<script setup lang="ts">
import type { RetentionPolicy, UsageStatsResponse } from '~/types/api'
import { formatCompactNumber, formatDurationNS, formatSpeedTPS } from '~/composables/useUsageStats'

const props = defineProps<{
  retention: RetentionPolicy | null
}>()

const { activeProjectId, projects } = useWorkspaceContext()
const { fetchStats } = useUsageStats()

const loading = ref(false)
const stats = ref<UsageStatsResponse | null>(null)

const visible = computed(() =>
  Boolean(props.retention?.stats_opt_in) && props.retention?.stats_overview_widget !== false,
)

const activeProjectName = computed(() => {
  const proj = projects.value.find(p => p.id === activeProjectId.value)
  return proj?.name || 'Active workspace'
})

async function load() {
  if (!visible.value) {
    stats.value = null
    return
  }
  loading.value = true
  try {
    stats.value = await fetchStats({
      range: 'week',
      projectId: activeProjectId.value || undefined,
    })
  } catch {
    stats.value = null
  } finally {
    loading.value = false
  }
}

const maxTokens = computed(() => {
  const pts = stats.value?.daily ?? []
  let max = 0
  for (const pt of pts) {
    if (pt.total_tokens > max) max = pt.total_tokens
  }
  return max > 0 ? max : 1
})

const topModel = computed(() => stats.value?.models?.[0] || null)
const topTool = computed(() => stats.value?.tools?.[0] || null)

watch([visible, () => activeProjectId.value], () => {
  void load()
}, { immediate: true })
</script>

<template>
  <section
    v-if="visible"
    class="rounded-xl border border-muted bg-elevated/60 p-4 sm:p-5 space-y-4"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2">
        <UIcon name="i-lucide-bar-chart-3" class="size-4 text-primary" />
        <h2 class="text-sm font-semibold text-highlighted">
          7-day usage · {{ activeProjectName }}
        </h2>
      </div>
      <UButton
        to="/stats"
        size="xs"
        color="primary"
        variant="ghost"
        trailing-icon="i-lucide-arrow-right"
        label="Full stats"
      />
    </div>

    <div v-if="loading && !stats" class="grid grid-cols-2 sm:grid-cols-4 gap-3">
      <USkeleton v-for="i in 4" :key="i" class="h-14 rounded-lg" />
    </div>

    <div v-else-if="stats" class="grid grid-cols-1 lg:grid-cols-12 gap-4 items-end">
      <!-- Compact KPI tiles -->
      <div class="lg:col-span-7 grid grid-cols-2 sm:grid-cols-4 gap-2.5">
        <div class="rounded-lg border border-muted/70 bg-default/50 p-2.5 space-y-0.5">
          <p class="text-[11px] text-muted">Model time</p>
          <p class="text-base font-semibold text-highlighted">
            {{ formatDurationNS(stats.totals.total_duration_ns) }}
          </p>
          <p class="text-[10px] text-muted">{{ stats.totals.turns }} turns</p>
        </div>

        <div class="rounded-lg border border-muted/70 bg-default/50 p-2.5 space-y-0.5">
          <p class="text-[11px] text-muted">Tokens</p>
          <p class="text-base font-semibold text-highlighted">
            {{ formatCompactNumber(stats.totals.total_tokens) }}
          </p>
          <p class="text-[10px] text-muted">{{ formatSpeedTPS(stats.totals.avg_tokens_per_second) }}</p>
        </div>

        <div class="rounded-lg border border-muted/70 bg-default/50 p-2.5 space-y-0.5">
          <p class="text-[11px] text-muted">Top model</p>
          <p class="text-xs font-semibold text-highlighted truncate" :title="topModel?.model">
            {{ topModel?.model || '—' }}
          </p>
          <p class="text-[10px] text-muted">
            {{ topModel ? formatDurationNS(topModel.total_duration_ns) : 'No runs' }}
          </p>
        </div>

        <div class="rounded-lg border border-muted/70 bg-default/50 p-2.5 space-y-0.5">
          <p class="text-[11px] text-muted">Tool calls</p>
          <p class="text-base font-semibold text-highlighted">
            {{ formatCompactNumber(stats.totals.tool_calls) }}
          </p>
          <p class="text-[10px] text-muted truncate" :title="topTool?.tool_name">
            <template v-if="stats.totals.tool_failures > 0">
              {{ stats.totals.tool_failures }} failed
            </template>
            <template v-else-if="topTool">
              Top: {{ topTool.tool_name }}
            </template>
            <template v-else>
              None yet
            </template>
          </p>
        </div>
      </div>

      <!-- Mini 7-day token bar chart -->
      <div class="lg:col-span-5 rounded-lg border border-muted/70 bg-default/50 p-2.5 space-y-1.5">
        <div class="flex items-center justify-between text-[11px] text-muted">
          <span>Daily tokens (7d)</span>
          <span>{{ stats.daily.length }} active {{ stats.daily.length === 1 ? 'day' : 'days' }}</span>
        </div>
        <div v-if="stats.daily.length === 0" class="h-12 flex items-center justify-center text-[11px] text-muted">
          No activity in this workspace yet
        </div>
        <div v-else class="flex items-end gap-1.5 h-12">
          <div
            v-for="pt in stats.daily"
            :key="pt.day"
            class="flex-1 h-full flex items-end"
            :title="`${pt.day}: ${pt.total_tokens.toLocaleString()} tokens, ${pt.turns} turns`"
          >
            <div
              class="w-full rounded-t bg-primary/75 hover:bg-primary transition-colors"
              :style="{ height: `${Math.max(8, Math.round((pt.total_tokens / maxTokens) * 100))}%` }"
            />
          </div>
        </div>
      </div>
    </div>
  </section>
</template>
