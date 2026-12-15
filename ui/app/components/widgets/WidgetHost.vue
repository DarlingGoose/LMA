<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { extractApiError, useApi } from '~/composables/useApi'
import type { WidgetContext, WidgetDefinition, WidgetSource } from '~/types/widgets'
import { resolveWidgetArguments, safeWidgetLink, safeWidgetRoute } from '~/types/widgets'
import { acquireWidgetSubscription, type WidgetEnvelope } from '~/utils/widgetSubscriptions'

const props = defineProps<{
  instanceId?: string
  connectorId: string
  pluginId: string
  definition: WidgetDefinition
  parameters?: Record<string, unknown>
  mode?: 'live' | 'snapshot'
  size?: 'compact' | 'normal' | 'wide'
  snapshot?: Record<string, { data: unknown; timestamp: string }>
  canvasDocument?: { content: string; language: string; title: string } | null
  hostActionsOnly?: boolean
}>()
const api = useApi()
const root = ref<HTMLElement | null>(null)
const visible = ref(false)
const data = reactive<Record<string, unknown>>({})
const state = reactive<Record<string, unknown>>({})
const sourceStatus = reactive<Record<string, string>>({})
const sourceErrors = reactive<Record<string, string>>({})
const lastUpdated = reactive<Record<string, string>>({})
const sourceArtifacts = reactive<Record<string, { id: string; total_bytes: number; expires_at: string }>>({})
const artifactPages = reactive<Record<string, { content: string; next_offset: number; has_more: boolean }>>({})
const artifactErrors = reactive<Record<string, string>>({})
// Keep SSR and the first client render identical; start the live clock on mount.
const now = ref(0)
const busy = ref(false)
const actionError = ref('')
const actionNotice = ref('')
const dialogText = ref('')
const dialogRef = ref<HTMLDialogElement | null>(null)
const hostConfirmRef = ref<HTMLDialogElement | null>(null)
const pendingHostAction = ref<{ id: string; label: string; text: string; document?: { content: string; language: string; title: string } } | null>(null)
const instanceVersion = ref(0)
let persistedState = '{}'
let applyingRemote = false
let persistTimer: ReturnType<typeof setTimeout> | null = null
let instancePoll: ReturnType<typeof setInterval> | null = null
let pollRebind: ReturnType<typeof setTimeout> | null = null
function widgetErrorMessage(error: unknown): string {
  const status = (error as { statusCode?: number; status?: number; response?: { status?: number } } | null)?.statusCode
    ?? (error as { status?: number; response?: { status?: number } } | null)?.status
    ?? (error as { response?: { status?: number } } | null)?.response?.status
  if (status === 401) return 'Session expired. Sign in again.'
  if (status === 403) return 'Access to this widget was denied.'
  if (status === 404) return 'Widget route or revision was not found. Refresh the connector.'
  if (status === 502 || status === 504) return 'The widget API gateway is temporarily unavailable. Retry after the service recovers.'
  if (status === 503) return 'The connector or widget API is temporarily unavailable.'
  // A failed HTTP request can include "[POST]" in its message. Keep the
  // server's response visible so upstream plugin failures are diagnosable.
  if (!status && /NetworkError|Failed to fetch|<no response>/i.test(extractApiError(error).message)) return 'Cannot reach the widget API. It may be temporarily unavailable.'
  return extractApiError(error).message
}
const params = computed(() => {
  const defaults = Object.fromEntries(Object.entries(props.definition.parameters ?? {}).map(([name, spec]) => [name, spec.default ?? '']))
  return { ...defaults, ...(props.parameters ?? {}) }
})
const context = computed<WidgetContext>(() => ({ sources: data, state, params: params.value, status: sourceStatus, errors: sourceErrors, updated: lastUpdated, now: now.value, resourceLoader: loadResource, videoStreamUrl }))
const releases = new Map<string, () => void>()
const inFlight = new Set<string>()
const controllers = new Map<string, AbortController>()
const generations = new Map<string, number>()
const timers = new Map<string, ReturnType<typeof setTimeout>>()
let observer: IntersectionObserver | null = null
let clock: ReturnType<typeof setInterval> | null = null
let active = true

