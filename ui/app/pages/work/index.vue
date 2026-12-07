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
const codingAutonomy = ref<'read_only' | 'suggest' | 'implement' | 'autonomous'>('suggest')
const targetRepo = ref('')
const targetPR = ref('')
const reliabilityMode = ref<'off' | 'fast' | 'balanced' | 'strict'>('fast')
const maxModelCalls = ref(20)
const submitting = ref(false)

const workModeOptions = [
  { label: 'General Workflow (research, docs, data, repo tasks)', value: 'general' },
  { label: 'Isolated Coding (patch / implement / test in sandbox)', value: 'coding' },
  { label: 'Agentic PR Code Review (read-only evidence audit)', value: 'review' },
]

const autonomyOptions = [
  { label: 'Read-only (no edits)', value: 'read_only' },
  { label: 'Suggest (default: unified diff patch only)', value: 'suggest' },
  { label: 'Implement (approved edits in isolated session)', value: 'implement' },
  { label: 'Autonomous (bounded edit/test/repair in isolation)', value: 'autonomous' },
]

watch(workMode, (m) => {
  if (m === 'review') codingAutonomy.value = 'read_only'
  else if (m === 'coding') codingAutonomy.value = 'suggest'
})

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
    if (workMode.value !== 'general') {
      constraints.push(`work_mode=${workMode.value}`, `autonomy=${codingAutonomy.value}`)
      if (targetRepo.value.trim()) constraints.push(`repo=${targetRepo.value.trim()}`)
      if (workMode.value === 'review' && targetPR.value.trim()) constraints.push(`pr=${targetPR.value.trim()}`)
    }
    const created = await createRun(activeProject.value.id, {
      objective: objective.value.trim(),
      constraints,
      reliability_mode: reliabilityMode.value,
      budget: { max_model_calls: maxModelCalls.value },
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
  async (pid) => {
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
          <UFormField v-if="workMode !== 'general'" label="Autonomy Level (remote writes require separate approval)">
            <USelect
              v-model="codingAutonomy"
              :items="autonomyOptions"
              value-key="value"
              label-key="label"
              :disabled="isLocalOffline || workMode === 'review'"
            />
          </UFormField>
        </div>

        <div v-if="workMode !== 'general'" class="grid gap-4 sm:grid-cols-2">
          <UFormField label="Target Repository (local label or immutable Git repo ID)">
            <UInput v-model="targetRepo" placeholder="e.g., demo-repo or gh-repo-123456" :disabled="isLocalOffline" />
          </UFormField>
          <UFormField v-if="workMode === 'review'" label="Pull Request Number">
            <UInput v-model="targetPR" placeholder="e.g., 42" :disabled="isLocalOffline" />
          </UFormField>
        </div>

        <UFormField label="Objective" required>
          <UTextarea
            v-model="objective"
            :rows="3"
            placeholder="Describe the concrete goal and deliverables (e.g., inspect repository, generate tasks, and package as ZIP)."
            :disabled="isLocalOffline"
          />
        </UFormField>

        <UFormField label="Constraints (optional, one per line)">
          <UTextarea
            v-model="constraintsText"
            :rows="2"
            placeholder="e.g., Cite observed file paths only&#10;Do not modify repository files"
            :disabled="isLocalOffline"
          />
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

          <UFormField label="Max Model Calls">
            <UInput
              v-model.number="maxModelCalls"
              type="number"
              min="1"
              max="100"
              :disabled="isLocalOffline"
            />
          </UFormField>
        </div>

        <div class="flex items-center justify-between pt-2">
          <p class="text-xs text-muted">
            Plan acceptance never grants future side effects; external mutations require explicit single-use approval.
          </p>
          <UButton
            type="submit"
            icon="i-lucide-play"
            :loading="submitting"
            :disabled="!objective.trim() || !activeProject?.id || isLocalOffline"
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
