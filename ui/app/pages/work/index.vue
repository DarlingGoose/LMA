<script setup lang="ts">
const router = useRouter()
const { activeProject, storageMode, isLocalOffline } = useWorkspaceContext()
const { connectors } = useConnectors()
const {
  capabilities,
  unsupportedServer,
  runs,
  loading,
  error,
  fetchCapabilities,
  listRuns,
  createRun,
} = useWorkflow()

const objective = ref('')
const constraintsText = ref('')
const workMode = ref<'general' | 'coding' | 'review'>('general')
const codingAutonomy = ref<'suggest'>('suggest')
const targetRepo = ref('')
const targetPR = ref<number | undefined>()
const reliabilityMode = ref<'off' | 'fast' | 'balanced' | 'strict'>('fast')
const maxModelCalls = ref(40)
const submitting = ref(false)

const allWorkModeOptions = [
  { label: 'General Workflow (research, docs, data, repo tasks)', value: 'general' },
  { label: 'Coding patch proposal (isolated snapshot)', value: 'coding' },
  { label: 'PR review draft (read-only)', value: 'review' },
]
const supportedModes = computed(() => capabilities.value?.supported_workflow_modes ?? ['general'])
const workModeOptions = computed(() => allWorkModeOptions.filter(option => supportedModes.value.includes(option.value as 'general' | 'coding' | 'review')))

watch(workMode, (m) => {
  if (m === 'coding') codingAutonomy.value = 'suggest'
})
watch(supportedModes, modes => { if (!modes.includes(workMode.value)) workMode.value = 'general' })

const onlineConnectors = computed(() =>
  (connectors.value || []).filter(c => c.connected && !c.draining),
)

const reliabilityOptions = [
  { label: 'Fast (recommended deterministic checks, 0 extra model calls)', value: 'fast' },
  { label: 'Off (structural/security checks only)', value: 'off' },
  { label: 'Balanced (bounded semantic checks + repair)', value: 'balanced' },
  { label: 'Strict (requires independent verifier; fails closed if unavailable)', value: 'strict' },
]

function statusColor(status: string): 'neutral' | 'info' | 'warning' | 'success' | 'error' {
  switch (status) {
    case 'completed':
      return 'success'
    case 'completed_with_warnings':
    case 'partial':
    case 'waiting_approval':
    case 'paused':
      return 'warning'
    case 'failed':
      return 'error'
    case 'running':
    case 'queued':
    case 'planning':
      return 'info'
    default:
      return 'neutral'
  }
}

async function refresh() {
  await fetchCapabilities()
  if (capabilities.value?.max_model_calls_limit && maxModelCalls.value > capabilities.value.max_model_calls_limit) {
    maxModelCalls.value = capabilities.value.max_model_calls_limit
  }
  if (activeProject.value?.id && capabilities.value?.enabled) {
    await listRuns(activeProject.value.id)
  }
}

async function handleSubmit() {
  if (!activeProject.value?.id || !objective.value.trim() || submitting.value) return
  submitting.value = true
  try {
      const constraints = constraintsText.value
      .split('\n')
      .map(s => s.trim())
      .filter(Boolean)
    const workflow = workMode.value === 'general' ? undefined : {
      mode: workMode.value,
      repo_id: targetRepo.value.trim(),
      ...(workMode.value === 'review'
        ? { pr_number: Number(targetPR.value), autonomy: 'read_only' as const }
        : { autonomy: codingAutonomy.value }),
    }
    const created = await createRun(activeProject.value.id, {
      objective: objective.value.trim(),
      constraints,
      workflow,
      reliability_mode: reliabilityMode.value,
      max_model_calls: capabilities.value?.max_model_calls_limit ? maxModelCalls.value : undefined,
      idempotency_key: `ui-${Date.now()}`,
    })
    if (created) {
      objective.value = ''
      constraintsText.value = ''
      await router.push(`/work/${encodeURIComponent(created.id)}`)
    }
  } finally {
    submitting.value = false
  }
}

