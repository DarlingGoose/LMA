<script setup lang="ts">
import type { ActivityEventItem, ToolCallRecord } from '~/types/api'
import { groupActivity } from '~/utils/activity'

const props = defineProps<{ events: ActivityEventItem[]; toolCalls?: ToolCallRecord[]; streaming?: boolean; compact?: boolean; conversationId?: string; projectId?: string }>()
const api = useApi()
const expanded = ref(false)
const openGroups = ref(new Set<string>())
const openOutputs = ref(new Set<string>())
const outputText = ref<Record<string, string>>({})
const outputError = ref<Record<string, string>>({})
const loadingOutput = ref(new Set<string>())
const now = ref(Date.now())
let clock: ReturnType<typeof setInterval> | undefined
watch(() => props.streaming, active => {
  if (clock) clearInterval(clock)
  clock = active ? setInterval(() => { now.value = Date.now() }, 1000) : undefined
}, { immediate: true })
onUnmounted(() => { if (clock) clearInterval(clock) })

const groups = computed(() => groupActivity(props.events))
const toolCount = computed(() => props.events.filter(e => e.kind === 'tool').length)
const failed = computed(() => groups.value.reduce((n, g) => n + g.failed, 0))
const rejected = computed(() => groups.value.reduce((n, g) => n + g.rejected, 0))
const running = computed(() => groups.value.reduce((n, g) => n + g.running, 0))
const interrupted = computed(() => props.events.some(e => e.kind === 'error' || e.kind === 'cancelled'))
const turnCompleted = computed(() => props.events.some(e => e.turn_outcome === 'succeeded'))
const latestPhase = computed(() => [...props.events].reverse().find(e => e.kind === 'status'))
const lastEvent = computed(() => props.events[props.events.length - 1])
const shouldRender = computed(() => props.streaming || groups.value.length > 0)
const elapsed = computed(() => {
  const first = props.events[0]?.started_at || props.events[0]?.timestamp
  const last = lastEvent.value?.timestamp
  const start = first ? Date.parse(first) : NaN
  const end = props.streaming ? now.value : last ? Date.parse(last) : NaN
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return ''
  const seconds = Math.floor((end - start) / 1000)
  return seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m ${seconds % 60}s`
})
const phaseLabel = computed(() => {
  if (!props.streaming) return interrupted.value ? 'Response interrupted' : turnCompleted.value ? 'Response completed' : 'Activity'
  const phase = latestPhase.value?.label.toLowerCase() || ''
  if (phase.includes('approval')) return 'Waiting for approval'
  if (phase.includes('calling_tool') || running.value) return 'Running tools'
  if (phase.includes('verif')) return 'Verifying response'
  if (phase.includes('repair')) return 'Repairing response'
  if (phase.includes('synthesiz') || phase.includes('generat')) return 'Writing response'
  if (phase.includes('compaction')) return 'Compacting context'
  if (phase.includes('waiting')) return 'Waiting for model'
  return 'Working'
})
const statusColor = computed(() => interrupted.value || failed.value ? 'text-error' : rejected.value ? 'text-warning' : 'text-muted')

function toggleGroup(id: string) {
  const next = new Set(openGroups.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  openGroups.value = next
}
async function toggleOutput(call: ActivityEventItem) {
  if (!call.artifact_id || !props.conversationId) return
  const next = new Set(openOutputs.value)
  if (next.has(call.id)) { next.delete(call.id); openOutputs.value = next; return }
  next.add(call.id); openOutputs.value = next
  if (outputText.value[call.id] !== undefined || loadingOutput.value.has(call.id)) return
  const loading = new Set(loadingOutput.value); loading.add(call.id); loadingOutput.value = loading
  try {
    const result = await api.request<{ content: string }>(`/v1/chat/conversations/${encodeURIComponent(props.conversationId)}/tool-outputs/${encodeURIComponent(call.artifact_id)}`, { query: { project_id: props.projectId } })
    outputText.value = { ...outputText.value, [call.id]: result.content }
  } catch (error) {
    outputError.value = { ...outputError.value, [call.id]: extractApiError(error).message }
  } finally {
    const done = new Set(loadingOutput.value); done.delete(call.id); loadingOutput.value = done
  }
}
function callStatus(call: ActivityEventItem): string {
  if (call.outcome === 'rejected') return 'Rejected'
  if (call.outcome === 'cancelled' || call.outcome === 'interrupted') return 'Interrupted'
  if (call.status === 'failed') return 'Failed'
  if (call.status === 'running') return call.outcome === 'approval_required' ? 'Approval needed' : 'Running'
  return 'Completed'
}
function duration(ms?: number): string {
  if (ms === undefined || ms < 0) return ''
  return ms < 1000 ? `${ms}ms` : `${(ms / 1000).toFixed(1)}s`
}
const failureLabels: Record<string, string> = {
  authorization: 'Authorization or approval was denied',
  invalid_arguments: 'Tool arguments did not match the required schema',
  timeout: 'The tool timed out',
  rate_limited: 'The service rate limit was reached',
  not_found: 'The requested item or tool was not found',
  unavailable: 'The connector or upstream service was unavailable',
  tool_error: 'The tool reported an error',
}
function failureReason(call: ActivityEventItem): string {
  if (call.outcome === 'rejected') return 'The call was rejected or approval was denied.'
  if (call.status !== 'failed') return ''
  return failureLabels[call.failure_code || ''] || 'The tool failed; no detailed reason was retained.'
}
function resultPreview(call: ActivityEventItem): string {
  const record = props.toolCalls?.find(item => item.call_id === call.operation_id)
  const summary = record?.status === 'finished' || record?.status === 'partial' ? record.summary?.trim() : ''
  if (!summary || /https?:\/\/|bearer\s|(?:token|secret|password|credential|api[_-]?key)\s*[:=]/i.test(summary)) return ''
  return summary
}
</script>

<template>
  <div v-if="shouldRender" class="min-w-0 text-xs" aria-label="Turn activity">
    <UPopover v-model:open="expanded" :content="{ side: 'top', align: 'start', sideOffset: 8, collisionPadding: 12 }">
      <button type="button" class="inline-flex max-w-full items-center gap-1.5 rounded-full border border-default bg-elevated px-2.5 py-1 text-xs text-muted shadow-sm transition-colors hover:bg-accented focus-visible:outline-2 focus-visible:outline-primary disabled:cursor-default disabled:hover:bg-elevated"
        :disabled="groups.length === 0" :aria-expanded="groups.length ? expanded : undefined" :aria-label="groups.length ? `${phaseLabel}, ${toolCount} tool calls. Show activity details` : phaseLabel">
        <UIcon :name="streaming ? 'i-lucide-loader-circle' : interrupted || failed ? 'i-lucide-circle-alert' : rejected ? 'i-lucide-circle-minus' : 'i-lucide-check-circle-2'"
          class="size-3.5 shrink-0" :class="streaming ? 'animate-spin text-primary' : statusColor" />
        <span class="truncate font-medium text-highlighted">{{ phaseLabel }}</span>
        <span v-if="elapsed" class="shrink-0 text-[11px] text-muted">{{ elapsed }}</span>
        <span v-if="toolCount" class="shrink-0 text-[11px] text-muted">· {{ toolCount }} {{ toolCount === 1 ? 'call' : 'calls' }}</span>
        <span v-if="failed" class="shrink-0 text-[11px] text-error">· {{ failed }} failed</span>
        <span v-if="rejected" class="shrink-0 text-[11px] text-warning">· {{ rejected }} rejected</span>
        <UIcon v-if="groups.length" name="i-lucide-chevron-up" class="size-3 shrink-0 text-muted transition-transform" :class="expanded ? 'rotate-180' : ''" />
      </button>
      <template #content>
        <div class="w-[26rem] max-w-[calc(100vw-1rem)] p-2 text-xs">
          <div class="flex items-center justify-between gap-2 px-1 pb-2">
            <span class="font-semibold text-highlighted">Turn activity</span>
            <span class="text-muted">{{ toolCount }} {{ toolCount === 1 ? 'tool call' : 'tool calls' }}</span>
          </div>
          <div class="max-h-[min(60vh,24rem)] space-y-1 overflow-y-auto">
      <div v-for="group in groups" :key="group.id" class="rounded border border-default/70 bg-default/30">
        <button type="button" class="flex w-full min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 px-2 py-1.5 text-left focus-visible:outline-2 focus-visible:outline-primary" :aria-expanded="openGroups.has(group.id)" @click="toggleGroup(group.id)">
          <UIcon :name="group.kind === 'tools' ? 'i-lucide-wrench' : 'i-lucide-activity'" class="size-3 shrink-0" :class="group.failed ? 'text-error' : group.rejected ? 'text-warning' : 'text-muted'" />
          <span class="min-w-0 truncate font-medium text-highlighted">{{ group.label }}</span>
          <span v-if="group.kind === 'tools'" class="text-muted">{{ group.calls.length }} calls · {{ group.completed }} done<span v-if="group.running"> · {{ group.running }} running</span><span v-if="group.failed" class="text-error"> · {{ group.failed }} failed</span><span v-if="group.rejected" class="text-warning"> · {{ group.rejected }} rejected</span></span>
          <UIcon name="i-lucide-chevron-down" class="ml-auto size-3 shrink-0 transition-transform" :class="openGroups.has(group.id) ? 'rotate-180' : ''" />
        </button>
        <div v-if="openGroups.has(group.id)" class="max-h-64 space-y-1 overflow-y-auto border-t border-muted/70 p-2">
          <div v-for="(call, index) in group.calls" :key="call.id" class="min-w-0 rounded bg-elevated/60 px-2 py-1.5">
            <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
              <span class="font-medium text-highlighted">{{ group.kind === 'tools' ? `Call ${index + 1}` : call.label }}</span>
              <span :class="call.status === 'failed' ? call.outcome === 'rejected' ? 'text-warning' : 'text-error' : call.status === 'running' ? 'text-primary' : 'text-muted'">{{ callStatus(call) }}</span>
              <span v-if="duration(call.duration_ms)" class="text-muted">{{ duration(call.duration_ms) }}</span>
            </div>
            <p v-if="group.kind === 'tools' && call.argument_fields" class="mt-1 break-words text-[11px] text-muted">Inputs: {{ call.argument_fields }} <span class="text-dimmed">(values hidden)</span></p>
            <p v-if="group.kind === 'tools' && !call.argument_fields" class="mt-1 text-[11px] text-dimmed">Input values are not stored in activity history.</p>
            <p v-if="failureReason(call)" class="mt-1 break-words text-[11px] text-error">{{ failureReason(call) }}<span v-if="call.transport_status === 'failed'"> · Transport failed</span></p>
            <p v-if="resultPreview(call)" class="mt-1 max-h-28 overflow-auto whitespace-pre-wrap break-words rounded bg-default p-2 text-[11px] text-muted">{{ resultPreview(call) }}</p>
            <p v-if="call.operation_id" class="mt-1 truncate font-mono text-[10px] text-dimmed" :title="call.operation_id">Call ID: {{ call.operation_id }}</p>
            <p v-if="group.kind !== 'tools' && call.detail" class="mt-0.5 break-words text-[11px] text-muted">{{ call.detail }}</p>
            <button v-if="call.artifact_id && conversationId" type="button" class="mt-1 text-[11px] text-primary underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-primary" :aria-expanded="openOutputs.has(call.id)" @click="toggleOutput(call)">{{ openOutputs.has(call.id) ? 'Hide stored output' : 'Load stored output' }}</button>
            <div v-if="openOutputs.has(call.id)" class="mt-1">
              <span v-if="loadingOutput.has(call.id)" class="text-muted">Loading…</span>
              <span v-else-if="outputError[call.id]" class="text-error">{{ outputError[call.id] }}</span>
              <template v-else-if="outputText[call.id] !== undefined">
                <pre class="max-h-48 overflow-auto whitespace-pre-wrap break-words rounded bg-black p-2 font-mono text-[11px] text-green-200">{{ outputText[call.id]?.slice(0, 16384) }}</pre>
                <span v-if="(outputText[call.id]?.length || 0) > 16384" class="text-muted">Showing first 16 KiB</span>
              </template>
            </div>
          </div>
        </div>
      </div>
      </div>
          </div>
      </template>
    </UPopover>
  </div>
</template>
