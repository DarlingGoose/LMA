<script setup lang="ts">
import type { DashboardWidget } from '~/composables/useWidgetDashboard'
import type { NamedDashboard } from '~/composables/useNamedWidgetDashboards'
import type { WidgetBlock, WidgetDefinition } from '~/types/widgets'

const route = useRoute()
const { activeProjectId, activeProject } = useWorkspaceContext()
const { connectors } = useConnectors()
const { items, list, get, save, pin } = useNamedWidgetDashboards()
const { pin: pinOverview } = useWidgetDashboard()
const dashboard = ref<NamedDashboard | null>(null)
const loading = ref(false)
const busy = ref(false)
const layoutReset = ref(0)
const error = ref('')
const nameDraft = ref('')
const selectedWidget = ref('')
const draftParams = reactive<Record<string, string>>({})
const destinations = reactive<Record<string, string>>({})
const refreshCounters = reactive<Record<string, number>>({})
const catalog = computed(() => connectors.value.flatMap(connector => {
  if (connector.shared || !connector.connected || !connector.healthy) return []
  return (connector.capabilities?.plugins?.widgets ?? []).filter(item => connector.capabilities?.plugins?.installed?.some(plugin => plugin.id === item.plugin_id && plugin.enabled)).map(item => ({
    key: `${connector.id}/${item.plugin_id}/${item.definition.id}@${item.definition.revision}`,
    connectorId: connector.id, pluginId: item.plugin_id,
    connectorName: connector.device_name || connector.id, definition: item.definition,
  }))
}))
const chosen = computed(() => catalog.value.find(item => item.key === selectedWidget.value))
watch(chosen, item => {
  for (const key of Object.keys(draftParams)) delete draftParams[key]
  for (const [key, spec] of Object.entries(item?.definition.parameters ?? {})) draftParams[key] = spec.default ?? ''
})
function normalizeParameter(key: string, spec: NonNullable<WidgetDefinition['parameters']>[string], raw: string): unknown {
  if (spec.type === 'boolean') {
    if (raw !== 'true' && raw !== 'false') throw new Error(key + ' must be true or false.')
    return raw === 'true'
  }
  if (spec.type !== 'integer' && spec.type !== 'number') return raw
  if (raw.trim() === '') throw new Error(key + ' is required.')
  const value = Number(raw)
  if (!Number.isFinite(value) || (spec.type === 'integer' && !Number.isInteger(value)) || (spec.minimum !== undefined && value < spec.minimum) || (spec.maximum !== undefined && value > spec.maximum)) throw new Error(key + ' must be within the declared numeric range.')
  return value
}
async function loadDashboard(projectId: string, id: string) {
  dashboard.value = null
  loading.value = true
  error.value = ''
  try {
    const [result] = await Promise.all([get(projectId, id), list(projectId)])
    if (activeProjectId.value === projectId && String(route.params.id) === id) { dashboard.value = result; nameDraft.value = result.name }
  } catch (reason) { error.value = extractApiError(reason).message }
  finally { loading.value = false }
}
watch([activeProjectId, () => String(route.params.id)], ([projectId, id]) => {
  if (projectId && id) void loadDashboard(projectId, id)
  else dashboard.value = null
}, { immediate: true })
async function persist(widgets: DashboardWidget[], name = dashboard.value?.name) {
  if (!dashboard.value || !name || busy.value) return false
  const current = dashboard.value
  busy.value = true
  error.value = ''
  try {
    const result = await save({ ...current, name, widgets })
    if (activeProjectId.value === current.project_id && String(route.params.id) === current.id) { dashboard.value = result; nameDraft.value = result.name }
    return true
  }
  catch (reason) { error.value = extractApiError(reason).message; layoutReset.value++; return false }
  finally { busy.value = false }
}
function parameterSpec(item: DashboardWidget, key: string) {
  return catalog.value.find(entry => entry.connectorId === item.block.connector_id && entry.pluginId === item.block.plugin_id && entry.definition.id === item.block.widget_id && entry.definition.revision === item.block.revision)?.definition.parameters?.[key]
}
async function addWidget() {
  if (!dashboard.value || !chosen.value) return
  try {
    const parameters = Object.fromEntries(Object.entries(chosen.value.definition.parameters ?? {}).filter(([key]) => draftParams[key] !== '').map(([key, spec]) => [key, normalizeParameter(key, spec, draftParams[key] || '')]))
    const item = chosen.value
    const block: WidgetBlock = { instance_id: crypto.randomUUID(), connector_id: item.connectorId, plugin_id: item.pluginId, widget_id: item.definition.id, revision: item.definition.revision, parameters, mode: 'live', label: item.definition.name }
    await persist([...dashboard.value.widgets, { block, size: 'normal' }])
  } catch (reason) { error.value = extractApiError(reason).message }
}
async function editWidget(index: number, update: Partial<DashboardWidget>) {
  if (!dashboard.value) return
  await persist(dashboard.value.widgets.map((item, position) => position === index ? { ...item, ...update } : item))
}
async function moveWidget(index: number, direction: number) {
  if (!dashboard.value) return
  const widgets = [...dashboard.value.widgets]
  const target = index + direction
  if (target < 0 || target >= widgets.length) return
  ;[widgets[index], widgets[target]] = [widgets[target]!, widgets[index]!]
  await persist(widgets)
}
const widgetTiles = computed(() => dashboard.value?.widgets.map(item => ({ id: item.block.instance_id, label: item.block.label, size: item.size, height: item.height })) || [])
function widgetIndex(id: string) { return dashboard.value?.widgets.findIndex(item => item.block.instance_id === id) ?? -1 }
async function reorderWidgets(ids: string[]) {
  if (!dashboard.value) return
  const byId = new Map(dashboard.value.widgets.map(item => [item.block.instance_id, item]))
  if (ids.length !== byId.size || ids.some(id => !byId.has(id))) return
  await persist(ids.map(id => byId.get(id)!))
}
async function resizeWidget(id: string, size: DashboardWidget['size'], height: 0 | 1 | 2) {
  if (dashboard.value) await persist(dashboard.value.widgets.map(item => item.block.instance_id === id ? { ...item, size, height } : item))
}
async function removeWidget(index: number) { if (dashboard.value) await persist(dashboard.value.widgets.filter((_, position) => position !== index)) }
async function replaceWidget(index: number, key: string) {
  const item = catalog.value.find(entry => entry.key === key)
  const original = dashboard.value?.widgets[index]
  if (!item || !original) return
  const block: WidgetBlock = { instance_id: original.block.instance_id, connector_id: item.connectorId, plugin_id: item.pluginId, widget_id: item.definition.id, revision: item.definition.revision, parameters: {}, mode: 'live', label: item.definition.name }
  await editWidget(index, { block })
}
async function changeParameter(index: number, key: string, raw: string) {
  const item = dashboard.value?.widgets[index]
  const spec = item ? parameterSpec(item, key) : undefined
  if (!item || !spec) return
  try {
    const value = normalizeParameter(key, spec, raw)
    await editWidget(index, { block: { ...item.block, parameters: { ...item.block.parameters, [key]: value }, snapshot: undefined } })
  } catch (reason) { error.value = extractApiError(reason).message }
}
async function transfer(index: number, move: boolean) {
  const source = dashboard.value
  const item = source?.widgets[index]
  if (!source || !item || busy.value) return
  const destination = destinations[item.block.instance_id]
  if (!destination) { error.value = 'Choose a dashboard destination.'; return }
  if (destination === source.id) return
  busy.value = true
  error.value = ''
  try {
    if (destination === 'overview') await pinOverview(item.block, source.project_id)
    else await pin(item.block, source.project_id, destination)
    if (move) {
      const result = await save({ ...source, widgets: source.widgets.filter((_, position) => position !== index) })
      if (activeProjectId.value === source.project_id && String(route.params.id) === source.id) dashboard.value = result
    }
  } catch (reason) { error.value = extractApiError(reason).message }
  finally { busy.value = false }
}
</script>

