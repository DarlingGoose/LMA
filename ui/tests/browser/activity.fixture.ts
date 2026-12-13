import { createApp, computed, h, nextTick, onUnmounted, reactive, ref, watch } from 'vue'
import ActivityTimeline from '../../app/components/ActivityTimeline.vue'
import { activityRows } from '../../app/utils/activity'

Object.assign(globalThis, {
  computed, onUnmounted, ref, watch,
  useApi: () => ({ request: async () => ({ content: 'authorized stored result' }) }),
  extractApiError: (error: unknown) => ({ message: String(error) }),
})

const base = { version: 1, turn_id: 'fixture-turn', timestamp: '2026-12-13T00:00:00Z', source: 'tool', kind: 'tool', parent_id: 'fixture-turn' }
const events = []
for (let i = 0; i < 12; i++) {
  events.push({ ...base, event_id: `start-${i}`, activity_seq: i * 2 + 1, operation_id: `call-${i}`, state: 'running', payload: { server_id: 'fixture', tool_name: 'read', connector_id: 'connector' } })
  events.push({ ...base, event_id: `finish-${i}`, activity_seq: i * 2 + 2, operation_id: `call-${i}`, state: i < 10 ? 'succeeded' : 'rejected', payload: { server_id: 'fixture', tool_name: 'read', connector_id: 'connector', duration_ms: 100 + i, artifact_id: i === 0 ? 'artifact-one' : '' } })
}
const app = createApp({
  components: { ActivityTimeline },
  setup() {
    const rows = reactive(activityRows(events as any))
    return { rows }
  },
  render() { return h(ActivityTimeline, { events: this.rows, conversationId: 'conversation-one', projectId: 'project-one' }) },
})
app.component('UIcon', { props: ['name'], render: () => h('span', { 'aria-hidden': 'true' }) })
app.mount('#app')

const result = document.querySelector('#result')!
try {
  if ((document.querySelector('#app') as HTMLElement).clientWidth > 400) throw new Error('fixture container not narrow')
  const details = [...document.querySelectorAll('button')].find(node => node.textContent?.includes('Details')) as HTMLButtonElement
  if (!details) throw new Error('compact details button missing')
  details.click()
  await nextTick()
  const group = [...document.querySelectorAll('button')].find(node => node.textContent?.includes('12 calls') && node.textContent?.includes('10 done') && node.textContent?.includes('2 rejected')) as HTMLButtonElement
  if (!group) throw new Error('group counts missing')
  group.click()
  await nextTick()
  if (!document.body.textContent?.includes('call-10') || !document.body.textContent?.includes('call-11')) throw new Error('rejected calls missing')
  const load = [...document.querySelectorAll('button')].find(node => node.textContent?.includes('Load stored output')) as HTMLButtonElement
  if (!load) throw new Error('artifact control missing')
  load.click()
  await new Promise(resolve => setTimeout(resolve, 0))
  await nextTick()
  if (!document.body.textContent?.includes('authorized stored result')) throw new Error('lazy output missing')
  const root = document.querySelector('#app') as HTMLElement
  if (root.scrollWidth > root.clientWidth) throw new Error('horizontal overflow on narrow container')
  result.setAttribute('data-result', 'pass')
} catch (error) {
  result.setAttribute('data-result', 'fail')
  result.textContent = String(error)
}
