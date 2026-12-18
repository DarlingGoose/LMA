export type WidgetPlacement = 'chat' | 'canvas' | 'side_panel' | 'dashboard'
export type WidgetLayoutEntry = { instance_id: string; conversation_id?: string; size?: 'compact' | 'normal' | 'wide'; height?: 0 | 1 | 2 }
export interface WidgetLayout { canvas?: string; side_panel?: string; canvas_widgets?: WidgetLayoutEntry[]; side_panels?: WidgetLayoutEntry[]; canvas_conversation?: string; side_conversation?: string }

export const MAX_PINNED_SIDE_WIDGETS = 8
export const MAX_CANVAS_WIDGETS = 8

const instanceId = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

export function widgetLayoutKey(projectId: string): string {
  return `lma-widget-layout:v2:${projectId}`
}
export function widgetLayoutDirtyKey(projectId: string): string { return `lma-widget-layout:v2:dirty:${projectId}` }
export function legacyWidgetLayoutKey(projectId: string): string { return `lma-widget-layout:v1:${projectId}` }

function parseEntries(value: unknown, limit: number): WidgetLayoutEntry[] {
  if (!Array.isArray(value)) return []
  const seen = new Set<string>()
  return value.slice(0, limit).flatMap((entry) => {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) return []
    const panel = entry as Record<string, unknown>
    if (typeof panel.instance_id !== 'string' || !instanceId.test(panel.instance_id) || seen.has(panel.instance_id)) return []
    seen.add(panel.instance_id)
    const size = panel.size === 'compact' || panel.size === 'normal' || panel.size === 'wide' ? panel.size : undefined
    const height = panel.height === 0 || panel.height === 1 || panel.height === 2 ? panel.height : undefined
    return [{ instance_id: panel.instance_id, ...(typeof panel.conversation_id === 'string' && instanceId.test(panel.conversation_id) ? { conversation_id: panel.conversation_id } : {}), ...(size ? { size } : {}), ...(height !== undefined ? { height } : {}) }]
  })
}

export function parseWidgetLayout(raw: string | null): WidgetLayout {
  if (!raw || raw.length > 8192) return {}
  try {
    const value = JSON.parse(raw) as Record<string, unknown>
    if (!value || typeof value !== 'object' || Array.isArray(value)) return {}
    const sidePanels = parseEntries(value.side_panels, MAX_PINNED_SIDE_WIDGETS)
    if (sidePanels.length === 0 && typeof value.side_panel === 'string' && instanceId.test(value.side_panel)) {
      sidePanels.push({ instance_id: value.side_panel, ...(typeof value.side_conversation === 'string' && instanceId.test(value.side_conversation) ? { conversation_id: value.side_conversation } : {}) })
    }
    const canvasWidgets = parseEntries(value.canvas_widgets, MAX_CANVAS_WIDGETS)
    if (canvasWidgets.length === 0 && typeof value.canvas === 'string' && instanceId.test(value.canvas)) {
      canvasWidgets.push({ instance_id: value.canvas, ...(typeof value.canvas_conversation === 'string' && instanceId.test(value.canvas_conversation) ? { conversation_id: value.canvas_conversation } : {}) })
    }
    return {
      ...(typeof value.canvas === 'string' && instanceId.test(value.canvas) ? { canvas: value.canvas } : {}),
      ...(typeof value.side_panel === 'string' && instanceId.test(value.side_panel) ? { side_panel: value.side_panel } : {}),
      ...(typeof value.canvas_conversation === 'string' && instanceId.test(value.canvas_conversation) ? { canvas_conversation: value.canvas_conversation } : {}),
      ...(typeof value.side_conversation === 'string' && instanceId.test(value.side_conversation) ? { side_conversation: value.side_conversation } : {}),
      ...(canvasWidgets.length ? { canvas_widgets: canvasWidgets } : {}),
      ...(sidePanels.length ? { side_panels: sidePanels } : {}),
    }
  } catch { return {} }
}
