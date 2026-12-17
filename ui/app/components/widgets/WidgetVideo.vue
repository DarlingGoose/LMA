<script setup lang="ts">
import {
  computed,
  nextTick,
  onMounted,
  onUnmounted,
  ref,
  watch,
} from 'vue'
import type Hls from 'hls.js'
import type { WidgetContext, WidgetPlaybackEvent } from '~/types/widgets'
import WidgetImage from './WidgetImage.vue'
import {
  WidgetPlaybackError,
  type WidgetPlaybackLoader,
  type WidgetPlaybackSession,
} from '~/utils/widgetPlayback'
import {
  claimWidgetPlayback,
  releaseWidgetPlayback,
} from '~/utils/widgetPlaybackCoordinator'

const props = defineProps<{
  videoId: unknown
  provider?: 'youtube' | 'file' | 'hls'
  resourceId?: string
  playbackLoader?: WidgetPlaybackLoader
  contextKey?: string
  // Retained for older standalone renderers and fixtures.
  streamUrl?: (id: string, itemId?: string) => string
  label?: string
  title?: unknown
  description?: unknown
  durationSeconds?: unknown
  initialPosition?: unknown
  posterResourceId?: string
  posterItem?: unknown
  posterContext?: WidgetContext
}>()
const emit = defineEmits<{ 'playback-event': [event: WidgetPlaybackEvent] }>()

type PlaybackState =
  | 'idle'
  | 'opening'
  | 'buffering'
  | 'ready'
  | 'playing'
  | 'paused'
  | 'ended'
  | 'error'

const root = ref<HTMLElement | null>(null)
const video = ref<HTMLVideoElement | null>(null)

const mounted = ref(false)
const visible = ref(true)
const attached = ref(false)
const youtubeActive = ref(false)

const status = ref<PlaybackState>('idle')
const error = ref('')
const resumePosition = ref(0)
const duration = ref(0)
const volume = ref(0.15)
const muted = ref(false)
const playbackRate = ref(1)

function validSeconds(value: unknown): number {
  const number = typeof value === 'number' ? value : Number(value)
  return Number.isFinite(number) && number >= 0 ? number : 0
}

const displayTitle = computed(() =>
  typeof props.title === 'string' && props.title.trim()
    ? props.title.slice(0, 256)
    : props.label || 'Video',
)

const displayDescription = computed(() =>
  typeof props.description === 'string'
    ? props.description.slice(0, 512)
    : '',
)

const displayDuration = computed(() =>
  duration.value || validSeconds(props.durationSeconds),
)

const owner = Symbol('widget-video')

let generation = 0
let controller: AbortController | undefined
let session: WidgetPlaybackSession | undefined
let hls: Hls | undefined
let observer: IntersectionObserver | undefined
let startupTimer: ReturnType<typeof setTimeout> | undefined
let restoringPosition = false
let applyingSettings = false
let lastProgressReport = 0
let recoveryAttempts = 0
let playbackItemId = ''

function reportProgress(event: WidgetPlaybackEvent['event']) {
  const position = restoringPosition
    ? resumePosition.value
    : validSeconds(video.value?.currentTime ?? resumePosition.value)
  const total = validSeconds(video.value?.duration ?? displayDuration.value)
  emit('playback-event', {
    item_id: playbackItemId || itemId.value,
    position_seconds: total > 0 ? Math.min(position, total) : position,
    duration_seconds: total,
    finished: event === 'ended',
    event,
  })
}

const youtubeId = computed(() =>
  typeof props.videoId === 'string' &&
  /^[A-Za-z0-9_-]{11}$/.test(props.videoId)
    ? props.videoId
    : '',
)

const isFile = computed(() =>
  props.provider === 'file' ||
  props.provider === 'hls',
)

const itemId = computed(() =>
  typeof props.videoId === 'string' ||
  typeof props.videoId === 'number'
    ? String(props.videoId)
    : '',
)

