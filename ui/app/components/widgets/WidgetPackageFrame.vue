<script setup lang="ts">
import type { WidgetBlock, WidgetDefinition } from '~/types/widgets'
import { resolveWidgetArguments, safeWidgetLink, safeWidgetRoute } from '~/types/widgets'
import { acquireWidgetSubscription } from '~/utils/widgetSubscriptions'
import { verifyWidgetPackageMessage } from '~/utils/widgetPackageProtocol'

const props = defineProps<{ block: WidgetBlock; definition: WidgetDefinition; size: 'compact' | 'normal' | 'wide' }>()
const api = useApi()
const frame = ref<HTMLIFrameElement | null>(null)
const root = ref<HTMLElement | null>(null)
const visible = ref(false)
const srcdoc = ref('')
const loading = ref(true)
const failed = ref('')
const preferredHeight = ref(360)
const token = crypto.randomUUID()
const releases = new Map<string, () => void>()
const subscriptionSources = new Map<string, string>()
const sourceData = reactive<Record<string, unknown>>({})
const state = reactive<Record<string, unknown>>({})
const dialogText = ref('')
const dialogRef = ref<HTMLDialogElement | null>(null)
const pendingAction = ref<{ id: string; actionId: string; event: unknown } | null>(null)
let active = true
let messageWindowStart = 0
let messageCount = 0
let handshake: ReturnType<typeof setTimeout> | null = null
let observer: IntersectionObserver | null = null
const path = computed(() => `/v1/widgets/${encodeURIComponent(props.block.connector_id)}/${encodeURIComponent(props.block.plugin_id)}/${encodeURIComponent(props.definition.id)}`)
const requestBody = computed(() => ({ revision: props.definition.revision, parameters: props.block.parameters ?? {}, state: { ...state } }))
const instancePath = computed(() => `/v1/widget-instances/${encodeURIComponent(props.block.instance_id)}`)
const instanceVersion = ref(0)
let persistedState = '{}'
let instancePoll: ReturnType<typeof setInterval> | null = null
async function loadInstance() {
  if (props.block.mode === 'snapshot') return
  try {
    const current = await api.request<{ state: Record<string, unknown>; state_version: number }>(instancePath.value)
    if (!active || current.state_version <= instanceVersion.value) return
    for (const key of Object.keys(state)) delete state[key]
    Object.assign(state, current.state || {})
    persistedState = JSON.stringify(state)
    instanceVersion.value = current.state_version
    for (const [subscription, sourceId] of subscriptionSources) { releases.get(subscription)?.(); bindSubscription(subscription, sourceId) }
  } catch { /* A legacy placement can continue using its original widget route. */ }
}
async function persistState() {
  if (!instanceVersion.value) await loadInstance()
  if (!instanceVersion.value) return
  if (JSON.stringify(state) === persistedState) return
  const result = await api.request<{ state: Record<string, unknown>; state_version: number }>(`${instancePath.value}/state`, { method: 'POST', body: { expected_version: instanceVersion.value, idempotency_key: crypto.randomUUID(), state: { ...state } } })
  for (const key of Object.keys(state)) delete state[key]
  Object.assign(state, result.state)
  instanceVersion.value = result.state_version
  persistedState = JSON.stringify(state)
}
const allowed = (name: string) => Boolean(props.definition.view?.capabilities?.includes(name as 'snapshot' | 'subscribe' | 'invoke' | 'resize' | 'navigate'))

