<script setup lang="ts">
export type WorkspaceSetupChoice = 'existing' | 'new_project' | 'new_shared' | 'defer'

const api = useApi()
const {
  workspaces,
  projects,
  pendingInvitations,
  activeWorkspace,
  activeProject,
  activeProjectId,
  loading,
  refreshAll,
  selectProject,
} = useWorkspaceContext()

const choice = ref<WorkspaceSetupChoice>('existing')
const selectedExistingProjectId = ref('')
const newProjectName = ref('')
const newSharedWorkspaceName = ref('')
const newSharedProjectName = ref('')

// Track partial creation so retries never create duplicate workspaces or projects.
const createdWorkspaceId = ref<string | null>(null)
const createdProjectId = ref<string | null>(null)
const stepError = ref<string | null>(null)
const saving = ref(false)

const personalWorkspace = computed(() =>
  workspaces.value.find(w => w.kind === 'personal') ?? workspaces.value[0] ?? null,
)

const sharedWorkspaces = computed(() =>
  workspaces.value.filter(w => w.kind === 'shared'),
)

watch(
  () => activeProjectId.value,
  (id) => {
    if (id && !selectedExistingProjectId.value) {
      selectedExistingProjectId.value = id
    }
  },
  { immediate: true },
)

async function applyStepChanges(): Promise<boolean> {
  stepError.value = null

  if (choice.value === 'defer') {
    return true
  }

  if (choice.value === 'existing') {
    if (selectedExistingProjectId.value && selectedExistingProjectId.value !== activeProjectId.value) {
      await selectProject(selectedExistingProjectId.value)
    }
    return true
  }

  if (choice.value === 'new_project') {
    const name = newProjectName.value.trim()
    if (!name) {
      stepError.value = 'Enter a name for your new personal project, or choose Use existing workspace.'
      return false
    }
    if (createdProjectId.value) {
      await selectProject(createdProjectId.value)
      return true
    }
    const wsId = personalWorkspace.value?.id
    if (!wsId) {
      stepError.value = 'Your personal workspace could not be loaded. Retry loading workspaces or skip this step.'
      return false
    }
    saving.value = true
    try {
      const created = await api.request<{ id?: string; project?: { id?: string } }>(`/v1/workspaces/${encodeURIComponent(wsId)}/projects`, {
        method: 'POST',
        body: { name, storage_mode: 'hosted' },
      })
      const projId = created?.id || created?.project?.id || ''
      if (projId) {
        createdProjectId.value = projId
      }
      await refreshAll()
      if (projId) {
        await selectProject(projId)
      }
      return true
    } catch (err) {
      stepError.value = extractApiError(err).message || 'Could not create project.'
      return false
    } finally {
      saving.value = false
    }
  }

  if (choice.value === 'new_shared') {
    const wsName = newSharedWorkspaceName.value.trim()
    if (!wsName && !createdWorkspaceId.value) {
      stepError.value = 'Enter a name for the new shared workspace, or choose another option.'
      return false
    }
    saving.value = true
    try {
      let wsId = createdWorkspaceId.value
      if (!wsId) {
        const ws = await api.request<{ id?: string; workspace?: { id?: string } }>('/v1/workspaces', {
          method: 'POST',
          body: { name: wsName, kind: 'shared' },
        })
        wsId = ws?.id || ws?.workspace?.id || null
        if (!wsId) {
          throw new Error('Workspace was created without a returned ID.')
        }
        createdWorkspaceId.value = wsId
      }

      const projName = newSharedProjectName.value.trim()
      if (projName && !createdProjectId.value) {
        const proj = await api.request<{ id?: string; project?: { id?: string } }>(`/v1/workspaces/${encodeURIComponent(wsId)}/projects`, {
          method: 'POST',
          body: { name: projName, storage_mode: 'hosted' },
        })
        const projId = proj?.id || proj?.project?.id || null
        if (projId) {
          createdProjectId.value = projId
        }
      }

      await refreshAll()
      if (createdProjectId.value) {
        await selectProject(createdProjectId.value)
      }
      return true
    } catch (err) {
      const msg = extractApiError(err).message || 'Could not finish creating shared workspace.'
      stepError.value = createdWorkspaceId.value
        ? `Shared workspace was created, but creating its project failed: ${msg}. Retry to create only the project without duplicating the workspace.`
        : msg
      return false
    } finally {
      saving.value = false
    }
  }

  return true
}