const available = computed(() =>
  isFile.value
    ? Boolean(
        props.resourceId &&
        (props.playbackLoader || props.streamUrl),
      )
    : Boolean(youtubeId.value),
)

const youtubeEmbed = computed(() =>
  mounted.value && youtubeId.value
    ? `https://www.youtube.com/embed/${youtubeId.value}?autoplay=1&origin=${encodeURIComponent(window.location.origin)}`
    : '',
)

const youtubeExternal = computed(() =>
  youtubeId.value
    ? `https://www.youtube.com/watch?v=${youtubeId.value}`
    : '',
)

const loading = computed(() =>
  status.value === 'opening' ||
  status.value === 'buffering',
)

const statusMessage = computed(() => {
  switch (status.value) {
    case 'opening':
      return 'Opening video…'
    case 'buffering':
      return 'Buffering…'
    case 'paused':
      return 'Paused'
    case 'ended':
      return 'Playback finished'
    default:
      return ''
  }
})

function clearStartupTimer() {
  if (startupTimer !== undefined) {
    clearTimeout(startupTimer)
    startupTimer = undefined
  }
}

function rememberPosition() {
  const element = video.value

  if (!element || restoringPosition) return

  if (Number.isFinite(element.currentTime)) {
    resumePosition.value = Math.max(0, element.currentTime)
  }

  if (Number.isFinite(element.duration)) {
    duration.value = element.duration
  }
}

function stopPlayback(
  preservePosition = true,
  nextState: PlaybackState = 'idle',
) {
  if (attached.value && nextState !== 'error' && nextState !== 'ended') {
    reportProgress('close')
  }
  generation++

  clearStartupTimer()

  controller?.abort()
  controller = undefined

  if (preservePosition) {
    rememberPosition()
  } else {
    resumePosition.value = 0
    duration.value = 0
  }

  const element = video.value

  // Ignore events emitted while tearing down the media.
  attached.value = false
  youtubeActive.value = false
  playbackItemId = ''
  restoringPosition = false
  applyingSettings = false

  element?.pause()

  hls?.destroy()
  hls = undefined

  if (element) {
    element.removeAttribute('src')
    element.load()
  }

  const previousSession = session
  session = undefined

  if (previousSession) {
    void previousSession.close()
  }

  releaseWidgetPlayback(owner)

  status.value = nextState
}

function failPlayback(message: string) {
  stopPlayback(true, 'error')
  error.value = message
}

async function openSession(
  signal: AbortSignal,
): Promise<WidgetPlaybackSession> {
  if (!props.resourceId) {
    throw new Error('Video resource unavailable')
  }

  if (props.playbackLoader) {
    return props.playbackLoader(
      props.resourceId,
      itemId.value || undefined,
      signal,
    )
  }

  const url = props.streamUrl?.(
    props.resourceId,
    itemId.value || undefined,
  )

  if (!url) {
    throw new Error('Video resource unavailable')
  }

  return {
    id: '',
    provider: props.provider === 'hls' ? 'hls' : 'file',
    url,
    expiresAt: Number.MAX_SAFE_INTEGER,
    idleTimeoutSeconds: 0,
    close: async () => {},
  }
}

async function attachMedia(
  element: HTMLVideoElement,
  opened: WidgetPlaybackSession,
  current: number,
) {
  element.volume = volume.value
  element.muted = muted.value
  if (opened.provider === 'file') {
    element.src = opened.url
    return
  }

  const { default: HlsPlayer } = await import('hls.js')

  if (current !== generation) return

  if (HlsPlayer.isSupported()) {
    const player = new HlsPlayer({
      xhrSetup: xhr => {
        xhr.withCredentials = true
      },
      maxBufferLength: 20,
      maxMaxBufferLength: 40,
      backBufferLength: 30,
    })

    hls = player

    player.on(HlsPlayer.Events.ERROR, (_event, data) => {
      if (
        current !== generation ||
        !data.fatal
      ) return

      const code = data.response?.code

      if (code === 401) {
        failPlayback('Video access expired. Sign in again to continue.')
      } else if (code === 403) {
        failPlayback('You no longer have access to this video.')
      } else if (code === 404) {
        if (!recoverPlayback()) {
          failPlayback('Playback session expired. Try again.')
        }
      } else {
        failPlayback('The video connection was interrupted. Try again.')
      }
    })

    player.attachMedia(element)
    player.loadSource(opened.url)

    return
  }

  if (element.canPlayType('application/vnd.apple.mpegurl')) {
    element.src = opened.url
    return
  }

  throw new Error('HLS playback is unavailable in this browser')
}

