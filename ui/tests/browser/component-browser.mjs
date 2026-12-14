import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
import { spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'
import assert from 'node:assert/strict'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const server = await createServer({ root, configFile: false, plugins: [vue()], resolve: { alias: { '~': resolve(root, 'app') } }, server: { host: '127.0.0.1', port: 0 } })
try {
  await server.listen()
  const address = server.httpServer.address()
  assert.ok(address && typeof address !== 'string')
  const chrome = process.env.LMA_TEST_CHROME || '/opt/google/chrome/chrome'
  const url = `http://127.0.0.1:${address.port}/tests/browser/component.fixture.html`
  const output = await new Promise((resolveOutput, reject) => {
    const child = spawn(chrome, ['--headless=new', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage', '--virtual-time-budget=1000', '--dump-dom', url], { stdio: ['ignore', 'pipe', 'pipe'] })
    let stdout = '', stderr = ''
    child.stdout.on('data', chunk => { stdout += chunk })
    child.stderr.on('data', chunk => { stderr += chunk })
    child.on('error', reject)
    child.on('close', code => code === 0 ? resolveOutput(stdout) : reject(new Error(`Chrome exited ${code}: ${stderr}`)))
  })
  assert.match(output, /data-component-result="pass"/, 'component dependency plan did not render direct/transitive entries')
  const renderOutput = await new Promise((resolveOutput, reject) => {
    const child = spawn(chrome, ['--headless=new', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage', '--virtual-time-budget=1000', '--dump-dom', `http://127.0.0.1:${address.port}/tests/browser/component-render.fixture.html`], { stdio: ['ignore', 'pipe', 'pipe'] })
    let stdout = '', stderr = ''
    child.stdout.on('data', chunk => { stdout += chunk })
    child.stderr.on('data', chunk => { stderr += chunk })
    child.on('error', reject)
    child.on('close', code => code === 0 ? resolveOutput(stdout) : reject(new Error(`Chrome exited ${code}: ${stderr}`)))
  })
  assert.match(renderOutput, /data-component-render="pass"/, 'declarative component did not render safely or preserve semantic action')
  process.stdout.write('Component dependency review browser fixture passed\n')
} finally { await server.close() }
