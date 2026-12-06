<script setup lang="ts">
const props = withDefaults(defineProps<{
  source: string
  streaming?: boolean
}>(), {
  streaming: false,
})

interface NormalizedDataset {
  label: string
  data: number[]
  color: string
}

interface ScatterPoint {
  x: number
  y: number
  label?: string
  series: string
  color: string
}

interface ParsedChart {
  type: 'bar' | 'line' | 'area' | 'pie' | 'donut' | 'scatter'
  title: string
  xLabel: string
  yLabel: string
  labels: string[]
  datasets: NormalizedDataset[]
  scatterPoints: ScatterPoint[]
}

const PALETTE = [
  '#3b82f6', // blue
  '#10b981', // emerald
  '#f59e0b', // amber
  '#8b5cf6', // violet
  '#ec4899', // pink
  '#06b6d4', // cyan
  '#ef4444', // red
  '#84cc16', // lime
]

const showSource = ref(false)
const svgEl = ref<SVGSVGElement | null>(null)
const hoveredInfo = ref<{ label: string; value: string; series?: string } | null>(null)

function normalizeChart(raw: string): { chart: ParsedChart | null; error: string } {
  const trimmed = (raw || '').trim()
  if (!trimmed) return { chart: null, error: 'Empty chart block' }

  let obj: Record<string, unknown>
  try {
    obj = JSON.parse(trimmed) as Record<string, unknown>
  } catch (e) {
    return { chart: null, error: e instanceof Error ? e.message : 'Invalid JSON' }
  }
  if (!obj || typeof obj !== 'object') {
    return { chart: null, error: 'Chart specification must be a JSON object' }
  }

  const rawType = String(obj.type || 'bar').toLowerCase().trim()
  const type: ParsedChart['type'] =
    rawType === 'line' ? 'line'
      : rawType === 'area' ? 'area'
        : rawType === 'pie' ? 'pie'
          : rawType === 'donut' || rawType === 'doughnut' ? 'donut'
            : rawType === 'scatter' ? 'scatter'
              : 'bar'

  const title = typeof obj.title === 'string'
    ? obj.title.trim()
    : (typeof (obj.options as Record<string, unknown> | undefined)?.plugins === 'object'
        ? String((((obj.options as Record<string, unknown>).plugins as Record<string, unknown>)?.title as Record<string, unknown> | undefined)?.text || '')
        : '')
  const xLabel = typeof obj.xLabel === 'string' ? obj.xLabel : (typeof obj.x_label === 'string' ? obj.x_label : '')
  const yLabel = typeof obj.yLabel === 'string' ? obj.yLabel : (typeof obj.y_label === 'string' ? obj.y_label : '')

  // Unwrap Chart.js `{ type, data: { labels, datasets } }` if present
  const dataRoot = (obj.data && typeof obj.data === 'object' && !Array.isArray(obj.data))
    ? obj.data as Record<string, unknown>
    : obj

  if (type === 'scatter') {
    const scatterPoints: ScatterPoint[] = []
    const rawDatasets = Array.isArray(dataRoot.datasets) ? dataRoot.datasets : null
    if (rawDatasets) {
      rawDatasets.forEach((ds: unknown, dsIdx: number) => {
        if (!ds || typeof ds !== 'object') return
        const d = ds as Record<string, unknown>
        const series = typeof d.label === 'string' && d.label.trim() ? d.label.trim() : `Series ${dsIdx + 1}`
        const color = typeof d.color === 'string' && d.color.trim() ? d.color.trim() : PALETTE[dsIdx % PALETTE.length]!
        const pts = Array.isArray(d.data) ? d.data : []
        for (const pt of pts) {
          if (Array.isArray(pt) && pt.length >= 2) {
            const x = Number(pt[0])
            const y = Number(pt[1])
            if (Number.isFinite(x) && Number.isFinite(y)) {
              scatterPoints.push({ x, y, series, color })
            }
          } else if (pt && typeof pt === 'object') {
            const pObj = pt as Record<string, unknown>
            const x = Number(pObj.x)
            const y = Number(pObj.y)
            if (Number.isFinite(x) && Number.isFinite(y)) {
              scatterPoints.push({
                x,
                y,
                label: typeof pObj.label === 'string' ? pObj.label : undefined,
                series,
                color,
              })
            }
          }
        }
      })
    } else if (Array.isArray(obj.data)) {
      for (const pt of obj.data) {
        if (Array.isArray(pt) && pt.length >= 2) {
          const x = Number(pt[0])
          const y = Number(pt[1])
          if (Number.isFinite(x) && Number.isFinite(y)) {
            scatterPoints.push({ x, y, series: 'Data', color: PALETTE[0]! })
          }
        } else if (pt && typeof pt === 'object') {
          const pObj = pt as Record<string, unknown>
          const x = Number(pObj.x)
          const y = Number(pObj.y)
          if (Number.isFinite(x) && Number.isFinite(y)) {
            scatterPoints.push({
              x,
              y,
              label: typeof pObj.label === 'string' ? pObj.label : undefined,
              series: 'Data',
              color: PALETTE[0]!,
            })
          }
        }
      }
    }
    if (scatterPoints.length === 0) {
      return { chart: null, error: 'Scatter chart needs numeric {x, y} points' }
    }
    return {
      chart: { type, title, xLabel, yLabel, labels: [], datasets: [], scatterPoints },
      error: '',
    }
  }

  let labels: string[] = Array.isArray(dataRoot.labels)
    ? dataRoot.labels.map(v => String(v))
    : []
  const datasets: NormalizedDataset[] = []

  if (Array.isArray(dataRoot.datasets)) {
    dataRoot.datasets.forEach((ds: unknown, idx: number) => {
      if (!ds || typeof ds !== 'object') return
      const d = ds as Record<string, unknown>
      const rawVals = Array.isArray(d.data) ? d.data : (Array.isArray(d.values) ? d.values : [])
      const vals = rawVals.map(v => Number(v) || 0)
      const label = typeof d.label === 'string' && d.label.trim() ? d.label.trim() : `Series ${idx + 1}`
      const color = typeof d.color === 'string' && d.color.trim()
        ? d.color.trim()
        : (typeof d.backgroundColor === 'string' && d.backgroundColor.trim()
            ? d.backgroundColor.trim()
            : PALETTE[idx % PALETTE.length]!)
      datasets.push({ label, data: vals, color })
    })
  } else if (Array.isArray(obj.data)) {
    if (obj.data.length > 0 && typeof obj.data[0] === 'object' && obj.data[0] !== null) {
      const vals: number[] = []
      const derivedLabels: string[] = []
      for (const item of obj.data as Array<Record<string, unknown>>) {
        derivedLabels.push(String(item.label ?? item.name ?? item.x ?? ''))
        vals.push(Number(item.value ?? item.y ?? item.count ?? 0) || 0)
      }
      if (labels.length === 0) labels = derivedLabels
      datasets.push({ label: title || 'Value', data: vals, color: PALETTE[0]! })
    } else {
      const vals = obj.data.map(v => Number(v) || 0)
      datasets.push({ label: title || 'Value', data: vals, color: PALETTE[0]! })
    }
  } else if (Array.isArray(obj.values)) {
    const vals = obj.values.map(v => Number(v) || 0)
    datasets.push({ label: title || 'Value', data: vals, color: PALETTE[0]! })
  }

  const maxLen = Math.max(labels.length, ...datasets.map(d => d.data.length), 0)
  if (maxLen === 0 || datasets.length === 0) {
    return { chart: null, error: 'Chart needs at least one dataset with numeric values' }
  }
  while (labels.length < maxLen) {
    labels.push(String(labels.length + 1))
  }

  return {
    chart: { type, title, xLabel, yLabel, labels, datasets, scatterPoints: [] },
    error: '',
  }
}

