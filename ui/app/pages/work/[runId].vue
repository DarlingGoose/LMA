<script setup lang="ts">
const route = useRoute()
const { activeProject } = useWorkspaceContext()
const {
  currentRun,
  currentTasks,
  loading,
  error,
  fetchRunDetail,
  pauseRun,
  resumeRun,
  cancelRun,
  artifactDownloadUrl,
} = useWorkflow()

const runId = computed(() => String(route.params.runId || ''))
const cancelNotice = ref('')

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
        <h1 class="text-xl font-semibold tracking-tight">{{ runId }}</h1>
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

      <UCard>
        <template #header>
          <h2 class="text-base font-medium">Execution Timeline</h2>
        </template>
        <div v-if="currentTasks.length === 0" class="py-4 text-sm text-muted">
          No tasks scheduled yet.
        </div>
        <ul v-else class="divide-y divide-default">
          <li v-for="task in currentTasks" :key="task.task_id" class="flex flex-wrap items-center justify-between gap-2 py-3 text-sm">
            <div>
              <p class="font-medium">{{ task.task_id }}</p>
              <p class="text-xs text-muted">
                Attempts: {{ task.attempt_count }} · Validation: {{ task.validation_status }}
                <span v-if="task.error_message"> · {{ task.error_message }}</span>
              </p>
            </div>
            <UBadge variant="subtle">{{ task.status }}</UBadge>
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