<template>
  <main class="mx-auto max-w-6xl space-y-5 p-4 sm:p-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div><h1 class="text-2xl font-semibold">{{ dashboard?.name || 'Widget dashboard' }}</h1><p class="text-sm text-muted">{{ activeProject?.name || 'Project' }} · {{ dashboard?.widgets.length || 0 }}/24 widgets</p></div>
      <div class="flex flex-wrap gap-2"><UButton to="/dashboards" color="neutral" variant="outline" icon="i-lucide-layout-grid" label="Dashboards" /><UButton to="/overview" color="neutral" variant="outline" label="Overview" /></div>
    </div>
    <p v-if="loading" role="status" class="text-sm text-muted">Loading dashboard…</p>
    <p v-if="error" role="alert" class="text-sm text-error">{{ error }}</p>
    <template v-if="dashboard">
      <section class="lma-panel flex flex-wrap items-end gap-2 p-4" aria-label="Rename dashboard"><label class="min-w-48 flex-1 text-sm">Dashboard name<input v-model="nameDraft" maxlength="80" class="mt-1 w-full rounded border border-default bg-default p-2" @keyup.enter="persist(dashboard.widgets, nameDraft.trim())"></label><UButton label="Rename" :disabled="busy || !nameDraft.trim() || nameDraft.trim() === dashboard.name" @click="persist(dashboard.widgets, nameDraft.trim())" /></section>
      <details class="lma-panel group p-4" aria-label="Add widget">
        <summary class="flex cursor-pointer list-none items-center gap-3 text-sm font-medium text-highlighted marker:hidden"><span class="flex size-8 items-center justify-center rounded-lg bg-primary/10 text-primary"><UIcon name="i-lucide-plus" class="size-4" /></span><span class="flex-1">Add a widget <span class="block text-xs font-normal text-muted">Browse widgets from connected plugins</span></span><UIcon name="i-lucide-chevron-down" class="size-4 text-muted transition-transform group-open:rotate-180" /></summary>
        <div class="mt-4 space-y-3 border-t border-default pt-4">
        <label class="block text-sm">Installed widget<select v-model="selectedWidget" class="mt-1 w-full rounded border border-default bg-default p-2"><option value="">Choose a widget</option><option v-for="item in catalog" :key="item.key" :value="item.key">{{ item.definition.name }} · {{ item.connectorName }}{{ item.definition.view ? ' · package ' + item.definition.view.package_id + ' ' + item.definition.view.version : '' }}</option></select></label>
        <div v-if="chosen" class="grid gap-2 sm:grid-cols-2"><label v-for="(spec, key) in chosen.definition.parameters" :key="key" class="text-sm">{{ key }}<select v-if="spec.type === 'boolean' || spec.enum?.length" v-model="draftParams[key]" class="mt-1 w-full rounded border border-default bg-default p-2"><option v-for="value in spec.enum?.length ? spec.enum : ['true', 'false']" :key="value" :value="value">{{ value }}</option></select><input v-else v-model="draftParams[key]" :type="spec.type === 'integer' || spec.type === 'number' ? 'number' : 'text'" :min="spec.minimum" :max="spec.maximum" :step="spec.type === 'integer' ? 1 : 'any'" :maxlength="spec.max_length || 512" class="mt-1 w-full rounded border border-default bg-default p-2"></label></div>
        <UButton icon="i-lucide-plus" label="Add widget" :disabled="busy || !chosen || dashboard.widgets.length >= 24" @click="addWidget" />
        </div>
      </details>
      <p v-if="!dashboard.widgets.length" class="text-sm text-muted">This dashboard is empty. Choose an installed widget above, or add one from chat or the plugin store.</p>
      <WidgetsWidgetTileGrid :tiles="widgetTiles" :busy="busy" :reset-generation="layoutReset" @reorder="reorderWidgets" @resize="resizeWidget">
        <template #default="{ tile, index }">
        <section v-for="item in dashboard.widgets.filter(entry => entry.block.instance_id === tile.id)" :key="item.block.instance_id" class="min-w-0 space-y-2" :aria-label="item.block.label">
          <details class="group rounded-xl border border-default bg-elevated/60 text-xs text-muted">
            <summary class="flex cursor-pointer list-none items-center gap-2 px-3 py-2 marker:hidden"><UIcon name="i-lucide-layout-grid" class="size-4 shrink-0 text-primary" /><span class="min-w-0 flex-1 truncate font-medium text-highlighted">{{ item.block.label }}</span><span class="rounded-full bg-default px-2 py-0.5">{{ item.block.mode === 'live' ? 'Live' : 'Snapshot' }}</span><span class="sr-only">Manage widget</span><UIcon name="i-lucide-settings-2" class="size-4" /><UIcon name="i-lucide-chevron-down" class="size-3 transition-transform group-open:rotate-180" /></summary>
            <div class="space-y-3 border-t border-default p-3">
              <div class="flex justify-end"><UButton size="xs" color="neutral" variant="outline" icon="i-lucide-refresh-cw" :label="`Refresh ${item.block.label}`" @click="refreshCounters[item.block.instance_id] = (refreshCounters[item.block.instance_id] || 0) + 1" /></div>
              <label class="block">Display mode<select :value="item.block.mode" :disabled="busy" :aria-label="`Mode of ${item.block.label}`" class="mt-1 w-full rounded border border-default bg-default p-2" @change="editWidget(widgetIndex(tile.id), { block: { ...item.block, mode: ($event.target as HTMLSelectElement).value as WidgetBlock['mode'], snapshot: undefined } })"><option value="live">Live</option><option value="snapshot">Snapshot</option></select></label>
              <label class="block">Widget and device<select :value="`${item.block.connector_id}/${item.block.plugin_id}/${item.block.widget_id}@${item.block.revision}`" :disabled="busy" class="mt-1 w-full rounded border border-default bg-default p-2" @change="replaceWidget(widgetIndex(tile.id), ($event.target as HTMLSelectElement).value)"><option value="" disabled>Choose a replacement</option><option v-for="entry in catalog" :key="entry.key" :value="entry.key">{{ entry.definition.name }} · {{ entry.connectorName }}</option></select></label>
              <div v-for="(value, key) in item.block.parameters" :key="key"><label>{{ key }}<input :value="String(value)" :type="parameterSpec(item, String(key))?.type === 'integer' || parameterSpec(item, String(key))?.type === 'number' ? 'number' : 'text'" :min="parameterSpec(item, String(key))?.minimum" :max="parameterSpec(item, String(key))?.maximum" :step="parameterSpec(item, String(key))?.type === 'integer' ? 1 : 'any'" :disabled="busy" class="mt-1 w-full rounded border border-default bg-default p-2" @change="changeParameter(widgetIndex(tile.id), String(key), ($event.target as HTMLInputElement).value)"></label></div>
              <div class="flex flex-wrap items-end gap-2 border-t border-default pt-3"><label class="min-w-36 flex-1">Send to dashboard<select v-model="destinations[item.block.instance_id]" class="mt-1 w-full rounded border border-default bg-default p-2"><option value="">Choose a dashboard</option><option value="overview">Overview</option><option v-for="target in items.filter(entry => entry.id !== dashboard?.id)" :key="target.id" :value="target.id">{{ target.name }}</option></select></label><UButton size="xs" color="neutral" variant="outline" label="Copy" :disabled="busy || !destinations[item.block.instance_id]" @click="transfer(widgetIndex(tile.id), false)" /><UButton size="xs" color="neutral" variant="outline" label="Move" :disabled="busy || !destinations[item.block.instance_id]" @click="transfer(widgetIndex(tile.id), true)" /></div>
              <UButton size="xs" color="error" variant="ghost" icon="i-lucide-trash-2" :label="`Remove ${item.block.label}`" :disabled="busy" @click="removeWidget(widgetIndex(tile.id))" />
            </div>
          </details>
          <WidgetsWidgetInstance :key="item.block.instance_id" :block="item.block" :size="item.size" :refresh-generation="refreshCounters[item.block.instance_id] || 0" />
        </section>
        </template>
      </WidgetsWidgetTileGrid>
    </template>
  </main>
</template>
