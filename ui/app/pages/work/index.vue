<script setup lang="ts">
import type { SecretMetadata } from '~/composables/useWorkflow'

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
  listSecrets,
} = useWorkflow()

const projectSecrets = ref<SecretMetadata[]>([])
const activeGitHubCredentials = computed(() => projectSecrets.value.filter(secret => secret.provider === 'github' && secret.status === 'active'))
const specializedModeMessage = computed(() => activeGitHubCredentials.value.length > 0
  ? `This project has ${activeGitHubCredentials.value.length} active GitHub credential${activeGitHubCredentials.value.length === 1 ? '' : 's'}. Credentials authorize access, but this server has not registered the coding session and live PR review execution services. Coding and review runs cannot start here yet.`
  : 'This server has not registered coding session and live PR review execution services. A GitHub credential is also needed for GitHub access, but adding one alone cannot enable these modes.')

const objective = ref('')
const constraintsText = ref('')
const workMode = ref<'general' | 'coding' | 'review'>('general')
const codingAutonomy = ref<'suggest'>('suggest')
const targetRepo = ref('')
const targetPR = ref<number | undefined>()
const reliabilityMode = ref<'off' | 'fast' | 'balanced' | 'strict'>('fast')
const maxModelCalls = ref(40)
const contextMode = ref<'default' | 'auto' | 'fixed'>('auto')
const contextMaxTokens = ref(0)
const contextChoices = [4096, 8192, 16384, 32768, 65536, 131072]
const submitting = ref(false)
const createRunOpen = ref(false)
const submitError = ref('')
watch(createRunOpen, open => { if (open) submitError.value = '' })

const allWorkModeOptions = [
  { label: 'General workflow', value: 'general' },
  { label: 'Coding patch proposal', value: 'coding' },
  { label: 'PR review draft', value: 'review' },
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
const canCreateRun = computed(() => capabilities.value?.enabled && capabilities.value.execution_available !== false && !!activeProject.value?.id && !isLocalOffline.value)

const reliabilityOptions = [
  { label: 'Fast', value: 'fast' },
  { label: 'Off', value: 'off' },
  { label: 'Balanced', value: 'balanced' },
  { label: 'Strict', value: 'strict' },
]
const reliabilityDescriptions: Record<typeof reliabilityMode.value, string> = {
  fast: 'Recommended. Deterministic checks with no extra model calls.',
  off: 'Structural and security checks only.',
  balanced: 'Bounded semantic checks and repair.',
  strict: 'Requires an independent verifier; fails if one is unavailable.',
}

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
    const projectId = activeProject.value.id
    const [, secrets] = await Promise.all([listRuns(projectId), listSecrets(projectId)])
    if (activeProject.value?.id === projectId) projectSecrets.value = secrets
  } else {
    projectSecrets.value = []
  }
}

async function handleSubmit() {
  if (!activeProject.value?.id || !objective.value.trim() || submitting.value) return
  submitting.value = true
  submitError.value = ''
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
      context_mode: contextMode.value,
      context_max_tokens: contextMode.value === 'default' ? 0 : contextMaxTokens.value,
      max_model_calls: capabilities.value?.max_model_calls_limit ? maxModelCalls.value : undefined,
      idempotency_key: `ui-${Date.now()}`,
    })
    if (created) {
      createRunOpen.value = false
      objective.value = ''
      constraintsText.value = ''
      await router.push(`/work/${encodeURIComponent(created.id)}`)
    } else {
      submitError.value = error.value || 'Could not create the run.'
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
      const [, secrets] = await Promise.all([listRuns(pid), listSecrets(pid)])
      if (activeProject.value?.id === pid) projectSecrets.value = secrets
    } else {
      projectSecrets.value = []
    }
  },
)

watch([contextMode, contextMaxTokens], () => {
  if (import.meta.client) localStorage.setItem('lma-work-context', JSON.stringify({ mode: contextMode.value, max: contextMaxTokens.value }))
})
onMounted(() => {
  try {
    const saved = JSON.parse(localStorage.getItem('lma-work-context') || '{}')
    if (['default', 'auto', 'fixed'].includes(saved.mode)) contextMode.value = saved.mode
    if ([0, ...contextChoices].includes(Number(saved.max))) contextMaxTokens.value = Number(saved.max)
  } catch { /* Keep defaults when local settings are unavailable. */ }
  refresh()
})
</script>

