import type { ConnectorSummary } from '../types/api'
import type { WidgetBlock, WidgetDefinition } from '../types/widgets'

export function resolvePlacedWidget(connectors: ConnectorSummary[], block: WidgetBlock): WidgetDefinition | null {
  const connector = connectors.find(item => item.id === block.connector_id && !item.shared)
  if (!connector?.connected || !connector.healthy) return null
  if (!connector.capabilities?.plugins?.installed?.some(item => item.id === block.plugin_id && item.enabled)) return null
  return connector.capabilities.plugins.widgets?.find(item => item.plugin_id === block.plugin_id && item.definition.id === block.widget_id && item.definition.revision === block.revision)?.definition ?? null
}
