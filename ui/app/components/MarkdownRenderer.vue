<script setup lang="ts">
import { parseContentSegments, renderSafeMarkdown, type ParsedContentSegment } from '~/utils/markdown'

const props = withDefaults(defineProps<{
  content: string
  streaming?: boolean
}>(), {
  streaming: false,
})

const { openArtifact } = useChatArtifact()
const { resolveLocalFileImage } = useLocalFileImage()

const collapsedDocs = reactive<Record<number, boolean>>({})

// Nesting-aware split so nested code blocks inside ```slides or ```markdown never break the deck.
const segments = computed<ParsedContentSegment[]>(() => parseContentSegments(props.content || ''))

function openDocInCanvas(seg: ParsedContentSegment) {
  const heading = seg.content.match(/^#\s+(.+)$/m)?.[1]?.trim() || 'Document'
  openArtifact({
    id: `doc-${Date.now()}`,
    kind: 'markdown',
    title: heading,
    content: seg.content,
    dirty: true,
  })
}

function previewHtmlInPanel(seg: ParsedContentSegment) {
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
  const canvasBtn = target?.closest<HTMLButtonElement>('button[data-open-canvas-code]')
  if (canvasBtn) {
    const encoded = canvasBtn.getAttribute('data-open-canvas-code') || ''
    const rawLang = (canvasBtn.getAttribute('data-open-canvas-lang') || 'text').toLowerCase()
    const normLang = rawLang === 'py' ? 'python' : rawLang === 'golang' ? 'go' : rawLang
    const extMap: Record<string, string> = {
      go: '.go', python: '.py', javascript: '.js', js: '.js', typescript: '.ts', ts: '.ts',
      bash: '.sh', sh: '.sh', sql: '.sql', yaml: '.yaml', yml: '.yaml', json: '.json', css: '.css', rust: '.rs', rs: '.rs', vue: '.vue',
    }
    const defaultName = `script${extMap[normLang] || '.txt'}`
    try {
      openArtifact({
        id: `code-${Date.now()}`,
        kind: 'code',
        language: normLang,
        title: defaultName,
        content: decodeURIComponent(encoded),
        dirty: true,
      })
    } catch {
      // Ignore malformed URI component
    }
    return
  }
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
      <MermaidDiagram
        v-else-if="seg.kind === 'mermaid'"
        :code="seg.content"
        :streaming="streaming"
      />
      <ChartRenderer
        v-else-if="seg.kind === 'chart'"
        :source="seg.content"
        :streaming="streaming"
      />
      <div v-else-if="seg.kind === 'doc'" class="rounded-xl border border-muted bg-default/60 overflow-hidden">
        <div class="px-3 py-1.5 border-b border-muted bg-elevated/70 flex items-center justify-between gap-2 text-xs">
          <button
            type="button"
            class="font-medium text-highlighted flex items-center gap-1.5 hover:text-primary transition-colors min-w-0"
            @click="collapsedDocs[idx] = !collapsedDocs[idx]"
          >
            <UIcon
              :name="collapsedDocs[idx] ? 'i-lucide-chevron-right' : 'i-lucide-chevron-down'"
              class="size-3.5 text-muted shrink-0"
            />
            <UIcon name="i-lucide-file-text" class="size-3.5 text-primary shrink-0" />
            <span class="truncate">{{ seg.content.match(/^#\s+(.+)$/m)?.[1]?.trim() || 'Markdown Document' }}</span>
          </button>
          <div class="flex items-center gap-1 shrink-0">
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              :label="collapsedDocs[idx] ? 'Expand' : 'Collapse'"
              @click="collapsedDocs[idx] = !collapsedDocs[idx]"
            />
            <UButton
              size="xs"
              color="primary"
              variant="soft"
              icon="i-lucide-panel-right"
              label="Edit in Live Canvas"
              @click="openDocInCanvas(seg)"
            />
          </div>
        </div>
        <!-- eslint-disable-next-line vue/no-v-html -->
        <div
          v-if="!collapsedDocs[idx]"
          class="lma-markdown p-3"
          v-html="renderSafeMarkdown(seg.content, { streaming, resolveLocalImage: resolveLocalFileImage })"
        />
      </div>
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
        <HtmlArtifactPreview
          v-if="seg.lang === 'svg'"
          :code="seg.content"
          language="svg"
          title="SVG Graphic"
          :default-mode="props.streaming ? 'code' : 'preview'"
        />
        <!-- eslint-disable-next-line vue/no-v-html -->
        <div
          v-else
          class="lma-markdown"
          v-html="renderSafeMarkdown('```' + (seg.lang || 'html') + '\n' + seg.content + '\n```', { streaming: props.streaming })"
        />
      </div>
      <XmlTreeViewer
        v-else-if="seg.kind === 'xml'"
        :code="seg.content"
        :streaming="props.streaming"
      />
      <!-- Safe: renderSafeMarkdown escapes all raw HTML and restricts URL protocols -->
      <!-- eslint-disable-next-line vue/no-v-html -->
      <div
        v-else
        class="lma-markdown"
        v-html="renderSafeMarkdown(seg.content, { streaming: props.streaming, resolveLocalImage: resolveLocalFileImage })"
      />
    </template>
  </div>
</template>
