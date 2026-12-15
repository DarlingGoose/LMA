<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import type Hls from 'hls.js'

const props = defineProps<{ videoId: unknown; provider?: 'youtube' | 'file' | 'hls'; resourceId?: string; streamUrl?: (id: string, itemId?: string) => string; label?: string }>()
const root = ref<HTMLElement | null>(null)
const video = ref<HTMLVideoElement | null>(null)
const active = ref(false)
const visible = ref(true)
const mounted = ref(false)
const playbackError = ref('')
const id = computed(() => typeof props.videoId === 'string' && /^[A-Za-z0-9_-]{11}$/.test(props.videoId) ? props.videoId : '')
const isFile = computed(() => props.provider === 'file' || props.provider === 'hls')
const isHLS = computed(() => props.provider === 'hls')
const itemId = computed(() => typeof props.videoId === 'string' || typeof props.videoId === 'number' ? String(props.videoId) : '')
const source = computed(() => mounted.value && isFile.value && props.resourceId ? props.streamUrl?.(props.resourceId, itemId.value || undefined) || '' : '')
const available = computed(() => isFile.value ? Boolean(source.value) : Boolean(id.value))
const embed = computed(() => id.value ? `https://www.youtube.com/embed/${id.value}?autoplay=1&origin=${encodeURIComponent(window.location.origin)}` : '')
const external = computed(() => id.value ? `https://www.youtube.com/watch?v=${id.value}` : '')
let observer: IntersectionObserver | undefined
let hls: Hls | undefined
let playbackGeneration = 0
function clearPlayback() {
  playbackGeneration++
  hls?.destroy()
  hls = undefined
  if (video.value && isHLS.value) { video.value.removeAttribute('src'); video.value.load() }
}
async function configureHLS() {
  clearPlayback()
  if (!isHLS.value || !active.value || !visible.value || !video.value || !source.value) return
  const generation = playbackGeneration
  playbackError.value = ''
  try {
    const { default: HlsPlayer } = await import('hls.js')
    if (generation !== playbackGeneration || !video.value) return
    if (HlsPlayer.isSupported()) {
      hls = new HlsPlayer({ xhrSetup: xhr => { xhr.withCredentials = true } })
      hls.on(HlsPlayer.Events.ERROR, (_event, data) => {
        if (data.fatal && generation === playbackGeneration) { playbackError.value = 'Stream unavailable'; active.value = false }
      })
      hls.loadSource(source.value)
      hls.attachMedia(video.value)
    } else if (video.value.canPlayType('application/vnd.apple.mpegurl')) {
      video.value.src = source.value
    } else {
      playbackError.value = 'HLS playback is unavailable in this browser'
      active.value = false
    }
  } catch {
    playbackError.value = 'HLS player unavailable'
    active.value = false
  }
}
function pageVisibility() { if (document.hidden) active.value = false }
onMounted(() => {
  mounted.value = true
  if (root.value && 'IntersectionObserver' in window) {
    observer = new IntersectionObserver((entries) => {
      visible.value = Boolean(entries[0]?.isIntersecting)
      if (!visible.value) active.value = false
    }, { threshold: 0.05 })
    observer.observe(root.value)
  }
  document.addEventListener('visibilitychange', pageVisibility)
})
onUnmounted(() => { clearPlayback(); observer?.disconnect(); document.removeEventListener('visibilitychange', pageVisibility) })
watch(() => [id.value, source.value, props.provider], () => { active.value = false })
watch(() => [active.value, visible.value, source.value, props.provider], () => { void configureHLS() }, { flush: 'post' })
</script>

<template>
  <section ref="root" class="w-full min-w-0 space-y-2" :aria-label="label || 'Video'">
    <div v-if="available" class="aspect-video w-full overflow-hidden rounded-lg bg-black">
      <video v-if="isFile && active && visible" ref="video" :src="isHLS ? undefined : source" :aria-label="label || 'Video player'" class="h-full w-full" controls playsinline preload="metadata" crossorigin="use-credentials" />
      <iframe v-else-if="!isFile && active && visible" :src="embed" :title="label || 'YouTube video player'" class="h-full w-full" allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture; web-share" allowfullscreen referrerpolicy="strict-origin-when-cross-origin" />
      <div v-else class="flex h-full items-center justify-center"><button type="button" class="rounded-md bg-white px-4 py-2 text-sm font-medium text-black" @click="active = true">Play video</button></div>
    </div>
    <p v-else role="status" class="text-sm text-muted">Video unavailable</p>
    <p v-if="playbackError" role="status" class="text-sm text-muted">{{ playbackError }}</p>
    <a v-if="!isFile && id" :href="external" target="_blank" rel="noopener noreferrer" class="text-sm text-primary underline">Open on YouTube if playback is blocked</a>
  </section>
</template>
