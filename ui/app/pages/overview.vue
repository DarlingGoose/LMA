<script setup lang="ts">
import type { DashboardWidget, OverviewSystemTile } from '~/composables/useWidgetDashboard'
import type { WidgetBlock, WidgetDefinition } from '~/types/widgets'

usePageSeo({
  title: 'Overview — Local Model Anywhere',
  description: 'Overview of your connected local models, workspaces, configuration, and recent conversations.',
  path: '/overview',
  type: 'website',
})

const { user } = useAuth()
const { connectors } = useConnectors()
const { activeProjectId } = useWorkspaceContext()
const { dashboard, loading: widgetsLoading, saving: widgetsSaving, error: widgetsError, load: loadWidgets, save: saveWidgets, saveSystemTiles } = useWidgetDashboard()
const widgetLayoutReset = ref(0)
const systemLayoutReset = ref(0)
const { items: namedDashboards, list: listNamedDashboards, pin: pinNamedWidget } = useNamedWidgetDashboards()
const transferDestination = reactive<Record<string, string>>({})
const transferError = ref('')
const transferBusy = ref(false)
watch(activeProjectId, id => { void listNamedDashboards(id).catch(() => {}) }, { immediate: true })
async function transferWidget(index: number, move: boolean) {
  const item = dashboard.value.widgets[index]
  const projectId = dashboard.value.project_id
  if (!item || !projectId || transferBusy.value) return
  const destination = transferDestination[item.block.instance_id]
  if (!destination) { transferError.value = 'Choose a dashboard destination.'; return }
  transferBusy.value = true
  transferError.value = ''
  try {
    await pinNamedWidget(item.block, projectId, destination)
    if (move && dashboard.value.project_id === projectId) await saveWidgets(dashboard.value.widgets.filter(widget => widget.block.instance_id !== item.block.instance_id))
  } catch (reason) { transferError.value = extractApiError(reason).message }
  finally { transferBusy.value = false }
}
const selectedWidget = ref('')
const draftParams = reactive<Record<string, string>>({})
const parameterError = ref('')
const catalog = computed(() => connectors.value.flatMap(connector => {
  if (connector.shared || !connector.connected || !connector.healthy) return []
  return (connector.capabilities?.plugins?.widgets ?? []).filter(item => connector.capabilities?.plugins?.installed?.some(plugin => plugin.id === item.plugin_id && plugin.enabled)).map(item => ({
    key: `${connector.id}/${item.plugin_id}/${item.definition.id}@${item.definition.revision}`,
    connectorId: connector.id,
    pluginId: item.plugin_id,
    connectorName: connector.device_name || connector.id,
    definition: item.definition,
  }))
}))
const chosen = computed(() => catalog.value.find(item => item.key === selectedWidget.value))
watch(chosen, item => {
  for (const key of Object.keys(draftParams)) delete draftParams[key]
  for (const [key, spec] of Object.entries(item?.definition.parameters ?? {})) draftParams[key] = spec.default ?? ''
})
function paramsFor(definition: WidgetDefinition, raw: Record<string, string>): Record<string, unknown> {
  return Object.fromEntries(Object.entries(definition.parameters ?? {}).filter(([key]) => raw[key] !== '').map(([key, spec]) => [key, normalizeParameter(String(key), spec, raw[key] || '')]))
}
function normalizeParameter(key: string, spec: NonNullable<WidgetDefinition['parameters']>[string], raw: string): unknown {
  if (spec.type === 'boolean') {
    if (raw !== 'true' && raw !== 'false') throw new Error(key + ' must be true or false.')
    return raw === 'true'
  }
  if (spec.type !== 'integer' && spec.type !== 'number') return raw
  if (raw.trim() === '') throw new Error(key + ' is required.')
  const value = Number(raw)
  if (!Number.isFinite(value) || (spec.type === 'integer' && !Number.isInteger(value)) || (spec.minimum !== undefined && value < spec.minimum) || (spec.maximum !== undefined && value > spec.maximum)) {
    throw new Error(key + ' must be within the declared numeric range.')
  }
  return value
}
async function addWidget() {
  const item = chosen.value
  if (!item || !activeProjectId.value) return
  let parameters: Record<string, unknown>
  try { parameters = paramsFor(item.definition, draftParams); parameterError.value = '' } catch (error) { parameterError.value = String(error); return }
  const block: WidgetBlock = { instance_id: crypto.randomUUID(), connector_id: item.connectorId, plugin_id: item.pluginId, widget_id: item.definition.id, revision: item.definition.revision, parameters, mode: 'live', label: item.definition.name }
  try { await saveWidgets([...dashboard.value.widgets, { block, size: 'normal' }]) } catch { /* surfaced by widgetsError */ }
}
async function editWidget(index: number, update: Partial<DashboardWidget>) {
  const widgets = dashboard.value.widgets.map((item, position) => position === index ? { ...item, ...update } : item)
  try { await saveWidgets(widgets) } catch { /* surfaced by widgetsError */ }
}
async function removeWidget(index: number) { try { await saveWidgets(dashboard.value.widgets.filter((_, position) => position !== index)) } catch { /* surfaced by widgetsError */ } }
async function moveWidget(index: number, direction: number) {
  const widgets = [...dashboard.value.widgets]
  const target = index + direction
  if (target < 0 || target >= widgets.length) return
  ;[widgets[index], widgets[target]] = [widgets[target]!, widgets[index]!]
  try { await saveWidgets(widgets) } catch { /* surfaced by widgetsError */ }
}
const widgetTiles = computed(() => dashboard.value.widgets.map(item => ({ id: item.block.instance_id, label: item.block.label, size: item.size, height: item.height })))
const defaultSystemTiles: OverviewSystemTile[] = [
  { id: 'system:devices', size: 'normal' }, { id: 'system:workspaces', size: 'normal' },
  { id: 'system:config', size: 'normal' }, { id: 'system:recent-conversations', size: 'normal' },
]
const systemTiles = computed(() => {
  const saved = dashboard.value.system_tiles || []
  const seen = new Set(saved.map(tile => tile.id))
  return [...saved, ...defaultSystemTiles.filter(tile => !seen.has(tile.id))].map(tile => ({ ...tile, label: tile.id.replace('system:', '').replaceAll('-', ' ') }))
})
async function reorderSystemTiles(ids: string[]) {
  const byId = new Map<string, (typeof systemTiles.value)[number]>(systemTiles.value.map(tile => [tile.id, tile]))
  if (ids.length !== defaultSystemTiles.length || ids.some(id => !byId.has(id))) return
  try { await saveSystemTiles(ids.map(id => ({ id: id as OverviewSystemTile['id'], size: byId.get(id)!.size, height: byId.get(id)!.height }))) } catch { systemLayoutReset.value++ }
}
async function resizeSystemTile(id: string, size: DashboardWidget['size'], height: 0 | 1 | 2) {
  try { await saveSystemTiles(systemTiles.value.map(tile => ({ id: tile.id, size: tile.id === id ? size : tile.size, height: tile.id === id ? height : tile.height }))) } catch { systemLayoutReset.value++ }
}
async function reorderWidgets(ids: string[]) {
  const byId = new Map(dashboard.value.widgets.map(item => [item.block.instance_id, item]))
  if (ids.length !== byId.size || ids.some(id => !byId.has(id))) return
  try { await saveWidgets(ids.map(id => byId.get(id)!)) } catch { widgetLayoutReset.value++ }
}
async function resizeWidget(id: string, size: DashboardWidget['size'], height: 0 | 1 | 2) {
  try { await saveWidgets(dashboard.value.widgets.map(item => item.block.instance_id === id ? { ...item, size, height } : item)) } catch { widgetLayoutReset.value++ }
}
function widgetIndex(id: string) { return dashboard.value.widgets.findIndex(item => item.block.instance_id === id) }
function replaceWidget(index: number, key: string) {
  const item = catalog.value.find(entry => entry.key === key)
  if (!item) return
  const block: WidgetBlock = { instance_id: dashboard.value.widgets[index]!.block.instance_id, connector_id: item.connectorId, plugin_id: item.pluginId, widget_id: item.definition.id, revision: item.definition.revision, parameters: {}, mode: 'live', label: item.definition.name }
  void editWidget(index, { block })
}
function parameterSpec(item: DashboardWidget, key: string) {
  return catalog.value.find(entry => entry.connectorId === item.block.connector_id && entry.pluginId === item.block.plugin_id && entry.definition.id === item.block.widget_id && entry.definition.revision === item.block.revision)?.definition.parameters?.[key]
}
function changeParameter(index: number, key: string, value: string) {
	const item = dashboard.value.widgets[index]
	const spec = item ? parameterSpec(item, key) : undefined
  if (!item || !spec) return
  let normalized: unknown
  try { normalized = normalizeParameter(key, spec, value); parameterError.value = '' } catch (error) { parameterError.value = String(error); return }
  void editWidget(index, { block: { ...item.block, parameters: { ...item.block.parameters, [key]: normalized }, snapshot: undefined } })
}
watch(activeProjectId, id => { if (id) void loadWidgets(id, true) }, { immediate: true })
const {
  retention,
  retentionError,
  recentConversations,
  conversationsLoading,
  conversationsError,
  checklistHidden,
  permittedModels,
  activeRequestsTotal,
  queuedRequestsTotal,
  loadRecentConversations,
  refreshAll,
  refreshProjectScoped,
  hideChecklist,
  showChecklist,
} = useOverview()

