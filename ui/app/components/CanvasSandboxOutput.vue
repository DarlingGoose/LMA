<script setup lang="ts">
defineProps<{
  run: {
    runtime: 'go' | 'python_uv'
    command: string[]
    state: 'running' | 'finished' | 'failed' | 'cancelled'
    jobId: string
    sourceFile: string
    stdout: string
    stderr: string
    exitCode?: number
    error?: string
  }
}>()
defineEmits<{ openSource: [] }>()
</script>

<template>
  <section class="mt-3 overflow-hidden rounded-lg border border-default bg-elevated text-xs" aria-label="Sandbox run output">
    <div class="flex flex-wrap items-center gap-2 border-b border-default px-3 py-2">
      <UIcon name="i-lucide-terminal" class="size-4" />
      <strong>{{ run.runtime === 'go' ? 'Go' : 'Python' }} sandbox</strong>
      <span class="text-muted">{{ run.state === 'running' ? 'Running…' : run.state === 'finished' ? `Exited ${run.exitCode ?? 0}` : run.state }}</span>
      <span v-if="run.jobId" class="font-mono text-muted">{{ run.jobId.slice(0, 8) }}</span>
    </div>
    <div class="space-y-2 p-3">
      <p class="font-mono text-muted">$ {{ run.command.join(' ') }}</p>
      <UButton v-if="run.sourceFile" size="xs" variant="soft" icon="i-lucide-file-code" :label="`Open saved source · ${run.sourceFile}`" @click="$emit('openSource')" />
      <pre class="max-h-72 min-h-16 overflow-auto whitespace-pre-wrap break-all rounded bg-black p-3 font-mono text-green-200" aria-live="polite">{{ run.stdout }}<span v-if="run.stderr" class="text-red-300">{{ run.stderr }}</span><span v-if="!run.stdout && !run.stderr" class="text-gray-400">{{ run.state === 'running' ? 'Waiting for output…' : 'No output' }}</span></pre>
      <p v-if="run.error" class="text-error">{{ run.error }}</p>
    </div>
  </section>
</template>