defineExpose({ applyStepChanges, saving })
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-2">
      <p class="text-xs font-semibold uppercase tracking-wider text-primary">Step 3 of 7</p>
      <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted focus:outline-none" tabindex="-1">
        Workspaces &amp; projects
      </h1>
      <p class="text-sm text-muted leading-relaxed max-w-2xl">
        LMA organizes work as <strong>Workspace → Project → Conversations &amp; scoped context</strong>. Your personal workspace and default project are ready immediately; shared workspaces are optional and never expose models or invite collaborators automatically.
      </p>
    </div>

    <UAlert
      v-if="stepError"
      color="error"
      variant="soft"
      icon="i-lucide-alert-circle"
      :title="stepError"
    />

    <!-- Pending invitations notice (never auto-accepted) -->
    <UAlert
      v-if="pendingInvitations.length > 0"
      color="info"
      variant="soft"
      icon="i-lucide-mail"
      :title="`You have ${pendingInvitations.length} pending workspace ${pendingInvitations.length === 1 ? 'invitation' : 'invitations'}`"
      description="Invitations are never accepted automatically during setup. You can review and accept or decline them in Workspaces."
    >
      <template #actions>
        <UButton to="/workspaces" target="_blank" size="xs" color="neutral" variant="outline" label="Review invitations" />
      </template>
    </UAlert>

    <!-- Current workspace summary -->
    <div class="rounded-xl border border-muted bg-default p-4 space-y-3 text-xs">
      <div class="flex items-center justify-between gap-2">
        <p class="font-semibold text-highlighted">Your current workspaces</p>
        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-refresh-cw"
          label="Refresh"
          :loading="loading"
          @click="refreshAll()"
        />
      </div>

      <div v-if="projects.length === 0 && !loading" class="text-muted space-y-2">
        <p>No projects could be loaded right now. You can retry or skip this step and manage workspaces later.</p>
      </div>
      <div v-else class="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <div class="rounded-lg border border-muted bg-elevated/50 p-3 space-y-1">
          <p class="font-medium text-highlighted">{{ activeWorkspace?.name || personalWorkspace?.name || 'Personal workspace' }}</p>
          <p class="text-muted">Active project: <span class="text-default font-medium">{{ activeProject?.name || 'Default' }}</span></p>
        </div>
        <div class="rounded-lg border border-muted bg-elevated/50 p-3 space-y-1">
          <p class="font-medium text-highlighted">Shared workspaces</p>
          <p class="text-muted">
            {{ sharedWorkspaces.length > 0 ? `${sharedWorkspaces.length} shared workspace(s) accessible` : 'None yet (optional)' }}
          </p>
        </div>
      </div>
    </div>

    <!-- Choice selector -->
    <fieldset class="space-y-2.5">
      <legend class="text-xs font-semibold text-highlighted">Choose how to start</legend>
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <button
          type="button"
          class="text-left rounded-xl border p-3.5 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
          :class="choice === 'existing' ? 'border-primary bg-primary/10' : 'border-muted bg-elevated/50 hover:border-default'"
          :aria-pressed="choice === 'existing'"
          @click="choice = 'existing'; stepError = null"
        >
          <p class="text-xs font-semibold text-highlighted">Use existing workspace &amp; project</p>
          <p class="text-[11px] text-muted mt-0.5">Recommended default — avoids creating duplicate projects.</p>
        </button>

        <button
          type="button"
          class="text-left rounded-xl border p-3.5 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
          :class="choice === 'new_project' ? 'border-primary bg-primary/10' : 'border-muted bg-elevated/50 hover:border-default'"
          :aria-pressed="choice === 'new_project'"
          @click="choice = 'new_project'; stepError = null"
        >
          <p class="text-xs font-semibold text-highlighted">Create a personal project</p>
          <p class="text-[11px] text-muted mt-0.5">Add a named project inside your personal workspace.</p>
        </button>

        <button
          type="button"
          class="text-left rounded-xl border p-3.5 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
          :class="choice === 'new_shared' ? 'border-primary bg-primary/10' : 'border-muted bg-elevated/50 hover:border-default'"
          :aria-pressed="choice === 'new_shared'"
          @click="choice = 'new_shared'; stepError = null"
        >
          <p class="text-xs font-semibold text-highlighted">Create a shared workspace</p>
          <p class="text-[11px] text-muted mt-0.5">Optional team space; invites and model shares remain explicit.</p>
        </button>

        <button
          type="button"
          class="text-left rounded-xl border p-3.5 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
          :class="choice === 'defer' ? 'border-primary bg-primary/10' : 'border-muted bg-elevated/50 hover:border-default'"
          :aria-pressed="choice === 'defer'"
          @click="choice = 'defer'; stepError = null"
        >
          <p class="text-xs font-semibold text-highlighted">Decide later</p>
          <p class="text-[11px] text-muted mt-0.5">Keep your current defaults unchanged.</p>
        </button>
      </div>
    </fieldset>

    <!-- Conditional inputs -->
    <div v-if="choice === 'existing' && projects.length > 1" class="rounded-xl border border-muted bg-elevated/40 p-4 space-y-2">
      <label for="onb-existing-project" class="block text-xs font-medium text-highlighted">Select active project</label>
      <select
        id="onb-existing-project"
        v-model="selectedExistingProjectId"
        class="w-full rounded-md border border-muted bg-default px-3 py-2 text-xs text-default focus-visible:outline-2 focus-visible:outline-primary"
      >
        <option v-for="p in projects" :key="p.id" :value="p.id">
          {{ p.name }} ({{ p.storage_mode === 'local' ? 'Local store' : 'Hosted' }})
        </option>
      </select>
    </div>

    <div v-else-if="choice === 'new_project'" class="rounded-xl border border-muted bg-elevated/40 p-4 space-y-3">
      <UFormField label="Personal project name" name="new_project_name" required>
        <UInput
          v-model="newProjectName"
          placeholder="e.g. Research notes or Homelab"
          class="w-full"
          :disabled="Boolean(createdProjectId)"
        />
      </UFormField>
      <p class="text-[11px] text-muted">
        Created with hosted project storage by default. You can configure local private storage per project in Settings.
      </p>
    </div>

    <div v-else-if="choice === 'new_shared'" class="rounded-xl border border-muted bg-elevated/40 p-4 space-y-3">
      <UFormField label="Shared workspace name" name="new_shared_workspace_name" required>
        <UInput
          v-model="newSharedWorkspaceName"
          placeholder="e.g. Engineering Team"
          class="w-full"
          :disabled="Boolean(createdWorkspaceId)"
        />
      </UFormField>
      <UFormField label="Initial project name (optional)" name="new_shared_project_name">
        <UInput
          v-model="newSharedProjectName"
          placeholder="e.g. Architecture"
          class="w-full"
          :disabled="Boolean(createdProjectId)"
        />
      </UFormField>
      <p class="text-[11px] text-muted">
        Creating a shared workspace does not invite anyone or share any device automatically. Manage members and model grants explicitly in <NuxtLink to="/workspaces" target="_blank" class="text-primary hover:underline">Workspaces</NuxtLink>.
      </p>
    </div>
  </div>
</template>