function recoverPlayback(): boolean {
  if (!session?.id || recoveryAttempts >= 1 || document.hidden) return false
  recoveryAttempts++
  stopPlayback(true)
  void startPlayback(true)
  return true
}

async function startPlayback(recovering = false) {
  if (
    !mounted.value ||
    !available.value ||
    !visible.value ||
    document.hidden ||
    status.value === 'opening'
  ) return

  if (!recovering) recoveryAttempts = 0
  stopPlayback(true)
  error.value = ''

  claimWidgetPlayback(owner, () => {
    stopPlayback(true, 'paused')
  })
  playbackItemId = itemId.value

  if (!isFile.value) {
    youtubeActive.value = true
    status.value = 'playing'
    return
  }

  const current = ++generation

  controller = new AbortController()
  const signal = controller.signal

  status.value = 'opening'

  startupTimer = setTimeout(() => {
    if (current === generation) {
      failPlayback('Video took too long to open. Try again.')
    }
  }, 60_000)

  let stage = 'session creation'
  try {
    const opened = await openSession(signal)

    if (current !== generation || signal.aborted) {
      void opened.close()
      return
    }

    const expectedProvider =
      props.provider === 'hls' ? 'hls' : 'file'

    if (opened.provider !== expectedProvider) {
      void opened.close()
      throw new Error('Unexpected video provider')
    }

    session = opened

    restoringPosition = resumePosition.value > 0
    applyingSettings = true
    attached.value = true
    status.value = 'buffering'

    await nextTick()

    if (current !== generation) return

    const element = video.value

    if (!element) {
      throw new Error('Video player unavailable')
    }

    stage = 'media attachment'
    await attachMedia(element, opened, current)

  } catch (cause) {
    if (current !== generation || signal.aborted) return

    // Keep details such as resolver URLs and credentials out of browser logs.
    console.error('Widget video startup failed', {
      provider: props.provider,
      stage,
      type: cause instanceof Error ? cause.name : typeof cause,
    })
    failPlayback(
      cause instanceof WidgetPlaybackError
        ? cause.message
        : cause instanceof Error && cause.message === 'HLS playback is unavailable in this browser'
          ? 'This browser does not support HLS playback.'
        : 'Unable to open video. Try again.',
    )
  }
}

async function onMetadata() {
  const element = video.value

  if (!attached.value || !element) return

  const current = generation

  element.volume = volume.value
  element.muted = muted.value
  element.playbackRate = playbackRate.value
  applyingSettings = false

  if (Number.isFinite(element.duration)) {
    duration.value = element.duration
  }

  if (resumePosition.value > 0) {
    try {
      const target = duration.value > 0
        ? Math.min(
            resumePosition.value,
            Math.max(0, duration.value - 0.25),
          )
        : resumePosition.value

      element.currentTime = target
    } catch {
      // Some streams cannot seek until their timeline is ready.
      restoringPosition = false
    }
  } else {
    restoringPosition = false
  }

  try {
    await element.play()
  } catch (cause) {
    if (current !== generation) return

    if (
      cause instanceof DOMException &&
      cause.name === 'NotAllowedError'
    ) {
      clearStartupTimer()
      status.value = 'ready'
      return
    }

    failPlayback('Unable to start playback. Try again.')
  }
}

function onPlaying() {
  if (!attached.value) return

  clearStartupTimer()

  claimWidgetPlayback(owner, () => {
    stopPlayback(true, 'paused')
  })

  status.value = 'playing'
  lastProgressReport = Date.now()
  reportProgress('play')
}

