<script setup lang="ts">
import type { DashboardWidget } from '~/composables/useWidgetDashboard'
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
const { dashboard, loading: widgetsLoading, error: widgetsError, load: loadWidgets, save: saveWidgets } = useWidgetDashboard()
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
      <div class="flex flex-wrap items-center justify-between gap-2"><div><h2 class="text-lg font-semibold text-highlighted">Project widgets</h2><span class="text-xs text-muted">{{ dashboard.widgets.length }}/24 on Overview</span></div><UButton to="/dashboards" size="sm" color="neutral" variant="outline" icon="i-lucide-layout-grid" label="My dashboards" /></div>
      <p v-if="widgetsError" role="alert" class="text-sm text-error">{{ widgetsError }}</p>
      <p v-if="parameterError" role="alert" class="text-sm text-error">{{ parameterError }}</p>
      <p v-if="transferError" role="alert" class="text-sm text-error">{{ transferError }}</p>
      <p v-if="widgetsLoading" role="status" class="text-sm text-muted">Loading widgets…</p>
      <div class="lma-panel space-y-3 p-4">
        <label class="block text-sm">Add a widget
          <select v-model="selectedWidget" class="mt-1 w-full rounded-md border border-default bg-default p-2"><option value="">Choose an installed widget</option><option v-for="item in catalog" :key="item.key" :value="item.key">{{ item.definition.name }} · {{ item.connectorName }}{{ item.definition.view ? ' · package ' + item.definition.view.package_id + ' ' + item.definition.view.version : '' }}</option></select>
        </label>
        <div v-if="chosen" class="grid gap-2 sm:grid-cols-2">
          <label v-for="(spec, key) in chosen.definition.parameters" :key="key" class="text-sm">{{ key }}<select v-if="spec.type === 'boolean' || spec.enum?.length" v-model="draftParams[key]" class="mt-1 w-full rounded-md border border-default bg-default p-2"><option v-for="value in spec.enum?.length ? spec.enum : ['true', 'false']" :key="value" :value="value">{{ value }}</option></select><input v-else v-model="draftParams[key]" :type="spec.type === 'integer' || spec.type === 'number' ? 'number' : 'text'" :min="spec.minimum" :max="spec.maximum" :step="spec.type === 'integer' ? 1 : 'any'" :maxlength="spec.max_length || 512" class="mt-1 w-full rounded border border-default bg-default p-2"></label>
        </div>
        <UButton size="sm" icon="i-lucide-plus" :disabled="!chosen || dashboard.widgets.length >= 24" @click="addWidget">Add widget</UButton>
      </div>
      <p v-if="!widgetsLoading && !dashboard.widgets.length" class="text-sm text-muted">No widgets pinned to this project yet.</p>
      <div class="grid gap-4 lg:grid-cols-2">
        <div v-for="(item, index) in dashboard.widgets" :key="item.block.instance_id" class="min-w-0 space-y-2" :class="item.size === 'wide' ? 'lg:col-span-2' : ''">
          <div class="flex flex-wrap items-center gap-1"><button type="button" class="rounded px-2 py-1 text-xs hover:bg-elevated disabled:opacity-40" :disabled="index === 0" :aria-label="`Move ${item.block.label} earlier`" @click="moveWidget(index, -1)">↑</button><button type="button" class="rounded px-2 py-1 text-xs hover:bg-elevated disabled:opacity-40" :disabled="index === dashboard.widgets.length - 1" :aria-label="`Move ${item.block.label} later`" @click="moveWidget(index, 1)">↓</button><select :value="item.size" :aria-label="`Size of ${item.block.label}`" class="rounded border border-default bg-default p-1 text-xs" @change="editWidget(index, { size: ($event.target as HTMLSelectElement).value as DashboardWidget['size'] })"><option value="compact">Compact</option><option value="normal">Normal</option><option value="wide">Wide</option></select><select :value="item.block.mode" :aria-label="`Mode of ${item.block.label}`" class="rounded border border-default bg-default p-1 text-xs" @change="editWidget(index, { block: { ...item.block, mode: ($event.target as HTMLSelectElement).value as WidgetBlock['mode'], snapshot: undefined } })"><option value="live">Live</option><option value="snapshot">Snapshot</option></select><button type="button" class="ml-auto rounded px-2 py-1 text-xs text-error hover:bg-elevated" :aria-label="`Remove ${item.block.label}`" @click="removeWidget(index)">Remove</button></div>
          <details class="text-xs text-muted"><summary class="cursor-pointer">Device and parameters</summary><select :value="`${item.block.connector_id}/${item.block.plugin_id}/${item.block.widget_id}@${item.block.revision}`" class="mt-2 w-full rounded border border-default bg-default p-1" @change="replaceWidget(index, ($event.target as HTMLSelectElement).value)"><option v-for="entry in catalog" :key="entry.key" :value="entry.key">{{ entry.definition.name }} · {{ entry.connectorName }}</option></select><div v-for="(value, key) in item.block.parameters" :key="key" class="mt-2"><label>{{ key }}<input :value="String(value)" :type="parameterSpec(item, String(key))?.type === 'integer' || parameterSpec(item, String(key))?.type === 'number' ? 'number' : 'text'" :min="parameterSpec(item, String(key))?.minimum" :max="parameterSpec(item, String(key))?.maximum" :step="parameterSpec(item, String(key))?.type === 'integer' ? 1 : 'any'" class="mt-1 w-full rounded border border-default bg-default p-1" @change="changeParameter(index, String(key), ($event.target as HTMLInputElement).value)"></label></div></details>
          <div class="flex flex-wrap items-center gap-2 text-xs"><label>Destination <select v-model="transferDestination[item.block.instance_id]" class="rounded border border-default bg-default p-1"><option value="">Choose a dashboard</option><option v-for="target in namedDashboards" :key="target.id" :value="target.id">{{ target.name }}</option></select></label><UButton size="xs" color="neutral" variant="outline" label="Copy" :disabled="transferBusy || !transferDestination[item.block.instance_id]" @click="transferWidget(index, false)" /><UButton size="xs" color="neutral" variant="outline" label="Move" :disabled="transferBusy || !transferDestination[item.block.instance_id]" @click="transferWidget(index, true)" /></div>
          <WidgetsWidgetInstance :block="item.block" :size="item.size" />
        </div>
      </div>
    </section>

    <!-- Main dashboard grid -->
    <div class="grid grid-cols-1 lg:grid-cols-2 gap-5">
      <OverviewDevicesCard />
      <OverviewWorkspacesCard />
      <OverviewConfigCard
        :retention="retention"
        :retention-error="retentionError"
      />
      <OverviewRecentConversationsCard
        :conversations="recentConversations"
        :loading="conversationsLoading"
        :error="conversationsError"
        @retry="loadRecentConversations()"
      />
    </div>
  </div>
</template>
