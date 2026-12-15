export type WidgetPlacement = 'chat' | 'canvas' | 'side_panel' | 'dashboard'
export interface WidgetLayout { canvas?: string; side_panel?: string; canvas_conversation?: string; side_conversation?: string }

const instanceId = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

export function widgetLayoutKey(projectId: string): string {
  return `lma-widget-layout:v1:${projectId}`
}

export function parseWidgetLayout(raw: string | null): WidgetLayout {
  if (!raw || raw.length > 512) return {}
  try {
    const value = JSON.parse(raw) as Record<string, unknown>
    if (!value || typeof value !== 'object' || Array.isArray(value)) return {}
    return {
      ...(typeof value.canvas === 'string' && instanceId.test(value.canvas) ? { canvas: value.canvas } : {}),
      ...(typeof value.side_panel === 'string' && instanceId.test(value.side_panel) ? { side_panel: value.side_panel } : {}),
      ...(typeof value.canvas_conversation === 'string' && instanceId.test(value.canvas_conversation) ? { canvas_conversation: value.canvas_conversation } : {}),
      ...(typeof value.side_conversation === 'string' && instanceId.test(value.side_conversation) ? { side_conversation: value.side_conversation } : {}),
    }
  } catch { return {} }
}
