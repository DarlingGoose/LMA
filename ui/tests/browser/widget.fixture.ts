import { createApp, h, reactive } from 'vue'
import WidgetNode from '../../app/components/widgets/WidgetNode.vue'

const context = reactive({ sources: { sample: { name: 'First', count: 1 } }, params: {}, state: {}, now: 0 })
const node = {
  type: 'column', children: [
    { type: 'text', label: 'Name', value: '$sources.sample.name' },
    { type: 'statistic', label: 'Count', value: '$sources.sample.count', format: 'number' },
    { type: 'button', label: 'Refresh fixture', action_id: 'refresh' },
    { type: 'markdown', text: '<script>window.fixtureUnsafe = true</script> Safe text' },
  ],
}
createApp({ render: () => h(WidgetNode, { node, context, onAction: (id: string) => {
  if (id === 'refresh') { context.sources.sample.name = 'Updated'; context.sources.sample.count = 2 }
} }) }).mount('#app')
setTimeout(() => {
  const button = document.querySelector<HTMLButtonElement>('button')
  button?.click()
  setTimeout(() => {
    const text = document.querySelector('#app')?.textContent ?? ''
    document.body.dataset.result = button && text.includes('Updated') && text.includes('Count') && text.includes('2') && !document.querySelector('script:not([type="module"])') && !(window as any).fixtureUnsafe ? 'pass' : 'fail'
  }, 50)
}, 50)
