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
  <div class="w-full py-0.5 text-[11px]">
    <!-- Compact single-line divider -->
    <div class="flex items-center gap-2">
      <div class="h-px flex-1 bg-muted/70" />
      <button
        type="button"
        class="inline-flex items-center gap-1.5 rounded-full border border-muted/80 bg-elevated/70 hover:bg-elevated px-2.5 py-0.5 text-[11px] text-muted hover:text-highlighted transition-colors max-w-full"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <UIcon
          name="i-lucide-layers"
          class="size-3 shrink-0"
          :class="checkpoint.status === 'failed' ? 'text-error' : 'text-primary'"
        />
        <span class="font-medium text-default whitespace-nowrap">
          {{ statusBadge.label }}
        </span>
        <span class="text-muted/80 hidden sm:inline whitespace-nowrap">
          · {{ checkpoint.trigger === 'manual' ? 'Manual' : 'Auto' }}
        </span>
        <span
          v-if="checkpoint.status === 'failed' && checkpoint.error"
          class="text-error truncate max-w-48"
        >
          · {{ checkpoint.error }}
        </span>
        <UIcon
          :name="expanded ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
          class="size-3 shrink-0 text-muted"
        />
      </button>
      <div class="h-px flex-1 bg-muted/70" />
    </div>

    <!-- Expandable details -->
    <div v-if="expanded" class="mt-2 rounded-lg border border-muted bg-muted/25 p-2.5 text-xs space-y-2">
      <p v-if="checkpoint.status === 'failed' && checkpoint.error" class="text-error">
        {{ checkpoint.error }}
      </p>
      <p v-else class="text-muted text-[11px]">
        Earlier context above was summarized for the model window. Your original transcript remains intact.
      </p>

      <dl class="grid grid-cols-2 sm:grid-cols-4 gap-2 text-muted text-[11px]">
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

      <div v-if="checkpoint.summary" class="rounded border border-muted bg-default p-2 max-h-60 overflow-y-auto">
        <p class="font-medium text-highlighted text-[11px] mb-1">Checkpoint summary</p>
        <MarkdownRenderer :content="checkpoint.summary" />
      </div>
    </div>
  </div>
</template>
