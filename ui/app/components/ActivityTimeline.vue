<script setup lang="ts">
import type { ActivityEventItem } from '~/types/api'

const props = defineProps<{
  events: ActivityEventItem[]
  streaming?: boolean
  compact?: boolean
}>()

const expanded = ref(false)

const latestEvent = computed(() => props.events[props.events.length - 1] ?? null)
const hasError = computed(() => props.events.some(e => e.kind === 'error' || e.status === 'failed'))
const hasRunningTool = computed(() => props.events.some(e => (e.kind === 'tool' || e.kind === 'compaction' || e.kind === 'verification' || e.kind === 'repair') && e.status === 'running'))

// Meaningful steps to show when expanded (skip noisy duplicate status transitions)
const detailSteps = computed(() =>
  props.events.filter(e => e.kind === 'tool' || e.kind === 'compaction' || e.kind === 'verification' || e.kind === 'repair' || e.kind === 'connection' || e.kind === 'error' || e.kind === 'cancelled'),
)

const headlineLabel = computed(() => {
  const last = latestEvent.value
  if (!last) return props.streaming ? 'Connecting…' : ''
  if (last.kind === 'error') return last.detail || 'Response interrupted'
  if (last.kind === 'cancelled') return 'Stopped'
  if (!props.streaming) {
    const toolCount = props.events.filter(e => e.kind === 'tool').length
    const verCount = props.events.filter(e => e.kind === 'verification' || e.kind === 'repair').length
    if (toolCount > 0 && verCount > 0) return `Used ${toolCount} ${toolCount === 1 ? 'tool' : 'tools'} · checks run`
    if (toolCount > 0) return `Used ${toolCount} ${toolCount === 1 ? 'tool' : 'tools'}`
    if (verCount > 0) return `Checked (${verCount} ${verCount === 1 ? 'step' : 'steps'})`
    return `${detailSteps.value.length || props.events.length} ${(detailSteps.value.length || props.events.length) === 1 ? 'step' : 'steps'}`
  }
  const lower = last.label.toLowerCase()
  if (lower.includes('verif')) return 'Verifying…'
  if (lower.includes('repair')) return 'Repairing…'
  if (lower.includes('generating')) return 'Streaming…'
  if (lower.includes('waiting')) return 'Thinking…'
  if (lower.includes('finalizing')) return 'Finishing…'
  if (lower.includes('connected to model')) return 'Thinking…'
  return last.label.endsWith('…') ? last.label : `${last.label}…`
})

// Show while streaming (even before the first SSE event arrives), or after completion
// only if there were tools, errors, cancellations, or compaction events.
const shouldRender = computed(() => {
  if (props.streaming) return true
  if (props.events.length === 0) return false
  return detailSteps.value.some(e => e.kind !== 'connection')
})

const showList = computed(() => {
  if (detailSteps.value.length === 0) return false
  if (props.streaming && hasRunningTool.value) return true
  return expanded.value
})

function iconFor(ev: ActivityEventItem): string {
  if (ev.status === 'running') return 'i-lucide-loader-circle'
  if (ev.kind === 'error' || ev.status === 'failed') return 'i-lucide-circle-x'
  if (ev.kind === 'cancelled') return 'i-lucide-square'
  if (ev.kind === 'tool') return 'i-lucide-wrench'
  if (ev.kind === 'compaction') return 'i-lucide-layers'
  if (ev.kind === 'verification') return 'i-lucide-shield-check'
  if (ev.kind === 'repair') return 'i-lucide-sparkles'
  if (ev.kind === 'connection') return 'i-lucide-route'
  return 'i-lucide-check-circle-2'
}
</script>

<template>
  <div v-if="shouldRender" role="status" aria-live="polite" aria-label="Turn activity">
    <!-- Active streaming bar -->
    <div
      v-if="streaming"
      class="text-xs space-y-2"
      :class="compact
        ? ''
        : 'rounded-lg border border-default/70 bg-elevated/60 px-3 py-2'"
    >
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-2 min-w-0">
          <UIcon
            :name="hasError ? 'i-lucide-circle-alert' : 'i-lucide-loader-circle'"
            class="size-3.5 shrink-0"
            :class="hasError ? 'text-error' : 'animate-spin text-primary'"
          />
          <span class="font-medium text-highlighted truncate">{{ headlineLabel }}</span>
        </div>

        <button
          v-if="detailSteps.length > 0"
          type="button"
          class="inline-flex items-center gap-1 text-[11px] text-muted hover:text-highlighted transition cursor-pointer shrink-0"
          :aria-expanded="showList"
          @click="expanded = !expanded"
        >
          <span>{{ detailSteps.length }} {{ detailSteps.length === 1 ? 'step' : 'steps' }}</span>
          <UIcon
            name="i-lucide-chevron-down"
            class="size-3 transition-transform"
            :class="showList ? '' : '-rotate-90'"
          />
        </button>
      </div>

      <div v-if="showList" class="space-y-1 pt-1.5 border-t border-muted/70">
        <div
          v-for="ev in detailSteps"
          :key="ev.id"
          class="flex items-center gap-2 text-[11px]"
          :class="ev.status === 'running' ? 'text-primary font-medium' : ev.kind === 'error' || ev.status === 'failed' ? 'text-error' : 'text-muted'"
        >
          <UIcon
            :name="iconFor(ev)"
            class="size-3.5 shrink-0"
            :class="{
              'animate-spin': ev.status === 'running',
              'text-success': ev.status === 'completed' && ev.kind !== 'error',
            }"
          />
          <span class="truncate">{{ ev.label }}</span>
          <span v-if="ev.detail" class="truncate opacity-75">· {{ ev.detail }}</span>
        </div>
      </div>
    </div>

    <!-- Completed compact collapsible pill -->
    <div v-else class="space-y-1.5">
      <button
        type="button"
        class="inline-flex items-center gap-1.5 rounded-md border border-muted bg-elevated/50 px-2.5 py-1 text-[11px] text-muted hover:text-highlighted hover:bg-elevated transition cursor-pointer"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <UIcon
          :name="hasError ? 'i-lucide-circle-alert' : 'i-lucide-check-circle-2'"
          class="size-3.5"
          :class="hasError ? 'text-error' : 'text-success'"
        />
        <span>{{ headlineLabel }}</span>
        <UIcon
          name="i-lucide-chevron-down"
          class="size-3 transition-transform"
          :class="expanded ? '' : '-rotate-90'"
        />
      </button>

      <div
        v-if="expanded"
        class="rounded-lg border border-muted bg-elevated/40 px-3 py-2 space-y-1"
      >
        <div
          v-for="ev in detailSteps"
          :key="ev.id"
          class="flex items-center gap-2 text-[11px] text-muted"
          :class="{ 'text-error': ev.kind === 'error' || ev.status === 'failed' }"
        >
          <UIcon :name="iconFor(ev)" class="size-3.5 shrink-0" />
          <span class="truncate">{{ ev.label }}</span>
          <span v-if="ev.detail" class="truncate opacity-75">· {{ ev.detail }}</span>
        </div>
      </div>
    </div>
  </div>
</template>
