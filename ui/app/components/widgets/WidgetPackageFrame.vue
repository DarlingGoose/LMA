<script setup lang="ts">
import type { WidgetBlock, WidgetDefinition } from '~/types/widgets'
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
const pendingAction = ref<{ id: string; actionId: string; event: unknown } | null>(null)
let active = true
let messageWindowStart = 0
let messageCount = 0
let handshake: ReturnType<typeof setTimeout> | null = null
let observer: IntersectionObserver | null = null
const path = computed(() => `/v1/widgets/${encodeURIComponent(props.block.connector_id)}/${encodeURIComponent(props.block.plugin_id)}/${encodeURIComponent(props.definition.id)}`)
const requestBody = computed(() => ({ revision: props.definition.revision, parameters: props.block.parameters ?? {} }))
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
    const action = props.definition.actions?.find(item => item.id === actionId)
    if (!action) throw new Error('Action unavailable')
    let approvalId: string | undefined
    if (action.confirm) {
      const approval = await api.request<{ approval_id: string }>(`${path.value}/actions/${encodeURIComponent(actionId)}/approve`, { method: 'POST', body: { ...requestBody.value, event } })
      approvalId = approval.approval_id
    }
    const result = await api.request<{ result?: { isError?: boolean; is_error?: boolean; content?: Array<{ text?: string }> } }>(`${path.value}/actions/${encodeURIComponent(actionId)}/invoke`, { method: 'POST', body: { ...requestBody.value, event, approval_id: approvalId } })
    if (result?.result?.isError || result?.result?.is_error) throw new Error(result.result.content?.find(part => part.text)?.text || 'Action failed')
    reply(id, result)
  } catch (reason) { reply(id, undefined, widgetError(reason)) }
}
function releaseSubscriptions() { for (const release of releases.values()) release(); releases.clear() }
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
    const target = args.target
    if (typeof target !== 'string' || target.length > 512 || !target.startsWith('/') || target.startsWith('//') || /[\\\u0000-\u001f]/.test(target)) { reply(id, undefined, 'Invalid navigation target'); return }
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
      if (props.block.mode === 'snapshot') { reply(id, method === 'getSnapshot' ? props.block.snapshot?.[sourceId]?.data : { data: props.block.snapshot?.[sourceId]?.data, status: 'snapshot' }); return }
      try {
        const result = await api.request<{ data: unknown; artifact?: unknown; status?: string }>(`${path.value}/sources/${encodeURIComponent(sourceId)}/snapshot`, { method: 'POST', body: requestBody.value })
        reply(id, method === 'getSnapshot' ? result.data : { data: result.data, artifact: result.artifact, status: result.status })
      } catch (reason) { reply(id, undefined, widgetError(reason)) }
      return
    }
    if (props.block.mode === 'snapshot' || !visible.value || document.hidden) { reply(id, undefined, 'Widget is not visible'); return }
    const subscription = args.subscription
    if (typeof subscription !== 'string' || !/^s\d{1,12}$/.test(subscription) || releases.size >= 8 || releases.has(subscription)) { reply(id, undefined, 'Subscription limit reached'); return }
    const subPath = `${path.value}/sources/${encodeURIComponent(sourceId)}/subscriptions`
    const release = acquireWidgetSubscription(JSON.stringify([subPath, requestBody.value]), api.request, api.resolveUrl(subPath), requestBody.value, props.definition.sources.find(source => source.id === sourceId)?.interval_seconds || 2, value => post({ kind: 'event', subscription, value }))
    releases.set(subscription, release)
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
  window.addEventListener('message', onMessage)
  document.addEventListener('visibilitychange', onVisibility)
  observer = new IntersectionObserver(entries => { visible.value = Boolean(entries[0]?.isIntersecting) && !document.hidden })
  if (root.value) observer.observe(root.value)
  void loadPackage()
})
onUnmounted(() => { active = false; window.removeEventListener('message', onMessage); document.removeEventListener('visibilitychange', onVisibility); observer?.disconnect(); releaseSubscriptions(); if (handshake) clearTimeout(handshake) })
function confirmAction() { const action = pendingAction.value; pendingAction.value = null; if (action) void executeAction(action.id, action.actionId, action.event) }
function cancelAction() { const action = pendingAction.value; pendingAction.value = null; if (action) reply(action.id, undefined, 'Action canceled') }
</script>

<template>
  <section ref="root" class="space-y-2" :style="{ minHeight: preferredHeight + 'px' }" :aria-label="definition.name">
    <p v-if="loading && !failed" role="status" class="text-sm text-muted">Loading custom widget…</p>
    <template v-if="failed">
      <p role="alert" class="text-xs text-error">Custom view unavailable: {{ failed }}. Showing the standard widget.</p>
      <WidgetsWidgetHost :connector-id="block.connector_id" :plugin-id="block.plugin_id" :definition="definition" :parameters="block.parameters" :mode="block.mode" :snapshot="block.snapshot" :size="size" />
    </template>
    <iframe v-if="srcdoc && !failed && visible" ref="frame" :srcdoc="srcdoc" sandbox="allow-scripts" referrerpolicy="no-referrer" :title="`${definition.name} custom view`" class="w-full rounded-lg border border-default bg-default" :style="{ height: preferredHeight + 'px' }" />
    <div v-if="pendingAction" class="lma-panel flex flex-wrap items-center gap-2 p-3 text-sm" role="group" :aria-label="`Confirm ${pendingAction.actionId}`"><span>Run {{ pendingAction.actionId }}?</span><UButton size="xs" label="Confirm" @click="confirmAction" /><UButton size="xs" color="neutral" variant="outline" label="Cancel" @click="cancelAction" /></div>
  </section>
</template>
