import { createApp, h, nextTick, reactive } from 'vue'
import WidgetNode from '../../app/components/widgets/WidgetNode.vue'

let resourceCalls = 0
const context = reactive({ sources: {}, params: {}, state: { video: 'dQw4w9WgXcQ' }, videoStreamUrl: (id: string) => id === 'clip' ? '/tests/browser/media/sample.mp4' : id === 'hls' ? '/tests/browser/media/hls/index.m3u8' : '', resourceLoader: async () => {
  resourceCalls++
  return { url: URL.createObjectURL(new Blob(['%PDF-1.4\n%%EOF'], { type: 'application/pdf' })), mime: 'application/pdf' }
} })
const node = { type: 'column', children: [
  { type: 'video', media_version: 1, provider: 'youtube', label: 'Video', value: '$state.video' },
  { type: 'video', media_version: 1, provider: 'file', label: 'File video', resource_id: 'clip' },
  { type: 'video', media_version: 1, provider: 'hls', label: 'HLS video', resource_id: 'hls' },
  { type: 'pdf', media_version: 1, label: 'Document', resource_id: 'pdf', allow_download: true },
] }
createApp({ render: () => h(WidgetNode, { node, context }) }).mount('#app')

const sleep = (ms: number) =>
  new Promise<void>(resolve => setTimeout(resolve, ms))

async function waitFor(
  predicate: () => boolean,
  message: string,
) {
  for (let attempt = 0; attempt < 40; attempt++) {
    if (predicate()) return
    await sleep(20)
  }

  throw new Error(message)
}

function check(condition: unknown, message: string) {
  if (!condition) throw new Error(message)
}

async function run() {
  await nextTick()
  await sleep(100)

  const video = document.querySelector<HTMLElement>(
    'section[aria-label="Video"]',
  )!

  const fileVideo = document.querySelector<HTMLElement>(
    'section[aria-label="File video"]',
  )!

  const hlsVideo = document.querySelector<HTMLElement>(
    'section[aria-label="HLS video"]',
  )!

  const pdf = document.querySelector<HTMLElement>(
    'section[aria-label="Document"]',
  )!

  check(
    !video.querySelector('iframe') &&
    !fileVideo.querySelector('video') &&
    !hlsVideo.querySelector('video') &&
    !pdf.querySelector('iframe') &&
    resourceCalls === 0,
    'Media was loaded before explicit interaction',
  )

  // YouTube
  const youtubePlay =
    video.querySelector<HTMLButtonElement>('button')

  check(youtubePlay, 'YouTube play button unavailable')

  youtubePlay!.click()

  await waitFor(
    () => Boolean(video.querySelector('iframe')),
    'YouTube iframe did not mount',
  )

  check(
    video.querySelector<HTMLIFrameElement>('iframe')
      ?.src.startsWith(
        'https://www.youtube.com/embed/dQw4w9WgXcQ?',
      ),
    'Incorrect YouTube URL',
  )

  // File playback should close the YouTube player.
  fileVideo.querySelector<HTMLButtonElement>('button')?.click()

  await waitFor(
    () => Boolean(
      fileVideo.querySelector('video[controls]'),
    ),
    'File player did not mount',
  )

  check(
    !video.querySelector('iframe'),
    'YouTube remained active after file playback',
  )

  const native =
    fileVideo.querySelector<HTMLVideoElement>('video')!

  check(
    native.src === new URL('/tests/browser/media/sample.mp4', location.href).href,
    'Incorrect file video URL',
  )

  await waitFor(
    () => Math.abs(native.volume - 0.15) < 0.001,
    'Incorrect initial video volume',
  )

  // HLS playback should release the file player.
  hlsVideo.querySelector<HTMLButtonElement>('button')?.click()

  await waitFor(
    () => Boolean(
      hlsVideo.querySelector('video[controls]'),
    ),
    'HLS player did not mount',
  )

  check(
    !fileVideo.querySelector('video'),
    'File player remained active after HLS playback',
  )

  // PDF remains independent of the playback coordinator.
  pdf.querySelector<HTMLButtonElement>('button')?.click()

  await waitFor(
    () => Boolean(pdf.querySelector('iframe')),
    'PDF did not mount',
  )

  check(
    pdf.querySelector<HTMLIFrameElement>('iframe')
      ?.src.startsWith('blob:') &&
    resourceCalls === 1,
    'Incorrect PDF resource loading',
  )

  const download = [...pdf.querySelectorAll('button')]
    .find(button => button.textContent?.trim() === 'Download')

  download?.click()

  await nextTick()

  check(
    [...pdf.querySelectorAll('button')].some(
      button =>
        button.textContent?.trim() === 'Confirm download',
    ),
    'PDF download confirmation missing',
  )

  // Invalid YouTube values must not produce an iframe.
  context.state.video = 'https://evil.example'

  await nextTick()

  check(
    !video.querySelector('iframe') &&
    video.textContent?.includes('Video unavailable'),
    'Unsafe YouTube value was accepted',
  )

  document.body.dataset.mediaResult = 'pass'
}

run().catch(error => {
  document.body.dataset.mediaResult = 'fail'
  document.body.dataset.mediaError =
    error instanceof Error ? error.message : String(error)

  console.error(error)
})
