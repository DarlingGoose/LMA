<script setup lang="ts">
import type { EventSubscription, SecretMetadata } from '~/composables/useWorkflow'

const { activeProject, storageMode } = useWorkspaceContext()
const {
  error,
  listSecrets,
  createSecret,
  revokeSecret,
  listEventSubscriptions,
  upsertEventSubscription,
} = useWorkflow()

const secrets = ref<SecretMetadata[]>([])
const subscriptions = ref<EventSubscription[]>([])
const savingSecret = ref(false)
const savingSub = ref(false)
const statusMessage = ref('')

// Write-only credential form (masked input, never persisted to browser storage, cleared immediately on submit/error).
const credProvider = ref('github')
const credOrigin = ref('https://github.com')
const credTargets = ref('')
const credOperations = ref('git.repo.inspect, pr.review.create')
const credSecretValue = ref('')

// Event subscription form (disabled by default; independent opt-ins).
const subRepoId = ref('')
const subActors = ref('')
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
      allowed_targets: credTargets.value.split(',').map(s => s.trim()).filter(Boolean),
      allowed_operations: credOperations.value.split(',').map(s => s.trim()).filter(Boolean),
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
      allowed_actors: subActors.value.split(',').map(s => s.trim()).filter(Boolean),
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
          <h1 class="text-2xl font-semibold tracking-tight">Git Integrations, Vault &amp; Automation</h1>
          <p class="text-sm text-muted">
            Write-only encrypted credentials, branch protection policies, and opt-in webhook triggers.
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

    <UAlert
      color="info"
      variant="subtle"
      icon="i-lucide-lock"
      title="Security &amp; Branch Protection Invariants"
      description="Raw tokens stay inside the encrypted broker vault and are never sent to models, sandboxes, or browser responses. Direct pushes to main, master, default, and protected branches cannot be overridden. Configure GitHub branch rulesets requiring PRs with no agent bypass before enabling remote writes."
    />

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
        <UFormField label="Allowed Immutable Repository IDs (comma-separated)">
          <UInput v-model="credTargets" placeholder="gh-repo-123456" />
        </UFormField>
        <UFormField label="Allowed Operations (comma-separated)">
          <UInput v-model="credOperations" placeholder="git.repo.inspect, pr.review.create" />
        </UFormField>
      </div>

      <UFormField label="Secret Token (Write-Only — masked and cleared immediately on submit)" class="mt-4">
        <UInput
          v-model="credSecretValue"
          type="password"
          autocomplete="off"
          placeholder="Fine-grained PAT or GitHub App installation token"
        />
      </UFormField>

      <div class="mt-4 flex justify-end">
        <UButton
          icon="i-lucide-key-round"
          :loading="savingSecret"
          :disabled="!activeProject?.id || !credSecretValue.trim()"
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
        <div v-for="sec in secrets" :key="sec.id" class="flex flex-wrap items-center justify-between gap-3 py-3">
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
            <p class="text-xs text-muted">
              ID: {{ sec.id }} · Origins: {{ sec.allowed_origins.join(', ') }} · Ops: {{ sec.allowed_operations.join(', ') }}
            </p>
          </div>
          <UButton
            v-if="sec.status === 'active'"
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
    </UCard>

    <UCard>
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
        <UFormField label="Allowed GitHub Actors (comma-separated)">
          <UInput v-model="subActors" placeholder="alice, bob" />
        </UFormField>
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
        <div v-for="sub in subscriptions" :key="sub.id" class="flex items-center justify-between text-xs">
          <span>{{ sub.id }} · repo={{ sub.repo_immutable_id }} · template={{ sub.template_id }}</span>
          <UBadge :color="sub.enabled ? 'success' : 'neutral'" variant="subtle" size="xs">
            {{ sub.enabled ? 'Enabled' : 'Disabled' }}
          </UBadge>
        </div>
      </div>
    </UCard>
  </div>
</template>
