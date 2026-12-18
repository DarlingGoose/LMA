import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { renderSafeMarkdown } from '../app/utils/markdown.ts'

describe('Markdown images', () => {
  it('embeds external HTTP(S) images without a referrer, including signed URLs', () => {
    const html = renderSafeMarkdown('![Book cover](https://images.example.test/cover?id=1&size=large "Cover")')
    assert.match(html, /<img src="https:\/\/images\.example\.test\/cover\?id=1&amp;size=large"/)
    assert.match(html, /alt="Book cover" title="Cover"/)
    assert.match(html, /referrerpolicy="no-referrer"/)
    assert.match(renderSafeMarkdown('![Photo](http://images.example.test/photo.png)'), /<img src="http:\/\/images\.example\.test\/photo\.png"/)
  })

  it('keeps local images on the authorized file resolver', () => {
    const html = renderSafeMarkdown('![Plot](plots/chart.png)', {
      resolveLocalImage: path => `/files/download?path=${encodeURIComponent(path)}`,
    })
    assert.match(html, /<img src="\/files\/download\?path=plots%2Fchart\.png"/)
  })

  it('does not embed unsafe image URLs or raw HTML', () => {
    for (const url of ['javascript:alert(1)', 'data:image/svg+xml;base64,AAAA', 'https://user:pass@example.test/p.png']) {
      const html = renderSafeMarkdown(`![Unsafe](${url})`)
      assert.doesNotMatch(html, /<img\b/)
    }
    assert.doesNotMatch(renderSafeMarkdown('<img src="https://example.test/p.png">'), /<img\b/)
  })
})
