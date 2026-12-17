import { createApp, h, reactive } from 'vue'
import WidgetNode from '../../app/components/widgets/WidgetNode.vue'

const context = reactive({ sources: { sample: { name: 'First', count: 1, watch_url: 'https://lib.darlinggoose.com/video/example', unsafe_url: 'javascript:alert(1)' } }, params: {}, state: {}, now: 0 })
const node = {
  type: 'column', children: [
    { type: 'text', label: 'Name', value: '$sources.sample.name' },
    { type: 'statistic', label: 'Count', value: '$sources.sample.count', format: 'number' },
    { type: 'button', label: 'Refresh fixture', action_id: 'refresh' },
    { type: 'link', label: 'Open in Library', value: '$sources.sample.watch_url', icon: 'i-lucide-play' },
    { type: 'link', label: 'Unsafe link', value: '$sources.sample.unsafe_url' },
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
    const link = document.querySelector<HTMLAnchorElement>('a[href="https://lib.darlinggoose.com/video/example"]')
    document.body.dataset.result = button && text.includes('Updated') && text.includes('Count') && text.includes('2') && link?.target === '_blank' && !document.querySelector('a[href^="javascript:"]') && !document.querySelector('script:not([type="module"])') && !(window as any).fixtureUnsafe ? 'pass' : 'fail'
  }, 50)
}, 50)
