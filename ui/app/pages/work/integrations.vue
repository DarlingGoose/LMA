<script setup lang="ts">
import type { EventSubscription, GitHubRepository, SecretMetadata } from '~/composables/useWorkflow'

const { activeProject, storageMode } = useWorkspaceContext()
const {
  error,
  listSecrets,
  createSecret,
  updateSecret,
  listGitHubRepositories,
  revokeSecret,
  listEventSubscriptions,
  upsertEventSubscription,
} = useWorkflow()

const secrets = ref<SecretMetadata[]>([])
const subscriptions = ref<EventSubscription[]>([])
const savingSecret = ref(false)
const savingSub = ref(false)
const statusMessage = ref('')
const route = useRoute()
const activeSection = computed(() => route.query.section === 'automation' ? 'automation' : 'git')
const sections = [
  { id: 'git', label: 'Credentials & Git', icon: 'i-lucide-key-round' },
  { id: 'automation', label: 'Event automation', icon: 'i-lucide-webhook' },
] as const

function selectSection(section: 'git' | 'automation') {
  navigateTo({ path: '/work/integrations', query: { section } })
  statusMessage.value = ''
}

const operationOptions = [
  { id: 'git.repo.inspect', label: 'Inspect repository', description: 'Read repository identity and branch protections.' },
  { id: 'git.pr.snapshot', label: 'Read pull request', description: 'Read changed files and checks for a pull request.' },
  { id: 'git.branch.push', label: 'Push feature branch', description: 'Push a verified run-owned branch; requires approval.' },
  { id: 'git.pr.create', label: 'Create pull request', description: 'Open a draft pull request; requires approval.' },
  { id: 'pr.review.create', label: 'Publish review', description: 'Post a pull request review; requires a separate grant.' },
] as const

function toggleOperation(operation: string, selected: boolean) {
  credOperations.value = selected
    ? [...new Set([...credOperations.value, operation])]
    : credOperations.value.filter(item => item !== operation)
}

// Write-only credential form (masked input, never persisted to browser storage, cleared immediately on submit/error).
const credProvider = ref('github')
const isGitHubCredential = computed(() => credProvider.value.trim().toLowerCase() === 'github')
const credOrigin = ref('https://github.com')
const credTargets = ref<string[]>([])
const credOperations = ref<string[]>(['git.repo.inspect', 'pr.review.create'])
const credSecretValue = ref('')
const repositories = ref<GitHubRepository[] | null>(null)
const loadingRepositories = ref(false)
const repositorySearch = ref('')
const visibleRepositories = computed(() => repositories.value?.filter(repo =>
  repo.full_name.toLowerCase().includes(repositorySearch.value.trim().toLowerCase()),
) ?? [])

const editingSecretId = ref('')
const editingVersion = ref(0)
const editingOrigins = ref<string[]>([])
const editingTargets = ref<string[]>([])
const editingOperations = ref<string[]>([])
const otherEditingOperations = computed(() => editingOperations.value.filter(operation =>
  !operationOptions.some(option => option.id === operation),
))
const editingToken = ref('')
const editingRepositories = ref<GitHubRepository[] | null>(null)
const editingRepositorySearch = ref('')
const loadingEditRepositories = ref(false)
const savingEdit = ref(false)
const visibleEditRepositories = computed(() => editingRepositories.value?.filter(repo =>
  repo.full_name.toLowerCase().includes(editingRepositorySearch.value.trim().toLowerCase()),
) ?? [])

watch(editingToken, () => { editingRepositories.value = null })

function startEditing(secret: SecretMetadata) {
  if (savingEdit.value) return
  editingSecretId.value = secret.id
  editingVersion.value = secret.version
  editingOrigins.value = [...secret.allowed_origins]
  editingTargets.value = [...secret.allowed_targets]
  editingOperations.value = [...secret.allowed_operations]
  editingToken.value = ''
  editingRepositories.value = null
  editingRepositorySearch.value = ''
  statusMessage.value = ''
}

function stopEditing() {
  editingSecretId.value = ''
  editingToken.value = ''
  editingRepositories.value = null
}

function toggleEditingOperation(operation: string, selected: boolean) {
  editingOperations.value = selected
    ? [...new Set([...editingOperations.value, operation])]
    : editingOperations.value.filter(item => item !== operation)
}

