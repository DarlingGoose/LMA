import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
import { spawn } from 'node:child_process'
import { existsSync } from 'node:fs'
import { chromium } from 'playwright-core'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'
import assert from 'node:assert/strict'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const server = await createServer({ root, configFile: false, plugins: [vue()], resolve: { alias: { '~': resolve(root, 'app') } }, server: { host: '127.0.0.1', port: 0 } })
try {
  await server.listen()
  const address = server.httpServer.address()
  assert.ok(address && typeof address !== 'string')
  const chrome = process.env.LMA_TEST_CHROME || (existsSync('/opt/google/chrome/chrome') ? '/opt/google/chrome/chrome' : chromium.executablePath())
  const output = await new Promise((resolveOutput, reject) => {
    const child = spawn(chrome, ['--headless=new', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage', '--virtual-time-budget=2000', '--dump-dom', `http://127.0.0.1:${address.port}/tests/browser/composed-ui.fixture.html`], { stdio: ['ignore', 'pipe', 'pipe'] })
    let stdout = ''
    let stderr = ''
    child.stdout.on('data', chunk => { stdout += chunk })
    child.stderr.on('data', chunk => { stderr += chunk })
    child.on('error', reject)
    child.on('close', code => code === 0 ? resolveOutput(stdout) : reject(new Error(`Chrome exited ${code}: ${stderr}`)))
  })
  assert.match(output, /data-result="pass"/)
  assert.doesNotMatch(output, /<script>window\.bad = true<\/script>/)
  console.log('Composed chat UI browser fixture passed')
} finally {
  await server.close()
}
