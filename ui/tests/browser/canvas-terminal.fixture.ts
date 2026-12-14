import { createApp, h, nextTick, reactive, ref, watch } from 'vue'
import CanvasSandboxOutput from '../../app/components/CanvasSandboxOutput.vue'

Object.assign(globalThis, { ref, watch, nextTick })
const state = reactive({
  draft: { runtime: 'go' as const, command: ['go', 'run', 'main.go'], connectorName: 'Sandbox device' } as { runtime: 'go' | 'python_uv'; command: string[]; connectorName: string } | null,
  run: null as null | { runtime: 'go' | 'python_uv'; command: string[]; state: 'running' | 'finished' | 'failed' | 'cancelled'; jobId: string; sourceFile: string; stdout: string; stderr: string; exitCode?: number },
  stopped: false,
})
const app = createApp({
  render: () => h(CanvasSandboxOutput, {
    draft: state.draft, run: state.run, docked: true,
    onConfirm: () => { state.draft = null; state.run = { runtime: 'go', command: ['go', 'run', 'main.go'], state: 'running', jobId: 'job-1234', sourceFile: '', stdout: 'hello', stderr: '' } },
    onCancel: () => { state.draft = null },
    onStop: () => { state.stopped = true },
  }),
})
app.component('UIcon', { render: () => h('span', { 'aria-hidden': 'true' }) })
app.component('UButton', {
  props: ['label'],
  emits: ['click'],
  setup(props, { emit }) { return () => h('button', { type: 'button', onClick: () => emit('click') }, props.label) },
})
app.mount('#app')

const result = document.querySelector('#result')!
try {
  const terminal = document.querySelector('[aria-label="Sandbox terminal"]')
  if (!terminal || !terminal.textContent?.includes('Run the code shown above on Sandbox device')) throw new Error('inline run confirmation missing')
  const runButton = [...document.querySelectorAll('button')].find(node => node.textContent === 'Run once') as HTMLButtonElement | undefined
  if (!runButton) throw new Error('Run once control missing')
  runButton.click()
  await nextTick()
  if (!terminal.textContent?.includes('Running…') || !terminal.textContent?.includes('hello')) throw new Error('streamed output missing')
  const stopButton = [...document.querySelectorAll('button')].find(node => node.textContent === 'Stop') as HTMLButtonElement | undefined
  if (!stopButton) throw new Error('Stop control missing')
  stopButton.click()
  await nextTick()
  if (!state.stopped) throw new Error('Stop action missing')
  state.run!.state = 'finished'
  state.run!.exitCode = 1
  await nextTick()
  if (!terminal.textContent?.includes('Exited 1')) throw new Error('exit status missing')
  result.setAttribute('data-result', 'pass')
} catch (error) {
  result.setAttribute('data-result', 'fail')
  result.textContent = String(error)
}
