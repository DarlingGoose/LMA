<script setup lang="ts">
const route = useRoute()
const router = useRouter()
const api = useApi()
const { activeProject } = useWorkspaceContext()
const {
  capabilities,
  currentRun,
  currentTasks,
  currentPlan,
  currentAttempts,
  currentApprovals,
  approvalHistory,
  mutationOutcomes,
  events,
  loading,
  error,
  fetchCapabilities,
  fetchRunDetail,
  createRun,
  pauseRun,
  resumeRun,
  cancelRun,
  decideApproval,
  reconcileMutation,
  artifactDownloadUrl,
} = useWorkflow()

const runId = computed(() => String(route.params.runId || ''))
const cancelNotice = ref('')
const retrying = ref(false)
const decidingApproval = ref('')
const reconcilingMutation = ref('')
const reconciliationNotes = ref<Record<string, string>>({})
const previewText = ref('')
const previewError = ref('')
const lastCheckedAt = ref<Date | null>(null)
let refreshTimer: ReturnType<typeof setInterval> | undefined

const isTerminal = computed(() => {
  const st = currentRun.value?.status
  return st === 'completed' || st === 'completed_with_warnings' || st === 'partial' || st === 'failed' || st === 'canceled'
})
const canRetryPlanning = computed(() => currentRun.value?.status === 'failed' && currentRun.value.active_plan_revision === 0 && currentTasks.value.length === 0 && capabilities.value?.execution_available !== false)
const isActive = computed(() => !!currentRun.value && !isTerminal.value && currentRun.value.status !== 'paused' && !(capabilities.value?.execution_available === false && ['created', 'queued'].includes(currentRun.value.status)))
const statusTitle = computed(() => {
  switch (currentRun.value?.status) {
    case 'created': return 'Run saved, execution has not started'
    case 'planning': return 'Preparing the plan'
    case 'queued': return 'Waiting for an execution worker'
    case 'running': return 'Working through the plan'
    case 'waiting_approval': return 'Your approval is needed'
    case 'waiting_resource': return 'Waiting for a required resource'
    case 'paused': return 'Run paused'
    case 'canceling': return 'Stopping the run'
    case 'completed': return 'Run completed'
    case 'completed_with_warnings': return 'Run completed with warnings'
    case 'partial': return 'Run partially completed'
    case 'failed': return 'Run failed'
    case 'canceled': return 'Run canceled'
    default: return 'Run status unavailable'
  }
})
const statusDescription = computed(() => {
  if (currentRun.value?.error_message) return currentRun.value.error_message
  if (currentRun.value?.status === 'created' && capabilities.value?.execution_available === false) {
    return capabilities.value.execution_unavailable_reason || 'This server has no workflow execution worker. This saved run will not progress until one is configured.'
  }
  if (currentRun.value?.status === 'created') return 'The request is stored. No agent, tool call, or task has started yet.'
  if (currentRun.value?.status === 'queued') return 'No task is running yet. The run will move forward when a worker accepts it.'
  if (currentRun.value?.status === 'running' && currentTasks.value.length === 0) return 'Execution started, but no tasks have been reported yet.'
  if (currentRun.value?.status === 'waiting_approval') return 'Review the requested action below to continue.'
  if (currentRun.value?.status === 'paused') return 'Resume this run when you are ready to continue.'
  if (isTerminal.value) return 'Review the steps and deliverables below.'
  return 'Steps and results appear below as the run progresses.'
})

const publishedDeliverables = computed(() => {
  const outs = currentRun.value?.deliverable_outputs || {}
  return Object.entries(outs)
    .filter(([, ref]) => ref.published)
    .map(([deliverableName, ref]) => ({ ...ref, deliverableName }))
})

