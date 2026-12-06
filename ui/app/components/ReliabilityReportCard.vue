<script setup lang="ts">
import type { ReliabilityRecord } from '~/types/api'

const props = defineProps<{
  record: ReliabilityRecord
  canRetry?: boolean
}>()

const emit = defineEmits<{
  retry: []
}>()

const expanded = ref(false)

const statusMeta = computed(() => {
  const outcome = props.record.outcome || ''
  const errCode = props.record.error_code || ''
  if (errCode === 'model_unavailable') {
    return {
      label: 'Verifier unavailable',
      tone: 'text-warning',
      icon: 'i-lucide-shield-alert',
      failed: true,
    }
  }
  switch (outcome) {
    case 'accepted':
      return {
        label: 'Policy accepted',
        tone: 'text-success',
        icon: 'i-lucide-shield-check',
        failed: false,
      }
    case 'accepted_with_warnings':
      return {
        label: 'Accepted with warnings',
        tone: 'text-warning',
        icon: 'i-lucide-shield-alert',
        failed: false,
      }
    case 'abstained':
      return {
        label: 'Abstained (unverifiable)',
        tone: 'text-warning',
        icon: 'i-lucide-shield-question',
        failed: true,
      }
    case 'rejected':
      return {
        label: 'Rejected by policy',
        tone: 'text-error',
        icon: 'i-lucide-shield-x',
        failed: true,
      }
    case 'error':
      return {
        label: errCode === 'canceled' ? 'Verification canceled' : 'Verification error',
        tone: 'text-error',
        icon: 'i-lucide-shield-x',
        failed: true,
      }
    default:
      return {
        label: `Checked (${props.record.mode})`,
        tone: 'text-muted',
        icon: 'i-lucide-shield',
        failed: false,
      }
  }
})

const hasUnchecked = computed(() => (props.record.unchecked_scope?.length ?? 0) > 0)
const evidenceList = computed(() => props.record.evidence ?? [])
</script>

<template>
  <section
    v-if="record && record.mode !== 'off'"
    class="mt-2 rounded-lg border border-default/70 bg-elevated/40 px-3 py-2 text-xs"
    role="region"
    aria-label="Reliability verification report"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2 min-w-0">
        <UIcon :name="statusMeta.icon" class="size-3.5 shrink-0" :class="statusMeta.tone" />
        <span class="font-medium text-highlighted">{{ statusMeta.label }}</span>
        <span class="rounded bg-muted/20 px-1.5 py-0.5 text-[10px] uppercase tracking-wide text-muted">
          {{ record.mode }}
        </span>
        <span v-if="record.issue_count" class="text-[11px] text-warning">
          {{ record.issue_count }} {{ record.issue_count === 1 ? 'finding' : 'findings' }}
        </span>
        <span v-if="record.duration_ms" class="text-[11px] text-muted">
          {{ record.duration_ms }}ms
        </span>
      </div>

      <div class="flex items-center gap-2">
        <button
          v-if="statusMeta.failed && canRetry"
          type="button"
          class="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/10 transition cursor-pointer"
          @click="emit('retry')"
        >
          <UIcon name="i-lucide-rotate-cw" class="size-3" />
          Retry turn
        </button>
        <button
          type="button"
          class="inline-flex items-center gap-1 text-[11px] text-muted hover:text-highlighted transition cursor-pointer"
          :aria-expanded="expanded"
          @click="expanded = !expanded"
        >
          <span>{{ expanded ? 'Hide report' : 'Report details' }}</span>
          <UIcon :name="expanded ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'" class="size-3" />
        </button>
      </div>
    </div>

    <div v-if="expanded" class="mt-2 space-y-2 border-t border-default/50 pt-2 text-[11px] text-muted">
      <p class="text-[11px] text-toned">
        Policy acceptance reflects configured checks only, not universal factual certainty.
      </p>

      <div v-if="record.checked_scope?.length" class="space-y-0.5">
        <div class="font-medium text-highlighted">Checked scope</div>
        <div class="flex flex-wrap gap-1">
          <span
            v-for="item in record.checked_scope"
            :key="item"
            class="rounded bg-default/60 px-1.5 py-0.5 font-mono text-[10px]"
          >
            {{ item }}
          </span>
        </div>
      </div>

      <div v-if="hasUnchecked" class="space-y-0.5">
        <div class="font-medium text-highlighted">Unchecked / limitations</div>
        <div class="flex flex-wrap gap-1">
          <span
            v-for="item in record.unchecked_scope"
            :key="item"
            class="rounded bg-warning/10 text-warning px-1.5 py-0.5 font-mono text-[10px]"
          >
            {{ item }}
          </span>
        </div>
      </div>

      <div v-if="evidenceList.length > 0" class="space-y-1">
        <div class="font-medium text-highlighted">Evidence references ({{ evidenceList.length }})</div>
        <ul class="space-y-0.5">
          <li v-for="ev in evidenceList" :key="ev.id" class="flex flex-wrap items-center gap-1.5">
            <span class="font-mono text-[10px] text-primary">[{{ ev.id }}]</span>
            <span class="rounded bg-muted/20 px-1 py-0.2 text-[10px]">{{ ev.kind }}</span>
            <a
              v-if="ev.source_uri"
              :href="ev.source_uri"
              target="_blank"
              rel="noopener noreferrer"
              class="underline hover:text-highlighted truncate max-w-xs"
            >
              {{ ev.title || ev.source_uri }}
            </a>
            <code v-else-if="ev.source_path" class="text-[10px] text-toned">{{ ev.source_path }}</code>
            <span v-else-if="ev.title">{{ ev.title }}</span>
            <span v-if="ev.truncated || ev.model_truncated" class="text-[10px] text-warning">(truncated)</span>
          </li>
        </ul>
      </div>

      <div v-if="record.failed_tool_calls" class="text-warning">
        {{ record.failed_tool_calls }} failed tool {{ record.failed_tool_calls === 1 ? 'call' : 'calls' }} excluded from evidence.
      </div>
    </div>
  </section>
</template>
