import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
import { chromium } from 'playwright-core'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'
import assert from 'node:assert/strict'
import { mkdir } from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { mediaFixturePlugin } from './media-fixture-plugin.mjs'

const root = resolve(
  dirname(fileURLToPath(import.meta.url)),
  '../..',
)

const server = await createServer({
  root,
  configFile: false,
  plugins: [mediaFixturePlugin(), vue()],
  resolve: {
    alias: { '~': resolve(root, 'app') },
  },
  server: {
    host: '127.0.0.1',
    port: 0,
  },
})

let browser

try {
  await server.listen()

  const address = server.httpServer.address()
  assert.ok(address && typeof address !== 'string')

  browser = await chromium.launch({
    executablePath:
      process.env.LMA_TEST_CHROME ||
      (existsSync('/opt/google/chrome/chrome')
        ? '/opt/google/chrome/chrome'
        : chromium.executablePath()),
    headless: true,
    args: [
      '--no-sandbox',
      '--disable-dev-shm-usage',
      '--autoplay-policy=no-user-gesture-required',
    ],
  })

  const page = await browser.newPage({
    viewport: { width: 1440, height: 900 },
  })

  page.setDefaultTimeout(10000)
  const screenshotDir = '/tmp/r07-screenshots'
  await mkdir(screenshotDir, { recursive: true })

  page.on('pageerror', error => {
    const message = /https?:|authorization|capability|token/i.test(error.message)
      ? '[redacted]'
      : error.message.slice(0, 180)
    console.error('Browser error:', error.name, message)
  })

  await page.goto(
    `http://127.0.0.1:${address.port}/tests/browser/playback.fixture.html`,
  )

  const mp4 = page.locator(
    'section[aria-label="MP4 player"]',
  )

  const webm = page.locator(
    'section[aria-label="WebM player"]',
  )

  const hls = page.locator(
    'section[aria-label="HLS player"]',
  )

  const stats = () => page.evaluate(
    () => ({ ...window.playbackStats }),
  )

  async function waitForPlayback(label) {
    await page.waitForFunction(label => {
      const element = document.querySelector(
        `section[aria-label="${label}"] video`,
      )

      return element &&
        !element.paused &&
        element.currentTime > 0.3
    }, label)
  }

  async function test(name, run) {
    await run()
    console.log(`PASS: ${name}`)
  }

  await test('Lazy playback', async () => {
    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).waitFor()

    assert.equal((await stats()).opened, 0)
    assert.equal(await page.locator('video').count(), 0)
    await mp4.locator('img').waitFor()
    assert.equal((await stats()).posters, 1)
    await page.screenshot({ path: `${screenshotDir}/idle.png` })
  })

  await test('MP4 decodes and plays', async () => {
    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).click()

    await waitForPlayback('MP4 player')

    assert.equal((await stats()).active, 1)
    await page.screenshot({ path: `${screenshotDir}/active.png` })
  })

  await test('Initial volume is 15%', async () => {
    const volume = await mp4.locator('video').evaluate(
      video => video.volume,
    )

    assert.ok(Math.abs(volume - 0.15) < 0.001)
  })

  await test('Mute and speed survive player recreation', async () => {
    await mp4.locator('video').evaluate(video => {
      video.muted = true
      video.playbackRate = 1.25
    })
  })

  await test('Native seeking', async () => {
    await mp4.locator('video').evaluate(video => {
      video.currentTime = 5
    })

    await page.waitForFunction(() => {
      const video = document.querySelector(
        'section[aria-label="MP4 player"] video',
      )

      return video && !video.seeking &&
        video.currentTime >= 5
    })

    await page.waitForFunction(() => window.playbackStats.events.some(
      event => event.event === 'seek' && event.position_seconds >= 5,
    ))
  })

  await test('Fullscreen playback survives a visibility change', async () => {
    await mp4.locator('video').evaluate(video => {
      Object.defineProperty(document, 'hidden', {
        configurable: true,
        value: true,
      })
      Object.defineProperty(document, 'fullscreenElement', {
        configurable: true,
        value: video,
      })
      document.dispatchEvent(new Event('visibilitychange'))
      delete document.hidden
      delete document.fullscreenElement
    })

    assert.equal((await stats()).active, 1)
    assert.equal(await mp4.locator('video').count(), 1)
  })

  await test('WebM playback closes MP4 session', async () => {
    await webm.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).click()

    await waitForPlayback('WebM player')

    assert.equal(await mp4.locator('video').count(), 0)
    assert.equal((await stats()).closed, 1)
    assert.equal((await stats()).active, 1)
    assert.ok((await stats()).events.some(event =>
      event.event === 'close' && event.item_id === 'video-1' &&
      event.position_seconds >= 5,
    ))
  })

  await test('MP4 resumes at previous position', async () => {
    await mp4.getByRole('button', {
      name: 'Resume video',
      exact: true,
    }).click()

    await page.waitForFunction(() => {
      const video = document.querySelector(
        'section[aria-label="MP4 player"] video',
      )

      return video &&
        !video.paused &&
        video.currentTime >= 5
    })

    assert.equal((await stats()).active, 1)

    const settings = await mp4.locator('video').evaluate(video => ({
      muted: video.muted,
      playbackRate: video.playbackRate,
    }))

    assert.equal(settings.muted, true)
    assert.equal(settings.playbackRate, 1.25)
  })

  await test('HLS decodes real segments', async () => {
    await hls.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).click()

    await waitForPlayback('HLS player')

    assert.equal(await mp4.locator('video').count(), 0)
    assert.equal((await stats()).active, 1)
  })

  await test('Closing releases the session', async () => {
    await hls.getByRole('button', {
      name: 'Close player',
    }).click()

    assert.equal((await stats()).active, 0)
    assert.equal(await hls.locator('video').count(), 0)
  })

  await test('Pending playback can be cancelled', async () => {
    await page.evaluate(() => {
      window.playbackStats.delay = 3000
    })

    await mp4.getByRole('button', {
      name: 'Resume video',
      exact: true,
    }).click()

    await mp4.getByRole('button', {
      name: 'Cancel',
      exact: true,
    }).waitFor()

    await page.screenshot({ path: `${screenshotDir}/loading.png` })
    await mp4.getByRole('button', {
      name: 'Cancel',
      exact: true,
    }).click()

    assert.equal((await stats()).active, 0)
    assert.equal((await stats()).aborted, 1)
  })

  await test('Selection change cancels pending playback', async () => {
    await mp4.getByRole('button', {
      name: 'Resume video',
      exact: true,
    }).click()

    await mp4.getByRole('button', {
      name: 'Cancel',
      exact: true,
    }).waitFor()

    await page.evaluate(() => {
      window.playbackStats.selected = 'different-video'
    })

    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).waitFor()

    assert.equal((await stats()).aborted, 2)
    assert.equal((await stats()).active, 0)
  })

  await test('Late opening response is closed after cancellation', async () => {
    const openedBefore = (await stats()).opened

    await page.evaluate(() => {
      window.playbackStats.delay = 100
      window.playbackStats.ignoreAbort = true
    })

    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).click()

    await mp4.getByRole('button', {
      name: 'Cancel',
      exact: true,
    }).click()

    await page.waitForFunction(openedBefore => {
      const stats = window.playbackStats
      return stats.opened > openedBefore &&
        stats.opened === stats.closed && stats.active === 0
    }, openedBefore)

    await page.evaluate(() => {
      window.playbackStats.ignoreAbort = false
      window.playbackStats.delay = 0
    })
  })

  await test('Playback failure offers retry', async () => {
    await page.evaluate(() => {
      window.playbackStats.delay = 0
      window.playbackStats.fail = true
    })

    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).click()

    await mp4.getByRole('button', {
      name: 'Retry playback',
    }).waitFor()

    assert.equal((await stats()).active, 0)
    await page.screenshot({ path: `${screenshotDir}/error.png` })
  })

  await test('Retry and unmount release playback', async () => {
    await page.evaluate(() => {
      window.playbackStats.fail = false
    })

    await mp4.getByRole('button', {
      name: 'Retry playback',
    }).click()

    await waitForPlayback('MP4 player')

    await mp4.locator('video').evaluate(video => {
      video.currentTime = Math.max(0, video.duration - 0.15)
    })

    await mp4.getByRole('button', {
      name: 'Replay video',
      exact: true,
    }).waitFor()

    assert.equal((await stats()).active, 0)
    assert.ok((await stats()).events.some(event => event.event === 'ended' && event.finished))

    await mp4.getByRole('button', {
      name: 'Replay video',
      exact: true,
    }).click()

    await waitForPlayback('MP4 player')

    await page.evaluate(() => {
      window.playbackStats.contextKey = 'revised-parameters'
    })

    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).waitFor()

    assert.equal((await stats()).active, 0)

    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).click()

    await waitForPlayback('MP4 player')

    await page.evaluate(() => {
      window.playbackStats.selected = 'third-video'
    })

    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).waitFor()

    assert.ok((await stats()).events.some(event =>
      event.event === 'close' && event.item_id === 'different-video',
    ))

    await mp4.getByRole('button', {
      name: 'Play video',
      exact: true,
    }).click()

    await waitForPlayback('MP4 player')

    await page.evaluate(() => {
      window.playbackStats.mounted = false
    })

    await mp4.waitFor({ state: 'detached' })

    const final = await stats()

    assert.equal(final.active, 0)
    assert.equal(final.opened, final.closed)
  })

  await test('Initial progress resumes after a page load', async () => {
    await page.goto(
      `http://127.0.0.1:${address.port}/tests/browser/playback.fixture.html?resume=4`,
    )
    assert.equal((await stats()).opened, 0)
    await mp4.getByRole('button', { name: 'Resume video', exact: true }).click()
    await page.waitForFunction(() => {
      const video = document.querySelector('section[aria-label="MP4 player"] video')
      return video && !video.paused && video.currentTime >= 4
    })
    await mp4.getByRole('button', { name: 'Close player' }).click()
    await page.waitForFunction(() => window.playbackStats.active === 0)
    const final = await stats()
    assert.equal(final.opened, final.closed)
  })

  console.log('All playback browser tests passed')
} finally {
  await browser?.close()
  await server.close()
}
