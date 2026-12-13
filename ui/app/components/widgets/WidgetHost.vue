<script setup lang="ts">
import type { WidgetContext, WidgetDefinition, WidgetSource } from '~/types/widgets'
import { acquireWidgetSubscription, type WidgetEnvelope } from '~/utils/widgetSubscriptions'

const props = defineProps<{
  connectorId: string
  pluginId: string
  definition: WidgetDefinition
  parameters?: Record<string, unknown>
  mode?: 'live' | 'snapshot'
  size?: 'compact' | 'normal' | 'wide'
  snapshot?: Record<string, { data: unknown; timestamp: string }>
}>()
const api = useApi()
const root = ref<HTMLElement | null>(null)
const visible = ref(false)
const data = reactive<Record<string, unknown>>({})
const state = reactive<Record<string, unknown>>({})
const sourceStatus = reactive<Record<string, string>>({})
const sourceErrors = reactive<Record<string, string>>({})
const lastUpdated = reactive<Record<string, string>>({})
// Keep SSR and the first client render identical; start the live clock on mount.
const now = ref(0)
const busy = ref(false)
const actionError = ref('')
const actionNotice = ref('')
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
const context = computed<WidgetContext>(() => ({ sources: data, state, params: params.value, updated: lastUpdated, now: now.value }))
const releases = new Map<string, () => void>()
const inFlight = new Set<string>()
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
function acceptEnvelope(source: WidgetSource, envelope: WidgetEnvelope) {
  if (!active) return
  if (envelope.status === 'denied') envelope = { ...envelope, status: 'permission_denied', data: null }
  if (envelope.data !== undefined) data[source.id] = envelope.data
  if (envelope.timestamp) lastUpdated[source.id] = envelope.timestamp
  if (envelope.status === 'permission_denied') delete data[source.id]
  sourceStatus[source.id] = envelope.status === 'ready' && (envelope.data == null || (Array.isArray(envelope.data) && !envelope.data.length)) ? 'empty' : envelope.status
  if (envelope.status === 'ready' || envelope.status === 'empty') delete sourceErrors[source.id]
  else if (envelope.error) sourceErrors[source.id] = envelope.error
}
async function refreshSource(source: WidgetSource) {
  if (!active || !visible.value || inFlight.has(source.id) || document.hidden) return
  inFlight.add(source.id)
  sourceStatus[source.id] = data[source.id] === undefined ? 'loading' : sourceStatus[source.id] || 'ready'
  try {
    const reply = await api.request<{ data: unknown; timestamp: string }>(`${widgetPath.value}/sources/${encodeURIComponent(source.id)}/snapshot`, { method: 'POST', body: widgetRequest.value })
    if (active) acceptEnvelope(source, { status: 'ready', data: reply.data, timestamp: reply.timestamp })
  } catch (error) {
    if (active) {
      const status = (error as { statusCode?: number; status?: number }).statusCode ?? (error as { status?: number }).status
      sourceStatus[source.id] = status === 401 || status === 403 ? 'permission_denied' : data[source.id] === undefined ? 'error' : 'stale'
      sourceErrors[source.id] = widgetErrorMessage(error)
      if (sourceStatus[source.id] === 'permission_denied') delete data[source.id]
    }
  } finally { inFlight.delete(source.id) }
}
async function refreshAll() { if (!props.snapshot) await Promise.all((props.definition.sources ?? []).map(refreshSource)) }
function stopPolling() { for (const release of releases.values()) release(); releases.clear() }
function startPolling(source: WidgetSource) {
  if (!active || !visible.value || document.hidden || releases.has(source.id) || props.mode === 'snapshot') return
  const path = `${widgetPath.value}/sources/${encodeURIComponent(source.id)}/subscriptions`
  const body = widgetRequest.value
  releases.set(source.id, acquireWidgetSubscription(JSON.stringify([path, body]), api.request, path, body, source.interval_seconds || 2, envelope => acceptEnvelope(source, { ...envelope, error: envelope.error ? widgetErrorMessage({ message: envelope.error }) : undefined })))
}
function onDocumentVisibility() {
  if (props.snapshot) return
  if (document.hidden) stopPolling()
  else if (visible.value) for (const source of props.definition.sources ?? []) {
    if (source.refresh === 'polling' && props.mode !== 'snapshot') startPolling(source)
    else if (sourceStatus[source.id] === undefined) void refreshSource(source)
  }
}
async function invoke(actionId: string, eventValue?: unknown) {
  const action = props.definition.actions?.find(item => item.id === actionId)
  if (!action || busy.value) return
  actionError.value = ''
  actionNotice.value = ''
  busy.value = true
  try {
    let approvalId: string | undefined
    if (action.confirm) {
      const approval = await api.request<{ approval_id: string }>(`${widgetPath.value}/actions/${encodeURIComponent(actionId)}/approve`, { method: 'POST', body: { ...widgetRequest.value, state, event: eventValue } })
      approvalId = approval.approval_id
    }
    const reply = await api.request<ToolCallResponse>(`${widgetPath.value}/actions/${encodeURIComponent(actionId)}/invoke`, { method: 'POST', body: { ...widgetRequest.value, state, event: eventValue, approval_id: approvalId } })
    if (reply.result?.isError) throw new Error(reply.result.content?.[0]?.text || 'Tool returned an error')
    if (props.snapshot) { actionNotice.value = 'Action completed. Saved snapshot is unchanged.'; return }
    if (action.result_source) { data[action.result_source] = decodeResult(reply); lastUpdated[action.result_source] = new Date().toISOString() }
    const refreshIds = action.refresh_sources?.length ? action.refresh_sources : (props.definition.sources ?? []).map(source => source.id)
    await Promise.all(refreshIds.map(id => {
      const source = props.definition.sources?.find(item => item.id === id)
      return source ? refreshSource(source) : Promise.resolve()
    }))
  } catch (error) { actionError.value = widgetErrorMessage(error) }
  finally { busy.value = false }
}
onMounted(() => {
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
    if (visible.value && !wasVisible) for (const source of props.definition.sources ?? []) {
      if (props.snapshot) continue
      if (source.refresh === 'polling' && props.mode !== 'snapshot') startPolling(source)
      else void refreshSource(source)
    }
    else if (!visible.value && wasVisible) stopPolling()
  })
  if (root.value) observer.observe(root.value)
})
onUnmounted(() => { active = false; if (clock) clearInterval(clock); document.removeEventListener('visibilitychange', onDocumentVisibility); observer?.disconnect(); stopPolling() })
</script>