function onPause() {
  if (!attached.value) return

  rememberPosition()

  if (status.value !== 'ended') {
    status.value = 'paused'
    reportProgress('pause')
  }
}

function onWaiting() {
  if (!attached.value || video.value?.paused) return
  status.value = 'buffering'
}

function onCanPlay() {
  if (!attached.value) return

  clearStartupTimer()

  status.value = video.value?.paused
    ? 'ready'
    : 'playing'
}

function onEnded() {
  if (!attached.value) return

  reportProgress('ended')
  stopPlayback(false, 'ended')
}

function onSeeked() {
  const wasRestoring = restoringPosition
  restoringPosition = false
  rememberPosition()
  if (!wasRestoring) reportProgress('seek')
}

function onTimeUpdate() {
  rememberPosition()
  if (status.value !== 'playing') return
  const now = Date.now()
  if (now - lastProgressReport < 15_000) return
  lastProgressReport = now
  reportProgress('progress')
}

function onMediaError() {
  if (!attached.value) return
  const code = video.value?.error?.code
  if (code === MediaError.MEDIA_ERR_NETWORK && recoverPlayback()) return
  if (code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED) {
    failPlayback('This video format is unavailable in this browser.')
    return
  }
  failPlayback('Video could not be loaded. Try again.')
}

function onVolumeChange() {
  if (!attached.value || !video.value || applyingSettings) return
  volume.value = video.value.volume
  muted.value = video.value.muted
}

function onRateChange() {
  if (!attached.value || !video.value || applyingSettings) return
  playbackRate.value = video.value.playbackRate
}

function pageVisibility() {
  if (document.hidden && !isImmersivePlayback()) {
    stopPlayback(true, 'paused')
  }
}

function pageHide() {
  stopPlayback(true, 'paused')
}

function isImmersivePlayback() {
  return Boolean(
    (document.fullscreenElement && root.value?.contains(document.fullscreenElement)) ||
    document.pictureInPictureElement === video.value,
  )
}

function formatTime(value: number): string {
  const seconds = Math.max(0, Math.floor(value || 0))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  const remainder = String(seconds % 60).padStart(2, '0')

  return hours > 0
    ? `${hours}:${String(minutes).padStart(2, '0')}:${remainder}`
    : `${minutes}:${remainder}`
}

onMounted(() => {
  mounted.value = true
  resumePosition.value = validSeconds(props.initialPosition)

  if (root.value && 'IntersectionObserver' in window) {
    observer = new IntersectionObserver(entries => {
      const entry = entries[0]

      visible.value = Boolean(
        entry?.isIntersecting &&
        entry.intersectionRatio >= 0.05,
      )

      if (!visible.value && !isImmersivePlayback()) {
        stopPlayback(true, 'paused')
      }
    }, { threshold: 0.05 })

    observer.observe(root.value)
  }

  document.addEventListener(
    'visibilitychange',
    pageVisibility,
  )
  window.addEventListener('pagehide', pageHide)
})

watch(
  () => [
    itemId.value,
    props.provider,
    props.resourceId,
    props.contextKey,
  ],
  () => {
    stopPlayback(false)
    resumePosition.value = validSeconds(props.initialPosition)
    error.value = ''
  },
  { flush: 'sync' },
)

onUnmounted(() => {
  stopPlayback(false)

  observer?.disconnect()

  document.removeEventListener(
    'visibilitychange',
    pageVisibility,
  )
  window.removeEventListener('pagehide', pageHide)
})
</script>

