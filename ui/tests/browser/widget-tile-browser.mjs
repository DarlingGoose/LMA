import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
import { chromium } from 'playwright-core'
import { existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'
import assert from 'node:assert/strict'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const server = await createServer({ root, configFile: false, plugins: [vue()], resolve: { alias: { '~': resolve(root, 'app') } }, server: { host: '127.0.0.1', port: 0 } })
let browser
try {
  await server.listen()
  const address = server.httpServer.address()
  assert.ok(address && typeof address !== 'string')
  browser = await chromium.launch({ executablePath: process.env.LMA_TEST_CHROME || (existsSync('/opt/google/chrome/chrome') ? '/opt/google/chrome/chrome' : chromium.executablePath()), headless: true, args: ['--no-sandbox', '--disable-dev-shm-usage'] })
  const page = await browser.newPage({ viewport: { width: 1100, height: 800 } })
  await page.goto(`http://127.0.0.1:${address.port}/tests/browser/widget-tile.fixture.html`)
  await page.getByRole('button', { name: 'Arrange widgets' }).click()
  await page.getByRole('button', { name: 'Move Alpha later' }).click()
  await page.waitForFunction(() => [...document.querySelectorAll('[data-layout-tile-id]')].map(item => item.getAttribute('data-layout-tile-id')).join(',') === 'beta,alpha')
  await page.getByRole('combobox', { name: 'Width of Alpha' }).selectOption('wide')
  await page.getByRole('combobox', { name: 'Height of Alpha' }).selectOption('2')
  await page.waitForFunction(() => document.querySelector('[data-layout-tile-id="alpha"]')?.classList.contains('min-h-[30rem]'))
  const handle = page.getByRole('button', { name: 'Drag Beta' })
  const target = page.locator('[data-layout-tile-id="alpha"]')
  const a = await handle.boundingBox()
  const b = await target.boundingBox()
  assert.ok(a && b)
  await page.mouse.move(a.x + a.width / 2, a.y + a.height / 2)
  await page.mouse.down()
  await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2, { steps: 6 })
  await page.mouse.up()
  await page.waitForFunction(() => [...document.querySelectorAll('[data-layout-tile-id]')].map(item => item.getAttribute('data-layout-tile-id')).join(',') === 'alpha,beta')
  const result = await page.evaluate(() => ({ tiles: (window).tileFixture.tiles.value, mounts: (window).tileFixture.mounts }))
  assert.deepEqual(result.mounts, { alpha: 1, beta: 1 }, 'reorder or resize remounted a widget')
  assert.equal(result.tiles.find(tile => tile.id === 'alpha').size, 'wide')
  assert.equal(result.tiles.find(tile => tile.id === 'alpha').height, 2)
  await page.evaluate(() => { (window).tileFixture.rejectNext = true })
  await page.getByRole('button', { name: 'Move Alpha later' }).click()
  await page.waitForFunction(() => [...document.querySelectorAll('[data-layout-tile-id]')].map(item => item.getAttribute('data-layout-tile-id')).join(',') === 'beta,alpha')
  await page.evaluate(() => { (window).tileFixture.resetGeneration.value++ })
  await page.waitForFunction(() => [...document.querySelectorAll('[data-layout-tile-id]')].map(item => item.getAttribute('data-layout-tile-id')).join(',') === 'alpha,beta')
  assert.deepEqual(await page.evaluate(() => (window).tileFixture.mounts), { alpha: 1, beta: 1 }, 'failed save reset remounted a widget')
  const mobile = await browser.newPage({ viewport: { width: 390, height: 800 }, hasTouch: true, isMobile: true })
  await mobile.goto(`http://127.0.0.1:${address.port}/tests/browser/widget-tile.fixture.html`)
  await mobile.getByRole('button', { name: 'Arrange widgets' }).click()
  const touchHandle = await mobile.getByRole('button', { name: 'Drag Alpha' }).boundingBox()
  const touchTarget = await mobile.locator('[data-layout-tile-id="beta"]').boundingBox()
  assert.ok(touchHandle && touchTarget)
  const cdp = await mobile.context().newCDPSession(mobile)
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: touchHandle.x + touchHandle.width / 2, y: touchHandle.y + touchHandle.height / 2 }] })
  await new Promise(resolve => setTimeout(resolve, 420))
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: touchTarget.x + touchTarget.width / 2, y: touchTarget.y + touchTarget.height / 2 }] })
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  try { await mobile.waitForFunction(() => [...document.querySelectorAll('[data-layout-tile-id]')].map(item => item.getAttribute('data-layout-tile-id')).join(',') === 'beta,alpha', undefined, { timeout: 3000 }) }
  catch (error) { throw new Error(`Touch reorder failed: ${JSON.stringify(await mobile.evaluate(() => ({ events: (window).tileEvents, order: [...document.querySelectorAll('[data-layout-tile-id]')].map(item => item.getAttribute('data-layout-tile-id')) })))}`, { cause: error }) }
  const mobileMounts = await mobile.evaluate(() => (window).tileFixture.mounts)
  assert.deepEqual(mobileMounts, { alpha: 1, beta: 1 })
  console.log('Widget tile drag, resize, and mount preservation passed')
} finally {
  await browser?.close()
  await server.close()
}
