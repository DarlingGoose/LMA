import { createApp, h } from 'vue'
import WidgetHost from '../../app/components/widgets/WidgetHost.vue'
import WidgetNode from '../../app/components/widgets/WidgetNode.vue'

const calls: string[] = []
const aborted: string[] = []
const observedStates: Array<{ query?: string; region?: string }> = []
let pageCalls = 0
Object.assign(globalThis, {
  useRuntimeConfig: () => ({ public: { apiBase: '' } }),
  $fetch: (_path: string, options: { body?: { state?: { query?: string; region?: string } }; signal?: AbortSignal }) => new Promise((resolve, reject) => {
    if (_path.includes('/artifacts/')) { pageCalls++; resolve({ content: '{"items":[{"id":"item-0000"}]}', next_offset: 32, has_more: true }); return }
    if (!_path.endsWith('/snapshot')) { reject(new Error('Unexpected non-snapshot request')); return }
    const query = options.body?.state?.query ?? ''
    calls.push(query)
    observedStates.push({ ...options.body?.state })
    const timer = setTimeout(() => resolve({ status: query ? 'ready' : 'empty', data: query ? { query } : null, timestamp: new Date().toISOString(), artifact: query === 'ab' ? { id: '00000000-0000-4000-8000-000000000001', total_bytes: 64000, expires_at: new Date(Date.now() + 3600000).toISOString() } : undefined }), query === 'a' ? 850 : 20)
    options.signal?.addEventListener('abort', () => {
      aborted.push(query)
      // Simulate a transport that still resolves after cancellation.
      if (query !== 'a') { clearTimeout(timer); reject(new DOMException('Aborted', 'AbortError')) }
    }, { once: true })
  }),
  IntersectionObserver: class {
    callback: IntersectionObserverCallback
    constructor(callback: IntersectionObserverCallback) { this.callback = callback }
    observe(target: Element) { this.callback([{ isIntersecting: true, target } as IntersectionObserverEntry], this as unknown as IntersectionObserver) }
    disconnect() {}
  },
})

const definition = {
  id: 'search', name: 'Search', revision: 1,
  state: { query: { type: 'string', max_length: 80 }, region: { type: 'string', max_length: 8 } },
  sources: [{ id: 'results', tool: 'search', refresh: 'manual', when: '$state.query', debounce_ms: 300, arguments: { query: '$state.query', region: '$state.region' } }],
  root: { type: 'column', children: [{ type: 'input', id: 'query', label: 'Search' }, { type: 'input', id: 'region', label: 'Region' }, { type: 'text', value: '$sources.results.query' }] },
}
createApp({ render: () => h(WidgetHost, { connectorId: 'fixture', pluginId: 'fixture', definition }) })
  .component('WidgetsWidgetNode', WidgetNode).mount('#app')
const saved = document.createElement('div')
saved.id = 'saved'
document.body.append(saved)
createApp({ render: () => h(WidgetHost, { connectorId: 'fixture', pluginId: 'fixture', definition, mode: 'snapshot', snapshot: { results: { data: { query: 'saved' }, timestamp: new Date().toISOString() } } }) })
  .component('WidgetsWidgetNode', WidgetNode).mount(saved)

setTimeout(() => {
  const input = document.querySelector<HTMLInputElement>('input')!
  input.value = 'a'
  input.dispatchEvent(new Event('input', { bubbles: true }))
  setTimeout(() => {
    input.value = 'ab'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    const region = document.querySelectorAll<HTMLInputElement>('#app input')[1]!
    region.value = 'jp'
    region.dispatchEvent(new Event('input', { bubbles: true }))
    setTimeout(() => {
      const inspect = [...document.querySelectorAll<HTMLButtonElement>('#app button')].find(button => button.textContent?.includes('Inspect stored result'))
      inspect?.click()
      setTimeout(() => {
        const text = document.querySelector('#app')?.textContent ?? ''
        document.body.dataset.reactiveResult = text.includes('ab') && text.includes('item-0000') && !text.includes('Unavailable') && calls.join(',') === ',a,ab' && observedStates.at(-1)?.region === 'jp' && aborted.includes('a') && pageCalls === 1 && saved.textContent?.includes('saved') ? 'pass' : 'fail'
      }, 420)
    }, 750)
  }, 360)
}, 70)