function toggleEditingRepository(repoID: number, selected: boolean) {
  const id = String(repoID)
  editingTargets.value = selected
    ? [...new Set([...editingTargets.value, id])]
    : editingTargets.value.filter(target => target !== id)
}

async function discoverEditRepositories() {
  if (!activeProject.value?.id || !editingToken.value.trim()) return
  const projectId = activeProject.value.id
  const token = editingToken.value
  loadingEditRepositories.value = true
  try {
    const found = await listGitHubRepositories(projectId, token)
    if (editingToken.value === token && activeProject.value?.id === projectId) editingRepositories.value = found
  } finally {
    loadingEditRepositories.value = false
  }
}

async function handleUpdateSecret() {
  if (!activeProject.value?.id || !editingSecretId.value) return
  savingEdit.value = true
  statusMessage.value = ''
  const replacementToken = editingToken.value
  editingToken.value = ''
  try {
    const updated = await updateSecret(activeProject.value.id, editingSecretId.value, {
      expected_version: editingVersion.value,
      allowed_origins: [...new Set(editingOrigins.value.map(item => item.trim()).filter(Boolean))],
      allowed_targets: [...new Set(editingTargets.value.map(item => item.trim()).filter(Boolean))],
      allowed_operations: editingOperations.value,
      ...(replacementToken ? { secret_value: replacementToken } : {}),
    })
    if (updated) {
      statusMessage.value = `Updated credential ${updated.id}.`
      stopEditing()
      await refresh()
    }
  } finally {
    savingEdit.value = false
  }
}

watch(credSecretValue, () => { repositories.value = null })

async function discoverRepositories() {
  if (!activeProject.value?.id || !credSecretValue.value.trim()) return
  const projectId = activeProject.value.id
  const token = credSecretValue.value
  loadingRepositories.value = true
  try {
    const found = await listGitHubRepositories(projectId, token)
    if (credSecretValue.value === token && activeProject.value?.id === projectId) repositories.value = found
  } finally {
    loadingRepositories.value = false
  }
}

function toggleRepository(repoID: number, selected: boolean) {
  const id = String(repoID)
  credTargets.value = selected
    ? [...new Set([...credTargets.value, id])]
    : credTargets.value.filter(target => target !== id)
}

// Event subscription form (disabled by default; independent opt-ins).
const subRepoId = ref('')
const subActors = ref<string[]>([])
const subEnabled = ref(false)
const subAutoComment = ref(false)
const subAllowFix = ref(false)
const subWebhookSecret = ref('')

async function refresh() {
  if (!activeProject.value?.id) return
  const [secList, subList] = await Promise.all([
    listSecrets(activeProject.value.id),
    listEventSubscriptions(activeProject.value.id),
  ])
  secrets.value = secList
  subscriptions.value = subList
}

async function handleCreateSecret() {
  if (!activeProject.value?.id || !credSecretValue.value.trim()) return
  savingSecret.value = true
  statusMessage.value = ''
  const rawSecret = credSecretValue.value
  // Clear secret input immediately so it never lingers in component state.
  credSecretValue.value = ''
  try {
    const created = await createSecret(activeProject.value.id, {
      provider: credProvider.value.trim(),
      storage_mode: storageMode.value?.mode === 'local' ? 'local' : 'hosted',
      allowed_origins: [credOrigin.value.trim()],
      allowed_targets: [...new Set(credTargets.value.map(s => s.trim()).filter(Boolean))],
      allowed_operations: credOperations.value,
      secret_value: rawSecret,
    })
    if (created) {
      statusMessage.value = `Stored encrypted credential ${created.id} (write-only; raw token is never displayed).`
      await refresh()
    }
  } finally {
    savingSecret.value = false
  }
}

async function handleRevoke(secretId: string) {
  if (!activeProject.value?.id) return
  if (await revokeSecret(activeProject.value.id, secretId)) {
    statusMessage.value = `Revoked credential ${secretId}.`
    await refresh()
  }
}

