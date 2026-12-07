import type { UsageStatsRange, UsageStatsResponse } from '~/types/api'

export function formatDurationNS(ns: number | undefined | null): string {
  if (!ns || ns <= 0) return '0s'
  const totalSec = ns / 1e9
  if (totalSec < 1) {
    return `${Math.round(ns / 1e6)}ms`
  }
  if (totalSec < 60) {
    return `${totalSec.toFixed(totalSec < 10 ? 1 : 0)}s`
  }
  const mins = Math.floor(totalSec / 60)
  const remSec = Math.round(totalSec % 60)
  if (mins < 60) {
    return remSec > 0 ? `${mins}m ${remSec}s` : `${mins}m`
  }
  const hours = Math.floor(mins / 60)
  const remMin = mins % 60
  return remMin > 0 ? `${hours}h ${remMin}m` : `${hours}h`
}

export function formatCompactNumber(n: number | undefined | null): string {
  const val = Number(n || 0)
  if (!Number.isFinite(val)) return '0'
  if (Math.abs(val) >= 1_000_000) return `${(val / 1_000_000).toFixed(1)}M`
  if (Math.abs(val) >= 1_000) return `${(val / 1_000).toFixed(1)}k`
  return Math.round(val).toLocaleString()
}

export function formatSpeedTPS(tps: number | undefined | null): string {
  if (!tps || tps <= 0) return '—'
  return `${tps.toFixed(1)} tok/s`
}

export function formatLatencyMS(ms: number | undefined | null): string {
  if (!ms || ms <= 0) return '—'
  if (ms < 1000) return `${Math.round(ms)}ms`
  return `${(ms / 1000).toFixed(1)}s`
}

export function useUsageStats() {
  const api = useApi()
  const optedIn = useState<boolean>('lma-usage-stats-opted-in', () => false)
  const showOverviewWidget = useState<boolean>('lma-usage-stats-overview-widget', () => true)

  async function fetchStats(opts: { range?: UsageStatsRange; projectId?: string } = {}): Promise<UsageStatsResponse> {
    const params = new URLSearchParams()
    if (opts.range) params.set('range', opts.range)
    if (opts.projectId) params.set('project_id', opts.projectId)
    const qs = params.toString()
    const res = await api.request<UsageStatsResponse>(`/v1/stats/usage${qs ? `?${qs}` : ''}`)
    optedIn.value = Boolean(res.opted_in)
    showOverviewWidget.value = res.show_overview_widget !== false
    return res
  }

  async function clearStats(projectId?: string): Promise<void> {
    const qs = projectId ? `?project_id=${encodeURIComponent(projectId)}` : ''
    await api.request(`/v1/stats/usage${qs}`, { method: 'DELETE' })
  }

  function reset() {
    optedIn.value = false
    showOverviewWidget.value = true
  }

  return {
    optedIn,
    showOverviewWidget,
    fetchStats,
    clearStats,
    reset,
  }
}