const workflowKind = computed(() => {
  const id = currentRun.value?.snapshot.template?.template_id || ''
  if (id.startsWith('coding.')) return 'coding'
  if (id.startsWith('review.')) return 'review'
  return 'general'
})
const taskRows = computed(() => (currentPlan.value?.tasks || []).map(spec => ({
  ...spec,
  state: currentTasks.value.find(task => task.task_id === spec.id),
  attempt: [...currentAttempts.value].reverse().find(attempt => attempt.task_id === spec.id),
})))
const activeTask = computed(() => taskRows.value.find(task => ['leased', 'running', 'validating', 'waiting'].includes(task.state?.status || '')))
const recentEvents = computed(() => [...events.value].sort((a, b) => b.sequence - a.sequence).slice(0, 30))
function eventLabel(type: string): string {
  const labels: Record<string, string> = {
    'run.created': 'Run created',
    'run.planning': 'Planning started',
    'run.queued': 'Run queued',
    'run.running': 'Execution started',
    'run.completed': 'Run completed',
    'run.completed_with_warnings': 'Run completed with warnings',
    'run.failed': 'Run failed',
    'run.canceled': 'Run canceled',
    'task.accepted': 'Step completed',
    'task.skipped': 'Step skipped',
  }
  return labels[type] || type.replaceAll('.', ' · ').replaceAll('_', ' ')
}
function eventTaskName(taskId?: string): string {
  if (!taskId) return ''
  return currentPlan.value?.tasks.find(task => task.id === taskId)?.name || taskId
}
const acceptedCount = computed(() => currentTasks.value.filter(task => task.status === 'accepted').length)
const checkResults = computed(() => currentAttempts.value.flatMap(attempt =>
  (attempt.reliability_report?.checks || []).map(check => ({ ...check, taskId: attempt.task_id })),
))
const checkTasks = computed(() => taskRows.value.filter(task => task.capability?.capability_id === 'verify.check.run'))
const previewArtifact = computed(() => publishedDeliverables.value.find(item =>
  workflowKind.value === 'coding'
    ? item.deliverableName.endsWith('.patch') || item.deliverableName.endsWith('.diff')
    : workflowKind.value === 'review' && item.deliverableName.endsWith('.json'),
))
const changedFiles = computed(() => [...new Set(previewText.value.split('\n')
  .filter(line => line.startsWith('+++ b/'))
  .map(line => line.slice(6).trim()))])
const reviewFindings = computed(() => {
  if (workflowKind.value !== 'review' || !previewText.value) return []
  try {
    const report = JSON.parse(previewText.value) as { accepted_findings?: unknown[]; findings?: unknown[] }
    const entries = report.accepted_findings || report.findings || []
    return entries.filter((item): item is Record<string, unknown> => !!item && typeof item === 'object' && !Array.isArray(item))
  } catch { return [] }
})

watch(() => `${activeProject.value?.id || ''}:${currentRun.value?.id || ''}:${previewArtifact.value?.payload_id || ''}`, async (_key, _oldKey, onCleanup) => {
  previewText.value = ''
  previewError.value = ''
  const item = previewArtifact.value
  const projectId = activeProject.value?.id
  const currentId = currentRun.value?.id
  if (!item || !projectId || !currentId || item.byte_size > 128 * 1024) return
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  try {
    const url = api.resolveUrl(`/v1/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(currentId)}/artifacts/${encodeURIComponent(item.payload_id)}/content`)
    const response = await fetch(url, { credentials: 'include', signal: controller.signal })
    if (!response.ok || !response.body) throw new Error('Preview unavailable; download the artifact to inspect it.')
    const reader = response.body.getReader()
    const chunks: Uint8Array[] = []
    let bytes = 0
    while (true) {
      const next = await reader.read()
      if (next.done) break
      bytes += next.value.byteLength
      if (bytes > 128 * 1024) throw new Error('Preview exceeds 128 KB; download the artifact to inspect it.')
      chunks.push(next.value)
    }
    const merged = new Uint8Array(bytes)
    let offset = 0
    for (const chunk of chunks) { merged.set(chunk, offset); offset += chunk.byteLength }
    previewText.value = new TextDecoder('utf-8', { fatal: true }).decode(merged)
  } catch (err) {
    if (!controller.signal.aborted) previewError.value = err instanceof Error ? err.message : 'Preview unavailable.'
  }
}, { immediate: true })

async function refresh() {
  if (!activeProject.value?.id || !runId.value) return
  await fetchRunDetail(activeProject.value.id, runId.value)
  if (!error.value) lastCheckedAt.value = new Date()
}

async function handlePause() {
  if (!activeProject.value?.id || !runId.value) return
  await pauseRun(activeProject.value.id, runId.value)
}

