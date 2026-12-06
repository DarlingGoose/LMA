<script setup lang="ts">
import { parseContentSegments, renderSafeMarkdown, type ParsedContentSegment } from '~/utils/markdown'
import { exportSlidesToPptx } from '~/utils/pptx'

const props = withDefaults(defineProps<{
  source: string
  title?: string
  inSidePanel?: boolean
}>(), {
  title: 'Presentation',
  inSidePanel: false,
})

const { openArtifact } = useChatArtifact()

function openInSidePanel() {
  openArtifact({
    id: `slides-${Date.now()}`,
    kind: 'slides',
    title: slides.value[0]?.markdown.match(/^#\s+(.+)$/m)?.[1] || props.title || 'Presentation',
    content: props.source,
  })
}

interface ParsedSlide {
  markdown: string
  notes: string
}

const api = useApi()
const toast = useToast()
const { connectors } = useConnectors()
const { resolveLocalFileImage } = useLocalFileImage()

const stageRef = ref<HTMLElement | null>(null)
const currentIndex = ref(0)
const isFullscreen = ref(false)
const showNotes = ref(false)
const collapsed = ref(false)
const savingToFiles = ref(false)
const exportingPptx = ref(false)

const onlineFileConnector = computed(() =>
  connectors.value.find(c => c.connected && c.healthy && c.capabilities?.files?.enabled)
  ?? connectors.value.find(c => c.connected && c.healthy)
  ?? null,
)

const slides = computed<ParsedSlide[]>(() => {
  let body = (props.source || '').replace(/\r\n/g, '\n').trim()
  // Strip optional leading YAML frontmatter (--- ... ---)
  if (body.startsWith('---\n')) {
    const endIdx = body.indexOf('\n---\n', 4)
    if (endIdx !== -1) {
      body = body.slice(endIdx + 5).trim()
    }
  }
  if (!body) return []

  // Split slides on horizontal rule lines `---` outside fenced code blocks.
  const rawSlides: string[] = []
  const lines = body.split('\n')
  let buf: string[] = []
  let inFence = false

  for (const line of lines) {
    const trimmed = line.trim()
    if (trimmed.startsWith('```')) {
      inFence = !inFence
      buf.push(line)
      continue
    }
    if (!inFence && trimmed === '---') {
      const chunk = buf.join('\n').trim()
      if (chunk) rawSlides.push(chunk)
      buf = []
      continue
    }
    buf.push(line)
  }
  const tail = buf.join('\n').trim()
  if (tail) rawSlides.push(tail)

  return rawSlides.map((raw) => {
    const noteMatches: string[] = []
    const cleaned = raw.replace(/<!--\s*(?:notes?:)?([\s\S]*?)-->/gi, (_, noteText: string) => {
      const t = noteText.trim()
      if (t) noteMatches.push(t)
      return ''
    }).trim()
    return {
      markdown: cleaned,
      notes: noteMatches.join('\n\n'),
    }
  })
})

watch(() => slides.value.length, (len) => {
  if (currentIndex.value >= len) {
    currentIndex.value = Math.max(0, len - 1)
  }
})

const activeSlide = computed<ParsedSlide | null>(() => slides.value[currentIndex.value] ?? null)

watch(
  () => slides.value.length,
  (len) => {
    if (len === 0) {
      currentIndex.value = 0
    } else if (currentIndex.value >= len) {
      currentIndex.value = len - 1
    }
  },
)

const activeSlideSegments = computed<ParsedContentSegment[]>(() =>
  activeSlide.value ? parseContentSegments(activeSlide.value.markdown) : [],
)

function renderSlideMarkdown(md: string): string {
  return renderSafeMarkdown(md, { resolveLocalImage: resolveLocalFileImage })
}

function prevSlide() {
  if (currentIndex.value > 0) currentIndex.value--
}

function nextSlide() {
  if (currentIndex.value < slides.value.length - 1) currentIndex.value++
}

function handleKeydown(ev: KeyboardEvent) {
  if (ev.key === 'ArrowRight' || ev.key === 'PageDown' || ev.key === ' ') {
    ev.preventDefault()
    nextSlide()
  } else if (ev.key === 'ArrowLeft' || ev.key === 'PageUp') {
    ev.preventDefault()
    prevSlide()
  }
}

async function toggleFullscreen() {
  if (!import.meta.client || !stageRef.value) return
  try {
    if (!document.fullscreenElement) {
      await stageRef.value.requestFullscreen()
    } else {
      await document.exitFullscreen()
    }
  } catch {
    // Fullscreen may be blocked by browser policy.
  }
}

function onFullscreenChange() {
  if (!import.meta.client) return
  isFullscreen.value = document.fullscreenElement === stageRef.value
}

function buildMarpMarkdown(): string {
  const raw = (props.source || '').trim()
  if (raw.startsWith('---\n') && /marp:\s*true/i.test(raw.slice(0, 200))) {
    return raw + '\n'
  }
  return `---\nmarp: true\npaginate: true\n---\n\n${raw}\n`
}

function deriveFilename(): string {
  const firstHeading = slides.value[0]?.markdown.match(/^#\s+(.+)$/m)?.[1] || props.title || 'presentation'
  const slug = firstHeading
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48)
  return `${slug || 'presentation'}.md`
}

function downloadMarkdown() {
  if (!import.meta.client) return
  const blob = new Blob([buildMarpMarkdown()], { type: 'text/markdown;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = deriveFilename()
  a.click()
  URL.revokeObjectURL(url)
}

async function downloadPptx() {
  if (!import.meta.client || slides.value.length === 0 || exportingPptx.value) return
  exportingPptx.value = true
  try {
    const deckTitle = slides.value[0]?.markdown.match(/^#\s+(.+)$/m)?.[1] || props.title || 'Presentation'
    await exportSlidesToPptx(slides.value, deckTitle, deriveFilename().replace(/\.md$/i, '.pptx'), {
      resolveLocalImage: resolveLocalFileImage,
    })
    toast.add({
      title: 'Exported PowerPoint (.pptx)',
      description: `Downloaded ${deriveFilename().replace(/\.md$/i, '.pptx')} (${slides.value.length} slides).`,
      color: 'success',
    })
  } catch (e) {
    toast.add({
      title: 'Could not export PowerPoint',
      description: e instanceof Error ? e.message : String(e),
      color: 'error',
    })
  } finally {
    exportingPptx.value = false
  }
}

async function saveToSandboxedFiles() {
  const conn = onlineFileConnector.value
  if (!conn) return
  savingToFiles.value = true
  const filename = deriveFilename()
  try {
    const url = api.resolveUrl(
      `/v1/connectors/${encodeURIComponent(conn.id)}/files/upload?path=${encodeURIComponent(filename)}`,
    )
    const resp = await fetch(url, {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'text/markdown' },
      body: buildMarpMarkdown(),
    })
    if (!resp.ok) {
      const msg = await resp.text()
      throw new Error(msg || `Save failed (${resp.status})`)
    }
    toast.add({
      title: `Saved ${filename}`,
      description: `Uploaded to ${conn.device_name || conn.id.slice(0, 8)} sandboxed files.`,
      color: 'success',
    })
  } catch (e) {
    toast.add({
      title: 'Could not save presentation',
      description: e instanceof Error ? e.message : String(e),
      color: 'error',
    })
  } finally {
    savingToFiles.value = false
  }
}

onMounted(() => {
  if (import.meta.client) {
    document.addEventListener('fullscreenchange', onFullscreenChange)
  }
})

onBeforeUnmount(() => {
  if (import.meta.client) {
    document.removeEventListener('fullscreenchange', onFullscreenChange)
  }
})
</script>

<template>
  <div
    ref="stageRef"
    tabindex="0"
    class="rounded-xl border border-default bg-default overflow-hidden my-2 focus-visible:outline-2 focus-visible:outline-primary flex flex-col"
    :class="isFullscreen ? 'h-screen w-screen rounded-none border-0' : ''"
    @keydown="handleKeydown"
  >
    <!-- Header bar -->
    <div class="px-3 py-2 border-b border-muted bg-elevated flex flex-wrap items-center justify-between gap-2 text-xs">
      <div class="flex items-center gap-2 min-w-0">
        <button
          v-if="!isFullscreen && !inSidePanel"
          type="button"
          class="flex items-center gap-1.5 min-w-0 hover:text-primary transition-colors"
          :title="collapsed ? 'Expand presentation' : 'Collapse presentation'"
          @click="collapsed = !collapsed"
        >
          <UIcon
            :name="collapsed ? 'i-lucide-chevron-right' : 'i-lucide-chevron-down'"
            class="size-3.5 text-muted shrink-0"
          />
          <UIcon name="i-lucide-presentation" class="size-4 text-primary shrink-0" />
          <span class="font-semibold text-highlighted truncate">{{ title }}</span>
        </button>
        <template v-else>
          <UIcon name="i-lucide-presentation" class="size-4 text-primary shrink-0" />
          <span class="font-semibold text-highlighted truncate">{{ title }}</span>
        </template>
        <UBadge color="primary" variant="soft" size="xs">
          Slide {{ slides.length ? currentIndex + 1 : 0 }} / {{ slides.length }}
        </UBadge>
      </div>

      <div class="flex items-center gap-1 shrink-0">
        <UButton
          v-if="activeSlide?.notes"
          size="xs"
          :color="showNotes ? 'primary' : 'neutral'"
          :variant="showNotes ? 'soft' : 'ghost'"
          icon="i-lucide-sticky-note"
          label="Notes"
          @click="showNotes = !showNotes"
        />
        <UButton
          v-if="onlineFileConnector && !isFullscreen"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-folder-plus"
          :loading="savingToFiles"
          label="Save to Files"
          @click="saveToSandboxedFiles"
        />
        <UButton
          v-if="!isFullscreen"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-file-spreadsheet"
          :loading="exportingPptx"
          label=".pptx"
          title="Export as PowerPoint (.pptx)"
          @click="downloadPptx"
        />
        <UButton
          v-if="!isFullscreen"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-download"
          label=".md"
          title="Download Marp-compatible Markdown"
          @click="downloadMarkdown"
        />
        <UButton
          v-if="!isFullscreen && !inSidePanel"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-panel-right"
          label="Side panel"
          title="Open presentation in the collapsible right-hand panel"
          @click="openInSidePanel"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          :icon="isFullscreen ? 'i-lucide-minimize-2' : 'i-lucide-maximize-2'"
          :label="isFullscreen ? 'Exit' : 'Present'"
          @click="toggleFullscreen"
        />
      </div>
    </div>

    <!-- 16:9 Slide Stage -->
    <div
      v-if="!collapsed || isFullscreen || inSidePanel"
      class="flex-1 flex items-center justify-center bg-muted/30 p-4 sm:p-8 overflow-y-auto"
      :class="isFullscreen ? 'min-h-0' : 'aspect-[16/9] min-h-[240px]'"
    >
      <div
        class="w-full max-w-3xl rounded-xl border border-muted bg-elevated shadow-md p-6 sm:p-10"
        :class="isFullscreen ? 'max-w-5xl p-10 sm:p-16 text-lg' : ''"
      >
        <div class="slide-content space-y-3">
          <template v-for="(seg, sIdx) in activeSlideSegments" :key="`${currentIndex}-${sIdx}`">
            <MermaidDiagram
              v-if="seg.kind === 'mermaid'"
              :code="seg.content"
            />
            <ChartRenderer
              v-else-if="seg.kind === 'chart'"
              :source="seg.content"
            />
            <!-- eslint-disable-next-line vue/no-v-html -->
            <div
              v-else
              class="lma-markdown"
              v-html="renderSlideMarkdown(seg.content)"
            />
          </template>
        </div>
      </div>
    </div>

    <!-- Optional speaker notes -->
    <div
      v-if="(!collapsed || isFullscreen || inSidePanel) && showNotes && activeSlide?.notes"
      class="px-4 py-2.5 border-t border-muted bg-muted/40 text-xs text-muted"
    >
      <span class="font-semibold text-highlighted mr-1.5">Speaker notes:</span>
      <span>{{ activeSlide.notes }}</span>
    </div>

    <!-- Footer controls -->
    <div
      v-if="!collapsed || isFullscreen || inSidePanel"
      class="px-3 py-2 border-t border-muted bg-elevated flex items-center justify-between gap-2 text-xs"
    >
      <UButton
        size="xs"
        color="neutral"
        variant="outline"
        icon="i-lucide-chevron-left"
        label="Prev"
        :disabled="currentIndex <= 0"
        @click="prevSlide"
      />

      <!-- Slide dots -->
      <div class="flex items-center gap-1 overflow-x-auto max-w-[50%]">
        <button
          v-for="(_, idx) in slides"
          :key="idx"
          type="button"
          class="h-2 rounded-full transition-all"
          :class="idx === currentIndex ? 'w-5 bg-primary' : 'w-2 bg-muted hover:bg-default'"
          :aria-label="`Go to slide ${idx + 1}`"
          @click="currentIndex = idx"
        />
      </div>

      <UButton
        size="xs"
        color="neutral"
        variant="outline"
        trailing-icon="i-lucide-chevron-right"
        label="Next"
        :disabled="currentIndex >= slides.length - 1"
        @click="nextSlide"
      />
    </div>
  </div>
</template>
