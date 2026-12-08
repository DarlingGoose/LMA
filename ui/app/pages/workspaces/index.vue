<script setup lang="ts">
import type { UsageStatsResponse } from '~/types/api'
import { formatCompactNumber, formatDurationNS } from '~/composables/useUsageStats'

const api = useApi()
const toast = useToast()
const { user } = useAuth()
const { connectors, refresh: refreshConnectors } = useConnectors()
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
const selectedWorkspaceId = ref('')
const createWorkspaceOpen = ref(false)
const createProjectOpen = ref(false)
const selectedWorkspace = computed(() => workspaces.value.find(w => w.id === selectedWorkspaceId.value) ?? null)
const selectedWorkspaceProjects = computed(() => projects.value.filter(p => p.workspace_id === selectedWorkspaceId.value))
const workspaceUsage = ref<{ optedIn: boolean; modelRuntimeNS: number; toolCalls: number; tokens: number } | null>(null)
const loadingWorkspaceUsage = ref(false)
let usageRequestId = 0

watch(
  () => `${selectedWorkspaceId.value}:${selectedWorkspaceProjects.value.map(p => p.id).join(',')}`,
  async () => {
    const requestId = ++usageRequestId
    workspaceUsage.value = null
    loadingWorkspaceUsage.value = false
    if (!selectedWorkspaceId.value || selectedWorkspaceProjects.value.length === 0) return
    loadingWorkspaceUsage.value = true
    const results = await Promise.allSettled(selectedWorkspaceProjects.value.map(p =>
      api.request<UsageStatsResponse>(`/v1/stats/usage?range=month&project_id=${encodeURIComponent(p.id)}`),
    ))
    if (requestId !== usageRequestId) return
    const reports = results.flatMap(r => r.status === 'fulfilled' ? [r.value] : [])
    if (reports.length === selectedWorkspaceProjects.value.length) {
      workspaceUsage.value = {
        optedIn: reports.some(r => r.opted_in),
        modelRuntimeNS: reports.reduce((sum, r) => sum + (r.totals?.eval_duration_ns || 0), 0),
        toolCalls: reports.reduce((sum, r) => sum + (r.totals?.tool_calls || 0), 0),
        tokens: reports.reduce((sum, r) => sum + (r.totals?.total_tokens || 0), 0),
      }
    }
    loadingWorkspaceUsage.value = false
  },
  { immediate: true },
)

const workspaceNameById = computed<Record<string, string>>(() => {
  const map: Record<string, string> = {}
  for (const ws of workspaces.value) {
    map[ws.id] = ws.name
  }
  return map
})

const filteredProjects = computed(() => {
  if (!selectedWorkspaceId.value) return projects.value
  return projects.value.filter(p => p.workspace_id === selectedWorkspaceId.value)
})

async function selectWorkspace(ws: { id: string; name: string; kind: string }) {
  selectedWorkspaceId.value = ws.id
  newProjectWorkspaceId.value = ws.id
  membersWorkspaceId.value = ws.kind === 'shared' ? ws.id : ''
  inviteWorkspaceId.value = ws.kind === 'shared' ? ws.id : ''
  linkWorkspaceId.value = ws.kind === 'shared' ? ws.id : ''
  editingPolicyProjectId.value = null
  if (activeProject.value?.workspace_id !== ws.id) {
    const wsProjects = projects.value.filter(p => p.workspace_id === ws.id)
    const target = wsProjects.find(p => p.is_default) ?? wsProjects[0]
    if (target) await selectProject(target.id)
  }
}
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

// Shared workspace members, role management & live online presence
interface WorkspaceMemberUI {
  workspace_id: string
  user_id: string
  username?: string
  role: 'owner' | 'editor' | 'viewer'
  all_projects_access: boolean
  joined_at: string
}

const membersWorkspaceId = ref('')
const workspaceMembers = ref<WorkspaceMemberUI[]>([])
const onlineUserIds = ref<Record<string, boolean>>({})
const loadingMembers = ref(false)
const updatingMemberId = ref('')

const sharedWorkspaces = computed(() => workspaces.value.filter(w => w.kind === 'shared'))
const selectedMembersWorkspace = computed(() =>
  sharedWorkspaces.value.find(w => w.id === membersWorkspaceId.value) ?? null,
)
const canManageSelectedWorkspace = computed(() =>
  (selectedMembersWorkspace.value?.role || '').toLowerCase() === 'owner',
)

async function loadWorkspaceMembers() {
  if (!membersWorkspaceId.value) {
    workspaceMembers.value = []
    onlineUserIds.value = {}
    return
  }
  loadingMembers.value = true
  try {
    const res = await api.request<{ members?: WorkspaceMemberUI[] }>(
      `/v1/workspaces/${encodeURIComponent(membersWorkspaceId.value)}/members`,
    )
    workspaceMembers.value = res.members ?? []

    // Fetch live presence across projects in this workspace to show who is currently online.
    const wsProjects = projects.value.filter(p => p.workspace_id === membersWorkspaceId.value)
    const presenceResults = await Promise.allSettled(
      wsProjects.map(p =>
        api.request<{ participants?: Array<{ user_id: string; state?: string }> }>(
          `/v1/projects/${encodeURIComponent(p.id)}/presence`,
        ),
      ),
    )
    const online: Record<string, boolean> = {}
    for (const r of presenceResults) {
      if (r.status === 'fulfilled') {
        for (const part of r.value.participants ?? []) {
          if (part.user_id) {
            online[part.user_id] = true
          }
        }
      }
    }
    onlineUserIds.value = online
  } catch {
    workspaceMembers.value = []
    onlineUserIds.value = {}
  } finally {
    loadingMembers.value = false
  }
}

