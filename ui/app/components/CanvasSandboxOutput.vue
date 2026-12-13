<script setup lang="ts">
const props = defineProps<{
  draft?: {
    runtime: 'go' | 'python_uv'
    command: string[]
    connectorName: string
  } | null
  run?: {
    runtime: 'go' | 'python_uv'
    command: string[]
    state: 'running' | 'finished' | 'failed' | 'cancelled'
    jobId: string
    sourceFile: string
    stdout: string
    stderr: string
    exitCode?: number
    error?: string
  } | null
  docked?: boolean
}>()
defineEmits<{ confirm: []; cancel: []; stop: []; openSource: [] }>()

const outputEl = ref<HTMLElement | null>(null)
watch(() => [props.run?.stdout, props.run?.stderr], async () => {
  const el = outputEl.value
  if (!el) return
  const follow = el.scrollHeight - el.scrollTop - el.clientHeight < 40
  await nextTick()
  if (follow) el.scrollTop = el.scrollHeight
})
</script>

<template>
  <section
    class="min-h-0 overflow-hidden rounded-lg border border-default bg-elevated text-xs"
    :class="docked ? 'flex h-full flex-col' : 'mt-3'"
    aria-label="Sandbox terminal"
  >
    <div class="flex shrink-0 flex-wrap items-center gap-2 border-b border-default px-3 py-2">
      <UIcon name="i-lucide-terminal" class="size-4 text-primary" />
      <strong>Terminal</strong>
      <span v-if="draft" class="text-warning">Ready to run {{ draft.runtime === 'go' ? 'Go' : 'Python' }}</span>
      <span v-else-if="run" :class="run.state === 'failed' || (run.state === 'finished' && (run.exitCode ?? 0) !== 0) ? 'text-error' : run.state === 'cancelled' ? 'text-warning' : 'text-muted'">
        {{ run.state === 'running' ? 'Running…' : run.state === 'finished' ? `Exited ${run.exitCode ?? 0}` : run.state === 'cancelled' ? 'Stopped' : 'Failed' }}
      </span>
      <span v-if="run?.jobId && !draft" class="font-mono text-muted">{{ run.jobId.slice(0, 8) }}</span>
      <UButton v-if="run?.state === 'running' && !draft" size="xs" color="warning" variant="ghost" icon="i-lucide-square" label="Stop" class="ml-auto" @click="$emit('stop')" />
    </div>

    <div v-if="draft" class="flex min-h-0 flex-col gap-2 overflow-y-auto p-3">
      <p class="font-mono text-muted">$ {{ draft.command.join(' ') }}{{ draft.runtime === 'python_uv' ? ' (via uv)' : '' }}</p>
      <p class="text-muted">Run the code shown above on {{ draft.connectorName }}. This approves one sandbox run.</p>
      <p class="text-muted">Network access and package installation are disabled.</p>
      <div class="flex justify-end gap-2">
        <UButton size="xs" color="neutral" variant="outline" label="Cancel" @click="$emit('cancel')" />
        <UButton size="xs" color="success" icon="i-lucide-play" label="Run once" @click="$emit('confirm')" />
      </div>
    </div>

    <div v-else-if="run" class="flex min-h-0 flex-1 flex-col gap-2 p-3">
      <div class="flex shrink-0 flex-wrap items-center gap-2">
        <span class="font-mono text-muted">$ {{ run.command.join(' ') }}</span>
        <UButton v-if="run.sourceFile" size="xs" variant="soft" icon="i-lucide-file-code" :label="`Open saved source · ${run.sourceFile}`" @click="$emit('openSource')" />
      </div>
      <pre ref="outputEl" class="min-h-16 flex-1 overflow-auto whitespace-pre-wrap break-all rounded bg-default p-3 font-mono text-default" aria-live="polite">{{ run.stdout }}<span v-if="run.stderr" class="text-error">{{ run.stderr }}</span><span v-if="!run.stdout && !run.stderr" class="text-muted">{{ run.state === 'running' ? 'Waiting for output…' : 'No output' }}</span></pre>
      <p v-if="run.error" class="shrink-0 text-error">{{ run.error }}</p>
    </div>
  </section>
</template>
