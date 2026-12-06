import type { ReliabilityPreferencesResponse, ScopedReliabilityPreference } from '~/types/api'

export function useReliabilityPreferences() {
  const api = useApi()
  const prefs = useState<ReliabilityPreferencesResponse | null>('lma-reliability-prefs', () => null)
  const loading = ref(false)
  const supported = useState<boolean>('lma-reliability-supported', () => true)

  async function fetchPreferences(projectId?: string, conversationId?: string) {
    loading.value = true
    try {
      const qs = new URLSearchParams()
      if (projectId) qs.set('project_id', projectId)
      if (conversationId) qs.set('conversation_id', conversationId)
      const query = qs.toString() ? `?${qs.toString()}` : ''
      const res = await api.request<ReliabilityPreferencesResponse>(`/v1/chat/reliability/preferences${query}`, { method: 'GET' })
      prefs.value = res
      supported.value = true
      return res
    } catch {
      // Gracefully degrade when talking to older servers without reliability endpoints.
      supported.value = false
      return null
    } finally {
      loading.value = false
    }
  }

  async function savePreference(payload: ScopedReliabilityPreference) {
    const res = await api.request<ReliabilityPreferencesResponse>('/v1/chat/reliability/preferences', {
      method: 'PUT',
      body: payload as unknown as Record<string, unknown>,
    })
    prefs.value = res
    supported.value = true
    return res
  }

  return {
    prefs,
    loading,
    supported,
    fetchPreferences,
    savePreference,
  }
}
