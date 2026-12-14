import { createApp, h, reactive } from 'vue'
import WidgetNode from '../../app/components/widgets/WidgetNode.vue'
import { safeWidgetLink, safeWidgetRoute } from '../../app/types/widgets'

const calls: string[] = []
const context = reactive({ sources: {}, params: {}, state: {}, item: { id: 'first' }, resourceLoader: async (id: string, itemId?: string) => {
  calls.push(`${id}:${itemId}`)
  const bytes = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0, 0, 0, 0, 0])
  return { url: URL.createObjectURL(new Blob([bytes], { type: 'image/png' })), mime: 'image/png' }
} })
const node = { type: 'column', children: [
  { type: 'image', label: 'Cover', resource_id: 'cover', value: '$item.id' },
  { type: 'file', label: 'Download cover', resource_id: 'cover', value: '$item.id' },
] }
createApp({ render: () => h(WidgetNode, { node, context }) }).mount('#app')
setTimeout(() => {
  const first = document.querySelector<HTMLImageElement>('img')?.src || ''
  context.item.id = 'second'
  setTimeout(() => {
    const image = document.querySelector<HTMLImageElement>('img')
    const link = document.querySelector<HTMLAnchorElement>('a[download]')
    const safeTargets = safeWidgetRoute('/dashboard?tab=widgets') === '/dashboard?tab=widgets'
      && safeWidgetRoute('//evil.example') === null
      && safeWidgetRoute('/%2e%2e/private') === null
      && safeWidgetLink('https://example.com/watch') !== null
      && safeWidgetLink('https://localhost/watch') === null
      && safeWidgetLink('javascript:alert(1)') === null
    document.body.dataset.resourceResult = first.startsWith('blob:') && image?.src.startsWith('blob:') && image.src !== first && image.alt === 'Cover' && link?.href.startsWith('blob:') && calls.includes('cover:first') && calls.includes('cover:second') && safeTargets ? 'pass' : 'fail'
  }, 100)
}, 100)
