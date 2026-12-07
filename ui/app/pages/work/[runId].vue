<script setup lang="ts">
const route = useRoute()
const api = useApi()
const { activeProject } = useWorkspaceContext()
const {
  currentRun,
  currentTasks,
  currentPlan,
  currentAttempts,
  currentApprovals,
  loading,
  error,
  fetchRunDetail,
  pauseRun,
  resumeRun,
  cancelRun,
  decideApproval,
  artifactDownloadUrl,
} = useWorkflow()

const runId = computed(() => String(route.params.runId || ''))
const cancelNotice = ref('')
const decidingApproval = ref('')
const previewText = ref('')
const previewError = ref('')

const isTerminal = computed(() => {
  const st = currentRun.value?.status
  return st === 'completed' || st === 'completed_with_warnings' || st === 'partial' || st === 'failed' || st === 'canceled'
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
}

async function handlePause() {
  if (!activeProject.value?.id || !runId.value) return
  await pauseRun(activeProject.value.id, runId.value)
}

async function handleResume() {
  if (!activeProject.value?.id || !runId.value) return
  await resumeRun(activeProject.value.id, runId.value)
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

watch([() => activeProject.value?.id, runId], refresh)
onMounted(refresh)
</script>

<template>
  <div class="mx-auto max-w-5xl space-y-6 px-4 py-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex items-center gap-2">
        <UButton to="/work" variant="ghost" size="sm" icon="i-lucide-arrow-left">
          All Runs
        </UButton>
        <h1 class="text-xl font-semibold tracking-tight">{{ currentRun?.snapshot.objective || runId }}</h1>
      </div>

      <div v-if="currentRun" class="flex flex-wrap items-center gap-2">
        <UBadge variant="subtle">{{ currentRun.status }}</UBadge>
        <UButton
          v-if="!isTerminal && currentRun.status !== 'paused'"
          size="sm"
          variant="outline"
          icon="i-lucide-pause"
          @click="handlePause"
        >
          Pause
        </UButton>
        <UButton
          v-if="currentRun.status === 'paused'"
          size="sm"
          variant="outline"
          icon="i-lucide-play"
          @click="handleResume"
        >
          Resume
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
      <UCard>
        <template #header>
          <h2 class="text-base font-medium">Run Summary &amp; Policy</h2>
        </template>
        <div class="space-y-2 text-sm">
          <p><span class="font-medium">Objective:</span> {{ currentRun.snapshot.objective }}</p>
          <div class="flex flex-wrap gap-3 text-xs text-muted">
            <span>Execution: {{ currentRun.status }}</span>
            <span>Validation: {{ currentRun.validation_status }}</span>
            <span>Source coverage: {{ currentRun.source_coverage }}</span>
            <span>Policy mode: {{ currentRun.snapshot.reliability_policy.mode }}</span>
            <span>Tokens used: {{ currentRun.budget_usage.tokens }} / {{ currentRun.snapshot.budget.max_tokens }}</span>
            <span>Model calls: {{ currentRun.budget_usage.model_calls }} / {{ currentRun.snapshot.budget.max_model_calls }}</span>
          </div>
          <p class="text-xs text-muted">
            Passing configured reliability checks is not factual certainty; deterministic checks verify structure/provenance rather than freeform truth.
          </p>
        </div>
      </UCard>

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
            <p v-for="task in checkTasks" :key="task.id" class="text-xs">
              {{ task.name }}: {{ task.state?.status || 'pending' }}<span v-if="task.attempt?.error_message"> · {{ task.attempt.error_message }}</span>
            </p>
          </div>
          <div v-if="checkResults.length" class="space-y-1">
            <p class="font-medium">Reliability checks</p>
            <p v-for="(check, index) in checkResults" :key="`${check.taskId}-${index}`" class="text-xs">
              {{ check.taskId }} · {{ check.validator }}: {{ check.status }}<span v-if="check.summary"> · {{ check.summary }}</span>
            </p>
          </div>
          <div v-if="previewArtifact" class="space-y-2">
            <p class="font-medium">{{ workflowKind === 'coding' ? 'Proposed diff' : 'Review report' }}</p>
            <p v-if="previewError" class="text-xs text-muted">{{ previewError }}</p>
            <template v-if="previewText">
              <p v-if="workflowKind === 'coding' && changedFiles.length" class="text-xs text-muted">Changed files: {{ changedFiles.join(', ') }}</p>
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
        <ul class="divide-y divide-default">
          <li v-for="approval in currentApprovals" :key="approval.id" class="flex flex-wrap items-center justify-between gap-3 py-3 text-sm">
            <div>
              <p class="font-medium">{{ approval.reason }}</p>
              <p class="text-xs text-muted">{{ approval.capability_id }} · {{ approval.target || approval.task_id }} · Expires {{ new Date(approval.expires_at).toLocaleString() }}</p>
            </div>
            <div class="flex gap-2">
              <UButton size="xs" variant="outline" color="error" :loading="decidingApproval === approval.id" @click="handleApproval(approval.id, false)">Deny</UButton>
              <UButton size="xs" :loading="decidingApproval === approval.id" @click="handleApproval(approval.id, true)">Approve once</UButton>
            </div>
          </li>
        </ul>
      </UCard>

      <UCard>
        <template #header>
          <h2 class="text-base font-medium">Execution Timeline</h2>
        </template>
        <div v-if="currentTasks.length === 0" class="py-4 text-sm text-muted">
          No tasks scheduled yet.
        </div>
        <ul v-else class="divide-y divide-default">
          <li v-for="task in (taskRows.length ? taskRows : currentTasks.map(state => ({ id: state.task_id, name: state.task_id, state, attempt: undefined })))" :key="task.id" class="flex flex-wrap items-center justify-between gap-2 py-3 text-sm">
            <div>
              <p class="font-medium">{{ task.name }}</p>
              <p class="text-xs text-muted">
                Attempts: {{ task.state?.attempt_count || 0 }} · Validation: {{ task.state?.validation_status || 'not_run' }}
                <span v-if="task.state?.error_message"> · {{ task.state.error_message }}</span>
              </p>
            </div>
            <UBadge variant="subtle">{{ task.state?.status || 'pending' }}</UBadge>
          </li>
        </ul>
      </UCard>

      <UCard>
        <template #header>
          <h2 class="text-base font-medium">Published Deliverables</h2>
        </template>
        <div v-if="publishedDeliverables.length === 0" class="py-4 text-sm text-muted">
          No published artifacts available yet. Provisional or rejected drafts are never downloadable.
        </div>
        <ul v-else class="divide-y divide-default">
          <li
            v-for="item in publishedDeliverables"
            :key="item.deliverableName"
            class="flex flex-wrap items-center justify-between gap-2 py-3 text-sm"
          >
            <div>
              <p class="font-medium">{{ item.deliverableName }}</p>
              <p class="text-xs text-muted">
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
