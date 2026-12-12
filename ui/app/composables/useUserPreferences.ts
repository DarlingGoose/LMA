import type { UserStartPage, UserUIPreferences } from '~/types/api'
import { sanitizeLastVisitedRoute } from '~/utils/routing'

function lastVisitedStorageKey(userId: string): string {
  return `lma-last-visited:${userId}`
}

export function useUserPreferences() {
  const api = useApi()
  const prefs = useState<UserUIPreferences>('lma-user-ui-prefs', () => ({
    start_page: 'overview',
  }))
  const loaded = useState<boolean>('lma-user-ui-prefs-loaded', () => false)
  const loading = useState<boolean>('lma-user-ui-prefs-loading', () => false)
  const saving = useState<boolean>('lma-user-ui-prefs-saving', () => false)
  const error = useState<string | null>('lma-user-ui-prefs-error', () => null)

  async function fetchPreferences(force = false): Promise<UserUIPreferences> {
    if (loaded.value && !force) return prefs.value
    loading.value = true
    error.value = null
    try {
      const res = await api.request<UserUIPreferences>('/v1/user/preferences')
      if (res && res.start_page) {
        prefs.value = res
      }
      loaded.value = true
      return prefs.value
    } catch (err) {
      error.value = extractApiError(err).message || 'Unable to load start page preference.'
      return prefs.value
    } finally {
      loading.value = false
    }
  }

  async function saveStartPage(startPage: UserStartPage): Promise<UserUIPreferences | null> {
    saving.value = true
    error.value = null
    try {
      const res = await api.request<UserUIPreferences>('/v1/user/preferences', {
        method: 'PATCH',
        body: { start_page: startPage },
      })
      prefs.value = res
      loaded.value = true
      return res
    } catch (err) {
      error.value = extractApiError(err).message || 'Unable to save start page preference.'
      return null
    } finally {
      saving.value = false
    }
  }

  function recordLastVisited(userId: string | undefined, fullPath: string) {
    if (!import.meta.client || !userId) return
    const safe = sanitizeLastVisitedRoute(fullPath)
    if (!safe) return
    try {
      localStorage.setItem(lastVisitedStorageKey(userId), safe)
    } catch {
      // Ignore storage failures.
    }
  }

  function getLastVisited(userId: string | undefined): string | null {
    if (!import.meta.client || !userId) return null
    try {
      const raw = localStorage.getItem(lastVisitedStorageKey(userId))
      return raw ? sanitizeLastVisitedRoute(raw) : null
    } catch {
      return null
    }
  }

  function reset() {
    prefs.value = { start_page: 'overview' }
    loaded.value = false
    loading.value = false
    saving.value = false
    error.value = null
  }

  return {
    prefs,
    loaded,
    loading,
    saving,
    error,
    fetchPreferences,
    saveStartPage,
    recordLastVisited,
    getLastVisited,
    reset,
  }
}
