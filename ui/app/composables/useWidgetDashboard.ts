import type { WidgetBlock } from '~/types/widgets'

export interface DashboardWidget { block: WidgetBlock; size: 'compact' | 'normal' | 'wide' }
interface DashboardPayload { project_id: string; widgets: DashboardWidget[] }
export function useWidgetDashboard() {
  const api = useApi()
  const dashboard = useState<DashboardPayload>('lma-widget-dashboard', () => ({ project_id: '', widgets: [] }))
  const loading = useState<boolean>('lma-widget-dashboard-loading', () => false)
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
    const projectId = dashboard.value.project_id
    const previous = dashboard.value.widgets
    dashboard.value = { ...dashboard.value, widgets }
    error.value = ''
    try {
      const result = await api.request<DashboardPayload>('/v1/widgets/dashboard', { method: 'PUT', body: { project_id: projectId, widgets } })
      if (dashboard.value.project_id === projectId) dashboard.value = result
    } catch (reason) {
      if (dashboard.value.project_id === projectId) { dashboard.value = { ...dashboard.value, widgets: previous }; error.value = extractApiError(reason).message }
      throw reason
    }
  }
  async function pin(block: WidgetBlock, projectId: string) {
    await load(projectId)
    if (error.value) throw new Error(error.value)
    if (dashboard.value.project_id !== projectId) throw new Error('The active project changed. Choose a dashboard again.')
    const instance: WidgetBlock = { ...block, instance_id: crypto.randomUUID(), placement: 'dashboard', preferred_size: 'normal', snapshot: undefined }
    await save([...dashboard.value.widgets, { block: instance, size: 'normal' }])
  }
  return { dashboard, loading, error, load, save, pin }
}
