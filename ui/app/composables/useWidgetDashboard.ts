import type { WidgetBlock } from '~/types/widgets'

export interface DashboardWidget { block: WidgetBlock; size: 'compact' | 'normal' | 'wide'; height?: 0 | 1 | 2 }
export interface OverviewSystemTile { id: 'system:devices' | 'system:workspaces' | 'system:config' | 'system:recent-conversations'; size: DashboardWidget['size']; height?: 0 | 1 | 2 }
interface DashboardPayload { project_id: string; widgets: DashboardWidget[]; system_tiles?: OverviewSystemTile[]; revision?: string }
export function useWidgetDashboard() {
  const api = useApi()
  const dashboard = useState<DashboardPayload>('lma-widget-dashboard', () => ({ project_id: '', widgets: [] }))
  const loading = useState<boolean>('lma-widget-dashboard-loading', () => false)
  const saving = useState<boolean>('lma-widget-dashboard-saving', () => false)
  const error = useState<string>('lma-widget-dashboard-error', () => '')
  async function load(projectId: string, force = false) {
    if (!projectId || (dashboard.value.project_id === projectId && !force)) return
    loading.value = true
    error.value = ''
    dashboard.value = { project_id: projectId, widgets: [] }
    try {
      const result = await api.request<DashboardPayload>('/v1/widgets/dashboard', { query: { project_id: projectId } })
      if (dashboard.value.project_id === projectId) dashboard.value = result
    } catch (reason) { if (dashboard.value.project_id === projectId) error.value = extractApiError(reason).message }
    finally { if (dashboard.value.project_id === projectId) loading.value = false }
  }
  async function save(widgets: DashboardWidget[]) {
    if (!dashboard.value.project_id) throw new Error('Choose a project first')
    if (saving.value) throw new Error('A dashboard change is still saving')
    saving.value = true
    const projectId = dashboard.value.project_id
    const previous = dashboard.value.widgets
    dashboard.value = { ...dashboard.value, widgets }
    error.value = ''
    try {
      const result = await api.request<DashboardPayload>('/v1/widgets/dashboard', { method: 'PUT', headers: dashboard.value.revision ? { 'X-LMA-Layout-Revision': dashboard.value.revision } : {}, body: { project_id: projectId, widgets, system_tiles: dashboard.value.system_tiles, revision: dashboard.value.revision } })
      if (dashboard.value.project_id === projectId) dashboard.value = result
    } catch (reason) {
      if (dashboard.value.project_id === projectId) { dashboard.value = { ...dashboard.value, widgets: previous }; error.value = extractApiError(reason).message }
      throw reason
    } finally { saving.value = false }
  }
  async function saveSystemTiles(systemTiles: OverviewSystemTile[]) {
    if (!dashboard.value.project_id) throw new Error('Choose a project first')
    if (saving.value) throw new Error('A dashboard change is still saving')
    saving.value = true
    const projectId = dashboard.value.project_id
    const previous = dashboard.value.system_tiles
    dashboard.value = { ...dashboard.value, system_tiles: systemTiles }
    error.value = ''
    try {
      const result = await api.request<DashboardPayload>('/v1/widgets/dashboard', { method: 'PUT', headers: dashboard.value.revision ? { 'X-LMA-Layout-Revision': dashboard.value.revision } : {}, body: { project_id: projectId, widgets: dashboard.value.widgets, system_tiles: systemTiles, revision: dashboard.value.revision } })
      if (dashboard.value.project_id === projectId) dashboard.value = result
    } catch (reason) {
      if (dashboard.value.project_id === projectId) { dashboard.value = { ...dashboard.value, system_tiles: previous }; error.value = extractApiError(reason).message }
      throw reason
    } finally { saving.value = false }
  }
  async function pin(block: WidgetBlock, projectId: string) {
    await load(projectId)
    if (error.value) throw new Error(error.value)
    if (dashboard.value.project_id !== projectId) throw new Error('The active project changed. Choose a dashboard again.')
    const instance: WidgetBlock = { ...block, instance_id: crypto.randomUUID(), placement: 'dashboard', preferred_size: 'normal', snapshot: undefined }
    await save([...dashboard.value.widgets, { block: instance, size: 'normal' }])
  }
  return { dashboard, loading, saving, error, load, save, saveSystemTiles, pin }
}