watch(
  () => activeProject.value?.id,
  async (pid, previous) => {
    if (previous && pid !== previous) {
      targetRepo.value = ''
      targetPR.value = undefined
      workMode.value = 'general'
    }
    if (pid && capabilities.value?.enabled) {
      await listRuns(pid)
    }
  },
)

onMounted(refresh)
</script>

<template>
  <div class="mx-auto max-w-5xl space-y-6 px-4 py-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-2xl font-semibold tracking-tight">Work</h1>
        <p class="text-sm text-muted">
          Multi-stage durable workflows with explicit budgets, validation reports, and verifiable downloadable artifacts.
        </p>
      </div>
      <div class="flex items-center gap-2">
        <UButton to="/work/integrations" size="xs" variant="outline" icon="i-lucide-key-round">
          Integrations &amp; Vault
        </UButton>
        <UButton to="/work/templates" size="xs" variant="outline" icon="i-lucide-blocks">
          Templates &amp; Builder
        </UButton>
        <UBadge :color="storageMode?.mode === 'local' ? (isLocalOffline ? 'warning' : 'info') : 'neutral'" variant="subtle">
          Storage: {{ storageMode?.mode === 'local' ? (isLocalOffline ? 'Local (Offline)' : 'Local') : 'Hosted' }}
        </UBadge>
        <UBadge :color="onlineConnectors.length > 0 ? 'success' : 'warning'" variant="subtle">
          Devices online: {{ onlineConnectors.length }}
        </UBadge>
      </div>
    </div>

    <UAlert
      v-if="unsupportedServer"
      color="warning"
      variant="subtle"
      icon="i-lucide-info"
      title="Work API unavailable on this server"
      description="This server does not advertise the versioned Work API. Normal Chat continues to work without changes."
    />

    <UAlert
      v-else-if="capabilities && !capabilities.enabled"
      color="neutral"
      variant="subtle"
      icon="i-lucide-shield-alert"
      title="Work mode is currently disabled by server policy"
      description="Contact your administrator or enable workflow execution once required trust gates are configured."
    />

    <UAlert
      v-else-if="capabilities?.enabled && !supportedModes.includes('coding') && !supportedModes.includes('review')"
      color="info"
      variant="subtle"
      icon="i-lucide-info"
      title="Coding and PR review workflows are not available on this server"
      description="General workflows are available. Coding and review appear here after their execution services are configured."
    />

    <UAlert
      v-if="storageMode?.mode === 'local' && isLocalOffline"
      color="warning"
      variant="subtle"
      icon="i-lucide-wifi-off"
      title="Local project storage is offline"
      description="Durable local Work pauses safely rather than copying private content to hosted storage. Reconnect your local connector to submit or resume runs."
    />

    <UAlert
      v-if="error"
      color="error"
      variant="subtle"
      icon="i-lucide-alert-circle"
      :title="error"
    />

    <UCard v-if="capabilities?.enabled">
      <template #header>
        <div class="flex items-center justify-between">
          <h2 class="text-base font-medium">New Workflow Run</h2>
          <span v-if="activeProject" class="text-xs text-muted">Project: {{ activeProject.name }}</span>
        </div>
      </template>

      <form class="space-y-4" @submit.prevent="handleSubmit">
        <div class="grid gap-4 sm:grid-cols-2">
          <UFormField label="Workflow Mode">
            <USelect
              v-model="workMode"
              :items="workModeOptions"
              value-key="value"
              label-key="label"
              :disabled="isLocalOffline"
            />
          </UFormField>
        </div>

        <div v-if="workMode !== 'general'" class="grid gap-4 sm:grid-cols-2">
          <UFormField label="Target Repository (local label or immutable Git repo ID)">
            <UInput v-model="targetRepo" placeholder="e.g., demo-repo or gh-repo-123456" :disabled="isLocalOffline" required />
          </UFormField>
          <UFormField v-if="workMode === 'review'" label="Pull Request Number">
            <UInput v-model.number="targetPR" type="number" min="1" step="1" placeholder="e.g., 42" :disabled="isLocalOffline" required />
          </UFormField>
        </div>

        <p v-if="workMode === 'coding'" class="text-xs text-muted">
          This mode proposes a patch from inspected code. It does not apply edits or run tests.
        </p>
        <p v-if="workMode === 'review'" class="text-xs text-muted">
          This mode reads the selected PR snapshot and drafts a report. Review findings before sharing them.
        </p>

        <UFormField label="Objective" required>
          <UTextarea
            v-model="objective"
            :rows="3"
            placeholder="Describe the concrete goal and deliverables (e.g., inspect repository, generate tasks, and package as ZIP)."
            :disabled="isLocalOffline"
          />
        </UFormField>

        <details class="rounded-lg border border-default p-3">
          <summary class="cursor-pointer font-medium">Advanced settings</summary>
          <div class="mt-4 space-y-4">
          <UFormField label="Constraints (optional, one per line)">
            <UTextarea v-model="constraintsText" :rows="2" placeholder="e.g., Cite observed file paths only" :disabled="isLocalOffline" />
          </UFormField>
          <div class="grid gap-4 sm:grid-cols-2">
          <UFormField label="Reliability Mode">
            <USelect
              v-model="reliabilityMode"
              :items="reliabilityOptions"
              value-key="value"
              label-key="label"
              :disabled="isLocalOffline"
            />
          </UFormField>

          <UFormField v-if="capabilities?.max_model_calls_limit" label="Max Model Calls">
            <UInput
              v-model.number="maxModelCalls"
              type="number"
              min="1"
              :max="capabilities?.max_model_calls_limit || 40"
              :disabled="isLocalOffline"
            />
          </UFormField>
          </div>
          </div>
        </details>

        <div class="flex items-center justify-between pt-2">
          <p class="text-xs text-muted">
            Plan acceptance never grants future side effects; external mutations require explicit single-use approval.
          </p>
          <UButton
            type="submit"
            icon="i-lucide-play"
            :loading="submitting"
            :disabled="!objective.trim() || !activeProject?.id || isLocalOffline || (capabilities?.max_model_calls_limit && (!Number.isInteger(maxModelCalls) || maxModelCalls < 1 || maxModelCalls > capabilities.max_model_calls_limit)) || (workMode !== 'general' && (!targetRepo.trim() || !supportedModes.includes(workMode))) || (workMode === 'review' && (!Number.isInteger(Number(targetPR)) || Number(targetPR) < 1))"
          >
            Create Run
          </UButton>
        </div>
      </form>
    </UCard>

    <UCard>
      <template #header>
        <div class="flex items-center justify-between">
          <h2 class="text-base font-medium">Project Runs</h2>
          <UButton variant="ghost" size="xs" icon="i-lucide-refresh-cw" :loading="loading" @click="refresh">
            Refresh
          </UButton>
        </div>
      </template>

      <div v-if="loading && runs.length === 0" class="py-8 text-center text-sm text-muted">
        Loading workflow runs...
      </div>

      <div v-else-if="runs.length === 0" class="py-8 text-center text-sm text-muted">
        No workflow runs in this project yet.
      </div>

      <ul v-else class="divide-y divide-default">
        <li
          v-for="run in runs"
          :key="run.id"
          class="flex flex-wrap items-center justify-between gap-3 py-3"
        >
          <div class="min-w-0 flex-1">
            <NuxtLink
              :to="`/work/${encodeURIComponent(run.id)}`"
              class="block truncate font-medium hover:underline"
            >
              {{ run.snapshot.objective }}
            </NuxtLink>
            <p class="mt-0.5 text-xs text-muted">
              {{ run.id }} · Validation: {{ run.validation_status }} · Coverage: {{ run.source_coverage }} · Mode: {{ run.snapshot.reliability_policy.mode }}
            </p>
          </div>
          <div class="flex items-center gap-2">
            <UBadge :color="statusColor(run.status)" variant="subtle">
              {{ run.status }}
            </UBadge>
            <UButton
              size="xs"
              variant="outline"
              :to="`/work/${encodeURIComponent(run.id)}`"
            >
              Inspect
            </UButton>
          </div>
        </li>
      </ul>
    </UCard>
  </div>
</template>
