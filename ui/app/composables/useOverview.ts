import type { ConversationSummary, RetentionPolicy } from '~/types/api'
import { countPermittedModelRoutes } from '~/utils/connectors'

export function useOverview() {
  const api = useApi()
  const { user } = useAuth()
  const connectorsApi = useConnectors()
  const workspaceApi = useWorkspaceContext()
  const onboardingApi = useOnboarding()
  const reliabilityApi = useReliabilityPreferences()

  const retention = ref<RetentionPolicy | null>(null)
  const retentionLoading = ref(false)
  const retentionError = ref<string | null>(null)

  const recentConversations = ref<ConversationSummary[]>([])
  const conversationsLoading = ref(false)
  const conversationsError = ref<string | null>(null)

  const checklistHidden = ref(false)

  function checklistHiddenKey(): string {
    return user.value?.id ? `lma-overview-checklist-hidden:${user.value.id}` : ''
  }

  function loadChecklistHidden() {
    if (!import.meta.client) return
    const key = checklistHiddenKey()
    if (!key) return
    try {
      checklistHidden.value = localStorage.getItem(key) === '1'
    } catch {
      checklistHidden.value = false
    }
  }

  function hideChecklist() {
    checklistHidden.value = true
    if (!import.meta.client) return
    const key = checklistHiddenKey()
    if (!key) return
    try {
      localStorage.setItem(key, '1')
    } catch {
      // Ignore storage failures.
    }
  }

  function showChecklist() {
    checklistHidden.value = false
    if (!import.meta.client) return
    const key = checklistHiddenKey()
    if (!key) return
    try {
      localStorage.removeItem(key)
    } catch {
      // Ignore storage failures.
    }
  }

  async function loadRetention() {
    if (workspaceApi.isLocalOffline.value) {
      retention.value = null
      retentionError.value = null
      return
    }
    retentionLoading.value = true
    retentionError.value = null
    try {
      retention.value = await api.request<RetentionPolicy>('/v1/chat/retention', {
        query: workspaceApi.activeProjectId.value ? { project_id: workspaceApi.activeProjectId.value } : undefined,
      })
    } catch (err) {
      retentionError.value = extractApiError(err).message || 'Unable to load memory settings.'
    } finally {
      retentionLoading.value = false
    }
  }

  async function loadRecentConversations() {
    if (workspaceApi.isLocalOffline.value) {
      recentConversations.value = []
      conversationsError.value = null
      return
    }
    conversationsLoading.value = true
    conversationsError.value = null
    try {
      const res = await api.request<{ conversations?: ConversationSummary[] } | ConversationSummary[]>(
        '/v1/chat/conversations',
        {
          query: {
            project_id: workspaceApi.activeProjectId.value || undefined,
            limit: 6,
            offset: 0,
          },
        },
      )
      recentConversations.value = Array.isArray(res) ? res : (res.conversations ?? [])
    } catch (err) {
      conversationsError.value = extractApiError(err).message || 'Unable to load recent conversations.'
    } finally {
      conversationsLoading.value = false
    }
  }

  const projectAllowedModelsSet = computed<ReadonlySet<string>>(() => {
    const list = workspaceApi.activeProject.value?.allowed_models ?? []
    return new Set(list.map(m => m.trim().toLowerCase()).filter(Boolean))
  })

  const permittedModels = computed(() =>
    countPermittedModelRoutes(
      connectorsApi.connectors.value,
      projectAllowedModelsSet.value.size > 0 ? projectAllowedModelsSet.value : undefined,
    ),
  )

  const activeRequestsTotal = computed(() =>
    connectorsApi.connectors.value.reduce((acc, c) => acc + (c.connected && c.healthy ? (c.active_count || 0) : 0), 0),
  )

  const queuedRequestsTotal = computed(() =>
    connectorsApi.connectors.value.reduce((acc, c) => acc + (c.connected && c.healthy ? (c.queued_count || 0) : 0), 0),
  )

  async function refreshAll() {
    loadChecklistHidden()
    await Promise.allSettled([
      connectorsApi.refresh(),
      workspaceApi.refreshAll(),
      onboardingApi.fetchState(true),
      reliabilityApi.fetchPreferences(workspaceApi.activeProjectId.value || undefined),
    ])
    await Promise.allSettled([
      loadRetention(),
      loadRecentConversations(),
    ])
  }

  async function refreshProjectScoped() {
    await Promise.allSettled([
      reliabilityApi.fetchPreferences(workspaceApi.activeProjectId.value || undefined),
      loadRetention(),
      loadRecentConversations(),
    ])
  }

  return {
    retention,
    retentionLoading,
    retentionError,
    recentConversations,
    conversationsLoading,
    conversationsError,
    checklistHidden,
    permittedModels,
    activeRequestsTotal,
    queuedRequestsTotal,
    loadRetention,
    loadRecentConversations,
    refreshAll,
    refreshProjectScoped,
    hideChecklist,
    showChecklist,
  }
}
