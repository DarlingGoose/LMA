<script setup lang="ts">
const props = withDefaults(defineProps<{
  code: string
  streaming?: boolean
  title?: string
}>(), {
  streaming: false,
  title: '',
})

const colorMode = useColorMode()
const mode = ref<'diagram' | 'code'>(props.streaming ? 'code' : 'diagram')
const svgMarkup = ref('')
const renderError = ref('')
const rendering = ref(false)
const expanded = ref(false)
const copied = ref(false)

let renderCounter = 0

async function renderDiagram() {
  if (!import.meta.client) return
  const src = (props.code || '').trim()
  if (!src) {
    svgMarkup.value = ''
    renderError.value = ''
    return
  }
  if (props.streaming) return

  rendering.value = true
  renderError.value = ''
  try {
    const mermaid = (await import('mermaid')).default
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      theme: colorMode.value === 'dark' ? 'dark' : 'default',
      fontFamily: 'system-ui, -apple-system, sans-serif',
    })
    renderCounter += 1
    const id = `lma-mermaid-${Date.now()}-${renderCounter}-${Math.random().toString(36).slice(2, 7)}`
    const { svg } = await mermaid.render(id, src)
    svgMarkup.value = svg
  } catch (e) {
    svgMarkup.value = ''
    renderError.value = e instanceof Error ? e.message : String(e)
  } finally {
    rendering.value = false
  }
}

watch(
  () => [props.code, props.streaming, colorMode.value],
  ([, isStreaming], [, wasStreaming]) => {
    if (wasStreaming && !isStreaming) {
      mode.value = 'diagram'
    }
    if (!isStreaming) {
      void renderDiagram()
    }
  },
  { immediate: false },
)

onMounted(() => {
  if (!props.streaming) {
    void renderDiagram()
  }
})

async function copyCode() {
  try {
    await navigator.clipboard.writeText(props.code)
    copied.value = true
    setTimeout(() => {
      copied.value = false
    }, 1500)
  } catch {
    // ignore
  }
}

function downloadSvg() {
  if (!import.meta.client || !svgMarkup.value) return
  const blob = new Blob([svgMarkup.value], { type: 'image/svg+xml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${(props.title || 'diagram').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '') || 'diagram'}.svg`
  a.click()
  URL.revokeObjectURL(url)
}
</script>

<template>
  <div class="rounded-xl border border-muted bg-default overflow-hidden text-xs">
    <!-- Toolbar -->
    <div class="flex flex-wrap items-center justify-between gap-2 border-b border-muted bg-elevated/70 px-3 py-1.5">
      <div class="flex items-center gap-2 min-w-0">
        <UBadge color="primary" variant="subtle" size="xs" class="uppercase font-mono">
          mermaid
        </UBadge>
        <span v-if="title" class="font-medium text-highlighted truncate">{{ title }}</span>
        <span v-if="streaming" class="text-[11px] text-muted">
          Rendering when stream finishes…
        </span>
        <span v-else-if="rendering" class="text-[11px] text-muted">
          Rendering diagram…
        </span>
      </div>

      <div class="flex items-center gap-1 shrink-0">
        <UButton
          size="xs"
          :color="mode === 'diagram' ? 'primary' : 'neutral'"
          :variant="mode === 'diagram' ? 'soft' : 'ghost'"
          icon="i-lucide-git-branch"
          label="Diagram"
          :disabled="streaming"
          @click="mode = 'diagram'; if (!svgMarkup && !rendering) renderDiagram()"
        />
        <UButton
          size="xs"
          :color="mode === 'code' ? 'primary' : 'neutral'"
          :variant="mode === 'code' ? 'soft' : 'ghost'"
          icon="i-lucide-code"
          label="Code"
          @click="mode = 'code'"
        />
        <UButton
          v-if="svgMarkup && mode === 'diagram'"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-download"
          label=".svg"
          title="Download diagram as SVG"
          @click="downloadSvg"
        />
        <UButton
          v-if="svgMarkup && mode === 'diagram'"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-maximize-2"
          aria-label="Expand diagram"
          @click="expanded = true"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          :icon="copied ? 'i-lucide-check' : 'i-lucide-copy'"
          :label="copied ? 'Copied' : 'Copy'"
          @click="copyCode"
        />
      </div>
    </div>

    <!-- Diagram view -->
    <div v-if="mode === 'diagram' && !streaming">
      <div v-if="renderError" class="p-3 space-y-2">
        <p class="text-[11px] text-warning flex items-center gap-1.5">
          <UIcon name="i-lucide-alert-triangle" class="size-3.5 shrink-0" />
          <span>Could not render Mermaid diagram: {{ renderError }}</span>
        </p>
        <pre class="p-2.5 rounded-lg border border-muted bg-elevated/50 overflow-x-auto max-h-72 overflow-y-auto font-mono text-[11px] text-default"><code>{{ code }}</code></pre>
      </div>
      <!-- Safe: mermaid.initialize uses securityLevel: 'strict' -->
      <!-- eslint-disable-next-line vue/no-v-html -->
      <div
        v-else-if="svgMarkup"
        class="p-4 overflow-x-auto flex justify-center bg-default [&_svg]:max-w-full [&_svg]:h-auto"
        v-html="svgMarkup"
      />
      <div v-else class="p-4 text-center text-muted">
        Rendering diagram…
      </div>
    </div>

    <!-- Code view -->
    <pre
      v-else
      class="p-3 overflow-x-auto max-h-80 overflow-y-auto font-mono text-[11px] text-default bg-default"
    ><code>{{ code }}</code></pre>

    <!-- Fullscreen expand modal -->
    <UModal v-model:open="expanded" :title="title || 'Mermaid Diagram'" :ui="{ content: 'max-w-5xl' }">
      <template #body>
        <!-- eslint-disable-next-line vue/no-v-html -->
        <div
          class="p-4 overflow-auto max-h-[72vh] flex justify-center bg-default rounded-lg border border-muted [&_svg]:max-w-full [&_svg]:h-auto"
          v-html="svgMarkup"
        />
      </template>
    </UModal>
  </div>
</template>
