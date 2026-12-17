import { createApp, h, reactive } from 'vue'
import WidgetVideo from '../../app/components/widgets/WidgetVideo.vue'
import type {
  WidgetPlaybackLoader,
} from '../../app/utils/widgetPlayback'
import type { WidgetPlaybackEvent } from '../../app/types/widgets'
import { createTestImage } from './widget-test-image'

const stats = reactive({
  opened: 0,
  closed: 0,
  aborted: 0,
  active: 0,
  delay: 0,
  ignoreAbort: false,
  fail: false,
  selected: 'video-1',
  contextKey: 'initial',
  mounted: true,
  events: [] as WidgetPlaybackEvent[],
  posters: 0,
})

Object.assign(window, { playbackStats: stats })

const loader: WidgetPlaybackLoader = async (
  resourceId,
  _itemId,
  signal,
) => {
  if (stats.delay > 0) {
    await new Promise<void>((resolve, reject) => {
      const timer = setTimeout(resolve, stats.delay)

      signal?.addEventListener('abort', () => {
        if (stats.ignoreAbort) return
        clearTimeout(timer)
        stats.aborted++
        reject(new DOMException('Aborted', 'AbortError'))
      }, { once: true })
    })
  }

  if (!stats.ignoreAbort) signal?.throwIfAborted()

  if (stats.fail) {
    throw new Error('Simulated playback failure')
  }

  const number = ++stats.opened
  stats.active++

  const hls = resourceId === 'hls'
  const path = hls
    ? 'hls/index.m3u8'
    : resourceId === 'webm'
      ? 'sample.webm'
      : 'sample.mp4'

  let closed = false

  return {
    id: String(number).padStart(32, '0'),
    provider: hls ? 'hls' : 'file',
    url: `/tests/browser/media/${path}`,
    expiresAt: Math.floor(Date.now() / 1000) + 3600,
    idleTimeoutSeconds: 300,
    close: async () => {
      if (closed) return
      closed = true
      stats.closed++
      stats.active--
    },
  }
}

const posterContext = {
  sources: {}, params: {}, state: {},
  resourceLoader: async () => {
    stats.posters++
    return createTestImage()
  },
}

createApp({
  render: () => [
    stats.mounted
      ? h(WidgetVideo, {
          videoId: stats.selected,
          resourceId: 'mp4',
          provider: 'file',
          playbackLoader: loader,
          contextKey: stats.contextKey,
          label: 'MP4 player',
          title: 'Sample MP4',
          durationSeconds: 12,
          initialPosition: Number(new URLSearchParams(location.search).get('resume') || 0),
          posterResourceId: 'poster',
          posterItem: stats.selected,
          posterContext,
          onPlaybackEvent: (event: WidgetPlaybackEvent) => stats.events.push(event),
        })
      : null,
    h(WidgetVideo, {
      videoId: 'video-2',
      resourceId: 'webm',
      provider: 'file',
      playbackLoader: loader,
      label: 'WebM player',
    }),
    h(WidgetVideo, {
      videoId: 'video-3',
      resourceId: 'hls',
      provider: 'hls',
      playbackLoader: loader,
      label: 'HLS player',
    }),
  ],
}).mount('#app')