interface WorkspaceDeviceShareUI {
  workspace_id: string
  connector_id: string
  connector_name?: string
  owner_user_id: string
  owner_username?: string
  allow_models: boolean
  allowed_models?: string[]
  allow_mcp: boolean
  allowed_mcp_servers?: string[]
  connected?: boolean
  healthy?: boolean
}

const workspaceDevices = ref<WorkspaceDeviceShareUI[]>([])
const loadingWorkspaceDevices = ref(false)
const shareDeviceConnectorId = ref('')
const shareDeviceAllowModels = ref(true)
const shareDeviceAllowMCP = ref(true)
const savingWorkspaceDevice = ref(false)
const unsharingDeviceId = ref('')

const ownedConnectors = computed(() =>
  connectors.value.filter(c => !c.shared),
)

watch(ownedConnectors, (list) => {
  if (!shareDeviceConnectorId.value && list.length > 0) {
    shareDeviceConnectorId.value = list[0]!.id
  }
}, { immediate: true })

async function loadWorkspaceDevices() {
  if (!membersWorkspaceId.value) {
    workspaceDevices.value = []
    return
  }
  loadingWorkspaceDevices.value = true
  try {
    const res = await api.request<{ items?: WorkspaceDeviceShareUI[] }>(
      `/v1/workspaces/${encodeURIComponent(membersWorkspaceId.value)}/devices`,
    )
    workspaceDevices.value = res.items ?? []
  } catch {
    workspaceDevices.value = []
  } finally {
    loadingWorkspaceDevices.value = false
  }
}

async function shareDeviceWithWorkspace() {
  if (!membersWorkspaceId.value || !shareDeviceConnectorId.value) return
  if (!shareDeviceAllowModels.value && !shareDeviceAllowMCP.value) {
    toast.add({ title: 'Enable at least GPU/Models or MCP servers', color: 'warning' })
    return
  }
  savingWorkspaceDevice.value = true
  try {
    await api.request(
      `/v1/workspaces/${encodeURIComponent(membersWorkspaceId.value)}/devices`,
      {
        method: 'POST',
        body: {
          connector_id: shareDeviceConnectorId.value,
          allow_models: shareDeviceAllowModels.value,
          allow_mcp: shareDeviceAllowMCP.value,
        },
      },
    )
    toast.add({ title: 'Device shared with workspace', color: 'success' })
    await loadWorkspaceDevices()
  } catch (e) {
    toast.add({ title: 'Could not share device', description: String(e), color: 'error' })
  } finally {
    savingWorkspaceDevice.value = false
  }
}

async function unshareDeviceFromWorkspace(connectorId: string) {
  if (!membersWorkspaceId.value) return
  unsharingDeviceId.value = connectorId
  try {
    await api.request(
      `/v1/workspaces/${encodeURIComponent(membersWorkspaceId.value)}/devices/${encodeURIComponent(connectorId)}`,
      { method: 'DELETE' },
    )
    toast.add({ title: 'Device unshared from workspace', color: 'neutral' })
    await loadWorkspaceDevices()
  } catch (e) {
    toast.add({ title: 'Could not unshare device', description: String(e), color: 'error' })
  } finally {
    unsharingDeviceId.value = ''
  }
}

watch(membersWorkspaceId, () => {
  loadWorkspaceMembers()
  void loadWorkspaceDevices()
})

watch(
  () => workspaces.value.map(w => w.id).join('|'),
  () => {
    if (!workspaces.value.some(w => w.id === selectedWorkspaceId.value)) {
      const first = workspaces.value.find(w => w.id === activeProject.value?.workspace_id) ?? workspaces.value[0]
      if (first) void selectWorkspace(first)
    }
  },
  { immediate: true },
)

async function updateMemberPermission(member: WorkspaceMemberUI, role: 'owner' | 'editor' | 'viewer', allProjectsAccess: boolean) {
  if (!membersWorkspaceId.value) return
  updatingMemberId.value = member.user_id
  try {
    await api.request(
      `/v1/workspaces/${encodeURIComponent(membersWorkspaceId.value)}/members/${encodeURIComponent(member.user_id)}`,
      {
        method: 'PUT',
        body: {
          role,
          all_projects_access: allProjectsAccess,
        },
      },
    )
    toast.add({
      title: `Updated @${member.username || member.user_id.slice(0, 8)} to ${role}`,
      color: 'success',
    })
    await loadWorkspaceMembers()
  } catch (e) {
    toast.add({ title: 'Update failed', description: String(e), color: 'error' })
  } finally {
    updatingMemberId.value = ''
  }
}

