import assert from 'node:assert/strict'
import { mkdir } from 'node:fs/promises'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright-core'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const baseURL = process.env.LMA_VISUAL_BASE_URL
const password = process.env.LMA_VISUAL_ADMIN_PASSWORD
assert.ok(baseURL, 'LMA_VISUAL_BASE_URL is required')
assert.ok(password, 'LMA_VISUAL_ADMIN_PASSWORD is required')
const outputDir = resolve(process.env.LMA_VISUAL_OUTPUT_DIR || '/tmp/lma-visual')
const uiRoot = resolve(fileURLToPath(new URL('../..', import.meta.url)))
await mkdir(outputDir, { recursive: true })

const browser = await chromium.launch({
  executablePath: process.env.LMA_TEST_CHROME || '/opt/google/chrome/chrome',
  headless: true,
  args: ['--no-sandbox', '--disable-dev-shm-usage'],
})
try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1 })
  const pageErrors = []
  page.on('pageerror', error => pageErrors.push(error.message))
  await page.goto(`${baseURL}/login?redirect=%2F`, { waitUntil: 'networkidle' })
  await page.getByPlaceholder('Enter username').fill('visual_admin')
  await page.getByPlaceholder('Enter password').fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await page.waitForURL(url => !url.pathname.startsWith('/login'), { timeout: 30000 })
  const meResponse = await page.request.get(`${baseURL}/user`)
  assert.equal(meResponse.status(), 200, 'fake admin session should authenticate')
  const me = await meResponse.json()
  assert.equal(me.username, 'visual_admin')
  assert.equal(me.is_admin, true)
  await page.goto(baseURL, { waitUntil: 'networkidle' })
  await page.screenshot({ path: resolve(outputDir, 'chat-desktop.png'), fullPage: true })
  assert.equal(new URL(page.url()).pathname, '/', 'admin should reach chat')

  await page.setViewportSize({ width: 390, height: 844 })
  await page.reload({ waitUntil: 'networkidle' })
  await page.screenshot({ path: resolve(outputDir, 'chat-mobile.png'), fullPage: true })
  assert.equal(new URL(page.url()).pathname, '/', 'admin should reach mobile chat')
  assert.deepEqual(pageErrors, [], 'browser should have no uncaught page errors')
  const shellHTML = await (await page.request.get(baseURL)).text()
  const appCSS = shellHTML.match(/\/_nuxt\/entry\.[\w-]+\.css/)?.[0]
  assert.ok(appCSS, 'built application stylesheet should be linked from the shell')

  const fixtureServer = await createServer({
    root: uiRoot,
    configFile: false,
    plugins: [vue()],
    resolve: { alias: { '~': resolve(uiRoot, 'app') } },
    server: { host: '127.0.0.1', port: 0 },
  })
  try {
    await fixtureServer.listen()
    const address = fixtureServer.httpServer.address()
    assert.ok(address && typeof address !== 'string')
    const fixtures = ['activity', 'canvas-terminal']
    for (const fixture of fixtures) {
      const fixturePage = await browser.newPage({ viewport: { width: 390, height: 844 } })
      await fixturePage.goto(`http://127.0.0.1:${address.port}/tests/browser/${fixture}.fixture.html`)
      await fixturePage.locator('#result[data-result="pass"]').waitFor({ timeout: 15000 })
      assert.equal(await fixturePage.locator('#result').getAttribute('data-result'), 'pass')
      await fixturePage.addStyleTag({ url: new URL(appCSS, baseURL).href })
      await fixturePage.screenshot({ path: resolve(outputDir, `${fixture}-mobile.png`), fullPage: true })
      await fixturePage.close()
    }
  } finally {
    await fixtureServer.close()
  }
  console.log(`Visual check passed; screenshots: ${outputDir}`)
} finally {
  await browser.close()
}
