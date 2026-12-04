<script setup lang="ts">
const api = useApi()
const toast = useToast()
const {
  workspaces,
  pendingInvitations,
  projects,
  activeProject,
  selectProject,
  refreshAll,
  respondToWorkspaceInvitation,
  loading,
} = useWorkspaceContext()

const actingInviteId = ref('')

async function handleRespondInvite(workspaceId: string, invitationId: string, decision: 'accept' | 'decline') {
  actingInviteId.value = invitationId
  try {
    await respondToWorkspaceInvitation(workspaceId, invitationId, decision)
    toast.add({
      title: decision === 'accept' ? 'Joined shared workspace' : 'Invitation declined',
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: 'Action failed', description: String(e), color: 'error' })
  } finally {
    actingInviteId.value = ''
  }
}

const newWorkspaceName = ref('')
const newProjectName = ref('')
const newProjectWorkspaceId = ref('')
const newProjectStorage = ref<'hosted' | 'local'>('hosted')
const inviteUsername = ref('')
const inviteWorkspaceId = ref('')

// Shareable workspace invite links
interface WorkspaceInviteLinkUI {
  id: string
  workspace_id: string
  code_prefix: string
  role: string
  max_uses: number
  used_count: number
  expires_at?: string
  revoked_at?: string
  active: boolean
}

const linkWorkspaceId = ref('')
const linkRole = ref<'editor' | 'viewer'>('editor')
const linkMaxUses = ref(5)
const linkExpiresHours = ref(168)
const workspaceLinks = ref<WorkspaceInviteLinkUI[]>([])
const creatingLink = ref(false)
const latestWorkspaceLink = ref<string>('')

async function loadWorkspaceLinks() {
  if (!linkWorkspaceId.value) {
    workspaceLinks.value = []
    return
  }
  try {
    const res = await api.request<{ links?: WorkspaceInviteLinkUI[] }>(
      `/v1/workspaces/${encodeURIComponent(linkWorkspaceId.value)}/invite-links`,
    )
    workspaceLinks.value = res.links ?? []
  } catch {
    workspaceLinks.value = []
  }
}

watch(linkWorkspaceId, () => {
  latestWorkspaceLink.value = ''
  loadWorkspaceLinks()
})

async function createWorkspaceLink() {
  if (!linkWorkspaceId.value) return
  creatingLink.value = true
  latestWorkspaceLink.value = ''
  try {
    const res = await api.request<{ invite_url: string }>(
      `/v1/workspaces/${encodeURIComponent(linkWorkspaceId.value)}/invite-links`,
      {
        method: 'POST',
        body: {
          role: linkRole.value,
          max_uses: Math.max(1, Number(linkMaxUses.value) || 1),
          expires_in_hours: Math.max(1, Number(linkExpiresHours.value) || 168),
        },
      },
    )
    latestWorkspaceLink.value = res.invite_url
    toast.add({ title: 'Shareable invite link created', description: 'Copy the link now — it is shown once.', color: 'success' })
    await loadWorkspaceLinks()
  } catch (e) {
    toast.add({ title: 'Could not create link', description: String(e), color: 'error' })
  } finally {
    creatingLink.value = false
  }
}

async function revokeWorkspaceLink(linkId: string) {
  if (!linkWorkspaceId.value) return
  try {
    await api.request(
      `/v1/workspaces/${encodeURIComponent(linkWorkspaceId.value)}/invite-links/${encodeURIComponent(linkId)}`,
      { method: 'DELETE' },
    )
    toast.add({ title: 'Invite link revoked', color: 'success' })
    await loadWorkspaceLinks()
  } catch (e) {
    toast.add({ title: 'Revoke failed', description: String(e), color: 'error' })
  }
}

