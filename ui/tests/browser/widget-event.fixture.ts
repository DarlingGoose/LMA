import { acquireWidgetSubscription, widgetSubscriptionCount, type WidgetEnvelope } from '../../app/utils/widgetSubscriptions'

class FakeEventSource {
  static opened: FakeEventSource[] = []
  listeners = new Map<string, (event: MessageEvent) => void>()
  closed = false
  constructor(readonly url: string) { FakeEventSource.opened.push(this) }
  addEventListener(name: string, callback: EventListenerOrEventListenerObject) { this.listeners.set(name, callback as (event: MessageEvent) => void) }
  close() { this.closed = true }
  emit(value: WidgetEnvelope) { this.listeners.get('snapshot')?.({ data: JSON.stringify(value) } as MessageEvent) }
}
Object.assign(window, { EventSource: FakeEventSource })
const seen: WidgetEnvelope[] = []
let deleted = 0
const request = async <T>(path: string, options?: { method?: string }): Promise<T> => {
  if (options?.method === 'POST') return { subscription_id: 'fixture', snapshot: { status: 'ready', sequence: 1, data: 'first' } } as T
  if (options?.method === 'DELETE') { deleted++; return {} as T }
  throw new Error(`unexpected request ${path}`)
}
const release = acquireWidgetSubscription('event-fixture', request, '/v1/widgets/owner/plugin/widget/sources/live/subscriptions', { revision: 1 }, 2, value => seen.push(value))
setTimeout(() => {
  const stream = FakeEventSource.opened[0]
  stream?.emit({ status: 'ready', sequence: 3, data: 'third' })
  stream?.emit({ status: 'ready', sequence: 2, data: 'stale' })
  release()
  setTimeout(() => {
    document.body.dataset.eventResult = stream?.url.endsWith('/v1/widgets/subscriptions/fixture/events') && stream.closed && seen.at(-1)?.data === 'third' && widgetSubscriptionCount() === 0 && deleted === 1 ? 'pass' : 'fail'
  }, 20)
}, 50)