const parsed = computed(() => normalizeChart(props.source))
const chart = computed(() => parsed.value.chart)

// SVG coordinate system for Cartesian charts
const W = 640
const H = 300
const PAD = { top: 20, right: 20, bottom: 44, left: 54 }
const plotW = W - PAD.left - PAD.right
const plotH = H - PAD.top - PAD.bottom

const yRange = computed(() => {
  const c = chart.value
  if (!c) return { min: 0, max: 100 }
  if (c.type === 'scatter') {
    const ys = c.scatterPoints.map(p => p.y)
    const min = Math.min(...ys, 0)
    const max = Math.max(...ys, 1)
    const pad = (max - min) * 0.1 || 1
    return { min: min < 0 ? min - pad : 0, max: max + pad }
  }
  const all = c.datasets.flatMap(d => d.data)
  const minVal = Math.min(0, ...all)
  const maxVal = Math.max(1, ...all)
  const span = maxVal - minVal || 1
  return { min: minVal, max: maxVal + span * 0.1 }
})

const xScatterRange = computed(() => {
  const c = chart.value
  if (!c || c.type !== 'scatter' || c.scatterPoints.length === 0) return { min: 0, max: 100 }
  const xs = c.scatterPoints.map(p => p.x)
  const min = Math.min(...xs)
  const max = Math.max(...xs)
  const pad = (max - min) * 0.1 || 1
  return { min: min - pad, max: max + pad }
})

