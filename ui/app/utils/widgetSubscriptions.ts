export interface WidgetEnvelope { status: string; data?: unknown; timestamp?: string; error?: string }
export interface WidgetSubscriptionValue { status: string; data?: unknown; timestamp?: string; error?: string }
export type WidgetRequest = <T>(path: string, options?: { method?: 'GET' | 'POST' | 'DELETE'; body?: Record<string, unknown> }) => Promise<T>
interface Entry {
  listeners: Set<(value: WidgetSubscriptionValue) => void>
  value: WidgetSubscriptionValue
  id?: string
  timer?: ReturnType<typeof setTimeout>
  running: boolean
  closed: boolean
  failures: number
  request: WidgetRequest
  path: string
  body: Record<string, unknown>
  interval: number
}
const entries = new Map<string, Entry>()
const maxConcurrentRequests = 6
let activeRequests = 0
const pending = new Set<Entry>()
function statusCode(error: unknown): number | undefined {
  const e = error as { statusCode?: number; status?: number; response?: { status?: number } } | null
  return e?.statusCode ?? e?.status ?? e?.response?.status
}
function publish(entry: Entry, envelope: WidgetEnvelope) {
  if (envelope.status === 'denied') envelope = { ...envelope, status: 'permission_denied', data: null }
  entry.value = { ...entry.value, ...envelope, data: envelope.data === undefined ? entry.value.data : envelope.data }
  for (const listener of entry.listeners) listener(entry.value)
}
function schedule(entry: Entry, delay: number) {
  if (entry.closed) return
  entry.timer = setTimeout(() => { void tick(entry) }, delay)
}
async function tick(entry: Entry) {
  if (entry.closed || entry.running) return
  if (activeRequests >= maxConcurrentRequests) { pending.add(entry); return }
  pending.delete(entry)
  activeRequests++
  entry.running = true
  try {
    if (!entry.id) {
      const reply = await entry.request<{ subscription_id: string; snapshot: WidgetEnvelope }>(entry.path, { method: 'POST', body: entry.body })
      if (entry.closed) {
        void entry.request(`/v1/widgets/subscriptions/${encodeURIComponent(reply.subscription_id)}`, { method: 'DELETE' }).catch(() => {})
        return
      }
      entry.id = reply.subscription_id
      publish(entry, reply.snapshot)
    } else {
      const reply = await entry.request<{ snapshot: WidgetEnvelope }>(`/v1/widgets/subscriptions/${encodeURIComponent(entry.id)}`)
      if (entry.closed) return
      publish(entry, reply.snapshot)
    }
    entry.failures = 0
  } catch (error) {
    if (entry.closed) return
    const code = statusCode(error)
    if (code === 401 || code === 403) {
      publish(entry, { status: 'permission_denied', data: null, error: 'Permission denied' })
      return
    }
    if (entry.id && code === 404) entry.id = undefined
    entry.failures++
    publish(entry, { status: entry.value.data === undefined ? 'offline' : 'stale', error: error instanceof Error ? error.message : 'Connection lost' })
  } finally {
    entry.running = false
    activeRequests--
    const next = pending.values().next().value
    if (next) { pending.delete(next); void tick(next) }
    if (!entry.closed && entry.value.status !== 'permission_denied') schedule(entry, Math.min(30000, entry.interval * 1000 * 2 ** Math.min(entry.failures, 4)))
  }
}
export function acquireWidgetSubscription(key: string, request: WidgetRequest, path: string, body: Record<string, unknown>, interval: number, listener: (value: WidgetSubscriptionValue) => void): () => void {
  let entry = entries.get(key)
  if (!entry) {
    entry = { listeners: new Set(), value: { status: 'loading' }, running: false, closed: false, failures: 0, request, path, body, interval: Math.max(1, interval) }
    entries.set(key, entry)
    void tick(entry)
  }
  entry.listeners.add(listener)
  listener(entry.value)
  return () => {
    entry!.listeners.delete(listener)
    if (entry!.listeners.size) return
    entry!.closed = true
    pending.delete(entry!)
    if (entry!.timer) clearTimeout(entry!.timer)
    entries.delete(key)
    if (entry!.id) void entry!.request(`/v1/widgets/subscriptions/${encodeURIComponent(entry!.id)}`, { method: 'DELETE' }).catch(() => {})
  }
}
export function widgetSubscriptionCount(): number { return entries.size }
