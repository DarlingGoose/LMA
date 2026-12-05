import { extractLocalImagePath } from '~/utils/markdown'

export interface ExportableSlide {
  markdown: string
  notes?: string
}

interface ParsedSlideBlock {
  title: string
  subtitle: string
  bullets: Array<{ text: string; level: number }>
  codeBlocks: string[]
  imagePaths: string[]
}

function stripInlineMarkdown(text: string): string {
  return text
    .replace(/!\[([^\]]*)\]\([^)]+\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/\*\*([^*]+)\*\*/g, '$1')
    .replace(/__([^_]+)__/g, '$1')
    .replace(/\*([^*]+)\*/g, '$1')
    .replace(/_([^_]+)_/g, '$1')
    .replace(/~~([^~]+)~~/g, '$1')
    .trim()
}

function parseSlideMarkdown(md: string): ParsedSlideBlock {
  const lines = (md || '').replace(/\r\n/g, '\n').split('\n')
  let title = ''
  let subtitle = ''
  const bullets: Array<{ text: string; level: number }> = []
  const codeBlocks: string[] = []
  const imagePaths: string[] = []

  let inCode = false
  let codeBuf: string[] = []

  for (const rawLine of lines) {
    const trimmed = rawLine.trim()
    if (trimmed.startsWith('```')) {
      if (inCode) {
        codeBlocks.push(codeBuf.join('\n'))
        codeBuf = []
        inCode = false
      } else {
        inCode = true
        codeBuf = []
      }
      continue
    }
    if (inCode) {
      codeBuf.push(rawLine)
      continue
    }
    if (!trimmed) continue

    // Extract any local Markdown image references (`![alt](path.png)`).
    const imgRe = /!\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)/g
    let imgMatch: RegExpExecArray | null
    while ((imgMatch = imgRe.exec(trimmed)) !== null) {
      const localPath = extractLocalImagePath(imgMatch[1])
      if (localPath) imagePaths.push(localPath)
    }
    if (/^!\[[^\]]*\]\([^)]+\)$/.test(trimmed)) {
      continue
    }

    const h1 = trimmed.match(/^#\s+(.+)$/)
    if (h1 && !title) {
      title = stripInlineMarkdown(h1[1] ?? '')
      continue
    }
    const h2 = trimmed.match(/^#{2,3}\s+(.+)$/)
    if (h2) {
      if (!title) {
        title = stripInlineMarkdown(h2[1] ?? '')
      } else if (!subtitle && bullets.length === 0) {
        subtitle = stripInlineMarkdown(h2[1] ?? '')
      } else {
        bullets.push({ text: stripInlineMarkdown(h2[1] ?? ''), level: 0 })
      }
      continue
    }

    const bulletMatch = rawLine.match(/^(\s*)(?:[-*+]|\d+\.)\s+(.+)$/)
    if (bulletMatch) {
      const indent = (bulletMatch[1] ?? '').length
      const level = indent >= 2 ? 1 : 0
      const clean = stripInlineMarkdown(bulletMatch[2] ?? '')
      if (clean) bullets.push({ text: clean, level })
      continue
    }

    const quoteMatch = trimmed.match(/^>\s*(.+)$/)
    if (quoteMatch) {
      const clean = stripInlineMarkdown(quoteMatch[1] ?? '')
      if (clean) bullets.push({ text: clean, level: 0 })
      continue
    }

    const clean = stripInlineMarkdown(trimmed)
    if (clean) {
      if (!title) {
        title = clean
      } else if (!subtitle && bullets.length === 0) {
        subtitle = clean
      } else {
        bullets.push({ text: clean, level: 0 })
      }
    }
  }

  if (inCode && codeBuf.length > 0) {
    codeBlocks.push(codeBuf.join('\n'))
  }

  return { title, subtitle, bullets, codeBlocks, imagePaths }
}

async function fetchImageAsDataUri(url: string): Promise<string | null> {
  try {
    const resp = await fetch(url, { credentials: 'include' })
    if (!resp.ok) return null
    const blob = await resp.blob()
    return await new Promise<string | null>((resolve) => {
      const reader = new FileReader()
      reader.onloadend = () => resolve(typeof reader.result === 'string' ? reader.result : null)
      reader.onerror = () => resolve(null)
      reader.readAsDataURL(blob)
    })
  } catch {
    return null
  }
}

/**
 * Generates and downloads a real 16:9 PowerPoint (.pptx) file directly in the browser.
 * Lazy-imports `pptxgenjs` on demand so it does not bloat the initial chat bundle.
 */
