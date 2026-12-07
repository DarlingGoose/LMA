import type { ReliabilityPreferencesResponse, ScopedReliabilityPreference } from '~/types/api'

function getHttpStatus(err: unknown): number | undefined {
  if (!err || typeof err !== 'object') return undefined
  const anyErr = err as { statusCode?: number; status?: number; response?: { status?: number } }
  return anyErr.statusCode ?? anyErr.status ?? anyErr.response?.status
}

export function useReliabilityPreferences() {
  const api = useApi()
  const prefs = useState<ReliabilityPreferencesResponse | null>('lma-reliability-prefs', () => null)
  const loading = ref(false)
  const supported = useState<boolean>('lma-reliability-supported', () => true)
  const error = useState<string | null>('lma-reliability-error', () => null)

  async function fetchPreferences(projectId?: string, conversationId?: string) {
    loading.value = true
    error.value = null
    try {
      const qs = new URLSearchParams()
      if (projectId) qs.set('project_id', projectId)
      if (conversationId) qs.set('conversation_id', conversationId)
      const query = qs.toString() ? `?${qs.toString()}` : ''
      const res = await api.request<ReliabilityPreferencesResponse>(`/v1/chat/reliability/preferences${query}`, { method: 'GET' })
      prefs.value = res
      supported.value = true
      return res
    } catch (err) {
      const status = getHttpStatus(err)
      if (status === 404 || status === 405 || status === 501) {
        supported.value = false
        error.value = null
      } else {
        supported.value = true
        error.value = extractApiError(err).message || 'Unable to load reliability preferences'
      }
      return null
    } finally {
      loading.value = false
    }
  }

  async function savePreference(payload: ScopedReliabilityPreference) {
    error.value = null
    const res = await api.request<ReliabilityPreferencesResponse>('/v1/chat/reliability/preferences', {
      method: 'PUT',
      body: payload as unknown as Record<string, unknown>,
    })
    prefs.value = res
    supported.value = true
    return res
  }

  function reset() {
    prefs.value = null
    supported.value = true
    error.value = null
  }

  return {
    prefs,
    loading,
    supported,
    error,
    fetchPreferences,
    savePreference,
    reset,
  }
}
