<script setup lang="ts">
import type { RetentionPolicy, UsageDailyPoint, UsageStatsRange, UsageStatsResponse } from '~/types/api'
import { formatCompactNumber, formatDurationNS, formatLatencyMS, formatSpeedTPS } from '~/composables/useUsageStats'

usePageSeo({
  title: 'Usage & Stats — Local Model Anywhere',
  description: 'Opt-in local usage statistics for model runtime, tokens, generation speed, and tool call health.',
  path: '/stats',
  type: 'website',
})

const api = useApi()
const toast = useToast()
const { user } = useAuth()
const { activeProjectId, projects } = useWorkspaceContext()
const { fetchStats, clearStats } = useUsageStats()

const range = ref<UsageStatsRange>('month')
const scope = ref<'all' | 'project'>('all')
const chartMetric = ref<'tokens' | 'turns' | 'tools'>('tokens')
const loading = ref(false)
const enabling = ref(false)
const clearing = ref(false)
const error = ref<string | null>(null)
const data = ref<UsageStatsResponse | null>(null)

const rangeOptions: Array<{ id: UsageStatsRange; label: string }> = [
  { id: 'day', label: 'Today' },
  { id: 'week', label: '7 days' },
  { id: 'month', label: '30 days' },
  { id: 'all', label: 'All time' },
]

const activeProjectName = computed(() => {
  const proj = projects.value.find(p => p.id === activeProjectId.value)
  return proj?.name || 'Active project'
})

const effectiveProjectId = computed(() =>
  scope.value === 'project' && activeProjectId.value ? activeProjectId.value : undefined,
)

async function load() {
  if (!user.value) return
  loading.value = true
  error.value = null
  try {
    data.value = await fetchStats({
      range: range.value,
      projectId: effectiveProjectId.value,
    })
  } catch (err) {
    error.value = extractApiError(err).message || 'Could not load usage stats.'
  } finally {
    loading.value = false
  }
}

async function enableStatsOptIn() {
  enabling.value = true
  try {
    const current = await api.request<RetentionPolicy>('/v1/chat/retention')
    await api.request('/v1/chat/retention', {
      method: 'PUT',
      body: {
        project_id: activeProjectId.value || undefined,
        chat_retention_days: current.chat_retention_days || null,
        memory_retention_days: current.memory_retention_days || null,
        memory_opt_in: Boolean(current.memory_opt_in),
        memory_auto_confirm: Boolean(current.memory_auto_confirm),
        memory_extractor_model: current.memory_extractor_model || '',
        memory_embedding_model: current.memory_embedding_model || '',
        stats_opt_in: true,
        stats_overview_widget: current.stats_overview_widget !== false,
      },
    })
    toast.add({ title: 'Usage stats enabled', description: 'Future chat turns will be summarized here.', color: 'success' })
    await load()
  } catch (err) {
    toast.add({ title: 'Could not enable stats', description: extractApiError(err).message, color: 'error' })
  } finally {
    enabling.value = false
  }
}

async function handleClear() {
  if (!confirm(effectiveProjectId.value
    ? `Clear all usage stats for "${activeProjectName.value}"? This cannot be undone.`
    : 'Clear all recorded usage stats across all projects? This cannot be undone.')) {
    return
  }
  clearing.value = true
  try {
    await clearStats(effectiveProjectId.value)
    toast.add({ title: 'Usage stats cleared', color: 'success' })
    await load()
  } catch (err) {
    toast.add({ title: 'Could not clear stats', description: extractApiError(err).message, color: 'error' })
  } finally {
    clearing.value = false
  }
}

function metricValue(pt: UsageDailyPoint): number {
  if (chartMetric.value === 'turns') return pt.turns
  if (chartMetric.value === 'tools') return pt.tool_calls
  return pt.total_tokens
}

const maxChartValue = computed(() => {
  const pts = data.value?.daily ?? []
  let max = 0
  for (const pt of pts) {
    const v = metricValue(pt)
    if (v > max) max = v
  }
  return max > 0 ? max : 1
})

const totalModelTimeNS = computed(() => data.value?.totals.total_duration_ns || 0)

function modelTimeShare(ns: number): number {
  if (totalModelTimeNS.value <= 0) return 0
  return Math.min(100, Math.round((ns / totalModelTimeNS.value) * 100))
}