async function copyWorkspaceLink(url: string) {
  try {
    await navigator.clipboard.writeText(url)
    toast.add({ title: 'Invite link copied', color: 'success' })
  } catch {
    toast.add({ title: 'Copy failed', color: 'error' })
  }
}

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

    <UCard v-if="pendingInvitations.length > 0" class="lma-panel border-primary/40">
      <template #header>
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center gap-2">
            <UIcon name="i-lucide-bell-ring" class="size-4 text-primary" />
            <h2 class="text-sm font-semibold text-highlighted">
              Pending Workspace Invitations ({{ pendingInvitations.length }})
            </h2>
          </div>
          <UBadge color="primary" variant="soft" size="xs">Action needed</UBadge>
        </div>
      </template>

      <ul class="space-y-2 text-xs">
        <li
          v-for="inv in pendingInvitations"
          :key="inv.id"
          class="rounded-lg border border-muted bg-default p-3 flex flex-wrap items-center justify-between gap-2"
        >
          <div class="min-w-0">
            <p class="text-sm font-medium text-highlighted">
              {{ inv.workspace_name || inv.workspace_id }}
            </p>
            <p class="text-muted">
              Role: <span class="text-default font-medium">{{ inv.role }}</span>
              <span v-if="inv.inviter_username"> · Invited by @{{ inv.inviter_username }}</span>
            </p>
          </div>
          <div class="flex items-center gap-2">
            <UButton
              size="xs"
              color="primary"
              :loading="actingInviteId === inv.id"
              label="Join workspace"
              @click="handleRespondInvite(inv.workspace_id, inv.id, 'accept')"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              :disabled="actingInviteId === inv.id"
              label="Decline"
              @click="handleRespondInvite(inv.workspace_id, inv.id, 'decline')"
            />
          </div>
        </li>
      </ul>
    </UCard>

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

            <UFormField label="Username" hint="Type @username to search public users, or enter an exact username.">
              <UserAutocompleteInput
                v-model="inviteUsername"
                placeholder="@username or exact username"
                size="sm"
                aria-label="Workspace invite username"
              />
            </UFormField>

            <UButton type="submit" color="primary" size="sm" label="Send invitation" />
          </form>
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-sm font-semibold text-highlighted">Shareable Workspace Invite Links</h2>
          </template>

          <form class="space-y-3 text-xs" @submit.prevent="createWorkspaceLink">
            <UFormField label="Shared workspace">
              <select
                v-model="linkWorkspaceId"
                aria-label="Shared workspace for invite link"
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

            <div class="grid grid-cols-3 gap-2">
              <UFormField label="Role">
                <select
                  v-model="linkRole"
                  aria-label="Invite link role"
                  class="w-full rounded-md border border-default bg-default px-2 py-1.5 text-xs text-default"
                >
                  <option value="editor">Editor</option>
                  <option value="viewer">Viewer</option>
                </select>
              </UFormField>
              <UFormField label="Max uses">
                <UInput v-model.number="linkMaxUses" type="number" min="1" max="500" size="xs" />
              </UFormField>
              <UFormField label="Expires (hrs)">
                <UInput v-model.number="linkExpiresHours" type="number" min="1" max="8760" size="xs" />
              </UFormField>
            </div>

            <UButton
              type="submit"
              color="primary"
              size="sm"
              icon="i-lucide-link"
              :disabled="!linkWorkspaceId"
              :loading="creatingLink"
              label="Generate invite link"
            />
          </form>

          <div v-if="latestWorkspaceLink" class="mt-3 pt-3 border-t border-muted space-y-1.5 text-xs">
            <p class="font-medium text-highlighted">Shareable link (shown once):</p>
            <div class="flex items-center gap-1.5">
              <UInput :model-value="latestWorkspaceLink" readonly size="xs" class="flex-1 font-mono" />
              <UButton size="xs" color="primary" variant="soft" label="Copy" @click="copyWorkspaceLink(latestWorkspaceLink)" />
            </div>
          </div>

          <div v-if="linkWorkspaceId" class="mt-4 pt-3 border-t border-muted space-y-2 text-xs">
            <p class="font-semibold text-highlighted">Issued Links ({{ workspaceLinks.length }})</p>
            <p v-if="workspaceLinks.length === 0" class="text-muted">No links generated for this workspace yet.</p>
            <ul v-else class="space-y-1.5">
              <li
                v-for="lnk in workspaceLinks"
                :key="lnk.id"
                class="rounded border border-muted bg-default p-2 flex items-center justify-between gap-2"
              >
                <div class="min-w-0">
                  <div class="flex items-center gap-1.5">
                    <code class="font-mono text-highlighted">{{ lnk.code_prefix }}…</code>
                    <UBadge :color="lnk.active ? 'success' : 'neutral'" variant="soft" size="xs">
                      {{ lnk.revoked_at ? 'Revoked' : lnk.active ? 'Active' : 'Used / Expired' }}
                    </UBadge>
                    <UBadge color="neutral" variant="subtle" size="xs">{{ lnk.role }}</UBadge>
                  </div>
                  <p class="text-muted">
                    Uses: {{ lnk.used_count }} / {{ lnk.max_uses }}
                    <span v-if="lnk.expires_at"> · Expires {{ new Date(lnk.expires_at).toLocaleString() }}</span>
                  </p>
                </div>
                <UButton
                  v-if="lnk.active"
                  size="xs"
                  color="error"
                  variant="soft"
                  label="Revoke"
                  @click="revokeWorkspaceLink(lnk.id)"
                />
              </li>
            </ul>
          </div>
        </UCard>
      </div>
    </div>
  </div>
</template>