const yTicks = computed(() => {
  const { min, max } = yRange.value
  const steps = 4
  const out: Array<{ value: number; y: number; label: string }> = []
  for (let i = 0; i <= steps; i++) {
    const v = min + ((max - min) * i) / steps
    const y = PAD.top + plotH - ((v - min) / (max - min || 1)) * plotH
    out.push({ value: v, y, label: formatNum(v) })
  }
  return out
})

function yPos(val: number): number {
  const { min, max } = yRange.value
  return PAD.top + plotH - ((val - min) / (max - min || 1)) * plotH
}

function xPosScatter(val: number): number {
  const { min, max } = xScatterRange.value
  return PAD.left + ((val - min) / (max - min || 1)) * plotW
}

function formatNum(v: number): string {
  if (Math.abs(v) >= 1_000_000) return `${(v / 1_000_000).toFixed(1)}M`
  if (Math.abs(v) >= 1_000) return `${(v / 1_000).toFixed(1)}k`
  return Number.isInteger(v) ? String(v) : v.toFixed(1)
}

function truncateLabel(s: string, max = 12): string {
  return s.length > max ? `${s.slice(0, max - 1)}…` : s
}

function shouldShowXLabel(index: number, total: number): boolean {
  if (total <= 10) return true
  if (index === 0 || index === total - 1) return true
  const step = Math.ceil(total / 8)
  if (index % step !== 0) return false
  // Avoid crowding the final label
  return total - 1 - index >= Math.max(1, Math.floor(step / 2))
}