<template>
  <section
    ref="root"
    class="w-full min-w-0 space-y-2"
    :aria-label="label || displayTitle"
  >
    <div v-if="title || description" class="space-y-1">
      <p class="text-sm font-medium text-highlighted">{{ displayTitle }}</p>
      <p v-if="displayDescription" class="text-xs text-muted">{{ displayDescription }}</p>
    </div>
    <div
      v-if="available"
      class="relative aspect-video w-full overflow-hidden rounded-lg bg-black"
      :aria-busy="loading"
    >
      <video
        v-if="isFile && attached"
        ref="video"
        :aria-label="label || 'Video player'"
        class="h-full w-full object-contain"
        controls
        playsinline
        preload="metadata"
        crossorigin="use-credentials"
        @loadedmetadata="onMetadata"
        @playing="onPlaying"
        @pause="onPause"
        @waiting="onWaiting"
        @canplay="onCanPlay"
        @ended="onEnded"
        @error="onMediaError"
        @timeupdate="onTimeUpdate"
        @seeked="onSeeked"
        @volumechange="onVolumeChange"
        @ratechange="onRateChange"
      />

      <iframe
        v-else-if="youtubeActive"
        :src="youtubeEmbed"
        :title="label || 'YouTube video player'"
        class="h-full w-full"
        allow="accelerometer; autoplay; encrypted-media; gyroscope; picture-in-picture"
        allowfullscreen
        referrerpolicy="strict-origin-when-cross-origin"
      />

      <div
        v-else
        class="absolute inset-0 flex flex-col items-center justify-center gap-3 p-4 text-center text-white"
      >
        <div
          v-if="posterResourceId && posterContext"
          class="pointer-events-none absolute inset-0"
          style="pointer-events: none"
          aria-hidden="true"
        >
          <WidgetImage
            :resource-id="posterResourceId"
            :value="posterItem"
            :context="posterContext"
            :alt="displayTitle"
            decorative
            aspect-ratio="16:9"
            object-fit="cover"
          />
          <div class="absolute inset-0 bg-black/45" />
        </div>

        <UIcon
          v-if="status === 'opening'"
          name="i-lucide-loader-circle"
          class="size-8 animate-spin"
          aria-hidden="true"
        />

        <UIcon
          v-else
          :name="status === 'error'
            ? 'i-lucide-circle-alert'
            : 'i-lucide-play-circle'"
          class="size-10"
          style="position: relative"
          aria-hidden="true"
        />

        <button
          v-if="status !== 'opening'"
          type="button"
          class="min-h-11 rounded-lg bg-white px-5 py-2 text-sm font-medium text-black focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-white"
          style="position: relative"
          @click="startPlayback()"
        >
          {{
            status === 'error'
              ? 'Retry playback'
              : status === 'ended'
                ? 'Replay video'
                : resumePosition > 0
                  ? 'Resume video'
                  : 'Play video'
          }}
        </button>

        <span
          v-if="status === 'opening'"
          role="status"
          class="text-sm"
        >
          Opening video…
        </span>

        <span
          v-else-if="resumePosition > 0"
          class="relative text-xs text-white/90"
        >
          Resume at {{ formatTime(resumePosition) }}
        </span>

        <span v-if="displayDuration > 0" class="relative text-xs text-white/90">
          {{ formatTime(displayDuration) }}
        </span>

        <button
          v-if="status === 'opening'"
          type="button"
          class="min-h-11 px-3 text-sm text-white/80 underline"
          @click="stopPlayback(true)"
        >
          Cancel
        </button>
      </div>
    </div>

    <p
      v-else
      role="status"
      class="text-sm text-muted"
    >
      Video unavailable
    </p>

    <div
      v-if="attached || youtubeActive"
      class="flex flex-wrap items-center justify-between gap-2"
    >
      <span
        role="status"
        class="text-xs text-muted"
      >
        {{ statusMessage }}
      </span>

      <button
        type="button"
        class="min-h-11 px-2 text-xs text-muted hover:text-highlighted"
        @click="stopPlayback(true, 'paused')"
      >
        Close player
      </button>
    </div>

    <p
      v-if="error"
      role="alert"
      class="text-sm text-error"
    >
      {{ error }}
    </p>

    <a
      v-if="!isFile && youtubeId"
      :href="youtubeExternal"
      target="_blank"
      rel="noopener noreferrer"
      class="text-sm text-primary underline"
    >
      Open on YouTube
    </a>
  </section>
</template>
