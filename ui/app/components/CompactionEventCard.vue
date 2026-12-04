<script setup lang="ts">
import type { CompactionCheckpoint } from '~/types/api'

const props = defineProps<{
  checkpoint: CompactionCheckpoint
}>()

const expanded = ref(false)

const statusBadge = computed(() => {
  if (props.checkpoint.status === 'running') return { label: 'Compacting…', color: 'primary' as const }
  if (props.checkpoint.status === 'failed') return { label: 'Compaction failed', color: 'error' as const }
  return { label: `Compacted (rev ${props.checkpoint.revision})`, color: 'info' as const }
})
</script>

<template>
  <div class="rounded-lg border border-muted bg-muted/35 p-3 text-xs space-y-2">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2">
        <UIcon name="i-lucide-layers" class="size-4 text-primary shrink-0" />
        <span class="font-medium text-highlighted">Context compaction</span>
        <UBadge :color="statusBadge.color" variant="soft" size="xs">
          {{ statusBadge.label }}
        </UBadge>
        <span class="text-muted">
          {{ checkpoint.trigger === 'manual' ? 'Manual' : 'Automatic' }}
        </span>
      </div>

      <UButton
        size="xs"
        color="neutral"
        variant="ghost"
        :icon="expanded ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
        :label="expanded ? 'Hide details' : 'Inspect checkpoint'"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      />
    </div>

    <p v-if="checkpoint.status === 'failed' && checkpoint.error" class="text-error">
      {{ checkpoint.error }}
    </p>

    <p v-else class="text-muted">
      Earlier context was summarized for the model window. Your original conversation transcript remains intact above.
    </p>

    <div v-if="expanded" class="pt-2 border-t border-muted space-y-2">
      <dl class="grid grid-cols-2 sm:grid-cols-4 gap-2 text-muted">
        <div>
          <dt class="font-medium text-default">Trigger</dt>
          <dd class="capitalize">{{ checkpoint.trigger }}</dd>
        </div>
        <div>
          <dt class="font-medium text-default">Revision</dt>
          <dd>#{{ checkpoint.revision }}</dd>
        </div>
        <div>
          <dt class="font-medium text-default">Retained turns</dt>
          <dd>{{ checkpoint.retained_turns ?? 'Recent' }}</dd>
        </div>
        <div>
          <dt class="font-medium text-default">Token impact</dt>
          <dd v-if="checkpoint.tokens_before && checkpoint.tokens_after">
            {{ checkpoint.tokens_before }} → {{ checkpoint.tokens_after }}
          </dd>
          <dd v-else>Recorded</dd>
        </div>
      </dl>

      <div v-if="checkpoint.summary" class="rounded border border-muted bg-default p-2.5">
        <p class="font-medium text-highlighted mb-1">Checkpoint summary</p>
        <MarkdownRenderer :content="checkpoint.summary" />
      </div>
    </div>
  </div>
</template>