interface ToolCallResponse {
  result?: { structuredContent?: Record<string, unknown>; content?: Array<{ type?: string; text?: string }>; isError?: boolean }
}
function decodeResult(reply: ToolCallResponse): unknown {
  if (reply.result?.structuredContent) return reply.result.structuredContent
  const text = reply.result?.content?.find(item => item.type === 'text')?.text ?? ''
  try { return JSON.parse(text) } catch { throw new Error('Tool did not return valid JSON') }
}
const widgetPath = computed(() => `/v1/widgets/${encodeURIComponent(props.connectorId)}/${encodeURIComponent(props.pluginId)}/${encodeURIComponent(props.definition.id)}`)
const widgetRequest = computed(() => ({ revision: props.definition.revision, parameters: params.value }))
const instancePath = computed(() => `/v1/widget-instances/${encodeURIComponent(props.instanceId || '')}`)
async function loadInstance() {
  if (!props.instanceId || props.mode === 'snapshot' || props.snapshot) return
  try {
    const current = await api.request<{ state: Record<string, unknown>; state_version: number }>(instancePath.value)
    if (!active || current.state_version <= instanceVersion.value) return
    if (persistTimer) return
    applyingRemote = true
    for (const key of Object.keys(state)) delete state[key]
    Object.assign(state, current.state || {})
    persistedState = JSON.stringify(state)
    instanceVersion.value = current.state_version
    applyingRemote = false
    for (const source of props.definition.sources ?? []) void refreshSource(source, true)
  } catch { /* Legacy placements remain usable while registration catches up. */ }
}
async function persistState() {
  if (persistTimer) { clearTimeout(persistTimer); persistTimer = null }
  if (!props.instanceId || props.mode === 'snapshot' || props.snapshot) return
  if (!instanceVersion.value) await loadInstance()
  if (!instanceVersion.value) return
  const next = JSON.stringify(state)
  if (next === persistedState) return
  const result = await api.request<{ state_version: number; state: Record<string, unknown> }>(`${instancePath.value}/state`, {
    method: 'POST', body: { expected_version: instanceVersion.value, idempotency_key: crypto.randomUUID(), state: { ...state } },
  })
  applyingRemote = true
  for (const key of Object.keys(state)) delete state[key]
  Object.assign(state, result.state)
  applyingRemote = false
  instanceVersion.value = result.state_version
  persistedState = JSON.stringify(state)
}
watch(state, () => {
  if (applyingRemote || !props.instanceId || props.mode === 'snapshot' || props.snapshot) return
  if (JSON.stringify(state) === persistedState) return
  if (persistTimer) clearTimeout(persistTimer)
  persistTimer = setTimeout(() => { void persistState().catch(error => { actionError.value = widgetErrorMessage(error); void loadInstance() }) }, 350)
}, { deep: true })
async function loadResource(id: string, itemId?: string): Promise<{ url: string; mime: string }> {
  if (!props.definition.resources?.some(resource => resource.id === id)) throw new Error('Resource is unavailable')
  const response = await fetch(api.resolveUrl(`${widgetPath.value}/resources/${encodeURIComponent(id)}`), {
    method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...widgetRequest.value, state: { ...state }, event: itemId }),
  })
  if (!response.ok) throw new Error(`Resource unavailable (${response.status})`)
  const mime = response.headers.get('Content-Type')?.split(';')[0] || ''
  const blob = await response.blob()
  if (!mime || blob.size > 8 * 1024 * 1024) throw new Error('Resource is invalid or too large')
  return { url: URL.createObjectURL(blob), mime }
}
function videoStreamUrl(id: string, itemId?: string): string {
  const resource = props.definition.resources?.find(resource => resource.id === id)
  if (!resource || !resource.mime_types?.length || typeof window === 'undefined') return ''
  const hls = resource.mime_types.every(mime => mime === 'application/vnd.apple.mpegurl' || mime === 'application/x-mpegurl')
  if (!hls && resource.mime_types.some(mime => !mime.startsWith('video/'))) return ''
  const url = new URL(api.resolveUrl(`${widgetPath.value}/resources/${encodeURIComponent(id)}/${hls ? 'hls' : 'stream'}`), window.location.origin)
  url.searchParams.set('revision', String(props.definition.revision))
  if (itemId) url.searchParams.set('item_id', itemId)
  return url.toString()
}
function acceptEnvelope(source: WidgetSource, envelope: WidgetEnvelope) {
  if (!active) return
  const previous = JSON.stringify(data[source.id])
  if (envelope.artifact?.id) sourceArtifacts[source.id] = envelope.artifact
  else if (envelope.status === 'ready' || envelope.status === 'empty') { delete sourceArtifacts[source.id]; delete artifactPages[source.id] }
  if (envelope.status === 'denied') envelope = { ...envelope, status: 'permission_denied', data: null }
  if (envelope.data !== undefined) data[source.id] = envelope.data
  if (envelope.timestamp) lastUpdated[source.id] = envelope.timestamp
  if (envelope.status === 'permission_denied') delete data[source.id]
  sourceStatus[source.id] = envelope.status === 'ready' && (envelope.data == null || (Array.isArray(envelope.data) && !envelope.data.length)) ? 'empty' : envelope.status
  if (envelope.status === 'ready' || envelope.status === 'empty') delete sourceErrors[source.id]
  else if (envelope.error) sourceErrors[source.id] = envelope.error
  if (previous !== JSON.stringify(data[source.id]) && (envelope.status === 'ready' || envelope.status === 'empty')) {
    for (const dependent of props.definition.sources ?? []) {
      if (dependent.id !== source.id && sourceReferences(dependent, source.id) && !timers.has(dependent.id)) scheduleRefresh(dependent)
    }
  }
}
async function refreshSource(source: WidgetSource, replace = false) {
  if (!active || !visible.value || document.hidden || props.snapshot || props.mode === 'snapshot') return
  if (inFlight.has(source.id) && !replace) return
  controllers.get(source.id)?.abort()
  const controller = new AbortController()
  controllers.set(source.id, controller)
  const generation = (generations.get(source.id) ?? 0) + 1
  generations.set(source.id, generation)
  inFlight.add(source.id)
  sourceStatus[source.id] = data[source.id] === undefined ? 'loading' : sourceStatus[source.id] || 'ready'
  try {
    const reply = await api.request<{ data: unknown; timestamp: string; status?: string; artifact?: { id: string; total_bytes: number; expires_at: string } }>(`${widgetPath.value}/sources/${encodeURIComponent(source.id)}/snapshot`, { method: 'POST', body: { ...widgetRequest.value, state: { ...state } }, signal: controller.signal })
    if (active && !controller.signal.aborted && generations.get(source.id) === generation) {
      acceptEnvelope(source, { status: reply.status === 'empty' ? 'empty' : 'ready', data: reply.data, timestamp: reply.timestamp, artifact: reply.artifact })
    }
  } catch (error) {
    if (active && generations.get(source.id) === generation && !controller.signal.aborted) {
      const status = (error as { statusCode?: number; status?: number }).statusCode ?? (error as { status?: number }).status
      sourceStatus[source.id] = status === 401 || status === 403 ? 'permission_denied' : data[source.id] === undefined ? 'error' : 'stale'
      sourceErrors[source.id] = widgetErrorMessage(error)
      if (sourceStatus[source.id] === 'permission_denied') delete data[source.id]
    }
  } finally { if (generations.get(source.id) === generation) { inFlight.delete(source.id); controllers.delete(source.id) } }
}
async function readArtifactPage(sourceId: string) {
  const artifact = sourceArtifacts[sourceId]
  if (!artifact) return
  const offset = artifactPages[sourceId]?.has_more ? artifactPages[sourceId].next_offset : 0
  delete artifactErrors[sourceId]
  try {
    artifactPages[sourceId] = await api.request<{ content: string; next_offset: number; has_more: boolean }>(`${widgetPath.value}/sources/${encodeURIComponent(sourceId)}/artifacts/${encodeURIComponent(artifact.id)}`, { query: { revision: props.definition.revision, view: 'page', offset, limit: 4096 } })
  } catch (error) { artifactErrors[sourceId] = widgetErrorMessage(error) }
}
async function refreshAll() {
  if (props.snapshot || props.mode === 'snapshot') return
  actionError.value = ''
  try {
    if (props.instanceId) {
      await persistState()
      if (instanceVersion.value) {
        const result = await api.request<{ state_version: number; sources: Record<string, WidgetEnvelope> }>(`${instancePath.value}/refresh`, { method: 'POST', body: { expected_version: instanceVersion.value, idempotency_key: crypto.randomUUID() } })
        instanceVersion.value = result.state_version
        for (const source of props.definition.sources ?? []) if (result.sources[source.id]) acceptEnvelope(source, result.sources[source.id]!)
        return
      }
    }
    await Promise.all((props.definition.sources ?? []).filter(source => !source.internal).map(source => refreshSource(source, true)))
  } catch (error) { actionError.value = widgetErrorMessage(error) }
}
function stopPolling() { for (const release of releases.values()) release(); releases.clear() }
function startPolling(source: WidgetSource) {
  if (!active || !visible.value || document.hidden || releases.has(source.id) || props.mode === 'snapshot') return
  const path = `${widgetPath.value}/sources/${encodeURIComponent(source.id)}/subscriptions`
  const body = { ...widgetRequest.value, state: { ...state } }
  releases.set(source.id, acquireWidgetSubscription(JSON.stringify([path, body]), api.request, api.resolveUrl(path), body, source.interval_seconds || 2, envelope => acceptEnvelope(source, { ...envelope, error: envelope.error ? widgetErrorMessage({ message: envelope.error }) : undefined })))
}
function onDocumentVisibility() {
  if (props.snapshot) return
  if (document.hidden) { stopPolling(); for (const controller of controllers.values()) controller.abort() }
  else if (visible.value) for (const source of props.definition.sources ?? []) {
    if (['polling', 'event', 'stream'].includes(source.refresh || '') && props.mode !== 'snapshot') startPolling(source)
    else if (sourceStatus[source.id] === undefined) void refreshSource(source)
  }
}
function sourceReferences(source: WidgetSource, id: string): boolean {
  const bindings = JSON.stringify([source.arguments, source.when])
  return bindings.includes(`$sources.${id}.`) || bindings.includes(`"$sources.${id}"`)
}
function reactiveSources(): WidgetSource[] {
  const sources = (props.definition.sources ?? []).filter(source => !source.internal)
  const marked = new Set<string>()
  let changed = true
  while (changed) {
    changed = false
    for (const source of sources) {
      if (marked.has(source.id)) continue
      const bindings = JSON.stringify([source.arguments, source.when])
      if (/\$state\./.test(bindings) || [...marked].some(id => sourceReferences(source, id))) { marked.add(source.id); changed = true }
    }
  }
  return sources.filter(source => marked.has(source.id))
}
function scheduleRefresh(source: WidgetSource) {
  const prior = timers.get(source.id)
  if (prior) clearTimeout(prior)
  controllers.get(source.id)?.abort()
  generations.set(source.id, (generations.get(source.id) ?? 0) + 1)
  inFlight.delete(source.id)
  sourceStatus[source.id] = data[source.id] === undefined ? 'loading' : 'stale'
  timers.set(source.id, setTimeout(() => { timers.delete(source.id); void refreshSource(source, true) }, source.debounce_ms || 300))
}
watch(state, () => {
  if (props.snapshot || props.mode === 'snapshot') return
  for (const source of reactiveSources()) scheduleRefresh(source)
  if (pollRebind) clearTimeout(pollRebind)
  pollRebind = setTimeout(() => { pollRebind = null; stopPolling(); for (const source of props.definition.sources ?? []) if (['polling', 'event', 'stream'].includes(source.refresh || '')) startPolling(source) }, 350)
}, { deep: true })
function requestHostAction(actionId: string) {
  const action = props.definition.actions?.find(item => item.id === actionId && item.host_button)
  if (!action || busy.value) return
  const documentSnapshot = action.document_input && props.canvasDocument ? { ...props.canvasDocument } : undefined
  if (action.document_input && (!documentSnapshot || documentSnapshot.content.length > 12000)) {
    actionError.value = 'Open a Canvas document of at most 12 KB to use this action.'
    return
  }
  if (action.confirm) {
    pendingHostAction.value = { id: action.id, label: action.label || action.id, text: action.confirm_text || `Run ${action.label || action.id}?`, document: documentSnapshot }
    void nextTick(() => hostConfirmRef.value?.showModal())
  } else void invoke(action.id, undefined, undefined, documentSnapshot)
}
function confirmHostAction() {
  const pending = pendingHostAction.value
  pendingHostAction.value = null
  hostConfirmRef.value?.close()
  if (pending) void invoke(pending.id, undefined, undefined, pending.document)
}
async function invoke(actionId: string, eventValue?: unknown, item?: unknown, documentSnapshot?: { content: string; language: string; title: string }) {
  if (props.mode === 'snapshot' || props.snapshot) { actionError.value = 'Saved snapshots are read-only.'; return }
  const action = props.definition.actions?.find(item => item.id === actionId)
  if (!action || busy.value) return
  actionError.value = ''
  actionNotice.value = ''
  busy.value = true
  try {
    if (props.instanceId) await persistState()
    if (action.kind && action.kind !== 'tool') {
      const resolved = resolveWidgetArguments(action.value, { ...context.value, item, event: { value: eventValue } })
      const value = typeof resolved === 'string' ? resolved.slice(0, 2000) : String(resolved ?? '')
      switch (action.kind) {
        case 'refresh': {
          const ids = action.refresh_sources?.length ? action.refresh_sources : (props.definition.sources ?? []).filter(source => !source.internal).map(source => source.id)
          if (props.instanceId && ids.length === (props.definition.sources ?? []).filter(source => !source.internal).length) await refreshAll()
          else await Promise.all(ids.map(id => { const source = props.definition.sources?.find(source => source.id === id); return source ? refreshSource(source, true) : Promise.resolve() }))
          break
        }
        case 'state': if (action.target) state[action.target] = resolved; await persistState(); break
        case 'navigate': { const target = safeWidgetRoute(action.target); if (!target) throw new Error('Navigation target is unavailable'); await navigateTo(target); break }
        case 'dialog': dialogText.value = value; await nextTick(); dialogRef.value?.showModal(); break
        case 'copy': await navigator.clipboard.writeText(value); actionNotice.value = 'Copied.'; break
        case 'download': {
          if (!action.target) throw new Error('Resource is unavailable')
          const resource = await loadResource(action.target, value || undefined)
          const link = document.createElement('a')
          link.href = resource.url; link.download = action.target; link.click()
          setTimeout(() => URL.revokeObjectURL(resource.url), 60_000)
          break
        }
        case 'link': { const target = safeWidgetLink(action.target); if (!target) throw new Error('Link is unavailable'); window.open(target, '_blank', 'noopener,noreferrer'); break }
        case 'auth': {
          const result = await api.request<{ authorize_url: string }>('/v1/integrations/oauth/start', { method: 'POST', body: { connector_id: props.connectorId, server_id: props.pluginId, provider: props.pluginId } })
          if (!result.authorize_url || new URL(result.authorize_url).protocol !== 'https:') throw new Error('Authentication URL is unavailable')
          window.location.assign(result.authorize_url)
          break
        }
        case 'send_to_chat': await navigateTo({ path: '/', query: { prompt: value } }); break
        default: throw new Error('Unsupported action')
      }
      return
    }
    let approvalId: string | undefined
    if (action.confirm) {
      const approval = await api.request<{ approval_id: string }>(`${widgetPath.value}/actions/${encodeURIComponent(actionId)}/approve`, { method: 'POST', body: { ...widgetRequest.value, state, event: eventValue, document: documentSnapshot } })
      approvalId = approval.approval_id
    }
    let reply: ToolCallResponse
    if (props.instanceId && instanceVersion.value) {
      const instanceReply = await api.request<{ state_version: number; result: ToolCallResponse }>(`${instancePath.value}/actions/${encodeURIComponent(actionId)}`, { method: 'POST', body: { expected_version: instanceVersion.value, idempotency_key: crypto.randomUUID(), event: eventValue, document: documentSnapshot, approval_id: approvalId } })
      instanceVersion.value = instanceReply.state_version
      reply = instanceReply.result
    } else reply = await api.request<ToolCallResponse>(`${widgetPath.value}/actions/${encodeURIComponent(actionId)}/invoke`, { method: 'POST', body: { ...widgetRequest.value, state, event: eventValue, document: documentSnapshot, approval_id: approvalId } })
    if (reply.result?.isError) throw new Error(reply.result.content?.[0]?.text || 'Tool returned an error')
    if (props.snapshot) { actionNotice.value = 'Action completed. Saved snapshot is unchanged.'; return }
    if (action.result_source) { data[action.result_source] = decodeResult(reply); lastUpdated[action.result_source] = new Date().toISOString() }
    const refreshIds = action.refresh_sources?.length ? action.refresh_sources : (props.definition.sources ?? []).filter(source => !source.internal).map(source => source.id)
    await Promise.all(refreshIds.map(id => {
      const source = props.definition.sources?.find(item => item.id === id)
      return source ? refreshSource(source) : Promise.resolve()
    }))
  } catch (error) { actionError.value = widgetErrorMessage(error) }
  finally { busy.value = false }
}
onMounted(() => {
  void loadInstance()
  if (props.instanceId) instancePoll = setInterval(() => { if (!document.hidden) void loadInstance() }, 2000)
  now.value = Date.now()
  clock = setInterval(() => { now.value = Date.now() }, 1000)
  if (props.snapshot) for (const [id, value] of Object.entries(props.snapshot)) {
    data[id] = value.data
    lastUpdated[id] = value.timestamp
    sourceStatus[id] = 'snapshot'
  }
  document.addEventListener('visibilitychange', onDocumentVisibility)
  observer = new IntersectionObserver(entries => {
    const wasVisible = visible.value
    visible.value = Boolean(entries[0]?.isIntersecting)
    if (visible.value && !wasVisible && !props.hostActionsOnly) for (const source of props.definition.sources ?? []) {
      if (props.snapshot) continue
      if (['polling', 'event', 'stream'].includes(source.refresh || '') && props.mode !== 'snapshot') startPolling(source)
      else void refreshSource(source)
    }
    else if (!visible.value && wasVisible) stopPolling()
  })
  if (root.value) observer.observe(root.value)
})
onUnmounted(() => { active = false; if (persistTimer) clearTimeout(persistTimer); if (instancePoll) clearInterval(instancePoll); if (pollRebind) clearTimeout(pollRebind); for (const timer of timers.values()) clearTimeout(timer); for (const controller of controllers.values()) controller.abort(); if (clock) clearInterval(clock); document.removeEventListener('visibilitychange', onDocumentVisibility); observer?.disconnect(); stopPolling() })
</script>