const bridge = String.raw`(function(){
  const protocol='lma-widget-v1';
  const instance=__INSTANCE__;
  const token=__TOKEN__;
  const parentOrigin=__PARENT_ORIGIN__;
  let seq=0;
  const pending=new Map();
  const listeners=new Map();
  function request(method,args){
    const id=String(++seq);
    return new Promise((resolve,reject)=>{
      if(pending.size>=16){reject(new Error('Too many pending widget calls'));return;}
      pending.set(id,{resolve,reject});
      parent.postMessage({protocol,instance,token,kind:'request',id,method,args},'*');
      setTimeout(()=>{const item=pending.get(id);if(item){pending.delete(id);item.reject(new Error('Widget host timed out'));}},15000);
    });
  }
  addEventListener('message',event=>{
    if(event.source!==parent||event.origin!==parentOrigin)return;
    const data=event.data;
    if(!data||data.protocol!==protocol||data.instance!==instance||data.token!==token)return;
    if(data.kind==='reply'){
      const item=pending.get(data.id);if(!item)return;
      pending.delete(data.id);
      if(data.error)item.reject(new Error(data.error));else item.resolve(data.value);
    }else if(data.kind==='event'){
      const listener=listeners.get(data.subscription);if(listener)listener(data.value);
    }
  });
  const sdk={
    version:1,
    getSnapshot(sourceId){return request('getSnapshot',{sourceId});},
    getSnapshotEnvelope(sourceId){return request('getSnapshotEnvelope',{sourceId});},
    readArtifactPage(sourceId,artifactId,offset=0){return request('readArtifactPage',{sourceId,artifactId,offset});},
    subscribe(sourceId,listener){
      if(typeof listener!=='function')throw new Error('subscribe requires a listener');
      const subscription='s'+(++seq);
      listeners.set(subscription,listener);
      request('subscribe',{sourceId,subscription}).catch(error=>{listeners.delete(subscription);listener({status:'error',error:String(error)});});
      return ()=>{listeners.delete(subscription);request('unsubscribe',{subscription}).catch(()=>{});};
    },
    invoke(actionId,event){return request('invoke',{actionId,event});},
    getParameters(){return request('getParameters',{});},
    setPreferredSize(height){return request('setPreferredSize',{height});},
    emitNavigation(target){return request('emitNavigation',{target});}
  };
  Object.defineProperty(window,'LMAWidget',{value:Object.freeze(sdk),writable:false,configurable:false});
  parent.postMessage({protocol,instance,token,kind:'ready',version:1},'*');
})();`
function post(data: Record<string, unknown>) {
  if (!active) return
  const payload = { protocol: 'lma-widget-v1', instance: props.block.instance_id, token, ...data }
  try { if (JSON.stringify(payload).length <= 64 * 1024) frame.value?.contentWindow?.postMessage(payload, '*') } catch { /* bounded bridge message */ }
}
function reply(id: string, value?: unknown, error?: string) { post({ kind: 'reply', id, value, error }) }
function widgetError(reason: unknown) { return extractApiError(reason).message.slice(0, 300) }
async function executeAction(id: string, actionId: string, event: unknown) {
  try {
    if (props.block.mode === 'snapshot') throw new Error('Saved snapshots are read-only')
    await persistState()
    const action = props.definition.actions?.find(item => item.id === actionId)
    if (!action) throw new Error('Action unavailable')
    if (action.kind && action.kind !== 'tool') {
      const resolved = resolveWidgetArguments(action.value, { sources: sourceData, state, params: props.block.parameters ?? {}, event: { value: event } })
      const value = typeof resolved === 'string' ? resolved.slice(0, 2000) : String(resolved ?? '')
      switch (action.kind) {
        case 'refresh': {
          const ids = action.refresh_sources?.length ? action.refresh_sources : (props.definition.sources ?? []).map(source => source.id)
          if (instanceVersion.value && ids.length === (props.definition.sources ?? []).length) {
            const result = await api.request<{ state_version: number; sources: Record<string, { data: unknown }> }>(`${instancePath.value}/refresh`, { method: 'POST', body: { expected_version: instanceVersion.value, idempotency_key: crypto.randomUUID() } })
            instanceVersion.value = result.state_version
            for (const sourceId of ids) { const envelope = result.sources[sourceId]; if (!envelope) continue; sourceData[sourceId] = envelope.data; for (const [subscription, subscribedSource] of subscriptionSources) if (subscribedSource === sourceId) post({ kind: 'event', subscription, value: envelope }) }
          } else await Promise.all(ids.map(async sourceId => {
            const envelope = await api.request<{ data: unknown }>(`${path.value}/sources/${encodeURIComponent(sourceId)}/snapshot`, { method: 'POST', body: requestBody.value })
            sourceData[sourceId] = envelope.data
            for (const [subscription, subscribedSource] of subscriptionSources) if (subscribedSource === sourceId) post({ kind: 'event', subscription, value: envelope })
          }))
          break
        }
        case 'state': {
          if (action.target) state[action.target] = resolved
          await persistState()
          for (const [subscription, sourceId] of subscriptionSources) { releases.get(subscription)?.(); bindSubscription(subscription, sourceId) }
          break
        }
        case 'navigate': { const target = safeWidgetRoute(action.target); if (!target) throw new Error('Navigation target is unavailable'); await navigateTo(target); break }
        case 'dialog': dialogText.value = value; await nextTick(); dialogRef.value?.showModal(); break
        case 'copy': await navigator.clipboard.writeText(value); break
        case 'download': {
          if (!action.target) throw new Error('Resource unavailable')
          const response = await fetch(api.resolveUrl(`${path.value}/resources/${encodeURIComponent(action.target)}`), { method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...requestBody.value, event: value || undefined }) })
          if (!response.ok) throw new Error(`Resource unavailable (${response.status})`)
          const blob = await response.blob()
          if (blob.size > 8 * 1024 * 1024) throw new Error('Resource is too large')
          const url = URL.createObjectURL(blob)
          const link = document.createElement('a'); link.href = url; link.download = action.target; link.click()
          setTimeout(() => URL.revokeObjectURL(url), 60_000)
          break
        }
        case 'link': { const target = safeWidgetLink(action.target); if (!target) throw new Error('Link is unavailable'); window.open(target, '_blank', 'noopener,noreferrer'); break }
        case 'auth': {
          const result = await api.request<{ authorize_url: string }>('/v1/integrations/oauth/start', { method: 'POST', body: { connector_id: props.block.connector_id, server_id: props.block.plugin_id, provider: props.block.plugin_id } })
          if (!result.authorize_url || new URL(result.authorize_url).protocol !== 'https:') throw new Error('Authentication URL unavailable')
          window.location.assign(result.authorize_url)
          break
        }
        case 'send_to_chat': await navigateTo({ path: '/', query: { prompt: value } }); break
        default: throw new Error('Action unavailable')
      }
      reply(id, true)
      return
    }
    let approvalId: string | undefined
    if (action.confirm) {
      const approval = await api.request<{ approval_id: string }>(`${path.value}/actions/${encodeURIComponent(actionId)}/approve`, { method: 'POST', body: { ...requestBody.value, event } })
      approvalId = approval.approval_id
    }
    let result: { result?: { isError?: boolean; is_error?: boolean; content?: Array<{ text?: string }> } }
    if (instanceVersion.value) {
      const instanceResult = await api.request<{ state_version: number; result: typeof result }>(`${instancePath.value}/actions/${encodeURIComponent(actionId)}`, { method: 'POST', body: { expected_version: instanceVersion.value, idempotency_key: crypto.randomUUID(), event, approval_id: approvalId } })
      instanceVersion.value = instanceResult.state_version
      result = instanceResult.result
    } else result = await api.request<typeof result>(`${path.value}/actions/${encodeURIComponent(actionId)}/invoke`, { method: 'POST', body: { ...requestBody.value, event, approval_id: approvalId } })
    if (result?.result?.isError || result?.result?.is_error) throw new Error(result.result.content?.find(part => part.text)?.text || 'Action failed')
    reply(id, result)
  } catch (reason) { reply(id, undefined, widgetError(reason)) }
}
function releaseSubscriptions() { for (const release of releases.values()) release(); releases.clear(); subscriptionSources.clear() }
function bindSubscription(subscription: string, sourceId: string) {
  const subPath = `${path.value}/sources/${encodeURIComponent(sourceId)}/subscriptions`
  const body = requestBody.value
  const release = acquireWidgetSubscription(JSON.stringify([subPath, body]), api.request, api.resolveUrl(subPath), body, props.definition.sources?.find(source => source.id === sourceId)?.interval_seconds || 2, value => { if (value.data !== undefined) sourceData[sourceId] = value.data; post({ kind: 'event', subscription, value }) })
  releases.set(subscription, release)
  subscriptionSources.set(subscription, sourceId)
}
function onVisibility() {
  if (document.hidden) { releaseSubscriptions(); visible.value = false }
  else if (root.value) visible.value = root.value.getBoundingClientRect().bottom > 0 && root.value.getBoundingClientRect().top < window.innerHeight
}
async function onMessage(message: MessageEvent) {
  if (!active) return
  const data = verifyWidgetPackageMessage(message, frame.value?.contentWindow ?? null, props.block.instance_id, token)
  if (!data) return
  if (data.kind === 'ready') {
    if (data.version !== 1) { failed.value = 'Widget SDK version is unsupported.'; return }
    if (handshake) clearTimeout(handshake)
    loading.value = false
    return
  }
  if (data.kind !== 'request' || typeof data.id !== 'string' || data.id.length > 32 || typeof data.method !== 'string') return
  const now = Date.now()
  if (now - messageWindowStart > 1000) { messageWindowStart = now; messageCount = 0 }
  if (++messageCount > 30) { reply(data.id, undefined, 'Widget message rate exceeded'); return }
  const id = data.id
  const args = data.args && typeof data.args === 'object' && !Array.isArray(data.args) ? data.args as Record<string, unknown> : {}
  const method = data.method
  if (method === 'getParameters') { reply(id, props.block.parameters ?? {}); return }
  if (method === 'unsubscribe') {
    const subscription = String(args.subscription ?? '')
    releases.get(subscription)?.()
    releases.delete(subscription)
    subscriptionSources.delete(subscription)
    reply(id, true)
    return
  }
  if (method === 'setPreferredSize' && allowed('resize')) {
    const height = Number(args.height)
    if (!Number.isFinite(height)) { reply(id, undefined, 'Invalid size'); return }
    preferredHeight.value = Math.min(900, Math.max(160, Math.round(height)))
    reply(id, preferredHeight.value)
    return
  }
  if (method === 'emitNavigation' && allowed('navigate')) {
    const target = safeWidgetRoute(args.target)
    if (!target) { reply(id, undefined, 'Invalid navigation target'); return }
    reply(id, true)
    await navigateTo(target)
    return
  }
  const sourceId = args.sourceId
  if ((method === 'getSnapshot' || method === 'getSnapshotEnvelope' || method === 'subscribe' || method === 'readArtifactPage') && typeof sourceId === 'string' && props.definition.sources?.some(source => source.id === sourceId) && allowed(method === 'subscribe' ? 'subscribe' : 'snapshot')) {
    if (method === 'readArtifactPage') {
      const artifactId = args.artifactId
      const offset = args.offset
      if (typeof artifactId !== 'string' || !/^[a-f0-9-]{36}$/i.test(artifactId) || typeof offset !== 'number' || !Number.isInteger(offset) || offset < 0 || offset > 256 * 1024) { reply(id, undefined, 'Invalid artifact page'); return }
      try {
        const page = await api.request(`${path.value}/sources/${encodeURIComponent(sourceId)}/artifacts/${encodeURIComponent(artifactId)}`, { query: { revision: props.definition.revision, view: 'page', offset, limit: 4096 } })
        reply(id, page)
      } catch (reason) { reply(id, undefined, widgetError(reason)) }
      return
    }
    if (method === 'getSnapshot' || method === 'getSnapshotEnvelope') {
      if (props.block.mode === 'snapshot') { sourceData[sourceId] = props.block.snapshot?.[sourceId]?.data; reply(id, method === 'getSnapshot' ? sourceData[sourceId] : { data: sourceData[sourceId], status: 'snapshot' }); return }
      try {
        const result = await api.request<{ data: unknown; artifact?: unknown; status?: string }>(`${path.value}/sources/${encodeURIComponent(sourceId)}/snapshot`, { method: 'POST', body: requestBody.value })
        sourceData[sourceId] = result.data
        reply(id, method === 'getSnapshot' ? result.data : { data: result.data, artifact: result.artifact, status: result.status })
      } catch (reason) { reply(id, undefined, widgetError(reason)) }
      return
    }
    if (props.block.mode === 'snapshot' || !visible.value || document.hidden) { reply(id, undefined, 'Widget is not visible'); return }
    const subscription = args.subscription
    if (typeof subscription !== 'string' || !/^s\d{1,12}$/.test(subscription) || releases.size >= 8 || releases.has(subscription)) { reply(id, undefined, 'Subscription limit reached'); return }
    bindSubscription(subscription, sourceId)
    reply(id, true)
    return
  }
  if (method === 'invoke' && allowed('invoke') && typeof args.actionId === 'string') {
    const action = props.definition.actions?.find(item => item.id === args.actionId)
    if (!action) { reply(id, undefined, 'Action unavailable'); return }
    if (pendingAction.value) { reply(id, undefined, 'Confirm the pending action first'); return }
    if (action.confirm) pendingAction.value = { id, actionId: action.id, event: args.event }
    else await executeAction(id, action.id, args.event)
    return
  }
  reply(id, undefined, 'Widget capability unavailable')
}
async function loadPackage() {
  const view = props.definition.view
  if (!view) return
  loading.value = true
  failed.value = ''
  srcdoc.value = ''
  try {
    const asset = await api.request<string>(`${path.value}/assets/${encodeURIComponent(view.digest)}`, { query: { revision: props.definition.revision } })
    if (!active || typeof asset !== 'string' || asset.length > 256 * 1024) throw new Error('Widget package unavailable')
    const script = bridge.replace('__INSTANCE__', JSON.stringify(props.block.instance_id)).replace('__TOKEN__', JSON.stringify(token)).replace('__PARENT_ORIGIN__', JSON.stringify(window.location.origin))
    srcdoc.value = `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: https://*.mzstatic.com; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'; navigate-to 'none'"><script>${script}<\/script></head><body>${asset}</body></html>`
  } catch (reason) { failed.value = widgetError(reason) }
  finally { if (failed.value) loading.value = false }
}
watch(() => [props.block.connector_id, props.block.plugin_id, props.block.widget_id, props.definition.revision, props.definition.view?.digest], () => { releaseSubscriptions(); void loadPackage() })
watch([srcdoc, visible], ([html, shown]) => {
  if (handshake) clearTimeout(handshake)
  if (html && shown && loading.value) handshake = setTimeout(() => { if (loading.value) { failed.value = 'Widget package did not start.'; loading.value = false } }, 5000)
  if (!shown) {
    releaseSubscriptions()
    if (html && !failed.value) loading.value = true
  }
})
onMounted(() => {
  void loadInstance()
  instancePoll = setInterval(() => { if (!document.hidden) void loadInstance() }, 2000)
  window.addEventListener('message', onMessage)
  document.addEventListener('visibilitychange', onVisibility)
  observer = new IntersectionObserver(entries => { visible.value = Boolean(entries[0]?.isIntersecting) && !document.hidden })
  if (root.value) observer.observe(root.value)
  void loadPackage()
})
onUnmounted(() => { active = false; if (instancePoll) clearInterval(instancePoll); window.removeEventListener('message', onMessage); document.removeEventListener('visibilitychange', onVisibility); observer?.disconnect(); releaseSubscriptions(); if (handshake) clearTimeout(handshake) })
function confirmAction() { const action = pendingAction.value; pendingAction.value = null; if (action) void executeAction(action.id, action.actionId, action.event) }
function cancelAction() { const action = pendingAction.value; pendingAction.value = null; if (action) reply(action.id, undefined, 'Action canceled') }
</script>

