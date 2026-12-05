<script setup lang="ts">
interface LinkPreviewData {
  url: string
  domain: string
  site_name?: string
  title?: string
  description?: string
  image?: string
}

const props = defineProps<{
  content: string
  maxCards?: number
}>()

const api = useApi()
const previewCache = useState<Record<string, LinkPreviewData | null>>('lma-link-preview-cache', () => ({}))
const cards = ref<LinkPreviewData[]>([])
const imgFailed = reactive<Record<string, boolean>>({})

function extractUrls(markdown: string, limit: number): string[] {
  // Strip fenced code blocks so we don't preview example URLs inside code snippets.
  const withoutCode = markdown.replace(/```[\s\S]*?```/g, ' ')
  const matches = withoutCode.match(/https?:\/\/[^\s<>)\]"'`]+/gi) ?? []
  const seen = new Set<string>()
  const out: string[] = []
  for (const raw of matches) {
    const clean = raw.replace(/[.,;:!?]+$/, '')
    try {
      const u = new URL(clean)
      const host = u.hostname.toLowerCase()
      if (host === 'localhost' || host === '127.0.0.1' || host === '::1') continue
      if (seen.has(u.href)) continue
      seen.add(u.href)
      out.push(u.href)
      if (out.length >= limit) break
    } catch {
      // ignore invalid URLs
    }
  }
  return out
}

const urls = computed(() => extractUrls(props.content || '', props.maxCards ?? 2))

async function loadPreviews() {
  const list = urls.value
  if (list.length === 0) {
    cards.value = []
    return
  }
  const results = await Promise.all(
    list.map(async (u) => {
      if (u in previewCache.value) {
        return previewCache.value[u]
      }
      try {
        const data = await api.request<LinkPreviewData>('/v1/chat/link-preview', {
          query: { url: u },
        })
        if (!data.title && !data.description) {
          previewCache.value[u] = null
          return null
        }
        previewCache.value[u] = data
        return data
      } catch {
        previewCache.value[u] = null
        return null
      }
    }),
  )
  cards.value = results.filter((c): c is LinkPreviewData => Boolean(c))
}

watch(urls, () => {
  void loadPreviews()
}, { immediate: true })
</script>

<template>
  <div v-if="cards.length > 0" class="grid gap-2 pt-1.5 sm:grid-cols-2">
    <a
      v-for="card in cards"
      :key="card.url"
      :href="card.url"
      target="_blank"
      rel="noopener noreferrer"
      class="group flex items-stretch gap-3 rounded-xl border border-muted bg-default/80 p-2.5 hover:border-primary/50 hover:bg-default transition-colors overflow-hidden"
    >
      <div class="min-w-0 flex-1 space-y-1">
        <p class="text-[11px] text-muted flex items-center gap-1 truncate">
          <UIcon name="i-lucide-globe" class="size-3 shrink-0 text-primary" />
          <span class="truncate">{{ card.site_name || card.domain }}</span>
        </p>
        <p v-if="card.title" class="text-xs font-semibold text-highlighted group-hover:text-primary transition-colors line-clamp-1">
          {{ card.title }}
        </p>
        <p v-if="card.description" class="text-[11px] text-muted line-clamp-2 leading-snug">
          {{ card.description }}
        </p>
      </div>
      <img
        v-if="card.image && !imgFailed[card.url]"
        :src="card.image"
        :alt="card.title || card.domain"
        referrerpolicy="no-referrer"
        loading="lazy"
        class="w-16 h-16 rounded-lg object-cover shrink-0 border border-muted bg-muted/40"
        @error="imgFailed[card.url] = true"
      >
    </a>
  </div>
</template>
