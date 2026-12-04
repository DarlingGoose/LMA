<script setup lang="ts">
import type { ActivityEventItem } from '~/types/api'

defineProps<{
  events: ActivityEventItem[]
  streaming?: boolean
}>()

function iconFor(ev: ActivityEventItem): string {
  if (ev.kind === 'connection') return 'i-lucide-plug'
  if (ev.kind === 'tool') return 'i-lucide-wrench'
  if (ev.kind === 'compaction') return 'i-lucide-layers'
  if (ev.kind === 'cancelled') return 'i-lucide-square'
  if (ev.kind === 'error') return 'i-lucide-alert-circle'
  return 'i-lucide-activity'
}
</script>

<template>
  <div
    v-if="events.length > 0"
    class="rounded-lg border border-muted bg-muted/30 px-3 py-2 text-xs space-y-1.5"
    role="status"
    aria-live="polite"
    aria-label="Assistant activity timeline"
  >
    <div class="flex items-center justify-between">
      <span class="font-medium text-highlighted flex items-center gap-1.5">
        <UIcon
          :name="streaming ? 'i-lucide-loader-circle' : 'i-lucide-check-circle-2'"
          class="size-3.5 text-primary"
          :class="{ 'animate-spin': streaming }"
        />
        {{ streaming ? 'Live activity' : 'Turn activity' }}
      </span>
      <span class="text-muted">{{ events.length }} event{{ events.length === 1 ? '' : 's' }}</span>
    </div>

    <ol class="space-y-1">
      <li
        v-for="ev in events"
        :key="ev.id"
        class="flex items-start gap-2 text-muted"
      >
        <UIcon
          :name="iconFor(ev)"
          class="size-3.5 mt-0.5 shrink-0"
          :class="{
            'text-error': ev.kind === 'error' || ev.status === 'failed',
            'text-warning': ev.kind === 'cancelled',
            'text-primary': ev.status === 'running',
            'text-success': ev.status === 'completed',
          }"
        />
        <div class="min-w-0 flex-1">
          <span class="text-default font-medium">{{ ev.label }}</span>
          <span v-if="ev.detail" class="ml-1.5 text-muted">{{ ev.detail }}</span>
        </div>
      </li>
    </ol>
  </div>
</template>
