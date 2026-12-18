import type { DashboardWidget } from './useWidgetDashboard'
import type { WidgetBlock } from '~/types/widgets'

export interface NamedDashboardSummary { id: string; name: string; project_id: string; widget_count: number; updated_at: string }
export interface NamedDashboard extends Omit<NamedDashboardSummary, 'widget_count'> { widgets: DashboardWidget[] }

export function useNamedWidgetDashboards() {
  const api = useApi()
  const { activeProjectId } = useWorkspaceContext()
  const items = useState<NamedDashboardSummary[]>('lma-named-widget-dashboards', () => [])
  const listProject = useState<string>('lma-named-widget-dashboards-project', () => '')
  async function list(projectId: string) {
    if (!projectId) { items.value = []; listProject.value = ''; return [] }
    if (listProject.value !== projectId) { items.value = []; listProject.value = projectId }
    const result = await api.request<{ dashboards: NamedDashboardSummary[] }>('/v1/widgets/dashboards', { query: { project_id: projectId } })
    if (projectId === activeProjectId.value) { items.value = result.dashboards; listProject.value = projectId }
    return result.dashboards
  }
  async function create(projectId: string, name: string) {
    const result = await api.request<NamedDashboard>('/v1/widgets/dashboards', { method: 'POST', body: { project_id: projectId, name } })
    await list(projectId)
    return result
  }
  async function get(projectId: string, id: string) {
    return api.request<NamedDashboard>('/v1/widgets/dashboards/' + encodeURIComponent(id), { query: { project_id: projectId } })
  }
  async function save(dashboard: NamedDashboard) {
    const result = await api.request<NamedDashboard>('/v1/widgets/dashboards/' + encodeURIComponent(dashboard.id), { method: 'PUT', query: { project_id: dashboard.project_id }, body: { project_id: dashboard.project_id, name: dashboard.name, widgets: dashboard.widgets, expected_updated_at: dashboard.updated_at } })
    await list(result.project_id)
    return result
  }
  async function remove(dashboard: NamedDashboard) {
    await api.request('/v1/widgets/dashboards/' + encodeURIComponent(dashboard.id), { method: 'DELETE', query: { project_id: dashboard.project_id }, body: { project_id: dashboard.project_id, confirm_name: dashboard.name } })
    await list(dashboard.project_id)
  }
  async function pin(block: WidgetBlock, projectId: string, destinationId: string) {
    const target = await get(projectId, destinationId)
    const copy: WidgetBlock = { ...block, instance_id: crypto.randomUUID(), placement: 'dashboard', preferred_size: 'normal', snapshot: undefined }
    await save({ ...target, widgets: [...target.widgets, { block: copy, size: 'normal' }] })
  }
  return { items, listProject, list, create, get, save, remove, pin }
}