<template>
  <section ref="root" class="lma-panel p-4 space-y-3 min-w-0" :class="size === 'compact' ? 'max-w-sm' : size === 'wide' ? 'w-full' : 'max-w-2xl'" :aria-label="hostActionsOnly ? `${definition.name} actions` : definition.name">
    <div v-if="!hostActionsOnly" class="flex items-start justify-between gap-3">
      <div><h2 class="font-semibold text-highlighted">{{ definition.name }}</h2><p v-if="definition.description" class="text-sm text-muted">{{ definition.description }}</p></div>
      <button v-if="!snapshot && mode !== 'snapshot'" type="button" class="text-xs text-muted hover:text-highlighted" @click="refreshAll">Refresh</button>
    </div>
    <WidgetsWidgetNode v-if="!hostActionsOnly" :node="definition.root" :context="context" :busy="busy || mode === 'snapshot' || !!snapshot" @action="invoke" @input="(id, value) => { state[id] = value }" />
    <div v-if="definition.actions?.some(action => action.host_button)" class="flex flex-wrap gap-2 border-t border-default pt-2" aria-label="Widget actions">
      <button v-for="action in definition.actions.filter(item => item.host_button)" :key="action.id" type="button" class="rounded border border-default px-2 py-1 text-xs hover:bg-elevated disabled:opacity-50" :disabled="busy || mode === 'snapshot' || !!snapshot || !!action.document_input && !canvasDocument" @click="requestHostAction(action.id)">{{ action.label || action.id }}</button>
    </div>
    <p v-if="busy" role="status" class="text-xs text-muted">Working…</p>
    <p v-if="actionNotice" role="status" class="text-xs text-muted">{{ actionNotice }}</p>
    <p v-if="actionError" role="alert" class="text-sm text-error">{{ actionError }}</p>
    <dialog ref="dialogRef" class="max-w-lg rounded-xl border border-default bg-default p-4 text-highlighted shadow-xl"><p class="whitespace-pre-wrap break-words">{{ dialogText }}</p><form method="dialog" class="mt-4 text-right"><button type="submit" class="rounded border border-default px-3 py-1.5">Close</button></form></dialog>
    <dialog ref="hostConfirmRef" class="max-w-lg rounded-xl border border-default bg-default p-4 text-highlighted shadow-xl" @close="pendingHostAction = null"><h3 class="font-semibold">{{ pendingHostAction?.label }}</h3><p class="mt-2 text-sm">{{ pendingHostAction?.text }}</p><p v-if="pendingHostAction?.document" class="mt-2 text-xs text-muted">Document snapshot: {{ pendingHostAction.document.title }} ({{ pendingHostAction.document.content.length }} characters)</p><div class="mt-4 flex justify-end gap-2"><button type="button" class="rounded border border-default px-3 py-1.5" @click="hostConfirmRef?.close()">Cancel</button><button type="button" class="rounded bg-primary px-3 py-1.5 text-inverted" @click="confirmHostAction">Confirm</button></div></dialog>
    <div v-for="(status, id) in hostActionsOnly ? {} : sourceStatus" :key="id" role="status" class="text-xs" :class="status === 'permission_denied' || status === 'error' ? 'text-error' : 'text-muted'">{{ id }}: {{ status.replaceAll('_', ' ') }}<template v-if="sourceErrors[id]"> — {{ sourceErrors[id] }}</template></div>
    <div v-for="(artifact, id) in hostActionsOnly ? {} : sourceArtifacts" :key="`artifact-${id}`" class="text-xs space-y-1">
      <p>Showing a preview of {{ id }} ({{ artifact.total_bytes.toLocaleString() }} bytes).</p>
      <button type="button" class="text-primary underline" @click="readArtifactPage(id)">{{ artifactPages[id]?.has_more ? 'Next result page' : artifactPages[id] ? 'Read from start' : 'Inspect stored result' }}</button>
      <pre v-if="artifactPages[id]" class="max-h-64 overflow-auto whitespace-pre-wrap break-all">{{ artifactPages[id].content }}</pre>
      <p v-if="artifactErrors[id]" role="alert" class="text-error">{{ artifactErrors[id] }}</p>
    </div>
    <p v-if="!hostActionsOnly && Object.keys(lastUpdated).length" class="text-xs text-muted">Updated {{ new Date(Object.values(lastUpdated).sort().at(-1) || '').toLocaleTimeString() }}</p>
  </section>
</template>
