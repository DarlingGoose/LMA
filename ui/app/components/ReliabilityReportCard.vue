<script setup lang="ts">
import type { ReliabilityRecord } from '~/types/api'

const props = defineProps<{
  record: ReliabilityRecord
  canRetry?: boolean
  interruptReason?: string
}>()

const emit = defineEmits<{
  retry: []
}>()

const expanded = ref(false)
const interruptionLabel = computed(() => {
  const reason = props.interruptReason || props.record.unchecked_scope?.find(s => s.startsWith('turn_interrupted:'))?.split(':')[1]
  switch (reason) {
    case 'cancelled': return 'Stopped before verification'
    case 'timeout': return 'Model request timed out'
    case 'context_limit': return 'Model context limit reached'
    case 'output_limit': return 'Model output limit reached'
    case 'empty_response': return 'Model returned no answer'
    case 'upstream_error': return 'Model request failed'
    case 'stream_disconnected': return 'Connection interrupted'
    default: return reason ? 'Response interrupted' : 'Verification canceled'
  }
})

const statusMeta = computed(() => {
  const r = props.record
  const outcome = r.outcome || ''
  const errCode = r.error_code || ''
  if (errCode === 'model_unavailable') {
    return {
      label: 'Verifier unavailable',
      tone: 'text-warning',
      icon: 'i-lucide-shield-alert',
      failed: true,
    }
  }
  if (r.budget_exceeded || errCode === 'budget_exhausted') {
    return {
      label: 'Budget exhausted',
      tone: 'text-warning',
      icon: 'i-lucide-shield-alert',
      failed: outcome === 'rejected' || outcome === 'error',
    }
  }
  switch (outcome) {
    case 'accepted': {
      const semanticRan = (r.checked_claims ?? 0) > 0 && (!r.executed_checks || r.executed_checks.includes('semantic'))
      return {
        label: semanticRan ? 'Policy accepted' : 'Policy accepted (structural)',
        tone: semanticRan ? 'text-success' : 'text-muted',
        icon: semanticRan ? 'i-lucide-shield-check' : 'i-lucide-shield',
        failed: false,
      }
    }
    case 'accepted_with_warnings':
      return {
        label: 'Policy accepted with warnings',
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
        label: errCode === 'canceled' ? interruptionLabel.value : 'Verification error',
        tone: 'text-error',
        icon: 'i-lucide-shield-x',
        failed: true,
      }
    default:
      return {
        label: `Checked (${r.mode})`,
        tone: 'text-muted',
        icon: 'i-lucide-shield',
        failed: false,
      }
  }
})

