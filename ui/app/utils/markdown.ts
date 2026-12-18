import { Marked, type Tokens } from 'marked'

const SAFE_PROTOCOLS = new Set(['http:', 'https:', 'mailto:'])
const LOCAL_IMAGE_EXT_RE = /\.(?:png|jpe?g|webp|gif)$/i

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

function sanitizeRemoteImageUrl(href: string | null | undefined): string | null {
  if (!href) return null
  try {
    const url = new URL(href.trim())
    if ((url.protocol !== 'https:' && url.protocol !== 'http:') || !url.hostname || url.username || url.password) {
      return null
    }
    return url.href
  } catch {
    return null
  }
}

/**
 * Extracts a safe relative file path for local sandboxed raster images.
 * Accepts `lma-file://path/to/img.png` or relative `path/to/img.png` (no `..`, no external URLs).
 */
export function extractLocalImagePath(href: string | null | undefined): string | null {
  if (!href) return null
  let raw = href.trim()
  if (!raw) return null
  if (raw.toLowerCase().startsWith('lma-file://')) {
    raw = raw.slice('lma-file://'.length)
  } else if (/^[a-z][a-z0-9+.-]*:/i.test(raw) || raw.startsWith('//') || raw.startsWith('/')) {
    return null
  }
  raw = raw.replace(/^\.\//, '').replace(/^\/+/, '')
  if (!raw || raw.includes('\\') || raw.split('/').some(seg => seg === '..' || seg === '.')) {
    return null
  }
  if (!LOCAL_IMAGE_EXT_RE.test(raw)) {
    return null
  }
  return raw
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

export interface RenderMarkdownOptions {
  streaming?: boolean
  resolveLocalImage?: (relPath: string) => string | null
}

function createSafeMarked(resolveLocalImage?: (relPath: string) => string | null): Marked {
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

      // Render local sandboxed images through the authenticated file resolver and
      // external HTTP(S) images directly in the browser without sending a referrer.
      image(token: Tokens.Image) {
        const alt = escapeHtml(token.text || 'image')
        const titleAttr = token.title ? ` title="${escapeHtml(token.title)}"` : ''
        if (resolveLocalImage) {
          const localPath = extractLocalImagePath(token.href)
          if (localPath) {
            const resolved = resolveLocalImage(localPath)
            if (resolved) {
              return `<img src="${escapeHtml(resolved)}" alt="${alt}"${titleAttr} loading="lazy" class="lma-local-image max-h-80 max-w-full rounded-lg border border-muted my-2 object-contain" />`
            }
          }
        }
        const remoteUrl = sanitizeRemoteImageUrl(token.href)
        if (remoteUrl) {
          return `<img src="${escapeHtml(remoteUrl)}" alt="${alt}"${titleAttr} loading="lazy" referrerpolicy="no-referrer" class="lma-local-image max-h-80 max-w-full rounded-lg border border-muted my-2 object-contain" />`
        }
        const safeUrl = sanitizeHref(token.href)
        if (!safeUrl) {
          return `[Image: ${alt}]`
        }
        return `<a href="${escapeHtml(safeUrl)}" target="_blank" rel="noopener noreferrer nofollow">[Image: ${alt}]</a>`
      },

      // Fenced code blocks with language label, Open in Canvas (for scripts/code), and accessible copy button.
      code(token: Tokens.Code) {
        const lang = (token.lang || 'text').trim().split(/\s+/)[0] || 'text'
        const lowerLang = lang.toLowerCase()
        const safeLang = escapeHtml(lang)
        const safeCode = escapeHtml(token.text)
        const encoded = encodeURIComponent(token.text)
        const canvasCodeLangs = new Set(['go', 'golang', 'python', 'py', 'javascript', 'js', 'typescript', 'ts', 'tsx', 'jsx', 'bash', 'sh', 'zsh', 'sql', 'yaml', 'yml', 'json', 'css', 'rust', 'rs', 'c', 'cpp', 'java', 'vue', 'dockerfile'])
        const canvasBtn = canvasCodeLangs.has(lowerLang)
          ? `<button type="button" class="lma-code-copy" data-open-canvas-code="${encoded}" data-open-canvas-lang="${safeLang}" aria-label="Open ${safeLang} code in Live Canvas">Canvas</button>`
          : ''
        return [
          '<div class="lma-code-block">',
          '<div class="lma-code-header">',
          `<span>${safeLang}</span>`,
          `<span class="inline-flex items-center gap-1.5">${canvasBtn}<button type="button" class="lma-code-copy" data-copy-code="${encoded}" aria-label="Copy ${safeLang} code block">Copy</button></span>`,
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

const defaultSafeMarked = createSafeMarked()

export function renderSafeMarkdown(source: string, options?: RenderMarkdownOptions): string {
  const input = normalizeStreamingMarkdown(source || '', Boolean(options?.streaming))
  const engine = options?.resolveLocalImage ? createSafeMarked(options.resolveLocalImage) : defaultSafeMarked
  const rendered = engine.parse(input)
  return typeof rendered === 'string' ? rendered : ''
}

export interface ParsedContentSegment {
  kind: 'markdown' | 'slides' | 'html' | 'xml' | 'mermaid' | 'chart' | 'doc'
  content: string
  lang?: string
}

/**
 * Returns true when an XML/SVG snippet has an <svg> root element (ignoring
 * leading <?xml ...?>, <!DOCTYPE ...>, and HTML/XML comments).
 */
export function isSvgMarkup(raw: string): boolean {
  const stripped = (raw || '')
    .replace(/^\s*(?:<\?[\s\S]*?\?>\s*|<!--[\s\S]*?-->\s*|<!DOCTYPE[\s\S]*?>\s*)*/i, '')
    .trimStart()
  return /^<svg[\s>]/i.test(stripped)
}

const SPECIAL_FENCE_LANGS = new Set(['slides', 'marp', 'presentation', 'mermaid', 'chart', 'chartjs', 'graph', 'markdown', 'md', 'html', 'htm', 'svg', 'xml'])

/**
 * Nesting-aware line-by-line parser that splits out special fenced blocks
 * (slides/marp/presentation, mermaid, markdown/md, html/htm/svg) without breaking
 * when those blocks contain nested code fences (e.g. ```text ASCII art or ```go inside slides).
 */
export function parseContentSegments(raw: string): ParsedContentSegment[] {
  const text = (raw || '').replace(/\r\n/g, '\n')
  if (!text) return [{ kind: 'markdown', content: '' }]

  const lines = text.split('\n')
  const out: ParsedContentSegment[] = []
  let mdBuf: string[] = []

  let activeKind: ParsedContentSegment['kind'] | null = null
  let activeLang = ''
  let activeFenceLen = 3
  let activeBuf: string[] = []
  let inNestedFence = false
  let nestedFenceLen = 3

  const flushMarkdown = () => {
    const joined = mdBuf.join('\n')
    if (joined.trim()) {
      out.push({ kind: 'markdown', content: joined })
    }
    mdBuf = []
  }

  const flushActive = () => {
    if (!activeKind) return
    const body = activeBuf.join('\n').trim()
    if (body) {
      if (activeKind === 'xml' && isSvgMarkup(body)) {
        out.push({ kind: 'html', content: body, lang: 'svg' })
      } else {
        out.push({ kind: activeKind, content: body, lang: activeLang })
      }
    }
    activeKind = null
    activeLang = ''
    activeBuf = []
    inNestedFence = false
  }

  for (const line of lines) {
    const fenceMatch = line.match(/^ {0,3}(`{3,})\s*([a-zA-Z0-9_-]*)\s*$/)

    if (!activeKind) {
      if (fenceMatch) {
        const ticks = fenceMatch[1]!.length
        const lang = (fenceMatch[2] || '').toLowerCase()
        if (SPECIAL_FENCE_LANGS.has(lang)) {
          flushMarkdown()
          activeLang = lang
          activeFenceLen = ticks
          activeBuf = []
          inNestedFence = false
          if (lang === 'slides' || lang === 'marp' || lang === 'presentation') {
            activeKind = 'slides'
          } else if (lang === 'mermaid') {
            activeKind = 'mermaid'
          } else if (lang === 'chart' || lang === 'chartjs' || lang === 'graph') {
            activeKind = 'chart'
          } else if (lang === 'markdown' || lang === 'md') {
            activeKind = 'doc'
          } else if (lang === 'xml') {
            activeKind = 'xml'
          } else {
            activeKind = 'html'
          }
          continue
        }
      }
      mdBuf.push(line)
      continue
    }

    // Inside a special outer block:
    const canNestFences = activeKind === 'slides' || activeKind === 'doc'
    if (fenceMatch) {
      const ticks = fenceMatch[1]!.length
      const innerLang = (fenceMatch[2] || '').trim()

      if (canNestFences) {
        if (!inNestedFence && innerLang !== '') {
          // Opening a nested fenced code block (e.g. ```text, ```go, ```mermaid) inside slides/doc.
          inNestedFence = true
          nestedFenceLen = ticks
          activeBuf.push(line)
          continue
        }
        if (inNestedFence && innerLang === '' && ticks >= nestedFenceLen && ticks <= activeFenceLen) {
          // Closing the nested fenced code block.
          inNestedFence = false
          activeBuf.push(line)
          continue
        }
      }

      if (!inNestedFence && innerLang === '' && ticks >= activeFenceLen) {
        // Closing the outer special fence.
        flushActive()
        continue
      }
    }

    activeBuf.push(line)
  }

  if (activeKind) {
    // Still open (e.g. while streaming or missing final closing fence)
    flushActive()
  }
  if (mdBuf.length > 0) {
    const rest = mdBuf.join('\n')
    if (rest.trim() || out.length === 0) {
      out.push({ kind: 'markdown', content: rest })
    }
  }
  return out
}