// Line / area paths
const lineSeries = computed(() => {
  const c = chart.value
  if (!c || (c.type !== 'line' && c.type !== 'area')) return []
  const count = c.labels.length
  const step = count > 1 ? plotW / (count - 1) : 0
  const baseline = yPos(Math.max(0, yRange.value.min))

  return c.datasets.map((ds) => {
    const points = ds.data.map((val, i) => ({
      x: count > 1 ? PAD.left + i * step : PAD.left + plotW / 2,
      y: yPos(val),
      val,
      label: c.labels[i] ?? String(i + 1),
    }))
    const linePath = points.map((p, i) => `${i === 0 ? 'M' : 'L'} ${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join(' ')
    const areaPath = points.length > 0
      ? `${linePath} L ${points[points.length - 1]!.x.toFixed(1)} ${baseline.toFixed(1)} L ${points[0]!.x.toFixed(1)} ${baseline.toFixed(1)} Z`
      : ''
    return { ...ds, points, linePath, areaPath }
  })
})

// Pie / donut slices
const pieSlices = computed(() => {
  const c = chart.value
  if (!c || (c.type !== 'pie' && c.type !== 'donut')) return []
  const ds = c.datasets[0]
  if (!ds) return []
  const vals = ds.data.map(v => Math.max(0, v))
  const total = vals.reduce((a, b) => a + b, 0) || 1
  const cx = 140
  const cy = 140
  const r = 108
  const innerR = c.type === 'donut' ? 58 : 0

  let angle = -Math.PI / 2
  return vals.map((val, i) => {
    const frac = val / total
    const sweep = frac * Math.PI * 2
    const startAngle = angle
    const endAngle = angle + sweep
    angle = endAngle

    const x1 = cx + r * Math.cos(startAngle)
    const y1 = cy + r * Math.sin(startAngle)
    const x2 = cx + r * Math.cos(endAngle)
    const y2 = cy + r * Math.sin(endAngle)
    const largeArc = sweep > Math.PI ? 1 : 0

    let path: string
    if (frac >= 0.9999) {
      // Full circle fallback
      path = `M ${cx} ${cy - r} A ${r} ${r} 0 1 1 ${cx - 0.01} ${cy - r} Z`
    } else if (innerR > 0) {
      const ix1 = cx + innerR * Math.cos(endAngle)
      const iy1 = cy + innerR * Math.sin(endAngle)
      const ix2 = cx + innerR * Math.cos(startAngle)
      const iy2 = cy + innerR * Math.sin(startAngle)
      path = `M ${x1.toFixed(1)} ${y1.toFixed(1)} A ${r} ${r} 0 ${largeArc} 1 ${x2.toFixed(1)} ${y2.toFixed(1)} L ${ix1.toFixed(1)} ${iy1.toFixed(1)} A ${innerR} ${innerR} 0 ${largeArc} 0 ${ix2.toFixed(1)} ${iy2.toFixed(1)} Z`
    } else {
      path = `M ${cx} ${cy} L ${x1.toFixed(1)} ${y1.toFixed(1)} A ${r} ${r} 0 ${largeArc} 1 ${x2.toFixed(1)} ${y2.toFixed(1)} Z`
    }

    return {
      label: c.labels[i] ?? `Item ${i + 1}`,
      value: val,
      pct: Math.round(frac * 1000) / 10,
      color: PALETTE[i % PALETTE.length]!,
      path,
    }
  })
})

function downloadSVG() {
  if (!svgEl.value) return
  const clone = svgEl.value.cloneNode(true) as SVGSVGElement
  clone.setAttribute('xmlns', 'http://www.w3.org/2000/svg')
  const blob = new Blob([clone.outerHTML], { type: 'image/svg+xml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${(chart.value?.title || 'chart').toLowerCase().replace(/[^a-z0-9]+/g, '-')}.svg`
  a.click()
  URL.revokeObjectURL(url)
}
</script>

<template>
  <div class="rounded-xl border border-muted bg-default/70 overflow-hidden my-2">
    <div class="px-3 py-1.5 border-b border-muted bg-elevated/70 flex items-center justify-between gap-2 text-xs">
      <div class="flex items-center gap-1.5 min-w-0">
        <UIcon
          :name="chart?.type === 'pie' || chart?.type === 'donut' ? 'i-lucide-pie-chart' : chart?.type === 'line' || chart?.type === 'area' ? 'i-lucide-trending-up' : 'i-lucide-bar-chart-3'"
          class="size-3.5 text-primary shrink-0"
        />
        <span class="font-medium text-highlighted truncate">
          {{ chart?.title || 'Chart' }}
        </span>
        <UBadge v-if="chart" color="neutral" variant="subtle" size="xs" class="capitalize shrink-0">
          {{ chart.type }}
        </UBadge>
      </div>
      <div class="flex items-center gap-1 shrink-0">
        <span v-if="hoveredInfo" class="text-[11px] text-primary font-medium mr-1.5 truncate max-w-44">
          {{ hoveredInfo.series ? `${hoveredInfo.series} · ` : '' }}{{ hoveredInfo.label }}: {{ hoveredInfo.value }}
        </span>
        <UButton
          v-if="chart && !showSource"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-download"
          title="Download SVG"
          @click="downloadSVG"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          :icon="showSource ? 'i-lucide-bar-chart-3' : 'i-lucide-code-2'"
          :label="showSource ? 'Chart' : 'JSON'"
          @click="showSource = !showSource"
        />
      </div>
    </div>

    <div v-if="showSource" class="p-3">
      <pre class="rounded-lg border border-muted bg-elevated/50 p-3 font-mono text-[11px] overflow-x-auto max-h-72 overflow-y-auto text-default">{{ source }}</pre>
    </div>

    <div v-else-if="!chart" class="p-4 text-xs text-muted flex items-center gap-2">
      <template v-if="streaming">
        <UIcon name="i-lucide-loader-circle" class="size-4 animate-spin text-primary" />
        <span>Streaming chart data…</span>
      </template>
      <template v-else>
        <UIcon name="i-lucide-alert-circle" class="size-4 text-warning shrink-0" />
        <span>Could not render chart ({{ parsed.error }}). Click <strong>JSON</strong> to inspect.</span>
      </template>
    </div>

    <!-- Pie / Donut Chart -->
    <div v-else-if="chart.type === 'pie' || chart.type === 'donut'" class="p-4 flex flex-wrap items-center justify-center gap-6">
      <svg
        ref="svgEl"
        viewBox="0 0 280 280"
        class="w-56 h-56 shrink-0"
        @mouseleave="hoveredInfo = null"
      >
        <path
          v-for="(sl, idx) in pieSlices"
          :key="idx"
          :d="sl.path"
          :fill="sl.color"
          stroke="var(--ui-bg)"
          stroke-width="2"
          class="cursor-pointer transition-opacity hover:opacity-85"
          @mouseenter="hoveredInfo = { label: sl.label, value: `${formatNum(sl.value)} (${sl.pct}%)` }"
        >
          <title>{{ sl.label }}: {{ formatNum(sl.value) }} ({{ sl.pct }}%)</title>
        </path>
      </svg>
      <ul class="space-y-1.5 text-xs min-w-40">
        <li
          v-for="(sl, idx) in pieSlices"
          :key="idx"
          class="flex items-center justify-between gap-3 rounded px-1.5 py-0.5 hover:bg-muted/40"
          @mouseenter="hoveredInfo = { label: sl.label, value: `${formatNum(sl.value)} (${sl.pct}%)` }"
          @mouseleave="hoveredInfo = null"
        >
          <span class="flex items-center gap-2 min-w-0">
            <span class="size-2.5 rounded-full shrink-0" :style="{ backgroundColor: sl.color }" />
            <span class="text-default truncate">{{ sl.label }}</span>
          </span>
          <span class="font-mono text-muted shrink-0">{{ formatNum(sl.value) }} ({{ sl.pct }}%)</span>
        </li>
      </ul>
    </div>

    <!-- Bar / Line / Area / Scatter Chart -->
    <div v-else class="p-3 space-y-2">
      <svg
        ref="svgEl"
        :viewBox="`0 0 ${W} ${H}`"
        class="w-full h-auto max-h-80"
        @mouseleave="hoveredInfo = null"
      >
        <!-- Horizontal grid lines + Y labels -->
        <g v-for="(tick, idx) in yTicks" :key="idx">
          <line
            :x1="PAD.left"
            :x2="W - PAD.right"
            :y1="tick.y"
            :y2="tick.y"
            stroke="currentColor"
            stroke-opacity="0.12"
            stroke-dasharray="3 3"
          />
          <text
            :x="PAD.left - 8"
            :y="tick.y + 4"
            text-anchor="end"
            font-size="10"
            fill="currentColor"
            opacity="0.65"
          >
            {{ tick.label }}
          </text>
        </g>

        <!-- Axes -->
        <line :x1="PAD.left" :x2="PAD.left" :y1="PAD.top" :y2="H - PAD.bottom" stroke="currentColor" stroke-opacity="0.25" />
        <line :x1="PAD.left" :x2="W - PAD.right" :y1="H - PAD.bottom" :y2="H - PAD.bottom" stroke="currentColor" stroke-opacity="0.25" />

        <!-- BAR CHART -->
        <template v-if="chart.type === 'bar'">
          <g v-for="(lbl, i) in chart.labels" :key="i">
            <template v-for="(ds, dIdx) in chart.datasets" :key="dIdx">
              <rect
                :x="PAD.left + (i * plotW) / chart.labels.length + ((plotW / chart.labels.length) * 0.14) + dIdx * (((plotW / chart.labels.length) * 0.72) / chart.datasets.length)"
                :y="Math.min(yPos(ds.data[i] ?? 0), yPos(0))"
                :width="Math.max(4, (((plotW / chart.labels.length) * 0.72) / chart.datasets.length) - 2)"
                :height="Math.max(1, Math.abs(yPos(ds.data[i] ?? 0) - yPos(0)))"
                :fill="chart.datasets.length === 1 ? PALETTE[i % PALETTE.length] : ds.color"
                rx="3"
                class="cursor-pointer transition-opacity hover:opacity-80"
                @mouseenter="hoveredInfo = { series: chart.datasets.length > 1 ? ds.label : undefined, label: lbl, value: formatNum(ds.data[i] ?? 0) }"
              >
                <title>{{ ds.label }} · {{ lbl }}: {{ formatNum(ds.data[i] ?? 0) }}</title>
              </rect>
            </template>
            <text
              v-if="shouldShowXLabel(i, chart.labels.length)"
              :x="PAD.left + ((i + 0.5) * plotW) / chart.labels.length"
              :y="H - PAD.bottom + 16"
              text-anchor="middle"
              font-size="10"
              fill="currentColor"
              opacity="0.75"
            >
              {{ truncateLabel(lbl, chart.labels.length > 8 ? 7 : 12) }}
            </text>
          </g>
        </template>

        <!-- LINE / AREA CHART -->
        <template v-else-if="chart.type === 'line' || chart.type === 'area'">
          <g v-for="(s, sIdx) in lineSeries" :key="sIdx">
            <path
              v-if="chart.type === 'area' && s.areaPath"
              :d="s.areaPath"
              :fill="s.color"
              fill-opacity="0.18"
            />
            <path
              :d="s.linePath"
              fill="none"
              :stroke="s.color"
              stroke-width="2.5"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
            <circle
              v-for="(pt, pIdx) in s.points"
              :key="pIdx"
              :cx="pt.x"
              :cy="pt.y"
              :r="chart.labels.length > 35 ? 2.5 : 4"
              :fill="s.color"
              stroke="var(--ui-bg)"
              :stroke-width="chart.labels.length > 35 ? 0.8 : 1.5"
              class="cursor-pointer"
              @mouseenter="hoveredInfo = { series: chart.datasets.length > 1 ? s.label : undefined, label: pt.label, value: formatNum(pt.val) }"
            >
              <title>{{ s.label }} · {{ pt.label }}: {{ formatNum(pt.val) }}</title>
            </circle>
          </g>
          <template v-for="(lbl, i) in chart.labels" :key="i">
            <text
              v-if="shouldShowXLabel(i, chart.labels.length)"
              :x="chart.labels.length > 1 ? PAD.left + (i * plotW) / (chart.labels.length - 1) : PAD.left + plotW / 2"
              :y="H - PAD.bottom + 16"
              text-anchor="middle"
              font-size="10"
              fill="currentColor"
              opacity="0.75"
            >
              {{ truncateLabel(lbl, chart.labels.length > 8 ? 7 : 12) }}
            </text>
          </template>
        </template>

        <!-- SCATTER CHART -->
        <template v-else-if="chart.type === 'scatter'">
          <circle
            v-for="(pt, idx) in chart.scatterPoints"
            :key="idx"
            :cx="xPosScatter(pt.x)"
            :cy="yPos(pt.y)"
            r="4.5"
            :fill="pt.color"
            fill-opacity="0.85"
            stroke="var(--ui-bg)"
            stroke-width="1.2"
            class="cursor-pointer"
            @mouseenter="hoveredInfo = { series: pt.series, label: pt.label || `x=${formatNum(pt.x)}`, value: `y=${formatNum(pt.y)}` }"
          >
            <title>{{ pt.label || pt.series }} ({{ formatNum(pt.x) }}, {{ formatNum(pt.y) }})</title>
          </circle>
        </template>

        <!-- Axis titles -->
        <text
          v-if="chart.xLabel"
          :x="PAD.left + plotW / 2"
          :y="H - 6"
          text-anchor="middle"
          font-size="10"
          fill="currentColor"
          opacity="0.65"
        >
          {{ chart.xLabel }}
        </text>
        <text
          v-if="chart.yLabel"
          :x="14"
          :y="PAD.top + plotH / 2"
          text-anchor="middle"
          font-size="10"
          fill="currentColor"
          opacity="0.65"
          :transform="`rotate(-90 14 ${PAD.top + plotH / 2})`"
        >
          {{ chart.yLabel }}
        </text>
      </svg>

      <!-- Multi-series legend -->
      <div v-if="chart.datasets.length > 1" class="flex flex-wrap items-center justify-center gap-3 text-[11px] text-muted pt-1">
        <span v-for="(ds, idx) in chart.datasets" :key="idx" class="inline-flex items-center gap-1.5">
          <span class="size-2.5 rounded-full shrink-0" :style="{ backgroundColor: ds.color }" />
          <span>{{ ds.label }}</span>
        </span>
      </div>
    </div>
  </div>
</template>
