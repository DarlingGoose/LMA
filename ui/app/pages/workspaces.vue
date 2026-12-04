<script setup lang="ts">
const api = useApi()
const toast = useToast()
const { workspaces, projects, activeProject, selectProject, refreshAll, loading } = useWorkspaceContext()

const newWorkspaceName = ref('')
const newProjectName = ref('')
const newProjectWorkspaceId = ref('')
const newProjectStorage = ref<'hosted' | 'local'>('hosted')
const inviteUsername = ref('')
const inviteWorkspaceId = ref('')

async function createWorkspace() {
  if (!newWorkspaceName.value.trim()) return
  try {
    await api.request('/v1/workspaces', {
      method: 'POST',
      body: { name: newWorkspaceName.value.trim(), kind: 'shared' },
    })
    newWorkspaceName.value = ''
    toast.add({ title: 'Shared workspace created', color: 'success' })
    await refreshAll()
  } catch (e) {
    toast.add({ title: 'Create workspace failed', description: String(e), color: 'error' })
  }
}

async function createProject() {
  const wsId = newProjectWorkspaceId.value || workspaces.value[0]?.id
  if (!wsId || !newProjectName.value.trim()) return
  try {
    await api.request(`/v1/workspaces/${encodeURIComponent(wsId)}/projects`, {
      method: 'POST',
      body: {
        name: newProjectName.value.trim(),
        storage_mode: newProjectStorage.value,
      },
    })
    newProjectName.value = ''
    toast.add({ title: 'Project created', color: 'success' })
    await refreshAll()
  } catch (e) {
    toast.add({ title: 'Create project failed', description: String(e), color: 'error' })
  }
}

async function sendInvite() {
  if (!inviteWorkspaceId.value || !inviteUsername.value.trim()) return
  try {
    await api.request(`/v1/workspaces/${encodeURIComponent(inviteWorkspaceId.value)}/invitations`, {
      method: 'POST',
      body: { invitee_username: inviteUsername.value.trim(), role: 'member' },
    })
    inviteUsername.value = ''
    toast.add({ title: 'Invitation sent', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Invitation failed', description: String(e), color: 'error' })
  }
}

onMounted(refreshAll)
</script>

<template>
  <div class="max-w-6xl w-full mx-auto p-4 sm:p-6 space-y-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-highlighted">Workspaces &amp; Projects</h1>
        <p class="text-sm text-muted">
          Organize private and shared projects, inspect project membership, and verify where shared content is stored before contributing.
        </p>
      </div>
      <UButton
        icon="i-lucide-refresh-cw"
        color="neutral"
        variant="outline"
        label="Refresh"
        :loading="loading"
        @click="refreshAll"
      />
    </div>

    <div class="grid gap-6 lg:grid-cols-2">
      <!-- Projects -->
      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-sm font-semibold text-highlighted">Projects</h2>
        </template>

        <form class="grid gap-2 sm:grid-cols-3 mb-4" @submit.prevent="createProject">
          <UInput v-model="newProjectName" placeholder="New project name" size="sm" aria-label="New project name" />
          <select
            v-model="newProjectWorkspaceId"
            aria-label="Target workspace"
            class="rounded-md border border-default bg-default px-2 py-1.5 text-xs text-default"
          >
            <option value="">Personal / First workspace</option>
            <option v-for="ws in workspaces" :key="ws.id" :value="ws.id">
              {{ ws.name }} ({{ ws.kind }})
            </option>
          </select>
          <UButton type="submit" color="primary" size="sm" label="Create project" />
        </form>

        <div v-if="projects.length === 0" class="text-xs text-muted py-4">
          Your personal Default project will appear once connected to the API.
        </div>

        <ul v-else class="space-y-3">
          <li
            v-for="proj in projects"
            :key="proj.id"
            class="rounded-lg border p-3 text-xs space-y-2"
            :class="activeProject?.id === proj.id ? 'border-primary bg-accented/30' : 'border-muted bg-default'"
          >
            <div class="flex items-center justify-between gap-2">
              <div>
                <p class="text-sm font-medium text-highlighted">
                  {{ proj.name }}
                  <UBadge v-if="proj.is_default" color="neutral" variant="subtle" size="xs" class="ml-1">
                    Default
                  </UBadge>
                </p>
                <p class="text-muted">
                  Role: <span class="text-default font-medium">{{ proj.my_role || 'owner' }}</span>
                  · Storage: <span class="text-default font-medium">{{ proj.storage_mode === 'local' ? 'Local data store' : 'Hosted storage' }}</span>
                </p>
              </div>
              <UButton
                size="xs"
                :color="activeProject?.id === proj.id ? 'primary' : 'neutral'"
                :variant="activeProject?.id === proj.id ? 'soft' : 'outline'"
                :label="activeProject?.id === proj.id ? 'Active' : 'Open'"
                @click="selectProject(proj.id)"
              />
            </div>

            <UAlert
              v-if="proj.contributor_storage_notice"
              color="info"
              variant="subtle"
              icon="i-lucide-info"
              title="Contributor storage location"
              :description="proj.contributor_storage_notice"
            />
          </li>
        </ul>
      </UCard>

      <!-- Workspaces & Invitations -->
      <div class="space-y-6">
        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-sm font-semibold text-highlighted">Workspaces</h2>
          </template>

          <form class="flex gap-2 mb-4" @submit.prevent="createWorkspace">
            <UInput
              v-model="newWorkspaceName"
              placeholder="Create shared workspace"
              size="sm"
              class="flex-1"
              aria-label="New shared workspace name"
            />
            <UButton type="submit" color="primary" size="sm" label="Create" />
          </form>

          <ul class="space-y-2">
            <li
              v-for="ws in workspaces"
              :key="ws.id"
              class="rounded-lg border border-muted bg-default p-3 text-xs flex items-center justify-between gap-2"
            >
              <div>
                <p class="font-medium text-highlighted">{{ ws.name }}</p>
                <p class="text-muted capitalize">{{ ws.kind }} · Role: {{ ws.role || 'owner' }}</p>
              </div>
              <UBadge color="neutral" variant="soft" size="xs">
                {{ ws.storage_mode || 'hosted' }}
              </UBadge>
            </li>
          </ul>
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-sm font-semibold text-highlighted">Invite Member to Shared Workspace</h2>
          </template>

          <form class="space-y-3" @submit.prevent="sendInvite">
            <UFormField label="Shared workspace">
              <select
                v-model="inviteWorkspaceId"
                aria-label="Shared workspace to invite into"
                class="w-full rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
              >
                <option value="" disabled>Select shared workspace…</option>
                <option
                  v-for="ws in workspaces.filter(w => w.kind === 'shared')"
                  :key="ws.id"
                  :value="ws.id"
                >
                  {{ ws.name }}
                </option>
              </select>
            </UFormField>

            <UFormField label="Username">
              <UInput v-model="inviteUsername" placeholder="Enter username" size="sm" class="w-full" />
            </UFormField>

            <UButton type="submit" color="primary" size="sm" label="Send invitation" />
          </form>
        </UCard>
      </div>
    </div>
  </div>
</template>