async function removeMember(member: WorkspaceMemberUI) {
  if (!membersWorkspaceId.value) return
  updatingMemberId.value = member.user_id
  try {
    await api.request(
      `/v1/workspaces/${encodeURIComponent(membersWorkspaceId.value)}/members/${encodeURIComponent(member.user_id)}`,
      { method: 'DELETE' },
    )
    const isSelf = member.user_id === user.value?.id
    toast.add({
      title: isSelf ? 'Left workspace' : `Removed @${member.username || member.user_id.slice(0, 8)}`,
      color: 'success',
    })
    await refreshAll()
    await loadWorkspaceMembers()
  } catch (e) {
    toast.add({ title: 'Remove failed', description: String(e), color: 'error' })
  } finally {
    updatingMemberId.value = ''
  }
}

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
    const created = await api.request<{ id?: string; workspace?: { id: string } }>('/v1/workspaces', {
      method: 'POST',
      body: { name: newWorkspaceName.value.trim(), kind: 'shared' },
    })
    newWorkspaceName.value = ''
    createWorkspaceOpen.value = false
    toast.add({ title: 'Shared workspace created', color: 'success' })
    await refreshAll()
    const ws = workspaces.value.find(w => w.id === (created.workspace?.id || created.id))
    if (ws) await selectWorkspace(ws)
  } catch (e) {
    toast.add({ title: 'Create workspace failed', description: String(e), color: 'error' })
  }
}