<template>
  <section ref="root" class="space-y-2" :style="{ minHeight: preferredHeight + 'px' }" :aria-label="definition.name">
    <p v-if="loading && !failed" role="status" class="text-sm text-muted">Loading custom widget…</p>
    <template v-if="failed">
      <p role="alert" class="text-xs text-error">Custom view unavailable: {{ failed }}. Showing the standard widget.</p>
      <WidgetsWidgetHost :instance-id="block.instance_id" :connector-id="block.connector_id" :plugin-id="block.plugin_id" :definition="definition" :parameters="block.parameters" :mode="block.mode" :snapshot="block.snapshot" :size="size" />
    </template>
    <iframe v-if="srcdoc && !failed && visible" ref="frame" :srcdoc="srcdoc" sandbox="allow-scripts" referrerpolicy="no-referrer" :title="`${definition.name} custom view`" class="w-full rounded-lg border border-default bg-default" :style="{ height: preferredHeight + 'px' }" />
    <div v-if="pendingAction" class="lma-panel flex flex-wrap items-center gap-2 p-3 text-sm" role="group" :aria-label="`Confirm ${pendingAction.actionId}`"><span>Run {{ pendingAction.actionId }}?</span><UButton size="xs" label="Confirm" @click="confirmAction" /><UButton size="xs" color="neutral" variant="outline" label="Cancel" @click="cancelAction" /></div>
    <dialog ref="dialogRef" class="max-w-lg rounded-xl border border-default bg-default p-4 text-highlighted shadow-xl"><p class="whitespace-pre-wrap break-words">{{ dialogText }}</p><form method="dialog" class="mt-4 text-right"><button type="submit" class="rounded border border-default px-3 py-1.5">Close</button></form></dialog>
  </section>
</template>
