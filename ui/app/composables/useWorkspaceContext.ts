import type { ProjectRecord, StorageModeResponse, WorkspaceInvitationRecord, WorkspaceRecord } from '~/types/api'

export function useWorkspaceContext() {
  const api = useApi()
  const { user } = useAuth()

  const workspaces = useState<WorkspaceRecord[]>('lma-workspaces', () => [])
  const pendingInvitations = useState<WorkspaceInvitationRecord[]>('lma-pending-workspace-invitations', () => [])
  const projects = useState<ProjectRecord[]>('lma-projects', () => [])
  const activeProjectId = useState<string>('lma-active-project-id', () => '')
  const storageMode = useState<StorageModeResponse | null>('lma-storage-mode', () => null)
  const loading = useState<boolean>('lma-workspace-loading', () => false)

  const activeProject = computed<ProjectRecord | null>(() => {
    if (!projects.value.length) return null
    return (
      projects.value.find(p => p.id === activeProjectId.value)
      ?? projects.value.find(p => p.id === user.value?.default_project_id)
      ?? projects.value.find(p => p.is_default)
      ?? projects.value[0]
      ?? null
    )
  })

  const activeWorkspace = computed<WorkspaceRecord | null>(() => {
    if (!activeProject.value) return workspaces.value[0] ?? null
    return workspaces.value.find(w => w.id === activeProject.value?.workspace_id) ?? workspaces.value[0] ?? null
  })

  const isLocalOffline = computed<boolean>(() => {
    if (!storageMode.value) return false
    return storageMode.value.mode === 'local' && !storageMode.value.online
  })

  async function refreshAll() {
    loading.value = true
    try {
      const [wsRes, projRes] = await Promise.allSettled([
        api.request<{ workspaces?: WorkspaceRecord[]; pending_invitations?: WorkspaceInvitationRecord[] } | WorkspaceRecord[]>('/v1/workspaces'),
        api.request<{ projects?: ProjectRecord[] } | ProjectRecord[]>('/v1/projects'),
      ])

      if (wsRes.status === 'fulfilled') {
        workspaces.value = Array.isArray(wsRes.value) ? wsRes.value : (wsRes.value.workspaces ?? [])
        pendingInvitations.value = Array.isArray(wsRes.value) ? [] : (wsRes.value.pending_invitations ?? [])
      }
      if (projRes.status === 'fulfilled') {
        projects.value = Array.isArray(projRes.value) ? projRes.value : (projRes.value.projects ?? [])
      }

      if (!activeProjectId.value && projects.value.length > 0) {
        const defaultProj = projects.value.find(p => p.id === user.value?.default_project_id)
          ?? projects.value.find(p => p.is_default)
          ?? projects.value[0]
        if (defaultProj) {
          activeProjectId.value = defaultProj.id
        }
      }

      await refreshStorageMode()
    } finally {
      loading.value = false
    }
  }

  async function refreshStorageMode() {
    try {
      const query = activeProjectId.value ? { project_id: activeProjectId.value } : undefined
      storageMode.value = await api.request<StorageModeResponse>('/v1/storage/mode', { query })
    } catch {
      // Keep last known storage mode if offline.
    }
  }

  async function selectProject(projectId: string) {
    activeProjectId.value = projectId
    await refreshStorageMode()
  }

  async function respondToWorkspaceInvitation(
    workspaceId: string,
    invitationId: string,
    decision: 'accept' | 'decline',
  ) {
    await api.request(
      `/v1/workspaces/${encodeURIComponent(workspaceId)}/invitations/${encodeURIComponent(invitationId)}/respond`,
      {
        method: 'POST',
        body: { decision },
      },
    )
    await refreshAll()
  }

  function reset() {
    workspaces.value = []
    pendingInvitations.value = []
    projects.value = []
    activeProjectId.value = ''
    storageMode.value = null
    loading.value = false
  }

  return {
    workspaces,
    pendingInvitations,
    projects,
    activeProjectId,
    activeProject,
    activeWorkspace,
    storageMode,
    isLocalOffline,
    loading,
    refreshAll,
    refreshStorageMode,
    selectProject,
    respondToWorkspaceInvitation,
    reset,
  }
}