export async function exportSlidesToPptx(
  slides: ExportableSlide[],
  deckTitle: string,
  filename: string,
  options?: { resolveLocalImage?: (relPath: string) => string | null },
): Promise<void> {
  const mod = await import('pptxgenjs')
  const PptxGenJS = mod.default ?? (mod as unknown as typeof mod.default)
  const pptx = new PptxGenJS()

  pptx.layout = 'LAYOUT_WIDE' // 13.333 x 7.5 in (16:9)
  pptx.title = deckTitle || 'Presentation'
  pptx.author = 'Local Model Anywhere'

  const BG_DARK = '0F172A'
  const BG_LIGHT = 'FFFFFF'
  const ACCENT = '2563EB'
  const TEXT_DARK = '0F172A'
  const TEXT_MUTED = '475569'
  const CODE_BG = 'F1F5F9'

  for (let idx = 0; idx < slides.length; idx++) {
    const rawSlide = slides[idx]!
    const parsed = parseSlideMarkdown(rawSlide.markdown)
    const slide = pptx.addSlide()
    const firstImageData = (parsed.imagePaths.length > 0 && options?.resolveLocalImage)
      ? await (async () => {
          const url = options.resolveLocalImage!(parsed.imagePaths[0]!)
          return url ? fetchImageAsDataUri(url) : null
        })()
      : null
    const hasImage = Boolean(firstImageData)
    const isTitleSlide = idx === 0 && parsed.bullets.length <= 2 && parsed.codeBlocks.length === 0 && !hasImage

    if (isTitleSlide) {
      slide.background = { color: BG_DARK }
      slide.addShape(pptx.ShapeType.rect, {
        x: 0.8,
        y: 2.0,
        w: 1.2,
        h: 0.08,
        fill: { color: '38BDF8' },
        line: { type: 'none' },
      })
      slide.addText(parsed.title || deckTitle || 'Presentation', {
        x: 0.8,
        y: 2.3,
        w: 11.7,
        h: 1.6,
        fontSize: 40,
        bold: true,
        color: 'F8FAFC',
        fontFace: 'Calibri',
        valign: 'top',
      })
      const subText = parsed.subtitle || parsed.bullets.map(b => b.text).join('\n')
      if (subText) {
        slide.addText(subText, {
          x: 0.8,
          y: 4.1,
          w: 11.2,
          h: 1.5,
          fontSize: 20,
          color: 'CBD5E1',
          fontFace: 'Calibri',
          valign: 'top',
        })
      }
    } else {
      slide.background = { color: BG_LIGHT }
      // Top accent bar
      slide.addShape(pptx.ShapeType.rect, {
        x: 0,
        y: 0,
        w: 13.333,
        h: 0.12,
        fill: { color: ACCENT },
        line: { type: 'none' },
      })

      let yCursor = 0.45
      if (parsed.title) {
        slide.addText(parsed.title, {
          x: 0.7,
          y: yCursor,
          w: 11.9,
          h: 0.85,
          fontSize: 28,
          bold: true,
          color: TEXT_DARK,
          fontFace: 'Calibri',
        })
        yCursor += 0.9
      }

      if (parsed.subtitle) {
        slide.addText(parsed.subtitle, {
          x: 0.7,
          y: yCursor,
          w: 11.9,
          h: 0.5,
          fontSize: 16,
          color: TEXT_MUTED,
          fontFace: 'Calibri',
        })
        yCursor += 0.55
      }

      const textWidth = hasImage ? 6.6 : 11.7
      if (parsed.bullets.length > 0) {
        const bulletHeight = parsed.codeBlocks.length > 0 ? 2.6 : Math.max(2.0, 6.7 - yCursor)
        slide.addText(
          parsed.bullets.map(b => ({
            text: b.text,
            options: {
              bullet: true,
              indentLevel: b.level,
              paraSpaceAfter: 8,
              fontSize: b.level > 0 ? 16 : 19,
              color: b.level > 0 ? TEXT_MUTED : TEXT_DARK,
              fontFace: 'Calibri',
            },
          })),
          {
            x: 0.8,
            y: yCursor,
            w: textWidth,
            h: bulletHeight,
            valign: 'top',
          },
        )
        yCursor += Math.min(bulletHeight, parsed.bullets.length * 0.52 + 0.3)
      }

      if (parsed.codeBlocks.length > 0) {
        const codeText = parsed.codeBlocks.join('\n\n')
        const codeH = Math.max(1.4, Math.min(3.2, 6.7 - yCursor))
        slide.addText(codeText, {
          x: 0.8,
          y: yCursor,
          w: textWidth,
          h: codeH,
          fontSize: 12,
          fontFace: 'Courier New',
          color: TEXT_DARK,
          fill: { color: CODE_BG },
          margin: 10,
          valign: 'top',
        })
      }

      if (firstImageData) {
        const imgX = (parsed.bullets.length > 0 || parsed.codeBlocks.length > 0) ? 7.7 : 2.1
        const imgW = (parsed.bullets.length > 0 || parsed.codeBlocks.length > 0) ? 4.9 : 9.1
        const imgY = parsed.title ? 1.55 : 0.7
        const imgH = 5.1
        slide.addImage({
          data: firstImageData,
          x: imgX,
          y: imgY,
          w: imgW,
          h: imgH,
          sizing: { type: 'contain', w: imgW, h: imgH },
        })
      }

      // Slide number footer
      slide.addText(`${idx + 1} / ${slides.length}`, {
        x: 11.6,
        y: 6.95,
        w: 1.2,
        h: 0.35,
        fontSize: 10,
        color: TEXT_MUTED,
        align: 'right',
        fontFace: 'Calibri',
      })
    }

    if (rawSlide.notes && rawSlide.notes.trim()) {
      slide.addNotes(rawSlide.notes.trim())
    }
  }

  const outName = filename.toLowerCase().endsWith('.pptx') ? filename : `${filename.replace(/\.md$/i, '')}.pptx`
  await pptx.writeFile({ fileName: outName })
}
