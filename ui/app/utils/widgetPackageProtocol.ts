export interface WidgetPackageMessage {
  protocol: 'lma-widget-v1'
  instance: string
  token: string
  kind: string
  id?: unknown
  method?: unknown
  args?: unknown
  version?: unknown
}

// A sandboxed srcdoc frame has an opaque origin. Checking the source window,
// instance ID, and ephemeral token prevents other frames from using its bridge.
export function verifyWidgetPackageMessage(event: Pick<MessageEvent, 'source' | 'origin' | 'data'>, frameWindow: Window | null, instance: string, token: string): WidgetPackageMessage | null {
  if (!frameWindow || event.source !== frameWindow || event.origin !== 'null') return null
  const data = event.data
  if (!data || typeof data !== 'object' || Array.isArray(data)) return null
  let size = 0
  try { size = JSON.stringify(data).length } catch { return null }
  if (size > 8192 || data.protocol !== 'lma-widget-v1' || data.instance !== instance || data.token !== token || typeof data.kind !== 'string') return null
  return data as WidgetPackageMessage
}