<template>
  <div class="mx-auto min-w-0 max-w-5xl space-y-5 px-3 py-5 sm:space-y-6 sm:px-6 sm:py-8">
    <div class="space-y-4 sm:flex sm:items-start sm:justify-between sm:gap-4 sm:space-y-0">
      <div class="min-w-0">
        <h1 class="text-2xl font-semibold tracking-tight">Work</h1>
        <p class="mt-1 max-w-2xl text-sm text-muted">
          Multi-stage durable workflows with explicit budgets, validation reports, and verifiable downloadable artifacts.
        </p>
      </div>
      <div class="shrink-0 sm:flex sm:justify-end">
        <UButton
          v-if="capabilities?.enabled"
          class="w-full justify-center sm:w-auto"
          icon="i-lucide-plus"
          :disabled="!canCreateRun"
          @click="createRunOpen = true"
        >
          New run
        </UButton>
      </div>
    </div>
    <div class="space-y-3">
      <div class="grid grid-cols-1 gap-2 min-[420px]:grid-cols-2 sm:flex sm:flex-wrap">
        <UButton to="/work/integrations" size="xs" variant="outline" icon="i-lucide-key-round">
          Integrations &amp; Vault
        </UButton>
        <UButton to="/work/templates" size="xs" variant="outline" icon="i-lucide-blocks">
          Templates &amp; Builder
        </UButton>
      </div>
      <div class="flex flex-wrap items-center gap-2">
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
      v-else-if="capabilities?.execution_available === false"
      color="warning"
      variant="subtle"
      icon="i-lucide-circle-pause"
      title="Workflow execution is unavailable"
      :description="capabilities.execution_unavailable_reason || 'This server cannot start workflow runs yet.'"
    />

    <UAlert
      v-else-if="capabilities?.enabled && !supportedModes.includes('coding') && !supportedModes.includes('review')"
      color="info"
      variant="subtle"
      icon="i-lucide-info"
      title="Coding and PR review workflows are not available on this server"
      :description="specializedModeMessage"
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

    <UCard>
      <template #header>
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="min-w-0">
            <h2 class="text-base font-medium">Project runs</h2>
            <p v-if="activeProject" class="truncate text-xs text-muted">{{ activeProject.name }}</p>
          </div>
          <UButton variant="ghost" size="xs" icon="i-lucide-refresh-cw" :loading="loading" @click="refresh">
            Refresh
          </UButton>
        </div>
      </template>

      <div v-if="loading && runs.length === 0" class="py-8 text-center text-sm text-muted">
        Loading workflow runs...
      </div>

      <div v-else-if="runs.length === 0" class="flex flex-col items-center gap-3 px-4 py-12 text-center">
        <div class="flex size-12 items-center justify-center rounded-full bg-elevated">
          <UIcon name="i-lucide-workflow" class="size-6 text-muted" />
        </div>
        <div>
          <p class="font-medium">No runs in this project yet</p>
          <p class="mt-1 text-sm text-muted">Create a workflow run to start work in this project.</p>
        </div>
        <UButton
          v-if="capabilities?.enabled"
          icon="i-lucide-plus"
          :disabled="!canCreateRun"
          @click="createRunOpen = true"
        >
          New run
        </UButton>
      </div>

      <ul v-else class="divide-y divide-default">
        <li
          v-for="run in runs"
          :key="run.id"
          class="space-y-3 py-4 sm:flex sm:items-center sm:justify-between sm:gap-4 sm:space-y-0"
        >
          <div class="min-w-0 flex-1 space-y-2">
            <NuxtLink
              :to="`/work/${encodeURIComponent(run.id)}`"
              class="block break-words font-medium hover:underline sm:line-clamp-2"
            >
              {{ run.snapshot.objective }}
            </NuxtLink>
            <div class="flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted">
              <span>Validation: {{ run.validation_status.replaceAll('_', ' ') }}</span>
              <span>Coverage: {{ run.source_coverage.replaceAll('_', ' ') }}</span>
              <span>Mode: {{ run.snapshot.reliability_policy.mode }}</span>
            </div>
            <p class="truncate font-mono text-[11px] text-dimmed" :title="run.id">{{ run.id }}</p>
          </div>
          <div class="flex items-center justify-between gap-2 sm:shrink-0 sm:justify-end">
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

    <UModal
      v-model:open="createRunOpen"
      title="New workflow run"
      :description="activeProject ? `Project: ${activeProject.name}` : 'Select a project to create a run.'"
      :ui="{ content: 'sm:max-w-2xl' }"
    >
      <template #body>
        <form class="max-h-[calc(100dvh-9rem)] min-w-0 space-y-5 overflow-y-auto pr-1 sm:max-h-[min(75vh,48rem)]" @submit.prevent="handleSubmit">
          <UAlert v-if="submitError" color="error" variant="subtle" icon="i-lucide-alert-circle" :title="submitError" />
          <UFormField label="Workflow mode">
            <USelect v-model="workMode" :items="workModeOptions" value-key="value" label-key="label" class="w-full" :disabled="isLocalOffline" />
          </UFormField>

          <div v-if="workMode !== 'general'" class="grid gap-4 sm:grid-cols-2">
            <UFormField label="Target repository" required>
              <UInput v-model="targetRepo" placeholder="Repository label or Git ID" class="w-full" :disabled="isLocalOffline" required />
            </UFormField>
            <UFormField v-if="workMode === 'review'" label="Pull request number" required>
              <UInput v-model.number="targetPR" type="number" min="1" step="1" placeholder="e.g. 42" class="w-full" :disabled="isLocalOffline" required />
            </UFormField>
          </div>
          <p v-if="workMode === 'coding'" class="text-xs text-muted">Proposes a patch from inspected code. It does not apply edits or run tests.</p>
          <p v-if="workMode === 'review'" class="text-xs text-muted">Reads the selected PR snapshot and drafts a report for your review.</p>

          <UFormField label="Objective" required>
            <UTextarea
              v-model="objective"
              :rows="4"
              class="w-full"
              autofocus
              required
              placeholder="Describe the goal and what the run should deliver."
              :disabled="isLocalOffline"
            />
          </UFormField>

          <details class="group rounded-lg border border-default bg-elevated/30">
            <summary class="flex cursor-pointer list-none items-center justify-between gap-3 px-4 py-3 [&::-webkit-details-marker]:hidden">
              <span class="flex items-center gap-2 font-medium">
                <UIcon name="i-lucide-sliders-horizontal" class="size-4 text-muted" />
                Advanced settings
              </span>
              <UIcon name="i-lucide-chevron-down" class="size-4 text-muted transition-transform group-open:rotate-180" />
            </summary>
            <div class="space-y-4 border-t border-default px-4 py-4">
              <UFormField label="Constraints" description="Optional. Enter one constraint per line.">
                <UTextarea v-model="constraintsText" :rows="3" class="w-full" placeholder="e.g. Cite observed file paths only" :disabled="isLocalOffline" />
              </UFormField>
              <div class="grid gap-4 sm:grid-cols-2">
                <UFormField label="Reliability mode">
                  <USelect v-model="reliabilityMode" :items="reliabilityOptions" value-key="value" label-key="label" class="w-full" :disabled="isLocalOffline" />
                  <p class="mt-1.5 text-xs text-muted">{{ reliabilityDescriptions[reliabilityMode] }}</p>
                </UFormField>
                <UFormField v-if="capabilities?.max_model_calls_limit" label="Maximum model calls" :description="`Server limit: ${capabilities.max_model_calls_limit}`">
                  <UInput v-model.number="maxModelCalls" type="number" min="1" :max="capabilities.max_model_calls_limit" class="w-full" :disabled="isLocalOffline" />
                </UFormField>
              </div>
              <div class="grid gap-4 sm:grid-cols-2">
                <UFormField label="Model context allocation" description="Applies to every model call in this run.">
                  <USelect v-model="contextMode" :items="[{ label: 'Ollama default', value: 'default' }, { label: 'Auto: grow when needed', value: 'auto' }, { label: 'Fixed size', value: 'fixed' }]" value-key="value" label-key="label" class="w-full" :disabled="isLocalOffline" />
                </UFormField>
                <UFormField v-if="contextMode !== 'default'" :label="contextMode === 'auto' ? 'Maximum context' : 'Context size'">
                  <USelect v-model.number="contextMaxTokens" :items="[{ label: 'Recommended for the device', value: 0 }, ...contextChoices.map(size => ({ label: `${size.toLocaleString()} tokens`, value: size }))]" value-key="value" label-key="label" class="w-full" :disabled="isLocalOffline" />
                </UFormField>
              </div>
            </div>
          </details>

          <div class="flex flex-col gap-3 border-t border-default pt-4 sm:flex-row sm:items-center sm:justify-between">
            <p class="max-w-sm text-xs text-muted">External changes require explicit approval during the run.</p>
            <div class="flex flex-wrap justify-end gap-2">
              <UButton color="neutral" variant="ghost" :disabled="submitting" @click="createRunOpen = false">Cancel</UButton>
              <UButton
                type="submit"
                icon="i-lucide-play"
                :loading="submitting"
                :disabled="!objective.trim() || !activeProject?.id || isLocalOffline || (capabilities?.max_model_calls_limit && (!Number.isInteger(maxModelCalls) || maxModelCalls < 1 || maxModelCalls > capabilities.max_model_calls_limit)) || (workMode !== 'general' && (!targetRepo.trim() || !supportedModes.includes(workMode))) || (workMode === 'review' && (!Number.isInteger(Number(targetPR)) || Number(targetPR) < 1))"
              >
                Create run
              </UButton>
            </div>
          </div>
        </form>
      </template>
    </UModal>
  </div>
</template>
