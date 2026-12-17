import { access } from 'node:fs/promises'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

const directory = dirname(fileURLToPath(import.meta.url))
const assets = [
  'media/sample.mp4',
  'media/sample.webm',
  'media/hls/index.m3u8',
  'media/hls/segment_000.ts',
]

const present = await Promise.all(assets.map(async asset => {
  try {
    await access(resolve(directory, asset))
    return true
  } catch {
    return false
  }
}))

if (!present.every(Boolean)) {
  const result = spawnSync('bash', [resolve(directory, 'generate-media.sh')], {
    stdio: 'inherit',
  })
  if (result.status !== 0) {
    throw new Error('Synthetic media generation failed; FFmpeg is required')
  }
}
