import { spawn } from 'node:child_process'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import assert from 'node:assert/strict'

const pause = ms => new Promise(resolve => setTimeout(resolve, ms))

export async function checkPackageAccessibility(chrome, url) {
  const profile = await mkdtemp(join(tmpdir(), 'lma-widget-chrome-'))
  const child = spawn(chrome, ['--headless=new', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage', '--remote-debugging-port=0', `--user-data-dir=${profile}`, url], { stdio: 'ignore' })
  let socket
  try {
    let port
    for (let attempt = 0; attempt < 100; attempt++) {
      try { port = Number((await readFile(join(profile, 'DevToolsActivePort'), 'utf8')).split('\n')[0]); break } catch { await pause(50) }
    }
    assert.ok(port, 'Chrome did not start DevTools')
    let target
    for (let attempt = 0; attempt < 100; attempt++) {
      const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()
      target = targets.find(item => item.url === url)
      if (target) break
      await pause(50)
    }
    assert.ok(target, 'Chrome did not open the widget fixture')
    socket = new WebSocket(target.webSocketDebuggerUrl)
    await new Promise((resolve, reject) => { socket.addEventListener('open', resolve, { once: true }); socket.addEventListener('error', reject, { once: true }) })
    let nextID = 0
    const pending = new Map()
    socket.addEventListener('message', event => {
      const message = JSON.parse(event.data)
      if (!message.id) return
      const item = pending.get(message.id)
      if (!item) return
      pending.delete(message.id)
      if (message.error) item.reject(new Error(message.error.message))
      else item.resolve(message.result)
    })
    const send = (method, params = {}) => new Promise((resolve, reject) => {
      const id = ++nextID
      pending.set(id, { resolve, reject })
      socket.send(JSON.stringify({ id, method, params }))
    })
    await send('Accessibility.enable')
    await send('Page.enable')
    let names = []
    for (let attempt = 0; attempt < 50; attempt++) {
      const frames = await send('Page.getFrameTree')
      const childFrameID = frames.frameTree.childFrames?.[0]?.frame.id
      const tree = await send('Accessibility.getFullAXTree', childFrameID ? { frameId: childFrameID } : {})
      names = tree.nodes.map(node => node.name?.value).filter(Boolean)
      if (names.includes('Previous song')) break
      await pause(100)
    }
    for (const expected of ['Cider player custom view', 'Previous song', 'Play', 'Pause', 'Next song', 'Song progress']) {
      assert.ok(names.includes(expected), `accessibility tree is missing ${expected}; saw ${names.join(', ')}`)
    }
  } finally {
    socket?.close()
    const closed = new Promise(resolve => child.once('close', resolve))
    child.kill('SIGTERM')
    await Promise.race([closed, pause(2000)])
    for (let attempt = 0; attempt < 10; attempt++) {
      try { await rm(profile, { recursive: true, force: true }); break }
      catch (error) { if (attempt === 9) throw error; await pause(100) }
    }
  }
}
