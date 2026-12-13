import { cloneVNode, createApp, computed, defineComponent, h, nextTick, onUnmounted, reactive, ref, Teleport, watch } from 'vue'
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
const TestPopover = defineComponent({
  props: { open: Boolean, content: Object },
  emits: ['update:open'],
  setup(props, { emit, slots }) {
    return () => {
      const trigger = slots.default?.()[0]
      return [
        trigger && cloneVNode(trigger, { onClick: () => { if (!trigger.props?.disabled) emit('update:open', !props.open) } }),
        props.open ? h(Teleport, { to: 'body' }, h('div', { 'data-test-popover': '', 'data-side': (props.content as { side?: string } | undefined)?.side }, slots.content?.())) : null,
      ]
    }
  },
})
const app = createApp({
  components: { ActivityTimeline },
  setup() {
    const rows = reactive(activityRows(events as any))
    return { rows }
  },
  render() { return h(ActivityTimeline, { events: this.rows, conversationId: 'conversation-one', projectId: 'project-one' }) },
})
app.component('UIcon', { props: ['name'], render: () => h('span', { 'aria-hidden': 'true' }) })
app.component('UPopover', TestPopover)
app.mount('#app')
const idleApp = createApp({ render: () => h(ActivityTimeline, { events: [], streaming: true, compact: true }) })
idleApp.component('UIcon', { props: ['name'], render: () => h('span', { 'aria-hidden': 'true' }) })
idleApp.component('UPopover', TestPopover)
idleApp.mount('#idle')

const result = document.querySelector('#result')!
try {
  if ((document.querySelector('#app') as HTMLElement).clientWidth > 400) throw new Error('fixture container not narrow')
  const idlePanel = document.querySelector('#idle [aria-label="Turn activity"]') as HTMLElement | null
  if (!idlePanel?.textContent?.includes('Working') || idlePanel.childElementCount !== 1) throw new Error('idle status is not one compact line')
  const details = document.querySelector('#app button[aria-label$="Show activity details"]') as HTMLButtonElement | null
  if (!details) throw new Error('activity pill missing')
  const heightBefore = (document.querySelector('#app') as HTMLElement).getBoundingClientRect().height
  details.click()
  await nextTick()
  const heightAfter = (document.querySelector('#app') as HTMLElement).getBoundingClientRect().height
  if (heightBefore !== heightAfter || document.querySelector('#app [data-test-popover]')) throw new Error('activity popover changed chat height')
  if (!document.querySelector('body > [data-test-popover][data-side="top"]')) throw new Error('activity popover did not float above chat')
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