async function createProject() {
  const wsId = newProjectWorkspaceId.value || selectedWorkspaceId.value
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
    createProjectOpen.value = false
    toast.add({ title: 'Project created', color: 'success' })
    await refreshAll()
    const ws = workspaces.value.find(w => w.id === wsId)
    if (ws && selectedWorkspaceId.value !== wsId) await selectWorkspace(ws)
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

// Per-project model & MCP server policy editor
interface PolicyMCPServerItem {
  server_id: string
  name: string
  enabled?: boolean
}

const knownModels = ref<string[]>([])
const knownMCPServers = ref<PolicyMCPServerItem[]>([])
const editingPolicyProjectId = ref<string | null>(null)
const policyDefaultModel = ref('')
const policyAllowedModels = ref<string[]>([])
const policyAllowedMCPServers = ref<string[]>([])
const savingPolicy = ref(false)

async function loadPolicyCatalog() {
  const [connRes, mcpRes] = await Promise.allSettled([
    api.request<{ connectors?: Array<{ capabilities?: { ollama?: { models?: Array<string | { name?: string }> } } }>; items?: Array<{ capabilities?: { ollama?: { models?: Array<string | { name?: string }> } } }> } | Array<{ capabilities?: { ollama?: { models?: Array<string | { name?: string }> } } }>>('/v1/connectors'),
    api.request<{ items?: Array<{ server_id?: string; id?: string; name?: string; enabled?: boolean }>; servers?: Array<{ server_id?: string; id?: string; name?: string; enabled?: boolean }> } | Array<{ server_id?: string; id?: string; name?: string; enabled?: boolean }>>('/v1/mcp/servers'),
  ])

  const modelSet = new Set<string>()
  if (connRes.status === 'fulfilled') {
    const rawConns = Array.isArray(connRes.value)
      ? connRes.value
      : (connRes.value.connectors ?? connRes.value.items ?? [])
    for (const c of rawConns) {
      for (const m of c.capabilities?.ollama?.models ?? []) {
        const name = typeof m === 'string' ? m.trim() : (m?.name || '').trim()
        if (name) modelSet.add(name)
      }
    }
  }
  knownModels.value = Array.from(modelSet).sort((a, b) => a.localeCompare(b))

  const mcpMap = new Map<string, PolicyMCPServerItem>()
  if (mcpRes.status === 'fulfilled') {
    const rawMCP = Array.isArray(mcpRes.value)
      ? mcpRes.value
      : (mcpRes.value.items ?? mcpRes.value.servers ?? [])
    for (const s of rawMCP) {
      const sid = (s.server_id || s.id || s.name || '').trim()
      if (!sid || mcpMap.has(sid.toLowerCase())) continue
      mcpMap.set(sid.toLowerCase(), {
        server_id: sid,
        name: (s.name || sid).trim(),
        enabled: s.enabled,
      })
    }
  }
  knownMCPServers.value = Array.from(mcpMap.values()).sort((a, b) => a.server_id.localeCompare(b.server_id))
}

function openPolicyEditor(proj: typeof projects.value[number]) {
  if (editingPolicyProjectId.value === proj.id) {
    editingPolicyProjectId.value = null
    return
  }
  editingPolicyProjectId.value = proj.id
  policyDefaultModel.value = proj.default_model || ''
  policyAllowedModels.value = [...(proj.allowed_models ?? [])]
  policyAllowedMCPServers.value = [...(proj.allowed_mcp_servers ?? [])]
}

function toggleAllowedModel(modelName: string) {
  const idx = policyAllowedModels.value.findIndex(m => m.toLowerCase() === modelName.toLowerCase())
  if (idx >= 0) {
    policyAllowedModels.value.splice(idx, 1)
  } else {
    policyAllowedModels.value.push(modelName)
  }
  if (
    policyAllowedModels.value.length > 0
    && policyDefaultModel.value
    && !policyAllowedModels.value.some(m => m.toLowerCase() === policyDefaultModel.value.toLowerCase())
  ) {
    policyDefaultModel.value = ''
  }
}

function toggleAllowedMCP(serverId: string) {
  const idx = policyAllowedMCPServers.value.findIndex(s => s.toLowerCase() === serverId.toLowerCase())
  if (idx >= 0) {
    policyAllowedMCPServers.value.splice(idx, 1)
  } else {
    policyAllowedMCPServers.value.push(serverId)
  }
}

function allSelectableModelsForEditor(proj: typeof projects.value[number]): string[] {
  const set = new Set<string>(knownModels.value)
  if (proj.default_model) set.add(proj.default_model)
  for (const m of proj.allowed_models ?? []) set.add(m)
  for (const m of policyAllowedModels.value) set.add(m)
  return Array.from(set).sort((a, b) => a.localeCompare(b))
}

function allSelectableMCPForEditor(proj: typeof projects.value[number]): PolicyMCPServerItem[] {
  const map = new Map<string, PolicyMCPServerItem>()
  for (const s of knownMCPServers.value) map.set(s.server_id.toLowerCase(), s)
  for (const sid of [...(proj.allowed_mcp_servers ?? []), ...policyAllowedMCPServers.value]) {
    const key = sid.toLowerCase()
    if (!map.has(key)) map.set(key, { server_id: sid, name: sid })
  }
  return Array.from(map.values()).sort((a, b) => a.server_id.localeCompare(b.server_id))
}

async function saveProjectPolicy(proj: typeof projects.value[number]) {
  savingPolicy.value = true
  try {
    const isOwner = (proj.my_role || 'owner') === 'owner'
    const body: Record<string, unknown> = {
      default_model: policyDefaultModel.value.trim(),
    }
    if (isOwner) {
      body.allowed_models = policyAllowedModels.value
      body.allowed_mcp_servers = policyAllowedMCPServers.value
    }
    await api.request(`/v1/projects/${encodeURIComponent(proj.id)}`, {
      method: 'PUT',
      body,
    })
    toast.add({ title: `Updated ${proj.name} model & MCP policy`, color: 'success' })
    editingPolicyProjectId.value = null
    await refreshAll()
  } catch (e) {
    toast.add({ title: 'Save policy failed', description: e instanceof Error ? e.message : String(e), color: 'error' })
  } finally {
    savingPolicy.value = false
  }
}

onMounted(async () => {
  await Promise.allSettled([refreshAll(), loadPolicyCatalog(), refreshConnectors()])
  if (membersWorkspaceId.value) {
    void loadWorkspaceDevices()
  }
})
</script>

<template>
  <div class="max-w-7xl w-full mx-auto p-4 sm:p-6 space-y-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-highlighted">Workspaces &amp; Projects</h1>
        <p class="text-sm text-muted">
          Choose a workspace to see its projects, access, devices, and sharing settings.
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

    <div class="grid gap-5 lg:grid-cols-[minmax(16rem,20rem)_minmax(0,1fr)] items-start">
      <aside class="space-y-4 lg:sticky lg:top-20">
        <UCard class="lma-panel">
          <template #header>
            <div class="flex items-center justify-between gap-2 w-full">
              <h2 class="text-sm font-semibold text-highlighted">Workspaces</h2>
              <UButton size="xs" color="primary" variant="soft" icon="i-lucide-plus" label="New" @click="createWorkspaceOpen = true" />
            </div>
          </template>

          <ul class="space-y-2">
            <li
              v-for="ws in workspaces"
              :key="ws.id"
              class="rounded-lg border text-xs transition-colors"
              :class="selectedWorkspaceId === ws.id
                ? 'border-primary bg-accented/30'
                : 'border-muted bg-default hover:border-default'"
            >
              <button type="button" class="w-full p-3 text-left flex items-center justify-between gap-2 cursor-pointer" :aria-current="selectedWorkspaceId === ws.id ? 'true' : undefined" @click="selectWorkspace(ws)">
                <span class="min-w-0">
                  <span class="font-medium text-highlighted truncate block">{{ ws.name }}</span>
                  <span class="text-muted capitalize">{{ ws.kind }} · {{ ws.role || 'owner' }}</span>
                </span>
                <UBadge color="neutral" variant="soft" size="xs">{{ projects.filter(p => p.workspace_id === ws.id).length }}</UBadge>
              </button>
            </li>
          </ul>
        </UCard>
      </aside>

      <section v-if="selectedWorkspace" class="min-w-0 space-y-5">
        <UCard class="lma-panel">
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div>
              <div class="flex items-center gap-2">
                <UIcon :name="selectedWorkspace.kind === 'shared' ? 'i-lucide-users' : 'i-lucide-user-round'" class="size-5 text-primary" />
                <h2 class="text-lg font-semibold text-highlighted">{{ selectedWorkspace.name }}</h2>
                <UBadge color="neutral" variant="soft" size="xs" class="capitalize">{{ selectedWorkspace.kind }}</UBadge>
              </div>
              <p class="mt-1 text-xs text-muted">{{ selectedWorkspaceProjects.length }} projects · {{ selectedWorkspace.role || 'owner' }} · {{ selectedWorkspace.storage_mode || 'hosted' }} storage</p>
            </div>
            <UButton to="/stats" size="sm" color="neutral" variant="outline" icon="i-lucide-chart-no-axes-combined" label="Usage stats" />
          </div>
        </UCard>
      <!-- Projects -->
      <UCard class="lma-panel">
        <template #header>
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h2 class="text-sm font-semibold text-highlighted">Projects</h2>
            <UButton size="xs" color="primary" icon="i-lucide-plus" label="New project" @click="newProjectWorkspaceId = selectedWorkspaceId; createProjectOpen = true" />
          </div>
        </template>

        <div v-if="filteredProjects.length === 0" class="text-xs text-muted py-4">
          No projects in this workspace yet. Create one to start chatting.
        </div>

        <ul v-else class="space-y-3">
          <li
            v-for="proj in filteredProjects"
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
                  <UBadge v-if="workspaceNameById[proj.workspace_id]" color="info" variant="subtle" size="xs" class="ml-1">
                    {{ workspaceNameById[proj.workspace_id] }}
                  </UBadge>
                </p>
                <p class="text-muted">
                  Role: <span class="text-default font-medium">{{ proj.my_role || 'owner' }}</span>
                  · Storage: <span class="text-default font-medium">{{ proj.storage_mode === 'local' ? 'Local data store' : 'Hosted storage' }}</span>
                </p>
              </div>
              <div class="flex items-center gap-1.5 shrink-0">
                <UButton
                  v-if="(proj.my_role || 'owner') !== 'viewer'"
                  size="xs"
                  color="neutral"
                  :variant="editingPolicyProjectId === proj.id ? 'soft' : 'ghost'"
                  icon="i-lucide-sliders-horizontal"
                  label="Models & MCP"
                  @click="openPolicyEditor(proj)"
                />
                <UButton
                  size="xs"
                  :color="activeProject?.id === proj.id ? 'primary' : 'neutral'"
                  :variant="activeProject?.id === proj.id ? 'soft' : 'outline'"
                  :label="activeProject?.id === proj.id ? 'Active' : 'Open'"
                  @click="selectProject(proj.id)"
                />
              </div>
            </div>

            <!-- Active project model / MCP policy summary badges -->
            <div class="flex flex-wrap items-center gap-1.5">
              <UBadge
                v-if="proj.default_model"
                color="primary"
                variant="subtle"
                size="xs"
                icon="i-lucide-cpu"
              >
                Default: {{ proj.default_model }}
              </UBadge>
              <UBadge
                :color="(proj.allowed_models?.length ?? 0) > 0 ? 'warning' : 'neutral'"
                variant="subtle"
                size="xs"
              >
                {{ (proj.allowed_models?.length ?? 0) > 0 ? `${proj.allowed_models?.length} allowed model(s)` : 'All models allowed' }}
              </UBadge>
              <UBadge
                :color="(proj.allowed_mcp_servers?.length ?? 0) > 0 ? 'info' : 'neutral'"
                variant="subtle"
                size="xs"
              >
                {{ (proj.allowed_mcp_servers?.length ?? 0) > 0 ? `${proj.allowed_mcp_servers?.length} allowed MCP server(s)` : 'All MCP servers allowed' }}
              </UBadge>
            </div>

            <!-- Collapsible per-project Model & MCP policy editor -->
            <div
              v-if="editingPolicyProjectId === proj.id"
              class="rounded-lg border border-muted bg-elevated/60 p-3 space-y-3"
            >
              <div class="space-y-1">
                <label class="block text-[11px] font-medium text-highlighted">
                  Default model for this project
                </label>
                <select
                  v-model="policyDefaultModel"
                  class="w-full rounded-md border border-default bg-default px-2 py-1.5 text-xs text-default"
                >
                  <option value="">Use connector default</option>
                  <option
                    v-for="m in (policyAllowedModels.length > 0 ? policyAllowedModels : allSelectableModelsForEditor(proj))"
                    :key="m"
                    :value="m"
                  >
                    {{ m }}
                  </option>
                </select>
                <p class="text-[11px] text-muted">
                  Auto-selected in Chat whenever you open this project.
                </p>
              </div>

              <template v-if="(proj.my_role || 'owner') === 'owner'">
                <div class="space-y-1.5">
                  <div class="flex items-center justify-between gap-2">
                    <span class="text-[11px] font-medium text-highlighted">
                      Allowed models <span class="font-normal text-muted">(leave unchecked to allow all)</span>
                    </span>
                    <button
                      v-if="policyAllowedModels.length > 0"
                      type="button"
                      class="text-[11px] text-primary hover:underline"
                      @click="policyAllowedModels = []"
                    >
                      Allow all
                    </button>
                  </div>
                  <p v-if="allSelectableModelsForEditor(proj).length === 0" class="text-[11px] text-muted">
                    No models discovered yet — connect an Ollama device to populate this list.
                  </p>
                  <div v-else class="flex flex-wrap gap-1.5">
                    <label
                      v-for="m in allSelectableModelsForEditor(proj)"
                      :key="m"
                      class="inline-flex items-center gap-1.5 rounded border px-2 py-1 text-[11px] cursor-pointer transition-colors"
                      :class="policyAllowedModels.some(x => x.toLowerCase() === m.toLowerCase())
                        ? 'border-primary bg-primary/10 text-highlighted'
                        : 'border-muted bg-default text-muted hover:text-default'"
                    >
                      <input
                        type="checkbox"
                        class="accent-primary"
                        :checked="policyAllowedModels.some(x => x.toLowerCase() === m.toLowerCase())"
                        @change="toggleAllowedModel(m)"
                      >
                      <span class="font-mono">{{ m }}</span>
                    </label>
                  </div>
                </div>

                <div class="space-y-1.5">
                  <div class="flex items-center justify-between gap-2">
                    <span class="text-[11px] font-medium text-highlighted">
                      Allowed MCP servers <span class="font-normal text-muted">(leave unchecked to allow all)</span>
                    </span>
                    <button
                      v-if="policyAllowedMCPServers.length > 0"
                      type="button"
                      class="text-[11px] text-primary hover:underline"
                      @click="policyAllowedMCPServers = []"
                    >
                      Allow all
                    </button>
                  </div>
                  <p v-if="allSelectableMCPForEditor(proj).length === 0" class="text-[11px] text-muted">
                    No MCP servers registered yet.
                  </p>
                  <div v-else class="flex flex-wrap gap-1.5">
                    <label
                      v-for="srv in allSelectableMCPForEditor(proj)"
                      :key="srv.server_id"
                      class="inline-flex items-center gap-1.5 rounded border px-2 py-1 text-[11px] cursor-pointer transition-colors"
                      :class="policyAllowedMCPServers.some(x => x.toLowerCase() === srv.server_id.toLowerCase())
                        ? 'border-primary bg-primary/10 text-highlighted'
                        : 'border-muted bg-default text-muted hover:text-default'"
                    >
                      <input
                        type="checkbox"
                        class="accent-primary"
                        :checked="policyAllowedMCPServers.some(x => x.toLowerCase() === srv.server_id.toLowerCase())"
                        @change="toggleAllowedMCP(srv.server_id)"
                      >
                      <span>{{ srv.name }}</span>
                      <code v-if="srv.name !== srv.server_id" class="text-[10px] text-muted">({{ srv.server_id }})</code>
                    </label>
                  </div>
                </div>
              </template>

              <div class="flex justify-end gap-2 pt-1">
                <UButton size="xs" color="neutral" variant="ghost" label="Cancel" @click="editingPolicyProjectId = null" />
                <UButton
                  size="xs"
                  color="primary"
                  icon="i-lucide-save"
                  label="Save policy"
                  :loading="savingPolicy"
                  @click="saveProjectPolicy(proj)"
                />
              </div>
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

        <UCard class="lma-panel">
          <template #header><h3 class="text-sm font-semibold text-highlighted">Usage · last 30 days</h3></template>
          <p v-if="loadingWorkspaceUsage" class="text-xs text-muted">Loading usage…</p>
          <p v-else-if="!workspaceUsage?.optedIn" class="text-xs text-muted">Usage tracking is off or unavailable. Enable it in Usage stats to see model runtime and tool calls here.</p>
          <div v-else class="grid gap-3 sm:grid-cols-3">
            <div class="rounded-lg border border-muted bg-default p-3"><p class="text-xs text-muted">Model runtime</p><p class="mt-1 font-semibold text-highlighted">{{ formatDurationNS(workspaceUsage.modelRuntimeNS) }}</p></div>
            <div class="rounded-lg border border-muted bg-default p-3"><p class="text-xs text-muted">Tool calls</p><p class="mt-1 font-semibold text-highlighted">{{ workspaceUsage.toolCalls.toLocaleString() }}</p></div>
            <div class="rounded-lg border border-muted bg-default p-3"><p class="text-xs text-muted">Tokens</p><p class="mt-1 font-semibold text-highlighted">{{ formatCompactNumber(workspaceUsage.tokens) }}</p></div>
          </div>
          <p class="mt-3 text-[11px] text-muted">Model runtime is generation time recorded for your projects. Live GPU utilization is available on the device, not in workspace usage stats.</p>
        </UCard>

        <div v-if="selectedWorkspace.kind === 'shared'" class="space-y-5">


        <UCard class="lma-panel">
          <template #header>
            <div class="flex items-center justify-between gap-2">
              <h2 class="text-sm font-semibold text-highlighted">Shared Workspace Members &amp; Permissions</h2>
              <UButton
                v-if="membersWorkspaceId"
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-refresh-cw"
                :loading="loadingMembers"
                aria-label="Refresh members"
                @click="loadWorkspaceMembers"
              />
            </div>
          </template>

          <div v-if="sharedWorkspaces.length === 0" class="text-xs text-muted py-3">
            Create or join a shared workspace to manage members and see who is online.
          </div>

          <div v-else class="space-y-3 text-xs">
            <p v-if="loadingMembers" class="text-muted py-2">Loading members…</p>
            <p v-else-if="workspaceMembers.length === 0" class="text-muted py-2">No members found.</p>

            <ul v-else class="space-y-2">
              <li
                v-for="m in workspaceMembers"
                :key="m.user_id"
                class="rounded-lg border border-muted bg-default p-2.5 flex flex-wrap items-center justify-between gap-2"
              >
                <div class="flex items-center gap-2 min-w-0">
                  <div class="relative shrink-0">
                    <UserAvatar :username="m.username || m.user_id.slice(0, 8)" size="xs" />
                    <span
                      v-if="onlineUserIds[m.user_id]"
                      class="absolute -bottom-0.5 -right-0.5 size-2.5 rounded-full bg-success ring-2 ring-default"
                      title="Currently online in this workspace"
                    />
                  </div>
                  <div class="min-w-0">
                    <div class="flex items-center gap-1.5">
                      <span class="font-medium text-highlighted truncate">
                        @{{ m.username || m.user_id.slice(0, 8) }}
                      </span>
                      <UBadge v-if="m.user_id === user?.id" color="neutral" variant="subtle" size="xs">
                        You
                      </UBadge>
                      <UBadge v-if="onlineUserIds[m.user_id]" color="success" variant="soft" size="xs">
                        Online
                      </UBadge>
                    </div>
                    <p class="text-[11px] text-muted">
                      {{ m.all_projects_access ? 'All projects' : 'Invited projects' }}
                    </p>
                  </div>
                </div>

                <div class="flex flex-wrap items-center gap-1.5 shrink-0">
                  <template v-if="canManageSelectedWorkspace && m.user_id !== user?.id">
                    <select
                      :value="m.role"
                      :disabled="updatingMemberId === m.user_id"
                      aria-label="Member role"
                      class="rounded-md border border-default bg-elevated px-2 py-1 text-xs text-default"
                      @change="updateMemberPermission(m, ($event.target as HTMLSelectElement).value as 'owner' | 'editor' | 'viewer', m.all_projects_access)"
                    >
                      <option value="owner">Owner</option>
                      <option value="editor">Editor</option>
                      <option value="viewer">Viewer</option>
                    </select>
                    <UButton
                      size="xs"
                      :color="m.all_projects_access ? 'primary' : 'neutral'"
                      :variant="m.all_projects_access ? 'soft' : 'outline'"
                      :disabled="updatingMemberId === m.user_id"
                      :label="m.all_projects_access ? 'All projects' : 'Scoped'"
                      @click="updateMemberPermission(m, m.role, !m.all_projects_access)"
                    />
                    <UButton
                      size="xs"
                      color="error"
                      variant="ghost"
                      icon="i-lucide-user-minus"
                      :loading="updatingMemberId === m.user_id"
                      label="Remove"
                      @click="removeMember(m)"
                    />
                  </template>
                  <template v-else>
                    <UBadge color="neutral" variant="soft" size="xs" class="capitalize">
                      {{ m.role }}
                    </UBadge>
                    <UButton
                      v-if="m.user_id === user?.id && m.role !== 'owner'"
                      size="xs"
                      color="error"
                      variant="ghost"
                      :loading="updatingMemberId === m.user_id"
                      label="Leave"
                      @click="removeMember(m)"
                    />
                  </template>
                </div>
              </li>
            </ul>
          </div>
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <div class="flex items-center justify-between gap-2">
              <h2 class="text-sm font-semibold text-highlighted">Shared Workspace Devices (GPU &amp; MCP)</h2>
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-refresh-cw"
                :loading="loadingWorkspaceDevices"
                :disabled="!membersWorkspaceId"
                @click="loadWorkspaceDevices(); refreshConnectors()"
              />
            </div>
          </template>

          <div class="space-y-3 text-xs">
            <p class="text-muted">
              Share one of your devices so every member of the selected shared workspace can use its GPU models and/or MCP servers automatically (including with Auto routing).
            </p>

            <form
              v-if="membersWorkspaceId && ownedConnectors.length > 0"
              class="rounded-lg border border-muted bg-muted/20 p-2.5 space-y-2"
              @submit.prevent="shareDeviceWithWorkspace"
            >
              <div class="flex flex-wrap items-center gap-2">
                <select
                  v-model="shareDeviceConnectorId"
                  aria-label="Select your device to share"
                  class="flex-1 min-w-44 rounded-md border border-default bg-default px-2 py-1 text-xs text-default"
                >
                  <option value="" disabled>Select your device…</option>
                  <option v-for="c in ownedConnectors" :key="c.id" :value="c.id">
                    {{ c.device_name || c.id.slice(0, 8) }} ({{ c.connected ? 'online' : 'offline' }})
                  </option>
                </select>
                <UButton
                  type="submit"
                  size="xs"
                  color="primary"
                  icon="i-lucide-share-2"
                  :loading="savingWorkspaceDevice"
                  :disabled="!shareDeviceConnectorId"
                  label="Share with workspace"
                />
              </div>
              <div class="flex flex-wrap items-center gap-4 text-[11px] text-default">
                <label class="inline-flex items-center gap-1.5 cursor-pointer">
                  <input v-model="shareDeviceAllowModels" type="checkbox" class="rounded border-default">
                  <span>Allow GPU / Models</span>
                </label>
                <label class="inline-flex items-center gap-1.5 cursor-pointer">
                  <input v-model="shareDeviceAllowMCP" type="checkbox" class="rounded border-default">
                  <span>Allow MCP Servers</span>
                </label>
              </div>
            </form>

            <p v-if="!membersWorkspaceId" class="text-muted">Select a shared workspace above to view or share devices.</p>
            <p v-else-if="loadingWorkspaceDevices" class="text-muted py-2">Loading shared devices…</p>
            <p v-else-if="workspaceDevices.length === 0" class="text-muted py-2">
              No devices are shared with this workspace yet.
            </p>
            <ul v-else class="space-y-2">
              <li
                v-for="d in workspaceDevices"
                :key="d.connector_id"
                class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-muted bg-default p-2.5"
              >
                <div class="min-w-0 space-y-0.5">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span class="font-medium text-highlighted">{{ d.connector_name || d.connector_id.slice(0, 8) }}</span>
                    <UBadge :color="d.connected && d.healthy ? 'success' : 'neutral'" variant="soft" size="xs">
                      {{ d.connected && d.healthy ? 'Online' : 'Offline' }}
                    </UBadge>
                    <UBadge v-if="d.allow_models" color="primary" variant="subtle" size="xs">GPU / Models</UBadge>
                    <UBadge v-if="d.allow_mcp" color="info" variant="subtle" size="xs">MCP</UBadge>
                  </div>
                  <p class="text-[11px] text-muted">
                    Owner: <span class="text-default">@{{ d.owner_username || d.owner_user_id }}</span>
                  </p>
                </div>
                <UButton
                  v-if="d.owner_user_id === user?.id || canManageSelectedWorkspace"
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-unlink"
                  :loading="unsharingDeviceId === d.connector_id"
                  label="Unshare"
                  @click="unshareDeviceFromWorkspace(d.connector_id)"
                />
              </li>
            </ul>
          </div>
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-sm font-semibold text-highlighted">Invite Member to Shared Workspace</h2>
          </template>

          <form class="space-y-3" @submit.prevent="sendInvite">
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
        <UCard v-else class="lma-panel">
          <div class="flex items-start gap-3">
            <UIcon name="i-lucide-lock-keyhole" class="size-5 text-primary shrink-0" />
            <div>
              <h3 class="text-sm font-semibold text-highlighted">Personal workspace</h3>
              <p class="mt-1 text-sm text-muted">This workspace is private. Choose a shared workspace to manage members, device access, MCP servers, and invitations.</p>
            </div>
          </div>
        </UCard>
      </section>
      <UCard v-else class="lma-panel"><p class="text-sm text-muted">Select a workspace to view its projects and settings.</p></UCard>
    </div>

    <UModal v-model:open="createWorkspaceOpen" title="Create shared workspace">
      <template #body>
        <form class="space-y-4" @submit.prevent="createWorkspace">
          <UFormField label="Workspace name" required>
            <UInput v-model="newWorkspaceName" autofocus placeholder="Team or organization name" class="w-full" />
          </UFormField>
          <p class="text-xs text-muted">You can invite members and share devices after creating the workspace.</p>
          <div class="flex justify-end gap-2">
            <UButton color="neutral" variant="ghost" label="Cancel" @click="createWorkspaceOpen = false" />
            <UButton type="submit" color="primary" label="Create workspace" :disabled="!newWorkspaceName.trim()" />
          </div>
        </form>
      </template>
    </UModal>

    <UModal v-model:open="createProjectOpen" title="Create project">
      <template #body>
        <form class="space-y-4" @submit.prevent="createProject">
          <UFormField label="Project name" required>
            <UInput v-model="newProjectName" autofocus placeholder="New project name" class="w-full" />
          </UFormField>
          <UFormField label="Workspace">
            <select v-model="newProjectWorkspaceId" class="w-full rounded-md border border-default bg-default px-2.5 py-2 text-sm text-default">
              <option v-for="ws in workspaces" :key="ws.id" :value="ws.id">{{ ws.name }} ({{ ws.kind }})</option>
            </select>
          </UFormField>
          <UFormField label="Storage">
            <select v-model="newProjectStorage" class="w-full rounded-md border border-default bg-default px-2.5 py-2 text-sm text-default">
              <option value="hosted">Hosted storage</option>
              <option value="local">Local data store</option>
            </select>
          </UFormField>
          <div class="flex justify-end gap-2">
            <UButton color="neutral" variant="ghost" label="Cancel" @click="createProjectOpen = false" />
            <UButton type="submit" color="primary" label="Create project" :disabled="!newProjectName.trim() || !newProjectWorkspaceId" />
          </div>
        </form>
      </template>
    </UModal>
  </div>
</template>