async function handleSaveSubscription() {
  if (!activeProject.value?.id || !subRepoId.value.trim() || !subWebhookSecret.value.trim()) return
  savingSub.value = true
  statusMessage.value = ''
  const rawWhSecret = subWebhookSecret.value
  subWebhookSecret.value = ''
  try {
    const saved = await upsertEventSubscription(activeProject.value.id, {
      provider: 'github',
      repo_immutable_id: subRepoId.value.trim(),
      allowed_events: ['pull_request.opened', 'pull_request.synchronize', 'issue_comment.created'],
      allowed_actors: [...new Set(subActors.value.map(s => s.trim()).filter(Boolean))],
      template_id: 'review.pr_evidence_audit',
      template_version: '1.0.0',
      enabled: subEnabled.value,
      allow_auto_comment: subAutoComment.value,
      allow_fix_command: subAllowFix.value,
      allow_fork_tests: false,
      webhook_secret: rawWhSecret,
    })
    if (saved) {
      statusMessage.value = `Saved event subscription ${saved.id} (enabled=${saved.enabled}).`
      await refresh()
    }
  } finally {
    savingSub.value = false
  }
}

watch(() => activeProject.value?.id, refresh)
onMounted(refresh)
</script>

<template>
  <div class="mx-auto max-w-5xl space-y-6 px-4 py-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex items-center gap-2">
        <UButton to="/work" variant="ghost" size="sm" icon="i-lucide-arrow-left">
          Work
        </UButton>
        <div>
          <h1 class="text-2xl font-semibold tracking-tight">Work integrations</h1>
          <p class="text-sm text-muted">
            Configure scoped project credentials and opt-in event automation.
          </p>
        </div>
      </div>
      <UBadge variant="subtle" color="neutral">
        Branch prefix: lma/&lt;run-id&gt;-&lt;slug&gt; (main/default/protected always blocked)
      </UBadge>
    </div>

    <UAlert
      v-if="error"
      color="error"
      variant="subtle"
      icon="i-lucide-alert-circle"
      title="Integration request failed"
      :description="error"
    />

    <UAlert
      v-if="statusMessage"
      color="success"
      variant="subtle"
      icon="i-lucide-shield-check"
      :title="statusMessage"
    />

    <nav aria-label="Work integration settings" class="flex flex-wrap gap-2 border-b border-default pb-3">
      <UButton
        v-for="section in sections"
        :key="section.id"
        :icon="section.icon"
        :variant="activeSection === section.id ? 'solid' : 'ghost'"
        :color="activeSection === section.id ? 'primary' : 'neutral'"
        :aria-current="activeSection === section.id ? 'page' : undefined"
        @click="selectSection(section.id)"
      >
        {{ section.label }}
      </UButton>
    </nav>

    <template v-if="activeSection === 'git'">
      <UAlert
        color="info"
        variant="subtle"
        icon="i-lucide-lock"
        title="Credential scope"
        description="Credential values are write-only and never sent to models or browser responses. Each credential is limited to a provider, HTTPS origin, resource IDs, and operations. GitHub repository discovery sends the entered token to GitHub through this server. Other providers require a server-side adapter before their credentials can be used."
      />

      <p class="mt-2 text-xs text-muted">This Work vault currently keeps encrypted credentials in server memory. Credentials must be added again after a server restart.</p>

    <UCard>
      <template #header>
        <h2 class="text-base font-medium">Add Scoped Credential (Write-Only)</h2>
      </template>

      <div class="grid gap-4 sm:grid-cols-2">
        <UFormField label="Provider">
          <UInput v-model="credProvider" placeholder="github" />
        </UFormField>
        <UFormField label="Canonical HTTPS Origin">
          <UInput v-model="credOrigin" placeholder="https://github.com" />
        </UFormField>
      </div>

      <UFormField label="Secret value (write-only)" description="Cleared immediately after saving. GitHub tokens can also be used to list accessible repositories." class="mt-4">
        <UInput
          v-model="credSecretValue"
          type="password"
          autocomplete="off"
          :placeholder="isGitHubCredential ? 'Fine-grained PAT or GitHub App installation token' : 'API key or bearer token'"
        />
      </UFormField>

      <div v-if="isGitHubCredential" class="mt-4">
        <div class="mb-4 flex flex-wrap items-center gap-3">
          <UButton
            icon="i-lucide-list"
            variant="outline"
            :loading="loadingRepositories"
            :disabled="!activeProject?.id || !credSecretValue.trim() || credProvider.trim().toLowerCase() !== 'github' || credOrigin.trim() !== 'https://github.com'"
            @click="discoverRepositories"
          >
            List repositories using token
          </UButton>
          <span class="text-xs text-muted">Select the repositories this credential can access before storing it.</span>
        </div>
        <div v-if="repositories !== null" class="mb-4 rounded-lg border border-default p-3">
          <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
            <p class="text-sm font-medium">Repositories available to this token ({{ repositories.length }})</p>
            <UInput v-model="repositorySearch" icon="i-lucide-search" placeholder="Filter repositories" aria-label="Filter repositories" size="sm" />
          </div>
          <p v-if="repositories.length === 0" class="text-sm text-muted">GitHub returned no accessible repositories for this token.</p>
          <p v-else-if="visibleRepositories.length === 0" class="text-sm text-muted">No repositories match this filter.</p>
          <div v-else class="max-h-72 space-y-2 overflow-y-auto">
            <div v-for="repo in visibleRepositories" :key="repo.id" class="rounded-md border border-default p-2">
              <UCheckbox
                :model-value="credTargets.includes(String(repo.id))"
                :label="repo.full_name"
                :description="`${repo.private ? 'Private' : 'Public'} · GitHub ID ${repo.id}`"
                @update:model-value="toggleRepository(repo.id, $event === true)"
              />
            </div>
          </div>
        </div>
        <WorkEditableStringList
          v-model="credTargets"
          label="Allowed immutable repository IDs"
          placeholder="GitHub numeric repository ID"
          empty-message="No repository IDs added yet."
        />
      </div>

      <div v-else class="mt-4">
        <WorkEditableStringList
          v-model="credTargets"
          label="Allowed resource IDs"
          placeholder="Stable resource or account ID"
          empty-message="Add at least one resource ID."
        />
      </div>

      <fieldset class="mt-5 space-y-3">
        <legend class="text-sm font-medium text-default">Allowed operations</legend>
        <p class="text-xs text-muted">Choose the operations this credential may be used for. Write actions still require their own grants and approvals.</p>
        <div v-for="operation in (isGitHubCredential ? operationOptions : [])" :key="operation.id" class="rounded-lg border border-default p-3">
          <UCheckbox
            :model-value="credOperations.includes(operation.id)"
            :label="operation.label"
            :description="`${operation.description} (${operation.id})`"
            @update:model-value="toggleOperation(operation.id, $event === true)"
          />
        </div>
        <WorkEditableStringList
          v-if="!isGitHubCredential"
          v-model="credOperations"
          label="Allowed operation IDs"
          placeholder="provider.operation"
          empty-message="Add at least one operation ID."
        />
      </fieldset>

      <div class="mt-4 flex justify-end">
        <UButton
          icon="i-lucide-key-round"
          :loading="savingSecret"
          :disabled="!activeProject?.id || !credProvider.trim() || !credOrigin.trim() || !credSecretValue.trim() || credOperations.every(operation => !operation.trim()) || credTargets.every(target => !target.trim())"
          @click="handleCreateSecret"
        >
          Store Encrypted Credential
        </UButton>
      </div>
    </UCard>

    <UCard>
      <template #header>
        <h2 class="text-base font-medium">Stored Credentials ({{ secrets.length }})</h2>
      </template>

      <div v-if="secrets.length === 0" class="text-sm text-muted">
        No credentials configured for this project. Local read-only and suggest coding still work without Git credentials.
      </div>
      <div v-else class="divide-y divide-default">
        <div v-for="sec in secrets" :key="sec.id" class="py-4">
          <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="space-y-1 text-sm">
            <div class="flex items-center gap-2">
              <span class="font-medium">{{ sec.provider }}</span>
              <UBadge :color="sec.status === 'active' ? 'success' : 'error'" variant="subtle" size="xs">
                {{ sec.status }}
              </UBadge>
              <UBadge variant="subtle" color="neutral" size="xs">
                {{ sec.storage_mode }} (v{{ sec.version }})
              </UBadge>
            </div>
            <p class="text-xs text-muted">ID: {{ sec.id }}</p>
            <p class="text-xs text-muted">Origins and allowed {{ sec.provider === 'github' ? 'repositories' : 'resources' }}</p>
            <div class="flex flex-wrap gap-1">
              <UBadge v-for="origin in sec.allowed_origins" :key="origin" color="neutral" variant="subtle" size="xs">{{ origin }}</UBadge>
              <UBadge v-for="target in sec.allowed_targets" :key="target" color="info" variant="subtle" size="xs">{{ target }}</UBadge>
            </div>
            <p class="text-xs text-muted">Allowed operations</p>
            <div class="flex flex-wrap gap-1">
              <UBadge v-for="operation in sec.allowed_operations" :key="operation" color="primary" variant="subtle" size="xs">{{ operation }}</UBadge>
            </div>
          </div>
          <div v-if="sec.status === 'active'" class="flex gap-2">
            <UButton size="xs" variant="outline" icon="i-lucide-pencil" @click="startEditing(sec)">Edit</UButton>
            <UButton
              size="xs"
              color="error"
              variant="outline"
              icon="i-lucide-ban"
              @click="handleRevoke(sec.id)"
            >
              Revoke
            </UButton>
          </div>
          </div>

          <div v-if="editingSecretId === sec.id" class="mt-4 space-y-4 rounded-lg border border-default bg-elevated p-4">
            <div>
              <h3 class="font-medium">Edit credential scope</h3>
              <p class="text-xs text-muted">The current token stays encrypted. Enter a replacement token only if you want to rotate it or list its accessible repositories again.</p>
            </div>
            <WorkEditableStringList
              v-model="editingOrigins"
              label="Allowed HTTPS origins"
              placeholder="https://github.com"
              empty-message="Add at least one origin."
            />
            <UFormField label="Replacement token" description="Optional. Cleared after saving or if the request fails.">
              <UInput v-model="editingToken" type="password" autocomplete="off" placeholder="Leave empty to keep the current token" />
            </UFormField>
            <UButton
              v-if="sec.provider === 'github'"
              variant="outline"
              icon="i-lucide-list"
              :loading="loadingEditRepositories"
              :disabled="!editingToken.trim()"
              @click="discoverEditRepositories"
            >
              List repositories using replacement token
            </UButton>
            <div v-if="editingRepositories !== null" class="rounded-lg border border-default p-3">
              <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
                <p class="text-sm font-medium">Available repositories ({{ editingRepositories.length }})</p>
                <UInput v-model="editingRepositorySearch" icon="i-lucide-search" placeholder="Filter repositories" aria-label="Filter repositories for credential edit" size="sm" />
              </div>
              <p v-if="editingRepositories.length === 0" class="text-sm text-muted">GitHub returned no accessible repositories.</p>
              <p v-else-if="visibleEditRepositories.length === 0" class="text-sm text-muted">No repositories match this filter.</p>
              <div v-else class="max-h-72 space-y-2 overflow-y-auto">
                <div v-for="repo in visibleEditRepositories" :key="repo.id" class="rounded-md border border-default p-2">
                  <UCheckbox
                    :model-value="editingTargets.includes(String(repo.id))"
                    :label="repo.full_name"
                    :description="`${repo.private ? 'Private' : 'Public'} · GitHub ID ${repo.id}`"
                    @update:model-value="toggleEditingRepository(repo.id, $event === true)"
                  />
                </div>
              </div>
            </div>
            <WorkEditableStringList
              v-model="editingTargets"
              :label="sec.provider === 'github' ? 'Allowed immutable repository IDs' : 'Allowed resource IDs'"
              :placeholder="sec.provider === 'github' ? 'GitHub numeric repository ID' : 'Stable resource or account ID'"
              :empty-message="sec.provider === 'github' ? 'Add at least one repository.' : 'Add at least one resource ID.'"
            />
            <fieldset class="space-y-3">
              <legend class="text-sm font-medium text-default">Allowed operations</legend>
              <div v-for="operation in (sec.provider === 'github' ? operationOptions : [])" :key="operation.id" class="rounded-lg border border-default p-3">
                <UCheckbox
                  :model-value="editingOperations.includes(operation.id)"
                  :label="operation.label"
                  :description="`${operation.description} (${operation.id})`"
                  @update:model-value="toggleEditingOperation(operation.id, $event === true)"
                />
              </div>
              <WorkEditableStringList
                v-if="sec.provider !== 'github'"
                v-model="editingOperations"
                label="Allowed operation IDs"
                placeholder="provider.operation"
                empty-message="Add at least one operation ID."
              />
              <div v-if="sec.provider === 'github' && otherEditingOperations.length" class="space-y-2">
                <p class="text-xs text-muted">Other operations already on this credential</p>
                <div v-for="operation in otherEditingOperations" :key="operation" class="flex items-center justify-between gap-2 rounded-lg border border-default p-2 text-sm">
                  <span>{{ operation }}</span>
                  <UButton size="xs" color="error" variant="ghost" icon="i-lucide-x" :aria-label="`Remove ${operation}`" @click="toggleEditingOperation(operation, false)" />
                </div>
              </div>
            </fieldset>
            <div class="flex justify-end gap-2">
              <UButton variant="ghost" color="neutral" @click="stopEditing">Cancel</UButton>
              <UButton
                icon="i-lucide-save"
                :loading="savingEdit"
                :disabled="editingOrigins.every(item => !item.trim()) || editingTargets.every(item => !item.trim()) || editingOperations.every(item => !item.trim())"
                @click="handleUpdateSecret"
              >Save credential</UButton>
            </div>
          </div>
        </div>
      </div>
    </UCard>
    </template>

    <UCard v-else>
      <template #header>
        <h2 class="text-base font-medium">Webhook Event Automation (Opt-In, Disabled by Default)</h2>
      </template>

      <UAlert
        color="warning"
        variant="subtle"
        icon="i-lucide-alert-triangle"
        title="Untrusted Repository Text Warning"
        description="PR descriptions, source code, and comment commands (/lma review, /lma fix) are untrusted data and can never grant permissions or access secrets."
        class="mb-4"
      />

      <div class="grid gap-4 sm:grid-cols-2">
        <UFormField label="Immutable Repository ID">
          <UInput v-model="subRepoId" placeholder="gh-repo-123456" />
        </UFormField>
      </div>

      <div class="mt-4">
        <WorkEditableStringList
          v-model="subActors"
          label="Allowed GitHub actors"
          placeholder="GitHub username"
          empty-message="No actor filter: events from any GitHub sender may be accepted."
        />
      </div>

      <UFormField label="Webhook HMAC-SHA256 Secret (Write-Only)" class="mt-4">
        <UInput v-model="subWebhookSecret" type="password" autocomplete="off" placeholder="whsec_..." />
      </UFormField>

      <div class="mt-4 flex flex-wrap gap-6">
        <USwitch v-model="subEnabled" label="Enable webhook trigger" />
        <USwitch v-model="subAutoComment" label="Auto-publish COMMENT review (independent opt-in)" />
        <USwitch v-model="subAllowFix" label="Allow /lma fix (run-owned branch only)" />
      </div>

      <div class="mt-4 flex justify-end">
        <UButton
          icon="i-lucide-webhook"
          :loading="savingSub"
          :disabled="!activeProject?.id || !subRepoId.trim() || !subWebhookSecret.trim()"
          @click="handleSaveSubscription"
        >
          Save Subscription
        </UButton>
      </div>

      <div v-if="subscriptions.length > 0" class="mt-6 border-t border-default pt-4 space-y-2">
        <h3 class="text-xs font-medium uppercase text-muted">Active &amp; Saved Subscriptions</h3>
        <div v-for="sub in subscriptions" :key="sub.id" class="flex flex-wrap items-center justify-between gap-2 text-xs">
          <div class="space-y-1">
            <span>{{ sub.id }} · repo={{ sub.repo_immutable_id }} · template={{ sub.template_id }}</span>
            <div class="flex flex-wrap gap-1">
              <UBadge v-for="actor in sub.allowed_actors || []" :key="actor" color="neutral" variant="subtle" size="xs">{{ actor }}</UBadge>
            </div>
          </div>
          <UBadge :color="sub.enabled ? 'success' : 'neutral'" variant="subtle" size="xs">
            {{ sub.enabled ? 'Enabled' : 'Disabled' }}
          </UBadge>
        </div>
      </div>
    </UCard>
  </div>
</template>