const hasOpenCode = computed(() =>
  connectors.value.some(c => c.connected && c.healthy && c.capabilities?.opencode?.enabled),
)

onMounted(() => {
  if (user.value) {
    void refreshAll()
  }
})

watch(() => user.value?.id, (id, prevId) => {
  if (id && id !== prevId) {
    void refreshAll()
  }
})

watch(() => activeProjectId.value, (id, prevId) => {
  if (id && id !== prevId) {
    void refreshProjectScoped()
  }
})
</script>

<template>
  <div class="w-full max-w-6xl mx-auto px-4 sm:px-6 py-6 sm:py-8 space-y-6">
    <!-- Header -->
    <div class="flex flex-wrap items-center justify-between gap-4">
      <div class="space-y-1">
        <h1 class="text-2xl font-semibold tracking-tight text-highlighted">
          Your AI environment
        </h1>
        <p class="text-xs sm:text-sm text-muted">
          Monitor local compute, workspaces, configuration, and setup progress in one place.
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <WorkspaceProjectSwitcher />
        <UButton
          to="/"
          color="primary"
          size="sm"
          icon="i-lucide-message-square-plus"
          label="Start chat"
        />
      </div>
    </div>

    <!-- Summary cards -->
    <OverviewSummaryCards
      :permitted-model-routes="permittedModels.totalRoutes"
      :owned-model-routes="permittedModels.ownedRoutes"
      :shared-model-routes="permittedModels.sharedRoutes"
      :active-requests="activeRequestsTotal"
      :queued-requests="queuedRequestsTotal"
    />

    <!-- Quick actions -->
    <div class="flex flex-wrap items-center gap-2" aria-label="Quick actions">
      <UButton to="/" size="xs" color="neutral" variant="outline" icon="i-lucide-message-square-plus" label="New chat" />
      <UButton to="/devices" size="xs" color="neutral" variant="outline" icon="i-lucide-laptop" label="Connect device" />
      <UButton to="/workspaces" size="xs" color="neutral" variant="outline" icon="i-lucide-folder-plus" label="New project" />
      <UButton
        :to="hasOpenCode ? '/opencode' : '/onboarding'"
        size="xs"
        color="neutral"
        variant="outline"
        icon="i-lucide-code-2"
        :label="hasOpenCode ? 'Coding session' : 'Set up OpenCode'"
      />
      <UButton to="/settings" size="xs" color="neutral" variant="outline" icon="i-lucide-settings" label="Settings" />
      <UButton
        v-if="retention?.stats_opt_in"
        to="/stats"
        size="xs"
        color="neutral"
        variant="outline"
        icon="i-lucide-bar-chart-3"
        label="Usage stats"
      />
    </div>

    <!-- Getting started checklist -->
    <OverviewChecklistCard
      :permitted-model-routes="permittedModels.totalRoutes"
      :hidden="checklistHidden"
      @hide="hideChecklist"
      @show="showChecklist"
    />

    <!-- Optional workspace usage stats card -->
    <OverviewUsageCard :retention="retention" />

    <section class="space-y-3" aria-label="Project widgets">
      <div class="flex flex-wrap items-center justify-between gap-2"><div><h2 class="text-lg font-semibold text-highlighted">Project widgets</h2><p class="text-xs text-muted">{{ dashboard.widgets.length }}/24 on Overview · <NuxtLink to="/widgets" class="text-primary hover:underline">Browse installed widgets</NuxtLink> or <NuxtLink to="/" class="text-primary hover:underline">ask Chat to compose a card</NuxtLink></p></div><UButton to="/dashboards" size="sm" color="neutral" variant="outline" icon="i-lucide-layout-grid" label="My dashboards" /></div>
      <p v-if="widgetsError" role="alert" class="text-sm text-error">{{ widgetsError }}</p>
      <p v-if="parameterError" role="alert" class="text-sm text-error">{{ parameterError }}</p>
      <p v-if="transferError" role="alert" class="text-sm text-error">{{ transferError }}</p>
      <p v-if="widgetsLoading" role="status" class="text-sm text-muted">Loading widgets…</p>
      <details class="lma-panel group p-4">
        <summary class="flex cursor-pointer list-none items-center gap-3 text-sm font-medium text-highlighted marker:hidden"><span class="flex size-8 items-center justify-center rounded-lg bg-primary/10 text-primary"><UIcon name="i-lucide-plus" class="size-4" /></span><span class="flex-1">Add a widget <span class="block text-xs font-normal text-muted">Browse widgets from connected plugins</span></span><UIcon name="i-lucide-chevron-down" class="size-4 text-muted transition-transform group-open:rotate-180" /></summary>
        <div class="mt-4 space-y-3 border-t border-default pt-4">
        <label class="block text-sm">Installed widget
          <select v-model="selectedWidget" class="mt-1 w-full rounded-md border border-default bg-default p-2"><option value="">Choose an installed widget</option><option v-for="item in catalog" :key="item.key" :value="item.key">{{ item.definition.name }} · {{ item.connectorName }}{{ item.definition.view ? ' · package ' + item.definition.view.package_id + ' ' + item.definition.view.version : '' }}</option></select>
        </label>
        <div v-if="chosen" class="grid gap-2 sm:grid-cols-2">
          <label v-for="(spec, key) in chosen.definition.parameters" :key="key" class="text-sm">{{ key }}<select v-if="spec.type === 'boolean' || spec.enum?.length" v-model="draftParams[key]" class="mt-1 w-full rounded-md border border-default bg-default p-2"><option v-for="value in spec.enum?.length ? spec.enum : ['true', 'false']" :key="value" :value="value">{{ value }}</option></select><input v-else v-model="draftParams[key]" :type="spec.type === 'integer' || spec.type === 'number' ? 'number' : 'text'" :min="spec.minimum" :max="spec.maximum" :step="spec.type === 'integer' ? 1 : 'any'" :maxlength="spec.max_length || 512" class="mt-1 w-full rounded border border-default bg-default p-2"></label>
        </div>
        <UButton size="sm" icon="i-lucide-plus" :disabled="!chosen || dashboard.widgets.length >= 24" @click="addWidget">Add widget</UButton>
        </div>
      </details>
      <p v-if="!widgetsLoading && !dashboard.widgets.length" class="text-sm text-muted">No widgets pinned to this project yet.</p>
      <WidgetsWidgetTileGrid :tiles="widgetTiles" :busy="widgetsSaving" :reset-generation="widgetLayoutReset" @reorder="reorderWidgets" @resize="resizeWidget">
        <template #default="{ tile, index }">
        <div v-for="item in dashboard.widgets.filter(entry => entry.block.instance_id === tile.id)" :key="item.block.instance_id" class="min-w-0 space-y-2">
          <details class="group rounded-xl border border-default bg-elevated/60 text-xs text-muted">
            <summary class="flex cursor-pointer list-none items-center gap-2 px-3 py-2 marker:hidden"><UIcon name="i-lucide-layout-grid" class="size-4 shrink-0 text-primary" /><span class="min-w-0 flex-1 truncate font-medium text-highlighted">{{ item.block.label }}</span><span class="rounded-full bg-default px-2 py-0.5">{{ item.block.mode === 'live' ? 'Live' : 'Snapshot' }}</span><span class="sr-only">Manage widget</span><UIcon name="i-lucide-settings-2" class="size-4" /><UIcon name="i-lucide-chevron-down" class="size-3 transition-transform group-open:rotate-180" /></summary>
            <div class="space-y-3 border-t border-default p-3">
              <label class="block">Display mode<select :value="item.block.mode" :aria-label="`Mode of ${item.block.label}`" class="mt-1 w-full rounded border border-default bg-default p-2" @change="editWidget(widgetIndex(tile.id), { block: { ...item.block, mode: ($event.target as HTMLSelectElement).value as WidgetBlock['mode'], snapshot: undefined } })"><option value="live">Live</option><option value="snapshot">Snapshot</option></select></label>
              <label class="block">Widget and device<select :value="`${item.block.connector_id}/${item.block.plugin_id}/${item.block.widget_id}@${item.block.revision}`" class="mt-1 w-full rounded border border-default bg-default p-2" @change="replaceWidget(widgetIndex(tile.id), ($event.target as HTMLSelectElement).value)"><option v-for="entry in catalog" :key="entry.key" :value="entry.key">{{ entry.definition.name }} · {{ entry.connectorName }}</option></select></label>
              <div v-for="(value, key) in item.block.parameters" :key="key"><label>{{ key }}<input :value="String(value)" :type="parameterSpec(item, String(key))?.type === 'integer' || parameterSpec(item, String(key))?.type === 'number' ? 'number' : 'text'" :min="parameterSpec(item, String(key))?.minimum" :max="parameterSpec(item, String(key))?.maximum" :step="parameterSpec(item, String(key))?.type === 'integer' ? 1 : 'any'" class="mt-1 w-full rounded border border-default bg-default p-2" @change="changeParameter(widgetIndex(tile.id), String(key), ($event.target as HTMLInputElement).value)"></label></div>
              <div class="flex flex-wrap items-end gap-2 border-t border-default pt-3"><label class="min-w-36 flex-1">Send to dashboard<select v-model="transferDestination[item.block.instance_id]" class="mt-1 w-full rounded border border-default bg-default p-2"><option value="">Choose a dashboard</option><option v-for="target in namedDashboards" :key="target.id" :value="target.id">{{ target.name }}</option></select></label><UButton size="xs" color="neutral" variant="outline" label="Copy" :disabled="transferBusy || !transferDestination[item.block.instance_id]" @click="transferWidget(widgetIndex(tile.id), false)" /><UButton size="xs" color="neutral" variant="outline" label="Move" :disabled="transferBusy || !transferDestination[item.block.instance_id]" @click="transferWidget(widgetIndex(tile.id), true)" /></div>
              <UButton size="xs" color="error" variant="ghost" icon="i-lucide-trash-2" :label="`Remove ${item.block.label}`" @click="removeWidget(widgetIndex(tile.id))" />
            </div>
          </details>
          <WidgetsWidgetInstance :block="item.block" :size="item.size" />
        </div>
        </template>
      </WidgetsWidgetTileGrid>
    </section>

    <!-- Built-in Overview cards share the widget layout controls. -->
    <WidgetsWidgetTileGrid :tiles="systemTiles" :busy="widgetsSaving" :reset-generation="systemLayoutReset" @reorder="reorderSystemTiles" @resize="resizeSystemTile">
      <template #default="{ tile }">
        <OverviewDevicesCard v-if="tile.id === 'system:devices'" />
        <OverviewWorkspacesCard v-else-if="tile.id === 'system:workspaces'" />
        <OverviewConfigCard v-else-if="tile.id === 'system:config'" :retention="retention" :retention-error="retentionError" />
        <OverviewRecentConversationsCard v-else-if="tile.id === 'system:recent-conversations'" :conversations="recentConversations" :loading="conversationsLoading" :error="conversationsError" @retry="loadRecentConversations()" />
      </template>
    </WidgetsWidgetTileGrid>
  </div>
</template>