const hasUnchecked = computed(() => (props.record.unchecked_scope?.length ?? 0) > 0)
const evidenceList = computed(() => props.record.evidence ?? [])
const hasVerdictCounts = computed(() => {
  const r = props.record
  return r.supported_claims !== undefined
    || r.contradicted_claims !== undefined
    || r.unsupported_claims !== undefined
    || r.unknown_claims !== undefined
})
const coverageSummary = computed(() => {
  const r = props.record
  const unchecked = r.unchecked_scope ?? []
  if (r.error_code === 'canceled') return props.interruptReason || unchecked.some(s => s.startsWith('turn_interrupted:'))
    ? 'No response was verified because generation did not finish.'
    : 'Verification was canceled before factual coverage could be determined.'
  if (r.error_code === 'model_unavailable') return 'Independent verifier unavailable; factual claims were not checked.'
  if (r.budget_exceeded || r.error_code === 'budget_exhausted') return 'Verification budget exhausted before completing all checks.'
  if (unchecked.includes('malformed_verifier_output')) return 'Verifier returned malformed output; factual claims could not be verified.'
  const nonFactual = unchecked.find(s => s.startsWith('semantic_not_applicable_profile:'))
  if (nonFactual) return `Non-factual profile (${nonFactual.split(':')[1]}); semantic factual verification not applicable.`
  if (r.executed_checks && !r.executed_checks.includes('semantic')) return 'Structural checks only; factual accuracy was not assessed.'
  if (r.checked_claims === undefined) return 'Factual coverage is unknown for this report.'
  if (r.checked_claims === 0) {
    if ((r.evidence?.length ?? 0) === 0 && (r.visible_evidence ?? 0) === 0) {
      return 'No evidence available and no factual claims were checked.'
    }
    return 'No factual claims were checked.'
  }
  const noEvidenceReasonLabel = (reason?: string): string => {
    switch (reason) {
      case 'closed_source': return 'closed-source task'
      case 'retrieval_disabled': return 'active retrieval disabled'
      case 'retrieval_denied': return 'active retrieval denied by policy'
      case 'no_eligible_tool': return 'no eligible retrieval tool authorized'
      case 'empty_results': return 'retrieval returned no results'
      case 'budget_exhausted': return 'retrieval budget exhausted'
      case 'retrieval_error': return 'retrieval error'
      case 'unavailable_offline': return 'offline mode'
      case 'no_source': return 'no source supplied'
      default: return ''
    }
  }
  if (r.substantive_evaluation === false || (r.model_calls ?? 0) === 0) {
    const why = noEvidenceReasonLabel(r.no_evidence_reason)
    return `${r.checked_claims} claims assigned verdicts without a model evaluation${why ? ` (${why})` : ''}; factual coverage remains unverified.`
  }
  const extracted = r.extracted_claims
  const count = extracted === undefined ? `${r.checked_claims} extracted claims checked` : `${r.checked_claims} of ${extracted} extracted claims checked`
  const omitted = r.omitted_claims ? `; ${r.omitted_claims} omitted` : ''
  const verifier = r.semantic_independent === false ? ' Model-assisted self-check.' : ' Model-assisted verification.'
  const repaired = (r.repairs ?? 0) > 0 ? ` Repaired (${r.repairs} ${r.repairs === 1 ? 'attempt' : 'attempts'}).` : ''
  const noEvidence = (r.evidence?.length ?? 0) === 0 && (r.visible_evidence ?? 0) === 0 ? ' No evidence available.' : ''
  const userOnly = r.source_fidelity_only || (r.evidence?.length && r.evidence.every(ev => ev.kind === 'user_reference'))
  return `${count}${omitted}.${verifier}${repaired}${noEvidence}${userOnly ? ' Checked against user-provided material; external truth is unconfirmed.' : ''}`
})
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

    <p class="mt-1 text-[11px] text-toned">{{ coverageSummary }}</p>

    <div v-if="expanded" class="mt-2 space-y-2 border-t border-default/50 pt-2 text-[11px] text-muted">
      <p class="text-[11px] text-toned">
        Policy acceptance reflects configured checks only, not universal factual certainty.
      </p>

      <div v-if="record.planned_checks?.length" class="text-[11px] text-toned">
        Planned: {{ record.planned_checks.join(', ') }}. Executed: {{ record.executed_checks?.join(', ') || 'none' }}.
        <span v-if="record.skipped_checks?.length">Skipped: {{ record.skipped_checks.join(', ') }}.</span>
      </div>
      <div v-if="record.action_claims !== undefined || record.tool_receipts !== undefined" class="text-[11px] text-toned">
        {{ record.action_claims ?? 'Unknown' }} action claims; {{ record.tool_receipts ?? 'unknown' }} tool receipts examined.
      </div>
      <div v-if="record.tool_availability" class="text-[11px] text-toned">
        Tools: {{ record.tool_availability.reason }} ({{ record.tool_availability.exposed_count }} exposed, {{ record.tool_availability.invoked_count }} invoked). {{ record.tool_availability.detail }}
      </div>
      <div v-if="record.retrieval" class="text-[11px] text-toned">
        Active evidence: {{ record.retrieval.reason || record.retrieval.policy }}; {{ record.retrieval.results }} results from {{ record.retrieval.tool_calls }} calls, {{ record.retrieval.failures }} failures.
      </div>
      <div v-if="hasVerdictCounts" class="text-[11px] text-toned">
        Verdicts: {{ record.supported_claims ?? 0 }} supported, {{ record.contradicted_claims ?? 0 }} contradicted, {{ record.unsupported_claims ?? 0 }} unsupported, {{ record.unknown_claims ?? 0 }} unknown, {{ record.ambiguous_claims ?? 0 }} ambiguous, {{ record.unverifiable_claims ?? 0 }} unverifiable.
      </div>
      <div v-if="record.model_calls !== undefined || record.repairs !== undefined || record.verifier_model || record.visible_evidence !== undefined" class="text-[11px] text-toned">
        <span v-if="record.verifier_model">Verifier: {{ record.verifier_model }} ({{ record.semantic_independent ? 'independent' : 'self-check' }}). </span>
        <span v-if="record.visible_evidence !== undefined">Visible evidence: {{ record.visible_evidence }}. </span>
        <span v-if="record.model_calls !== undefined">Model calls: {{ record.model_calls }}. </span>
        <span v-if="record.repairs !== undefined">Repairs: {{ record.repairs }}.</span>
      </div>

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
            <span v-if="ev.alias" class="font-mono text-[10px] text-muted">({{ ev.alias }})</span>
            <span class="rounded bg-muted/20 px-1 py-0.2 text-[10px]">{{ ev.kind }}</span>
            <span v-if="ev.generator_visible === false" class="rounded bg-info/10 text-info px-1 py-0.2 text-[10px]">critic-only</span>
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
