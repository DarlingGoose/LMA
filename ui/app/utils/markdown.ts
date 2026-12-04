import { Marked, type Tokens } from 'marked'

const SAFE_PROTOCOLS = new Set(['http:', 'https:', 'mailto:'])

export function escapeHtml(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

export function sanitizeHref(href: string | null | undefined): string | null {
  if (!href) return null
  const trimmed = href.trim()
  if (!trimmed) return null
  if (trimmed.startsWith('#') || trimmed.startsWith('/')) {
    return trimmed
  }
  try {
    const parsed = new URL(trimmed)
    if (SAFE_PROTOCOLS.has(parsed.protocol)) {
      return parsed.href
    }
    return null
  } catch {
    return null
  }
}

/**
 * Normalizes incomplete streaming Markdown (such as an unclosed fenced code block)
 * so incremental streaming renders cleanly and matches the final persisted render.
 */
export function normalizeStreamingMarkdown(source: string, isStreaming: boolean): string {
  if (!isStreaming) return source
  const fenceMatches = source.match(/^```/gm)
  if (fenceMatches && fenceMatches.length % 2 === 1) {
    return `${source}\n\`\`\``
  }
  return source
}

function createSafeMarked(): Marked {
  const instance = new Marked({
    gfm: true,
    breaks: true,
  })

  instance.use({
    renderer: {
      // Never render raw HTML from user or model output; escape it as plain text.
      html(token: Tokens.HTML | Tokens.Tag) {
        return escapeHtml(token.raw ?? token.text ?? '')
      },

      // Only allow safe protocols on links and always enforce rel="noopener noreferrer".
      link(token: Tokens.Link) {
        const text = this.parser.parseInline(token.tokens)
        const safeUrl = sanitizeHref(token.href)
        if (!safeUrl) {
          return `<span class="underline decoration-dotted" title="Blocked unsafe URL">${text}</span>`
        }
        const titleAttr = token.title ? ` title="${escapeHtml(token.title)}"` : ''
        return `<a href="${escapeHtml(safeUrl)}" target="_blank" rel="noopener noreferrer nofollow"${titleAttr}>${text}</a>`
      },

      // Do not load arbitrary remote/model-injected images directly; render as safe text/link.
      image(token: Tokens.Image) {
        const alt = escapeHtml(token.text || 'image')
        const safeUrl = sanitizeHref(token.href)
        if (!safeUrl) {
          return `[Image: ${alt}]`
        }
        return `<a href="${escapeHtml(safeUrl)}" target="_blank" rel="noopener noreferrer nofollow">[Image: ${alt}]</a>`
      },

      // Fenced code blocks with language label and accessible copy button.
      code(token: Tokens.Code) {
        const lang = (token.lang || 'text').trim().split(/\s+/)[0] || 'text'
        const safeLang = escapeHtml(lang)
        const safeCode = escapeHtml(token.text)
        const encoded = encodeURIComponent(token.text)
        return [
          '<div class="lma-code-block">',
          '<div class="lma-code-header">',
          `<span>${safeLang}</span>`,
          `<button type="button" class="lma-code-copy" data-copy-code="${encoded}" aria-label="Copy ${safeLang} code block">Copy</button>`,
          '</div>',
          `<pre><code class="language-${safeLang}">${safeCode}</code></pre>`,
          '</div>',
        ].join('')
      },

      codespan(token: Tokens.Codespan) {
        return `<code>${escapeHtml(token.text)}</code>`
      },
    },
  })

  return instance
}

const safeMarked = createSafeMarked()

export function renderSafeMarkdown(source: string, options?: { streaming?: boolean }): string {
  const input = normalizeStreamingMarkdown(source || '', Boolean(options?.streaming))
  const rendered = safeMarked.parse(input)
  return typeof rendered === 'string' ? rendered : ''
}
