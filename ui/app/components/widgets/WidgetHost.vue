<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { extractApiError, useApi } from '~/composables/useApi'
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
const sourceArtifacts = reactive<Record<string, { id: string; total_bytes: number; expires_at: string }>>({})
const artifactPages = reactive<Record<string, { content: string; next_offset: number; has_more: boolean }>>({})
const artifactErrors = reactive<Record<string, string>>({})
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
const context = computed<WidgetContext>(() => ({ sources: data, state, params: params.value, status: sourceStatus, errors: sourceErrors, updated: lastUpdated, now: now.value }))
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
async function refreshAll() { if (!props.snapshot) await Promise.all((props.definition.sources ?? []).map(source => refreshSource(source, true))) }
function stopPolling() { for (const release of releases.values()) release(); releases.clear() }
function startPolling(source: WidgetSource) {
  if (!active || !visible.value || document.hidden || releases.has(source.id) || props.mode === 'snapshot') return
  const path = `${widgetPath.value}/sources/${encodeURIComponent(source.id)}/subscriptions`
  const body = widgetRequest.value
  releases.set(source.id, acquireWidgetSubscription(JSON.stringify([path, body]), api.request, path, body, source.interval_seconds || 2, envelope => acceptEnvelope(source, { ...envelope, error: envelope.error ? widgetErrorMessage({ message: envelope.error }) : undefined })))
}
function onDocumentVisibility() {
  if (props.snapshot) return
  if (document.hidden) { stopPolling(); for (const controller of controllers.values()) controller.abort() }
  else if (visible.value) for (const source of props.definition.sources ?? []) {
    if (source.refresh === 'polling' && props.mode !== 'snapshot') startPolling(source)
    else if (sourceStatus[source.id] === undefined) void refreshSource(source)
  }
}
function sourceReferences(source: WidgetSource, id: string): boolean {
  const bindings = JSON.stringify([source.arguments, source.when])
  return bindings.includes(`$sources.${id}.`) || bindings.includes(`"$sources.${id}"`)
}
function reactiveSources(): WidgetSource[] {
  const sources = props.definition.sources ?? []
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
}, { deep: true })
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
onUnmounted(() => { active = false; for (const timer of timers.values()) clearTimeout(timer); for (const controller of controllers.values()) controller.abort(); if (clock) clearInterval(clock); document.removeEventListener('visibilitychange', onDocumentVisibility); observer?.disconnect(); stopPolling() })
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
    <div v-for="(artifact, id) in sourceArtifacts" :key="`artifact-${id}`" class="text-xs space-y-1">
      <p>Showing a preview of {{ id }} ({{ artifact.total_bytes.toLocaleString() }} bytes).</p>
      <button type="button" class="text-primary underline" @click="readArtifactPage(id)">{{ artifactPages[id]?.has_more ? 'Next result page' : artifactPages[id] ? 'Read from start' : 'Inspect stored result' }}</button>
      <pre v-if="artifactPages[id]" class="max-h-64 overflow-auto whitespace-pre-wrap break-all">{{ artifactPages[id].content }}</pre>
      <p v-if="artifactErrors[id]" role="alert" class="text-error">{{ artifactErrors[id] }}</p>
    </div>
    <p v-if="Object.keys(lastUpdated).length" class="text-xs text-muted">Updated {{ new Date(Object.values(lastUpdated).sort().at(-1) || '').toLocaleTimeString() }}</p>
  </section>
</template>
