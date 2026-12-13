import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
import { spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'
import assert from 'node:assert/strict'

const uiRoot = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const server = await createServer({
  root: uiRoot,
  configFile: false,
  plugins: [vue()],
  resolve: { alias: { '~': resolve(uiRoot, 'app') } },
  server: { host: '127.0.0.1', port: 0 },
})
try {
  await server.listen()
  const address = server.httpServer.address()
  assert.ok(address && typeof address !== 'string')
  const chrome = process.env.LMA_TEST_CHROME || '/opt/google/chrome/chrome'
  const url = `http://127.0.0.1:${address.port}/tests/browser/canvas-terminal.fixture.html`
  const output = await new Promise((resolveOutput, reject) => {
    const child = spawn(chrome, ['--headless=new', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage', '--window-size=360,720', '--virtual-time-budget=3000', '--dump-dom', url], { stdio: ['ignore', 'pipe', 'pipe'] })
    let stdout = ''
    let stderr = ''
    child.stdout.on('data', chunk => { stdout += chunk })
    child.stderr.on('data', chunk => { stderr += chunk })
    child.on('error', reject)
    child.on('close', code => code === 0 ? resolveOutput(stdout) : reject(new Error(`Chrome exited ${code}: ${stderr}`)))
  })
  assert.match(output, /data-result="pass"/, String(output).slice(-1500))
  process.stdout.write('Canvas terminal browser fixture passed\n')
} finally {
  await server.close()
}
