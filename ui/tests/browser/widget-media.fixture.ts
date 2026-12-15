import { createApp, h, nextTick, reactive } from 'vue'
import WidgetNode from '../../app/components/widgets/WidgetNode.vue'

let resourceCalls = 0
const context = reactive({ sources: {}, params: {}, state: { video: 'dQw4w9WgXcQ' }, videoStreamUrl: (id: string) => id === 'clip' ? 'https://example.com/clip.mp4' : id === 'hls' ? '/tests/browser/sample.m3u8' : '', resourceLoader: async () => {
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
setTimeout(async () => {
  const video = document.querySelector<HTMLElement>('section[aria-label="Video"]')!
  const pdf = document.querySelector<HTMLElement>('section[aria-label="Document"]')!
  const fileVideo = document.querySelector<HTMLElement>('section[aria-label="File video"]')!
  const hlsVideo = document.querySelector<HTMLElement>('section[aria-label="HLS video"]')!
  const lazy = !video.querySelector('iframe') && !fileVideo.querySelector('video') && !hlsVideo.querySelector('video') && !pdf.querySelector('iframe') && resourceCalls === 0
  video.querySelector<HTMLButtonElement>('button')?.click()
  fileVideo.querySelector<HTMLButtonElement>('button')?.click()
  hlsVideo.querySelector<HTMLButtonElement>('button')?.click()
  await nextTick()
  const hlsMounted = Boolean(hlsVideo.querySelector('video[controls]'))
  pdf.querySelector<HTMLButtonElement>('button')?.click()
  await new Promise(resolve => setTimeout(resolve, 150))
  const videoFrame = video.querySelector<HTMLIFrameElement>('iframe')
  const pdfFrame = pdf.querySelector<HTMLIFrameElement>('iframe')
  const safeVideo = videoFrame?.src.startsWith('https://www.youtube.com/embed/dQw4w9WgXcQ?')
  const nativeVideo = fileVideo.querySelector<HTMLVideoElement>('video')?.src === 'https://example.com/clip.mp4' && fileVideo.querySelector('video')?.controls
  const safePdf = pdfFrame?.src.startsWith('blob:') && resourceCalls === 1
  const download = [...pdf.querySelectorAll('button')].find(button => button.textContent === 'Download')
  download?.click()
  await nextTick()
  const confirmed = [...pdf.querySelectorAll('button')].some(button => button.textContent === 'Confirm download')
  context.state.video = 'https://evil.example'
  await new Promise(resolve => setTimeout(resolve, 50))
  const rejected = !video.querySelector('iframe') && video.textContent?.includes('Video unavailable')
  document.body.dataset.mediaResult = lazy && safeVideo && nativeVideo && hlsMounted && safePdf && confirmed && rejected ? 'pass' : 'fail'
}, 100)
