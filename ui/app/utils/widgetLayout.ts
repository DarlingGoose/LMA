export type WidgetPlacement = 'chat' | 'canvas' | 'side_panel' | 'dashboard'
export interface WidgetLayout { canvas?: string; side_panel?: string; side_panels?: Array<{ instance_id: string; conversation_id?: string }>; canvas_conversation?: string; side_conversation?: string }

export const MAX_PINNED_SIDE_WIDGETS = 8

const instanceId = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

export function widgetLayoutKey(projectId: string): string {
  return `lma-widget-layout:v1:${projectId}`
}

export function parseWidgetLayout(raw: string | null): WidgetLayout {
  if (!raw || raw.length > 2048) return {}
  try {
    const value = JSON.parse(raw) as Record<string, unknown>
    if (!value || typeof value !== 'object' || Array.isArray(value)) return {}
    const sidePanels = Array.isArray(value.side_panels)
      ? value.side_panels.slice(0, MAX_PINNED_SIDE_WIDGETS).flatMap((entry) => {
          if (!entry || typeof entry !== 'object' || Array.isArray(entry)) return []
          const panel = entry as Record<string, unknown>
          if (typeof panel.instance_id !== 'string' || !instanceId.test(panel.instance_id)) return []
          return [{ instance_id: panel.instance_id, ...(typeof panel.conversation_id === 'string' && instanceId.test(panel.conversation_id) ? { conversation_id: panel.conversation_id } : {}) }]
        })
      : []
    if (sidePanels.length === 0 && typeof value.side_panel === 'string' && instanceId.test(value.side_panel)) {
      sidePanels.push({ instance_id: value.side_panel, ...(typeof value.side_conversation === 'string' && instanceId.test(value.side_conversation) ? { conversation_id: value.side_conversation } : {}) })
    }
    return {
      ...(typeof value.canvas === 'string' && instanceId.test(value.canvas) ? { canvas: value.canvas } : {}),
      ...(typeof value.side_panel === 'string' && instanceId.test(value.side_panel) ? { side_panel: value.side_panel } : {}),
      ...(typeof value.canvas_conversation === 'string' && instanceId.test(value.canvas_conversation) ? { canvas_conversation: value.canvas_conversation } : {}),
      ...(typeof value.side_conversation === 'string' && instanceId.test(value.side_conversation) ? { side_conversation: value.side_conversation } : {}),
      ...(sidePanels.length ? { side_panels: sidePanels.filter((panel, index) => sidePanels.findIndex(item => item.instance_id === panel.instance_id) === index) } : {}),
    }
  } catch { return {} }
}