<template>
  <section ref="root" class="lma-panel p-4 space-y-3 min-w-0" :class="size === 'compact' ? 'max-w-sm' : size === 'wide' ? 'w-full' : 'max-w-2xl'" :aria-label="definition.name">
    <div class="flex items-start justify-between gap-3">
      <div><h2 class="font-semibold text-highlighted">{{ definition.name }}</h2><p v-if="definition.description" class="text-sm text-muted">{{ definition.description }}</p></div>
      <button v-if="!snapshot" type="button" class="text-xs text-muted hover:text-highlighted" @click="refreshAll">Refresh</button>
    </div>
    <WidgetsWidgetNode :node="definition.root" :context="context" :busy="busy" @action="invoke" @input="(id, value) => { state[id] = value }" />
    <p v-if="busy" role="status" class="text-xs text-muted">Working…</p>
    <p v-if="actionNotice" role="status" class="text-xs text-muted">{{ actionNotice }}</p>
    <p v-if="actionError" role="alert" class="text-sm text-error">{{ actionError }}</p>
    <div v-for="(status, id) in sourceStatus" :key="id" role="status" class="text-xs" :class="status === 'permission_denied' || status === 'error' ? 'text-error' : 'text-muted'">{{ id }}: {{ status.replaceAll('_', ' ') }}<template v-if="sourceErrors[id]"> — {{ sourceErrors[id] }}</template></div>
    <p v-if="Object.keys(lastUpdated).length" class="text-xs text-muted">Updated {{ new Date(Object.values(lastUpdated).sort().at(-1) || '').toLocaleTimeString() }}</p>
  </section>
</template>
