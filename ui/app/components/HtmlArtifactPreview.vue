<script setup lang="ts">
const props = withDefaults(defineProps<{
  code: string
  language: 'html' | 'svg'
  title?: string
  defaultMode?: 'code' | 'preview'
}>(), {
  title: '',
  defaultMode: undefined,
})

const mode = ref<'code' | 'preview'>(props.defaultMode ?? (props.language === 'svg' ? 'preview' : 'code'))
const userToggled = ref(false)
const expanded = ref(false)
const copied = ref(false)

watch(
  () => props.defaultMode,
  (next) => {
    if (next && !userToggled.value) {
      mode.value = next
    }
  },
)

function setMode(next: 'code' | 'preview') {
  userToggled.value = true
  mode.value = next
}

function downloadSvg() {
  if (!import.meta.client || props.language !== 'svg') return
  const blob = new Blob([props.code], { type: 'image/svg+xml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${(props.title || 'graphic').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '') || 'graphic'}.svg`
  a.click()
  URL.revokeObjectURL(url)
}

const CSP_META = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data: blob:; font-src data:;">`

const safeSrcDoc = computed(() => {
  const raw = props.code || ''
  if (props.language === 'svg') {
    return `<!doctype html><html><head><meta charset="utf-8">${CSP_META}<style>html,body{margin:0;padding:16px;min-height:100%;box-sizing:border-box;display:flex;align-items:center;justify-content:center;background:#ffffff;}svg{max-width:100%;height:auto;}</style></head><body>${raw}</body></html>`
  }
  const headIdx = raw.search(/<head[^>]*>/i)
  if (headIdx >= 0) {
    const closeTag = raw.indexOf('>', headIdx)
    if (closeTag >= 0) {
      return raw.slice(0, closeTag + 1) + CSP_META + raw.slice(closeTag + 1)
    }
  }
  if (/<html[\s>]/i.test(raw)) {
    return raw.replace(/<html([^>]*)>/i, `<html$1><head>${CSP_META}</head>`)
  }
  return `<!doctype html><html><head><meta charset="utf-8">${CSP_META}<style>body{font-family:system-ui,-apple-system,sans-serif;margin:16px;}</style></head><body>${raw}</body></html>`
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
</script>

<template>
  <div class="rounded-xl border border-muted bg-default overflow-hidden text-xs">
    <!-- Toolbar -->
    <div class="flex flex-wrap items-center justify-between gap-2 border-b border-muted bg-elevated/70 px-3 py-1.5">
      <div class="flex items-center gap-2 min-w-0">
        <UBadge color="primary" variant="subtle" size="xs" class="uppercase font-mono">
          {{ language }}
        </UBadge>
        <span v-if="title" class="font-medium text-highlighted truncate">{{ title }}</span>
        <span v-if="mode === 'preview'" class="text-[11px] text-muted hidden sm:inline">
          Sandboxed preview (isolated origin)
        </span>
      </div>

      <div class="flex items-center gap-1 shrink-0">
        <UButton
          size="xs"
          :color="mode === 'code' ? 'primary' : 'neutral'"
          :variant="mode === 'code' ? 'soft' : 'ghost'"
          icon="i-lucide-code"
          label="Code"
          @click="setMode('code')"
        />
        <UButton
          size="xs"
          :color="mode === 'preview' ? 'primary' : 'neutral'"
          :variant="mode === 'preview' ? 'soft' : 'ghost'"
          icon="i-lucide-eye"
          :label="language === 'svg' ? 'Preview' : 'Preview UI'"
          @click="setMode('preview')"
        />
        <UButton
          v-if="language === 'svg'"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-download"
          label=".svg"
          aria-label="Download SVG"
          @click="downloadSvg"
        />
        <UButton
          v-if="mode === 'preview'"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-maximize-2"
          aria-label="Expand preview"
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

    <!-- Code view -->
    <pre
      v-if="mode === 'code'"
      class="p-3 overflow-x-auto max-h-80 overflow-y-auto font-mono text-[11px] text-default bg-default"
    ><code>{{ code }}</code></pre>

    <!-- Sandboxed iframe preview (strictly NO allow-same-origin; SVGs also disable scripts!) -->
    <iframe
      v-else
      :srcdoc="safeSrcDoc"
      :sandbox="language === 'svg' ? '' : 'allow-scripts'"
      referrerpolicy="no-referrer"
      :title="title || `${language.toUpperCase()} preview`"
      class="w-full h-80 bg-white border-0 block"
    />

    <!-- Fullscreen preview modal -->
    <UModal v-model:open="expanded" :title="title || `${language.toUpperCase()} Live Preview`" :ui="{ content: 'max-w-5xl' }">
      <template #body>
        <iframe
          :srcdoc="safeSrcDoc"
          :sandbox="language === 'svg' ? '' : 'allow-scripts'"
          referrerpolicy="no-referrer"
          :title="title || `${language.toUpperCase()} preview`"
          class="w-full h-[70vh] bg-white rounded-lg border border-muted block"
        />
      </template>
    </UModal>
  </div>
</template>