async function handleResume() {
  if (!activeProject.value?.id || !runId.value) return
  await resumeRun(activeProject.value.id, runId.value)
}

async function handleRetry() {
  const run = currentRun.value
  const projectId = activeProject.value?.id
  if (!run || !projectId || !canRetryPlanning.value || retrying.value) return
  retrying.value = true
  try {
    const snapshot = run.snapshot
    const created = await createRun(projectId, {
      objective: snapshot.objective,
      constraints: snapshot.constraints,
      allow_cross_device: snapshot.allow_cross_device,
      initial_inputs: snapshot.initial_inputs,
      deliverables: snapshot.deliverables,
      template: snapshot.template,
      reliability_mode: snapshot.reliability_policy.mode,
      context_mode: snapshot.context_mode,
      context_max_tokens: snapshot.context_max_tokens,
      budget: snapshot.budget,
      idempotency_key: `retry-${run.id}-${Date.now()}`,
    })
    if (created) await router.push(`/work/${encodeURIComponent(created.id)}`)
  } finally {
    retrying.value = false
  }
}

async function handleCancel() {
  if (!activeProject.value?.id || !runId.value) return
  cancelNotice.value = await cancelRun(activeProject.value.id, runId.value)
}

async function handleApproval(approvalId: string, approve: boolean) {
  if (!activeProject.value?.id || decidingApproval.value) return
  decidingApproval.value = approvalId
  try {
    if (await decideApproval(activeProject.value.id, runId.value, approvalId, approve)) await refresh()
  } finally {
    decidingApproval.value = ''
  }
}

async function handleReconcile(opId: string, confirmedSucceeded: boolean) {
  if (!activeProject.value?.id || reconcilingMutation.value) return
  const note = reconciliationNotes.value[opId]?.trim() || ''
  if (!note) return
  reconcilingMutation.value = opId
  try {
    if (await reconcileMutation(activeProject.value.id, runId.value, opId, confirmedSucceeded, note)) await refresh()
  } finally {
    reconcilingMutation.value = ''
  }
}

watch([() => activeProject.value?.id, runId], refresh)
onMounted(() => {
  void fetchCapabilities()
  void refresh()
  refreshTimer = setInterval(() => {
    if (isActive.value && !loading.value && document.visibilityState === 'visible') void refresh()
  }, 5000)
})
onUnmounted(() => { if (refreshTimer) clearInterval(refreshTimer) })
</script>