const toolSuccessRate = computed(() => {
  const total = data.value?.totals.tool_calls || 0
  if (total <= 0) return null
  return Math.round(((data.value?.totals.tool_successes || 0) / total) * 100)
})

function failureRateColor(rate: number): 'success' | 'warning' | 'error' {
  if (rate <= 0) return 'success'
  if (rate < 0.2) return 'warning'
  return 'error'
}

function shortDayLabel(day: string): string {
  // YYYY-MM-DD -> MM/DD
  const parts = day.split('-')
  if (parts.length === 3) return `${parts[1]}/${parts[2]}`
  return day
}

watch([range, scope, () => activeProjectId.value], () => {
  void load()
})

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="w-full max-w-6xl mx-auto px-4 sm:px-6 py-6 sm:py-8 space-y-6">
    <!-- Header -->
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div class="space-y-1">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-bar-chart-3" class="size-5 text-primary" />
          <h1 class="text-2xl font-semibold tracking-tight text-highlighted">
            Usage &amp; Stats
          </h1>
          <UBadge
            v-if="data"
            size="xs"
            variant="subtle"
            :color="data.opted_in ? 'success' : 'neutral'"
            :label="data.opted_in ? 'Opted in' : 'Off'"
          />
        </div>
        <p class="text-xs sm:text-sm text-muted">
          Private, opt-in rollups of model runtime, token volume, generation speed, and tool call health.
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <WorkspaceProjectSwitcher />
        <UButton
          to="/settings?tab=stats"
          size="sm"
          color="neutral"
          variant="outline"
          icon="i-lucide-settings"
          label="Stats settings"
        />
      </div>
    </div>

    <!-- Error banner -->
    <UAlert
      v-if="error"
      color="error"
      variant="soft"
      icon="i-lucide-alert-triangle"
      title="Could not load usage stats"
      :description="error"
    />

    <!-- Opt-in CTA when disabled -->
    <div
      v-if="data && !data.opted_in"
      class="rounded-2xl border border-muted bg-elevated/60 p-6 sm:p-8 max-w-2xl mx-auto text-center space-y-4"
    >
      <div class="mx-auto size-12 rounded-2xl bg-primary/10 text-primary flex items-center justify-center">
        <UIcon name="i-lucide-bar-chart-3" class="size-6" />
      </div>
      <div class="space-y-1.5">
        <h2 class="text-lg font-semibold text-highlighted">
          Usage stats are currently turned off
        </h2>
        <p class="text-sm text-muted leading-relaxed">
          Enable opt-in usage stats to track how long you run each model, prompt vs. generated tokens,
          average tokens/sec per device, and which tool calls succeed or fail.
          Rollups stay inside your selected datastore (Hosted or Local) and never include message content.
        </p>
      </div>
      <div class="flex flex-wrap items-center justify-center gap-2 pt-1">
        <UButton
          color="primary"
          icon="i-lucide-check-circle"
          label="Enable usage stats"
          :loading="enabling"
          @click="enableStatsOptIn"
        />
        <UButton
          to="/settings?tab=stats"
          color="neutral"
          variant="outline"
          label="Configure in Settings"
        />
      </div>
    </div>

    <!-- Main opted-in dashboard -->
    <template v-else-if="data && data.opted_in">
      <!-- Controls bar -->
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex flex-wrap items-center gap-1.5">
          <UButton
            v-for="opt in rangeOptions"
            :key="opt.id"
            size="xs"
            :color="range === opt.id ? 'primary' : 'neutral'"
            :variant="range === opt.id ? 'solid' : 'outline'"
            :label="opt.label"
            @click="range = opt.id"
          />
        </div>

        <div class="flex flex-wrap items-center gap-2">
          <div class="inline-flex rounded-lg border border-muted p-0.5 bg-elevated/40">
            <button
              type="button"
              class="px-2.5 py-1 text-xs rounded-md transition-colors"
              :class="scope === 'all' ? 'bg-primary text-inverted font-medium' : 'text-muted hover:text-highlighted'"
              @click="scope = 'all'"
            >
              All projects
            </button>
            <button
              type="button"
              class="px-2.5 py-1 text-xs rounded-md transition-colors"
              :class="scope === 'project' ? 'bg-primary text-inverted font-medium' : 'text-muted hover:text-highlighted'"
              :disabled="!activeProjectId"
              @click="scope = 'project'"
            >
              {{ activeProjectName }}
            </button>
          </div>

          <UButton
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-refresh-cw"
            :loading="loading"
            aria-label="Refresh stats"
            @click="load"
          />
          <UButton
            size="xs"
            color="error"
            variant="ghost"
            icon="i-lucide-trash-2"
            label="Clear"
            :loading="clearing"
            @click="handleClear"
          />
        </div>
      </div>

      <!-- Headline KPI cards -->
      <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3.5">
        <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-1.5">
          <div class="flex items-center justify-between text-xs text-muted">
            <span>Model time</span>
            <UIcon name="i-lucide-clock" class="size-4 text-primary" />
          </div>
          <p class="text-2xl font-semibold text-highlighted">
            {{ formatDurationNS(data.totals.total_duration_ns) }}
          </p>
          <p class="text-[11px] text-muted">
            Eval {{ formatDurationNS(data.totals.eval_duration_ns) }} · Load {{ formatDurationNS(data.totals.load_duration_ns) }}
          </p>
        </div>

        <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-1.5">
          <div class="flex items-center justify-between text-xs text-muted">
            <span>Total tokens</span>
            <UIcon name="i-lucide-hash" class="size-4 text-primary" />
          </div>
          <p class="text-2xl font-semibold text-highlighted">
            {{ formatCompactNumber(data.totals.total_tokens) }}
          </p>
          <p class="text-[11px] text-muted">
            {{ formatCompactNumber(data.totals.prompt_tokens) }} in · {{ formatCompactNumber(data.totals.eval_tokens) }} out
          </p>
        </div>

        <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-1.5">
          <div class="flex items-center justify-between text-xs text-muted">
            <span>Tool calls</span>
            <UIcon name="i-lucide-wrench" class="size-4 text-primary" />
          </div>
          <p class="text-2xl font-semibold text-highlighted">
            {{ formatCompactNumber(data.totals.tool_calls) }}
          </p>
          <p class="text-[11px] text-muted">
            <template v-if="toolSuccessRate !== null">
              {{ toolSuccessRate }}% succeeded · {{ data.totals.tool_failures }} failed
            </template>
            <template v-else>
              No tool calls recorded
            </template>
          </p>
        </div>

        <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-1.5">
          <div class="flex items-center justify-between text-xs text-muted">
            <span>Avg speed &amp; turns</span>
            <UIcon name="i-lucide-gauge" class="size-4 text-primary" />
          </div>
          <p class="text-2xl font-semibold text-highlighted">
            {{ formatSpeedTPS(data.totals.avg_tokens_per_second) }}
          </p>
          <p class="text-[11px] text-muted">
            {{ data.totals.turns }} {{ data.totals.turns === 1 ? 'turn' : 'turns' }}
            <template v-if="data.totals.interrupted_turns > 0">
              · {{ data.totals.interrupted_turns }} interrupted
            </template>
          </p>
        </div>
      </div>

      <!-- Daily Activity Chart -->
      <div class="rounded-xl border border-muted bg-elevated/50 p-4 sm:p-5 space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 class="text-sm font-semibold text-highlighted">
              Daily activity
            </h2>
            <p class="text-xs text-muted">
              UTC daily rollups for the selected period
            </p>
          </div>
          <div class="flex items-center gap-1">
            <UButton
              size="xs"
              :color="chartMetric === 'tokens' ? 'primary' : 'neutral'"
              :variant="chartMetric === 'tokens' ? 'soft' : 'ghost'"
              label="Tokens"
              @click="chartMetric = 'tokens'"
            />
            <UButton
              size="xs"
              :color="chartMetric === 'turns' ? 'primary' : 'neutral'"
              :variant="chartMetric === 'turns' ? 'soft' : 'ghost'"
              label="Turns"
              @click="chartMetric = 'turns'"
            />
            <UButton
              size="xs"
              :color="chartMetric === 'tools' ? 'primary' : 'neutral'"
              :variant="chartMetric === 'tools' ? 'soft' : 'ghost'"
              label="Tool calls"
              @click="chartMetric = 'tools'"
            />
          </div>
        </div>

        <div v-if="data.daily.length === 0" class="py-8 text-center text-xs text-muted">
          No usage recorded in this time range yet. Send a chat message while opted in to populate your stats.
        </div>

        <div v-else class="flex items-end gap-1.5 h-36 pt-3 overflow-x-auto">
          <div
            v-for="pt in data.daily"
            :key="pt.day"
            class="flex-1 min-w-[24px] max-w-[56px] flex flex-col items-center gap-1.5 h-full justify-end group"
            :title="`${pt.day}: ${pt.turns} turns, ${pt.total_tokens.toLocaleString()} tokens, ${pt.tool_calls} tool calls (${pt.tool_failures} failed)`"
          >
            <span class="text-[10px] text-muted opacity-0 group-hover:opacity-100 transition-opacity tabular-nums">
              {{ formatCompactNumber(metricValue(pt)) }}
            </span>
            <div class="w-full flex-1 flex items-end">
              <div
                class="w-full rounded-t-md bg-primary/75 group-hover:bg-primary transition-all"
                :style="{ height: `${Math.max(4, Math.round((metricValue(pt) / maxChartValue) * 100))}%` }"
              />
            </div>
            <span class="text-[10px] text-muted tabular-nums">
              {{ shortDayLabel(pt.day) }}
            </span>
          </div>
        </div>
      </div>

      <!-- Models & Tools side-by-side / stacked -->
      <div class="grid grid-cols-1 lg:grid-cols-2 gap-5">
        <!-- Model breakdown -->
        <div class="rounded-xl border border-muted bg-elevated/50 p-4 sm:p-5 space-y-3.5">
          <div class="flex items-center justify-between">
            <h2 class="text-sm font-semibold text-highlighted flex items-center gap-2">
              <UIcon name="i-lucide-cpu" class="size-4 text-primary" />
              Models used
            </h2>
            <span class="text-xs text-muted">{{ data.models.length }} {{ data.models.length === 1 ? 'model' : 'models' }}</span>
          </div>

          <div v-if="data.models.length === 0" class="py-6 text-center text-xs text-muted">
            No model activity recorded yet.
          </div>

          <div v-else class="space-y-3">
            <div
              v-for="m in data.models"
              :key="m.model"
              class="rounded-lg border border-muted/70 bg-default/50 p-3 space-y-2"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="text-sm font-medium text-highlighted truncate" :title="m.model">
                  {{ m.model }}
                </span>
                <span class="text-xs font-medium text-primary shrink-0">
                  {{ formatDurationNS(m.total_duration_ns) }}
                </span>
              </div>

              <div class="w-full h-1.5 rounded-full bg-muted/40 overflow-hidden">
                <div
                  class="h-full rounded-full bg-primary"
                  :style="{ width: `${modelTimeShare(m.total_duration_ns)}%` }"
                />
              </div>

              <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-[11px] text-muted">
                <span>{{ formatCompactNumber(m.total_tokens) }} tokens ({{ formatCompactNumber(m.prompt_tokens) }} in / {{ formatCompactNumber(m.eval_tokens) }} out)</span>
                <span>{{ formatSpeedTPS(m.avg_tokens_per_second) }} · {{ m.turns }} turns</span>
              </div>
              <div v-if="m.load_duration_ns > 0 || m.interrupted_turns > 0" class="flex items-center gap-3 text-[11px] text-muted">
                <span v-if="m.load_duration_ns > 0">Cold load: {{ formatDurationNS(m.load_duration_ns) }}</span>
                <span v-if="m.interrupted_turns > 0">{{ m.interrupted_turns }} interrupted</span>
              </div>
            </div>
          </div>
        </div>

        <!-- Tool calls breakdown -->
        <div class="rounded-xl border border-muted bg-elevated/50 p-4 sm:p-5 space-y-3.5">
          <div class="flex items-center justify-between">
            <h2 class="text-sm font-semibold text-highlighted flex items-center gap-2">
              <UIcon name="i-lucide-wrench" class="size-4 text-primary" />
              Tool calls &amp; failures
            </h2>
            <span class="text-xs text-muted">{{ data.tools.length }} {{ data.tools.length === 1 ? 'tool' : 'tools' }}</span>
          </div>

          <div v-if="data.tools.length === 0" class="py-6 text-center text-xs text-muted">
            No tool calls recorded in this period.
          </div>

          <div v-else class="space-y-2.5 max-h-[420px] overflow-y-auto pr-1">
            <div
              v-for="t in data.tools"
              :key="`${t.server_id}:${t.tool_name}`"
              class="rounded-lg border border-muted/70 bg-default/50 p-3 space-y-1.5"
            >
              <div class="flex items-center justify-between gap-2">
                <div class="flex items-center gap-1.5 min-w-0">
                  <span class="text-sm font-medium text-highlighted truncate">{{ t.tool_name }}</span>
                  <UBadge v-if="t.server_id" size="xs" variant="subtle" color="neutral" :label="t.server_id" />
                </div>
                <div class="flex items-center gap-1.5 shrink-0">
                  <UBadge size="xs" variant="subtle" color="primary" :label="`${t.call_count}×`" />
                  <UBadge
                    v-if="t.failure_count > 0"
                    size="xs"
                    variant="soft"
                    :color="failureRateColor(t.failure_rate)"
                    :label="`${t.failure_count} failed (${Math.round(t.failure_rate * 100)}%)`"
                  />
                </div>
              </div>
              <div class="flex items-center justify-between text-[11px] text-muted">
                <span>{{ t.success_count }} succeeded · avg {{ formatLatencyMS(t.avg_duration_ms) }}</span>
              </div>
              <p v-if="t.last_error" class="text-[11px] text-error/90 truncate" :title="t.last_error">
                Last error: {{ t.last_error }}
              </p>
            </div>
          </div>
        </div>
      </div>

      <!-- Devices & Hygiene row -->
      <div class="grid grid-cols-1 lg:grid-cols-2 gap-5">
        <!-- Devices breakdown -->
        <div class="rounded-xl border border-muted bg-elevated/50 p-4 sm:p-5 space-y-3">
          <h2 class="text-sm font-semibold text-highlighted flex items-center gap-2">
            <UIcon name="i-lucide-laptop" class="size-4 text-primary" />
            Devices / Connectors
          </h2>
          <div v-if="data.devices.length === 0" class="py-4 text-xs text-muted">
            No device activity recorded yet.
          </div>
          <div v-else class="space-y-2">
            <div
              v-for="d in data.devices"
              :key="d.connector_id"
              class="flex items-center justify-between gap-3 rounded-lg border border-muted/70 bg-default/50 px-3 py-2.5 text-xs"
            >
              <div class="min-w-0">
                <p class="font-medium text-highlighted truncate">
                  {{ d.device_name || d.connector_id }}
                </p>
                <p class="text-[11px] text-muted">
                  {{ d.turns }} turns · {{ formatCompactNumber(d.total_tokens) }} tokens
                </p>
              </div>
              <div class="text-right shrink-0">
                <p class="font-medium text-highlighted">{{ formatDurationNS(d.total_duration_ns) }}</p>
                <p class="text-[11px] text-muted">{{ formatSpeedTPS(d.avg_tokens_per_second) }}</p>
              </div>
            </div>
          </div>
        </div>

        <!-- Context & Reliability Hygiene -->
        <div class="rounded-xl border border-muted bg-elevated/50 p-4 sm:p-5 space-y-3">
          <h2 class="text-sm font-semibold text-highlighted flex items-center gap-2">
            <UIcon name="i-lucide-shield-check" class="size-4 text-primary" />
            Context &amp; Reliability Hygiene
          </h2>
          <div class="grid grid-cols-2 gap-3 text-xs">
            <div class="rounded-lg border border-muted/70 bg-default/50 p-3 space-y-1">
              <span class="text-muted">Auto-compactions</span>
              <p class="text-lg font-semibold text-highlighted">{{ data.totals.compactions }}</p>
            </div>
            <div class="rounded-lg border border-muted/70 bg-default/50 p-3 space-y-1">
              <span class="text-muted">Interrupted turns</span>
              <p class="text-lg font-semibold text-highlighted">{{ data.totals.interrupted_turns }}</p>
            </div>
            <div class="rounded-lg border border-muted/70 bg-default/50 p-3 space-y-1">
              <span class="text-muted">Reliability checks</span>
              <p class="text-lg font-semibold text-highlighted">{{ data.totals.reliability_checked }}</p>
            </div>
            <div class="rounded-lg border border-muted/70 bg-default/50 p-3 space-y-1">
              <span class="text-muted">Repairs / issues</span>
              <p class="text-lg font-semibold text-highlighted">
                {{ data.totals.reliability_repairs }} / {{ data.totals.reliability_issues }}
              </p>
            </div>
          </div>
        </div>
      </div>
    </template>

    <!-- Initial loading skeleton -->
    <div v-else-if="loading" class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3.5">
      <USkeleton v-for="i in 4" :key="i" class="h-24 rounded-xl" />
    </div>
  </div>
</template>
