<script setup lang="ts">
import { renderSafeMarkdown } from '~/utils/markdown'

const props = withDefaults(defineProps<{
  content: string
  streaming?: boolean
}>(), {
  streaming: false,
})

interface ContentSegment {
  kind: 'markdown' | 'slides' | 'artifact'
  content: string
  lang?: 'html' | 'svg'
}

// Split out ```slides / ```marp / ```presentation and ```html / ```svg fenced blocks
// so slides render in SlideDeckViewer and HTML/SVG blocks get an opt-in sandboxed UI preview.
const segments = computed<ContentSegment[]>(() => {
  const raw = props.content || ''
  const fenceRe = /```(slides|marp|presentation|html|htm|svg)\s*\n([\s\S]*?)```/gi
  const out: ContentSegment[] = []
  let lastIndex = 0
  let match: RegExpExecArray | null

  while ((match = fenceRe.exec(raw)) !== null) {
    if (match.index > lastIndex) {
      const before = raw.slice(lastIndex, match.index).trim()
      if (before) out.push({ kind: 'markdown', content: before })
    }
    const tag = (match[1] ?? '').toLowerCase()
    const body = (match[2] ?? '').trim()
    if (body) {
      if (tag === 'slides' || tag === 'marp' || tag === 'presentation') {
        out.push({ kind: 'slides', content: body })
      } else {
        out.push({
          kind: 'artifact',
          lang: tag === 'svg' ? 'svg' : 'html',
          content: body,
        })
      }
    }
    lastIndex = match.index + match[0].length
  }

  if (lastIndex < raw.length) {
    const rest = raw.slice(lastIndex)
    if (rest.trim() || out.length === 0) {
      out.push({ kind: 'markdown', content: rest })
    }
  }
  return out
})

async function handleClick(event: MouseEvent) {
  const target = event.target as HTMLElement | null
  const btn = target?.closest<HTMLButtonElement>('button[data-copy-code]')
  if (!btn) return

  const encoded = btn.getAttribute('data-copy-code') || ''
  try {
    await navigator.clipboard.writeText(decodeURIComponent(encoded))
    const prev = btn.textContent
    btn.textContent = 'Copied'
    setTimeout(() => {
      btn.textContent = prev || 'Copy'
    }, 1500)
  } catch {
    btn.textContent = 'Copy failed'
  }
}
</script>

<template>
  <div class="space-y-3" @click="handleClick">
    <template v-for="(seg, idx) in segments" :key="idx">
      <SlideDeckViewer
        v-if="seg.kind === 'slides'"
        :source="seg.content"
      />
      <HtmlArtifactPreview
        v-else-if="seg.kind === 'artifact'"
        :code="seg.content"
        :language="seg.lang || 'html'"
      />
      <!-- Safe: renderSafeMarkdown escapes all raw HTML and restricts URL protocols -->
      <!-- eslint-disable-next-line vue/no-v-html -->
      <div
        v-else
        class="lma-markdown"
        v-html="renderSafeMarkdown(seg.content, { streaming: props.streaming })"
      />
    </template>
  </div>
</template>
