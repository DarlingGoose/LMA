import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { chartBars, formatWidgetValue, resolveWidgetPath, safeWidgetImageUrl, widgetColumns, widgetRows } from '../app/types/widgets.ts'
import { renderSafeMarkdown } from '../app/utils/markdown.ts'
import { acquireWidgetSubscription, widgetSubscriptionCount } from '../app/utils/widgetSubscriptions.ts'

describe('generic widget content', () => {
  it('resolves scoped bindings, formats values, and bounds collections', () => {
    const context = { sources: { gpu: { load: 0.42 } }, params: {}, state: {}, item: { name: 'Card' } }
    assert.equal(resolveWidgetPath('$sources.gpu.load', context), 0.42)
    assert.equal(resolveWidgetPath('$item.name', context), 'Card')
    assert.equal(resolveWidgetPath('$item.__proto__.toString', context), undefined)
    assert.equal(formatWidgetValue(undefined, 'number'), 'Unavailable')
    assert.equal(formatWidgetValue(0.42, 'percent'), '42%')
    const rows = widgetRows(Array.from({ length: 200 }, (_, i) => ({ label: `GPU ${i}`, value: i })))
    assert.equal(rows.length, 100)
    assert.deepEqual(widgetColumns(rows), ['label', 'value'])
    assert.equal(chartBars(rows).length, 32)
  })
  it('blocks unsafe image URLs and markup', () => {
    assert.equal(safeWidgetImageUrl('javascript:alert(1)', 'https://example.test'), null)
    assert.equal(safeWidgetImageUrl('//evil.test/images/p.png', 'https://example.test'), null)
    assert.equal(safeWidgetImageUrl('/images/p.png', 'https://example.test'), 'https://example.test/images/p.png')
    const html = renderSafeMarkdown('<script>alert(1)</script> [bad](javascript:alert(1))')
    assert.ok(!html.includes('<script>'))
    assert.ok(!html.includes('href="javascript:'))
  })
})

describe('shared widget subscriptions', () => {
  it('shares and releases a subscription, including a late server response', async () => {
    let posts = 0
    let deletes = 0
    let resolvePost!: (value: { subscription_id: string; snapshot: { status: string; data: number } }) => void
    const pending = new Promise<{ subscription_id: string; snapshot: { status: string; data: number } }>(resolve => { resolvePost = resolve })
    const request = async <T>(_path: string, options?: { method?: string }): Promise<T> => {
      if (options?.method === 'POST') { posts++; return await pending as T }
      if (options?.method === 'DELETE') { deletes++; return {} as T }
      return { snapshot: { status: 'ready', data: 1 } } as T
    }
    const a = acquireWidgetSubscription('same', request, '/subscribe', {}, 60, () => {})
    const b = acquireWidgetSubscription('same', request, '/subscribe', {}, 60, () => {})
    assert.equal(posts, 1)
    assert.equal(widgetSubscriptionCount(), 1)
    a(); assert.equal(widgetSubscriptionCount(), 1)
    b()
    resolvePost({ subscription_id: 'late', snapshot: { status: 'ready', data: 1 } })
    await new Promise(resolve => setTimeout(resolve, 0))
    assert.equal(widgetSubscriptionCount(), 0)
    assert.equal(deletes, 1)
  })
})
