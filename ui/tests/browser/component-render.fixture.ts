import { createApp, h, nextTick } from 'vue'
import WidgetNode from '../../app/components/widgets/WidgetNode.vue'

const node = { type: 'card', children: [
  { type: 'text', text: '<script>window.componentHostile = true</script> Reusable title' },
  { type: 'column', children: [{ type: 'text', text: 'Slot content' }] },
  { type: 'button', label: 'Open', action_id: 'open' },
] }
createApp({ render: () => h(WidgetNode, { node, context: { sources: {}, params: {}, state: {} }, onAction: (id: string) => { document.body.dataset.componentAction = id } }) }).mount('#app')
void nextTick(() => {
  const button = document.querySelector<HTMLButtonElement>('button')
  button?.click()
  const text = document.querySelector('#app')?.textContent ?? ''
  document.body.dataset.componentRender = button?.getAttribute('type') === 'button' && text.includes('Slot content') && text.includes('<script>') && !document.querySelector('script:not([type="module"])') && !(window as any).componentHostile && document.body.dataset.componentAction === 'open' ? 'pass' : 'fail'
})