<template>
  <div class="mx-auto min-w-0 max-w-5xl space-y-5 px-3 py-5 sm:space-y-6 sm:px-6 sm:py-8">
    <div class="space-y-3">
      <UButton to="/work" variant="ghost" size="sm" icon="i-lucide-arrow-left">All runs</UButton>
      <h1 class="max-w-4xl break-words text-xl font-semibold tracking-tight sm:text-2xl">{{ currentRun?.snapshot.objective || runId }}</h1>

      <div v-if="currentRun" class="flex flex-wrap items-center gap-2">
        <UButton
          v-if="!isTerminal && currentRun.status !== 'paused' && capabilities?.execution_available !== false"
          size="sm"
          variant="outline"
          icon="i-lucide-pause"
          @click="handlePause"
        >
          Pause
        </UButton>
        <UButton
          v-if="currentRun.status === 'paused' && capabilities?.execution_available !== false"
          size="sm"
          variant="outline"
          icon="i-lucide-play"
          @click="handleResume"
        >
          Resume
        </UButton>
        <UButton
          v-if="canRetryPlanning"
          size="sm"
          variant="outline"
          icon="i-lucide-rotate-cw"
          :loading="retrying"
          @click="handleRetry"
        >
          Retry as new run
        </UButton>
        <UButton
          v-if="!isTerminal"
          size="sm"
          color="error"
          variant="subtle"
          icon="i-lucide-square"
          @click="handleCancel"
        >
          Cancel
        </UButton>
        <UButton size="sm" variant="ghost" icon="i-lucide-refresh-cw" :loading="loading" @click="refresh">
          Refresh
        </UButton>
        <span v-if="lastCheckedAt" class="basis-full text-xs text-muted sm:basis-auto">{{ isActive ? 'Auto-updating' : 'Updated' }} · {{ lastCheckedAt.toLocaleTimeString() }}</span>
      </div>
    </div>

    <UAlert
      v-if="cancelNotice"
      color="warning"
      variant="subtle"
      icon="i-lucide-info"
      title="Cancellation requested"
      :description="cancelNotice"
    />

    <UAlert
      v-if="error"
      color="error"
      variant="subtle"
      icon="i-lucide-alert-circle"
      :title="error"
    />

    <template v-if="currentRun">
      <section class="min-w-0 rounded-xl border border-default bg-elevated/30 p-4 sm:p-5" aria-live="polite">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="flex min-w-0 items-start gap-3">
            <UIcon :name="isActive ? 'i-lucide-loader-circle' : isTerminal ? 'i-lucide-circle-check' : 'i-lucide-circle-pause'" :class="['mt-0.5 size-5 shrink-0 text-primary', isActive && capabilities?.execution_available !== false ? 'animate-spin' : '']" />
            <div class="min-w-0 break-words">
              <h2 class="font-semibold">{{ statusTitle }}</h2>
              <p class="mt-1 max-w-2xl text-sm text-muted">{{ statusDescription }}</p>
            </div>
          </div>
          <UBadge :color="isTerminal ? (currentRun.status === 'failed' ? 'error' : 'success') : currentRun.status === 'waiting_approval' ? 'warning' : 'info'" variant="subtle">{{ currentRun.status.replaceAll('_', ' ') }}</UBadge>
        </div>
        <div v-if="currentPlan?.tasks.length || currentTasks.length" class="mt-5 border-t border-default pt-4">
          <div class="mb-2 flex justify-between text-xs text-muted"><span>{{ acceptedCount }} of {{ currentPlan?.tasks.length || currentTasks.length }} steps completed</span><span>{{ Math.round(acceptedCount / Math.max(1, currentPlan?.tasks.length || currentTasks.length) * 100) }}%</span></div>
          <div class="h-2 overflow-hidden rounded-full bg-elevated" role="progressbar" :aria-valuenow="acceptedCount" aria-valuemin="0" :aria-valuemax="Math.max(1, currentPlan?.tasks.length || currentTasks.length)" aria-label="Completed workflow steps">
            <div class="h-full bg-primary transition-all" :style="{ width: `${acceptedCount / Math.max(1, currentPlan?.tasks.length || currentTasks.length) * 100}%` }" />
          </div>
        </div>
        <details class="mt-4 border-t border-default pt-3 text-xs text-muted">
          <summary class="cursor-pointer font-medium">Run details and limits</summary>
          <div class="mt-3 grid gap-2 sm:grid-cols-2">
            <span>Validation: {{ currentRun.validation_status.replaceAll('_', ' ') }}</span>
            <span>Source coverage: {{ currentRun.source_coverage.replaceAll('_', ' ') }}</span>
            <span>Reliability mode: {{ currentRun.snapshot.reliability_policy.mode }}</span>
            <span>Model context: {{ currentRun.snapshot.context_mode === 'default' ? 'Ollama default' : currentRun.snapshot.context_mode === 'auto' ? 'Auto' : currentRun.snapshot.context_mode === 'fixed' ? 'Fixed' : 'Recommended' }}{{ currentRun.snapshot.context_mode !== 'default' ? ` · ${currentRun.snapshot.context_max_tokens ? currentRun.snapshot.context_max_tokens.toLocaleString() : 'device recommendation'} tokens` : '' }}</span>
            <span>Model calls: {{ currentRun.budget_usage.model_calls }} / {{ currentRun.snapshot.budget.max_model_calls }}</span>
            <span>Run tokens used: {{ currentRun.budget_usage.tokens }} / {{ currentRun.snapshot.budget.max_tokens }}</span>
            <span>Created: {{ new Date(currentRun.created_at).toLocaleString() }}</span>
          </div>
        </details>
      </section>

      <UCard v-if="workflowKind !== 'general'">
        <template #header>
          <h2 class="text-base font-medium">{{ workflowKind === 'coding' ? 'Coding results' : 'PR review draft' }}</h2>
        </template>
        <div class="space-y-3 text-sm">
          <p>{{ acceptedCount }} of {{ currentPlan?.tasks.length || currentTasks.length }} steps accepted.</p>
          <div class="h-2 overflow-hidden rounded-full bg-elevated" role="progressbar" :aria-valuenow="acceptedCount" aria-valuemin="0" :aria-valuemax="Math.max(1, currentPlan?.tasks.length || currentTasks.length)" aria-label="Accepted workflow steps">
            <div class="h-full bg-primary transition-all" :style="{ width: `${currentPlan?.tasks.length ? (acceptedCount / currentPlan.tasks.length) * 100 : 0}%` }" />
          </div>
          <p v-if="workflowKind === 'coding'" class="text-xs text-muted">
            This run produces a proposed patch. Applied file changes and test passes are shown only when their own execution steps and results are recorded.
          </p>
          <p v-if="workflowKind === 'review'" class="text-xs text-muted">Findings in this report are model drafts; check source anchors before publishing.</p>
          <p v-if="checkTasks.length === 0" class="text-xs text-muted">No software test execution is recorded for this run.</p>
          <div v-else class="space-y-1">
            <p class="font-medium">Software checks</p>
            <p v-for="task in checkTasks" :key="task.id" class="break-words text-xs">
              {{ task.name }}: {{ task.state?.status || 'pending' }}<span v-if="task.attempt?.error_message"> · {{ task.attempt.error_message }}</span>
            </p>
          </div>
          <div v-if="checkResults.length" class="space-y-1">
            <p class="font-medium">Reliability checks</p>
            <p v-for="(check, index) in checkResults" :key="`${check.taskId}-${index}`" class="break-words text-xs">
              {{ check.taskId }} · {{ check.validator }}: {{ check.status }}<span v-if="check.summary"> · {{ check.summary }}</span>
            </p>
          </div>
          <div v-if="previewArtifact" class="space-y-2">
            <p class="font-medium">{{ workflowKind === 'coding' ? 'Proposed diff' : 'Review report' }}</p>
            <p v-if="previewError" class="text-xs text-muted">{{ previewError }}</p>
            <template v-if="previewText">
              <p v-if="workflowKind === 'coding' && changedFiles.length" class="break-all text-xs text-muted">Changed files: {{ changedFiles.join(', ') }}</p>
              <ul v-if="workflowKind === 'review' && reviewFindings.length" class="space-y-2">
                <li v-for="(finding, index) in reviewFindings" :key="index" class="rounded border border-default p-2 text-xs">
                  <strong>{{ finding.severity || 'Finding' }}</strong> · {{ finding.path || 'Report' }}<span v-if="finding.start_line">:{{ finding.start_line }}</span>
                  <p>{{ finding.issue || finding.message || finding.summary }}</p>
                </li>
              </ul>
              <details class="rounded border border-default p-2">
                <summary class="cursor-pointer text-xs">{{ workflowKind === 'coding' ? 'View patch text' : 'View report JSON' }}</summary>
                <pre class="mt-2 max-h-80 overflow-auto whitespace-pre-wrap break-words text-xs">{{ previewText }}</pre>
              </details>
            </template>
          </div>
          <p v-if="currentRun.status === 'waiting_approval' && currentApprovals.length === 0" class="text-xs text-warning">Approval is required before this run can continue. Refresh to check for an available decision.</p>
        </div>
      </UCard>

      <UCard v-if="currentApprovals.length">
        <template #header><h2 class="text-base font-medium">Decisions needed</h2></template>
        <p v-if="currentApprovals.some(approval => approval.capability_id.startsWith('mcp.'))" class="pb-2 text-xs text-muted">MCP Allow permits access to a tool. Work still asks before a call if the tool is not marked read only, is marked destructive, or requires confirmation.</p>
        <ul class="divide-y divide-default">
          <li v-for="approval in currentApprovals" :key="approval.id" class="flex flex-wrap items-center justify-between gap-3 py-3 text-sm">
            <div class="min-w-0 flex-1 break-words">
              <p class="font-medium">{{ approval.reason }}</p>
              <p class="break-all text-xs text-muted">{{ approval.capability_id }} · {{ approval.target || approval.task_id }} · Expires {{ new Date(approval.expires_at).toLocaleString() }}</p>
            </div>
            <div class="flex gap-2">
              <UButton size="xs" variant="outline" color="error" :loading="decidingApproval === approval.id" @click="handleApproval(approval.id, false)">Deny</UButton>
              <UButton size="xs" :loading="decidingApproval === approval.id" @click="handleApproval(approval.id, true)">Approve once</UButton>
            </div>
          </li>
        </ul>
      </UCard>

      <UCard v-if="approvalHistory.length || mutationOutcomes.length">
        <template #header><h2 class="text-base font-medium">Approvals and external changes</h2></template>
        <ul v-if="approvalHistory.length" class="divide-y divide-default">
          <li v-for="approval in approvalHistory" :key="approval.id" class="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
            <span class="min-w-0 flex-1 break-all">{{ approval.reason }} · {{ approval.target || approval.task_id }}</span>
            <UBadge class="shrink-0" :color="approval.state === 'denied' || approval.state === 'expired' ? 'error' : approval.state === 'pending' ? 'warning' : 'success'" variant="subtle">{{ approval.state || 'pending' }}</UBadge>
          </li>
        </ul>
        <ul v-if="mutationOutcomes.length" class="divide-y divide-default">
          <li v-for="mutation in mutationOutcomes" :key="mutation.op_id" class="space-y-2 py-3 text-sm">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <span class="min-w-0 flex-1 break-all">{{ mutation.capability_id }} · {{ mutation.task_id }}</span>
              <UBadge :color="mutation.status === 'unknown_effect' ? 'warning' : mutation.status === 'confirmed_failed' ? 'error' : 'success'" variant="subtle">{{ mutation.status.replaceAll('_', ' ') }}</UBadge>
            </div>
            <p v-if="mutation.provider_receipt_id" class="text-xs text-muted">Provider receipt: {{ mutation.provider_receipt_id }}</p>
            <p v-if="mutation.resolution_note" class="text-xs text-muted">{{ mutation.resolution_note }}</p>
            <div v-if="mutation.status === 'unknown_effect'" class="space-y-2 rounded border border-default p-3">
              <p class="text-xs text-warning">Check the provider before recording the outcome. This action will not run again automatically.</p>
              <UInput v-model="reconciliationNotes[mutation.op_id]" placeholder="What did you verify with the provider?" maxlength="500" />
              <div class="flex flex-wrap gap-2">
                <UButton size="xs" :disabled="!reconciliationNotes[mutation.op_id]?.trim()" :loading="reconcilingMutation === mutation.op_id" @click="handleReconcile(mutation.op_id, true)">Confirmed succeeded</UButton>
                <UButton size="xs" variant="outline" color="error" :disabled="!reconciliationNotes[mutation.op_id]?.trim()" :loading="reconcilingMutation === mutation.op_id" @click="handleReconcile(mutation.op_id, false)">Confirmed failed</UButton>
              </div>
            </div>
          </li>
        </ul>
      </UCard>

      <UCard>
        <template #header>
          <h2 class="text-base font-medium">Activity and steps</h2>
        </template>
        <div v-if="currentRun.status === 'planning' || activeTask" class="mb-4 rounded-lg border border-primary/30 bg-primary/5 p-3 text-sm" role="status">
          <div class="flex items-start gap-2">
            <UIcon name="i-lucide-loader-circle" class="mt-0.5 size-4 shrink-0 animate-spin text-primary" />
            <div class="min-w-0">
              <p class="font-medium">{{ currentRun.status === 'planning' ? 'Model is preparing a plan' : activeTask?.state?.status === 'validating' ? 'Checking step output' : activeTask?.state?.status === 'leased' ? 'Starting step' : activeTask?.capability ? 'Tool step in progress' : 'Model step in progress' }}</p>
              <p class="mt-1 break-words text-xs text-muted">{{ currentRun.status === 'planning' ? `${currentRun.budget_usage.model_calls} model call${currentRun.budget_usage.model_calls === 1 ? '' : 's'} used so far` : `${activeTask?.name || ''}${activeTask?.capability?.capability_id ? ` · ${activeTask.capability.capability_id}` : ''}` }}</p>
            </div>
          </div>
        </div>
        <p class="mb-3 text-xs text-muted">This view shows recorded steps and calls. Model reasoning is private; step descriptions show what the run is working on.</p>
        <div v-if="currentTasks.length === 0" class="flex items-start gap-3 py-5 text-sm">
          <UIcon name="i-lucide-list-todo" class="mt-0.5 size-5 shrink-0 text-muted" />
          <div>
            <p class="font-medium">No steps have started</p>
            <p class="mt-1 text-muted">{{ capabilities?.execution_available === false ? 'This server has no workflow execution worker configured. No agent or tool activity can appear for this run.' : 'Planning, tool calls, and results will appear here when execution begins.' }}</p>
          </div>
        </div>
        <ul v-else class="divide-y divide-default">
          <li v-for="task in (taskRows.length ? taskRows : currentTasks.map(state => ({ id: state.task_id, name: state.task_id, description: undefined, model: undefined, capability: undefined, state, attempt: undefined })))" :key="task.id" class="flex flex-wrap items-center justify-between gap-2 py-3 text-sm">
            <div class="min-w-0 flex-1 break-words">
              <p class="font-medium">{{ task.name }}</p>
              <p v-if="task.description" class="mt-1 text-xs text-muted">{{ task.description }}</p>
              <p class="break-all text-xs text-muted">
                <span v-if="task.capability?.capability_id">Tool call: {{ task.capability.capability_id }} · </span>
                <span v-else-if="task.model?.role">Model: {{ task.model.role }} · </span>
                Attempts: {{ task.state?.attempt_count || 0 }} · Validation: {{ task.state?.validation_status || 'not_run' }}
                <span v-if="task.attempt?.status"> · Latest attempt: {{ task.attempt.status }}</span>
                <span v-if="task.state?.error_message"> · {{ task.state.error_message }}</span>
                <span v-else-if="task.attempt?.error_message"> · {{ task.attempt.error_message }}</span>
              </p>
              <p v-if="task.attempt?.route_audit" class="mt-1 break-all text-xs text-muted">
                {{ task.attempt.route_audit.model || 'Model' }}<span v-if="task.attempt.route_audit.connector_id"> · {{ task.attempt.route_audit.connector_id }}</span><span v-if="task.attempt.route_audit.input_tokens || task.attempt.route_audit.output_tokens"> · {{ task.attempt.route_audit.input_tokens || 0 }} in / {{ task.attempt.route_audit.output_tokens || 0 }} out tokens</span>
              </p>
            </div>
            <UBadge variant="subtle">{{ task.state?.status || 'pending' }}</UBadge>
          </li>
        </ul>
        <div v-if="recentEvents.length" class="mt-5 border-t border-default pt-4">
          <h3 class="mb-2 text-sm font-medium">Recent events</h3>
          <ol class="space-y-2">
            <li v-for="event in recentEvents" :key="event.sequence" class="flex flex-wrap items-start gap-x-2 text-xs text-muted">
              <time class="shrink-0 tabular-nums" :datetime="event.created_at">{{ new Date(event.created_at).toLocaleTimeString() }}</time>
              <span class="font-medium text-default">{{ eventLabel(event.type) }}</span>
              <span v-if="event.task_id" class="min-w-0 break-words">{{ eventTaskName(event.task_id) }}</span>
            </li>
          </ol>
        </div>
      </UCard>

      <UCard v-if="publishedDeliverables.length || isTerminal">
        <template #header>
          <h2 class="text-base font-medium">Published Deliverables</h2>
        </template>
        <div v-if="publishedDeliverables.length === 0" class="py-4 text-sm text-muted">
          No deliverables were published for this run.
        </div>
        <ul v-else class="divide-y divide-default">
          <li
            v-for="item in publishedDeliverables"
            :key="item.deliverableName"
            class="flex flex-wrap items-center justify-between gap-2 py-3 text-sm"
          >
            <div class="min-w-0 flex-1 break-words">
              <p class="break-all font-medium">{{ item.deliverableName }}</p>
              <p class="break-all text-xs text-muted">
                {{ item.media_type }} · {{ item.byte_size }} bytes · SHA-256: {{ item.content_hash.slice(0, 16) }}…
              </p>
            </div>
            <UButton
              v-if="activeProject?.id"
              size="xs"
              variant="outline"
              icon="i-lucide-download"
              :to="artifactDownloadUrl(activeProject.id, currentRun.id, item.payload_id)"
              external
            >
              Download
            </UButton>
          </li>
        </ul>
      </UCard>
    </template>
  </div>
</template>
