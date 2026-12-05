<script setup lang="ts">
import { renderSafeMarkdown } from '~/utils/markdown'

const props = withDefaults(defineProps<{
  content: string
  streaming?: boolean
}>(), {
  streaming: false,
})

const { openArtifact } = useChatArtifact()

interface ContentSegment {
  kind: 'markdown' | 'slides' | 'html'
  content: string
  lang?: string
}

// Split out ```slides / ```marp / ```presentation blocks (interactive deck) and
// ```html / ```svg blocks (code + one-click sandboxed live preview in the right panel).
const segments = computed<ContentSegment[]>(() => {
  const raw = props.content || ''
  const fenceRe = /```(slides|marp|presentation|html|svg)\s*\n([\s\S]*?)```/gi
  const out: ContentSegment[] = []
  let lastIndex = 0
  let match: RegExpExecArray | null

  while ((match = fenceRe.exec(raw)) !== null) {
    if (match.index > lastIndex) {
      const before = raw.slice(lastIndex, match.index).trim()
      if (before) out.push({ kind: 'markdown', content: before })
    }
    const lang = (match[1] ?? '').toLowerCase()
    const body = (match[2] ?? '').trim()
    if (body) {
      if (lang === 'slides' || lang === 'marp' || lang === 'presentation') {
        out.push({ kind: 'slides', content: body, lang })
      } else {
        out.push({ kind: 'html', content: body, lang })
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

function previewHtmlInPanel(seg: ContentSegment) {
  const htmlDoc = seg.lang === 'svg'
    ? `<!doctype html><html><body style="margin:0;display:flex;align-items:center;justify-content:center;min-height:100vh;background:#fff;">${seg.content}</body></html>`
    : seg.content
  openArtifact({
    id: `html-${Date.now()}`,
    kind: 'html',
    title: seg.lang === 'svg' ? 'SVG Preview' : 'HTML Preview',
    content: htmlDoc,
  })
}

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
      <div v-else-if="seg.kind === 'html'" class="space-y-1.5">
        <div class="flex items-center justify-end">
          <UButton
            size="xs"
            color="primary"
            variant="soft"
            icon="i-lucide-panel-right"
            :label="`Preview ${seg.lang?.toUpperCase() || 'HTML'} in side panel`"
            @click="previewHtmlInPanel(seg)"
          />
        </div>
        <!-- eslint-disable-next-line vue/no-v-html -->
        <div
          class="lma-markdown"
          v-html="renderSafeMarkdown('```' + (seg.lang || 'html') + '\n' + seg.content + '\n```', { streaming: props.streaming })"
        />
      </div>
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
