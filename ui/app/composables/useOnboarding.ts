import type {
  OnboardingConflictResponse,
  OnboardingFeatureId,
  OnboardingState,
  OnboardingStepId,
} from '~/types/api'

export const ONBOARDING_STEP_ORDER: OnboardingStepId[] = [
  'welcome',
  'devices',
  'workspaces',
  'storage-memory',
  'reliability',
  'capabilities',
  'finish',
]

export interface OnboardingStepMeta {
  id: OnboardingStepId
  title: string
  shortTitle: string
  description: string
  icon: string
}

export const ONBOARDING_STEPS: OnboardingStepMeta[] = [
  {
    id: 'welcome',
    title: 'Welcome',
    shortTitle: 'Welcome',
    description: 'How LMA works and what is optional',
    icon: 'i-lucide-sparkles',
  },
  {
    id: 'devices',
    title: 'Devices',
    shortTitle: 'Devices',
    description: 'Connect local Ollama or Strata models',
    icon: 'i-lucide-laptop',
  },
  {
    id: 'workspaces',
    title: 'Workspaces',
    shortTitle: 'Workspaces',
    description: 'Projects and collaboration boundaries',
    icon: 'i-lucide-layers',
  },
  {
    id: 'storage-memory',
    title: 'Storage & memory',
    shortTitle: 'Storage',
    description: 'Residency, opt-in memory, and instructions',
    icon: 'i-lucide-hard-drive',
  },
  {
    id: 'reliability',
    title: 'Reliability',
    shortTitle: 'Reliability',
    description: 'Verification mode and limitations',
    icon: 'i-lucide-shield-check',
  },
  {
    id: 'capabilities',
    title: 'Tools & coding',
    shortTitle: 'Tools',
    description: 'OpenCode, MCP, files, plugins, and apps',
    icon: 'i-lucide-wrench',
  },
  {
    id: 'finish',
    title: 'Finish',
    shortTitle: 'Finish',
    description: 'Summary and next steps',
    icon: 'i-lucide-check-circle-2',
  },
]

let onboardingGeneration = 0

function extractConflict(err: unknown): OnboardingConflictResponse | null {
  if (!err || typeof err !== 'object') return null
  const anyErr = err as {
    statusCode?: number
    status?: number
    data?: OnboardingConflictResponse
    response?: { status?: number; _data?: OnboardingConflictResponse }
  }
  const status = anyErr.statusCode ?? anyErr.status ?? anyErr.response?.status
  if (status !== 409) return null
  const data = anyErr.data ?? anyErr.response?._data
  if (data && typeof data === 'object') return data
  return { error: 'revision_conflict', message: 'Onboarding state was updated elsewhere.' }
}

/**
 * Safely retires the obsolete browser-only onboarding dismissal key after
 * server-backed onboarding state is active.
 */
export function retireLegacyOnboardingKey(userId?: string | null) {
  if (!import.meta.client || !userId) return
  try {
    localStorage.removeItem(`lma-onboarding-dismissed:${userId}`)
  } catch {
    // Ignore storage failures.
  }
}

export function useOnboarding() {
  const api = useApi()
  const state = useState<OnboardingState | null>('lma-onboarding-state', () => null)
  const loaded = useState<boolean>('lma-onboarding-loaded', () => false)
  const loading = useState<boolean>('lma-onboarding-loading', () => false)
  const saving = useState<boolean>('lma-onboarding-saving', () => false)
  const error = useState<string | null>('lma-onboarding-error', () => null)
  const conflict = useState<OnboardingConflictResponse | null>('lma-onboarding-conflict', () => null)
  const hydratedForUserId = useState<string>('lma-onboarding-user-id', () => '')

  const isTerminal = computed(() => state.value?.status === 'completed' || state.value?.status === 'skipped')

  function reset() {
    onboardingGeneration++
    state.value = null
    loaded.value = false
    loading.value = false
    saving.value = false
    error.value = null
    conflict.value = null
    hydratedForUserId.value = ''
  }

  async function fetchState(force = false): Promise<OnboardingState | null> {
    const { user } = useAuth()
    const uid = user.value?.id || ''
    if (!uid) return null
    if (hydratedForUserId.value && hydratedForUserId.value !== uid) {
      reset()
    }
    if (loaded.value && !force && hydratedForUserId.value === uid) {
      return state.value
    }

    const gen = onboardingGeneration
    loading.value = true
    error.value = null
    conflict.value = null
    try {
      const res = await api.request<OnboardingState>('/v1/user/onboarding')
      if (gen !== onboardingGeneration) return state.value
      state.value = res
      loaded.value = true
      hydratedForUserId.value = uid
      retireLegacyOnboardingKey(uid)
      return res
    } catch (err) {
      if (gen !== onboardingGeneration) return state.value
      error.value = extractApiError(err).message || 'Unable to load onboarding progress.'
      return null
    } finally {
      if (gen === onboardingGeneration) {
        loading.value = false
      }
    }
  }

  async function updateProgress(patch: {
    current_step?: OnboardingStepId
    completed_steps?: OnboardingStepId[]
    skipped_steps?: OnboardingStepId[]
    selected_features?: OnboardingFeatureId[]
  }): Promise<OnboardingState | null> {
    const gen = onboardingGeneration
    saving.value = true
    error.value = null
    conflict.value = null
    try {
      const body: Record<string, unknown> = { ...patch }
      if (state.value?.revision) {
        body.expected_revision = state.value.revision
      }
      const res = await api.request<OnboardingState>('/v1/user/onboarding', {
        method: 'PATCH',
        body,
      })
      if (gen !== onboardingGeneration) return state.value
      state.value = res
      loaded.value = true
      return res
    } catch (err) {
      if (gen !== onboardingGeneration) return state.value
      const conf = extractConflict(err)
      if (conf) {
        conflict.value = conf
        if (conf.state) {
          state.value = conf.state
        }
        return null
      }
      error.value = extractApiError(err).message || 'Failed to save onboarding progress.'
      return null
    } finally {
      if (gen === onboardingGeneration) {
        saving.value = false
      }
    }
  }

  async function complete(extra?: {
    completed_steps?: OnboardingStepId[]
    skipped_steps?: OnboardingStepId[]
    selected_features?: OnboardingFeatureId[]
  }): Promise<OnboardingState | null> {
    const gen = onboardingGeneration
    saving.value = true
    error.value = null
    conflict.value = null
    try {
      const body: Record<string, unknown> = { ...(extra ?? {}) }
      if (state.value?.revision) {
        body.expected_revision = state.value.revision
      }
      const res = await api.request<OnboardingState>('/v1/user/onboarding/complete', {
        method: 'POST',
        body,
      })
      if (gen !== onboardingGeneration) return state.value
      state.value = res
      loaded.value = true
      return res
    } catch (err) {
      if (gen !== onboardingGeneration) return state.value
      const conf = extractConflict(err)
      if (conf) {
        conflict.value = conf
        if (conf.state) state.value = conf.state
        return null
      }
      error.value = extractApiError(err).message || 'Failed to complete setup.'
      return null
    } finally {
      if (gen === onboardingGeneration) {
        saving.value = false
      }
    }
  }

  async function skip(): Promise<OnboardingState | null> {
    const gen = onboardingGeneration
    saving.value = true
    error.value = null
    conflict.value = null
    try {
      const body: Record<string, unknown> = {}
      if (state.value?.revision) {
        body.expected_revision = state.value.revision
      }
      const res = await api.request<OnboardingState>('/v1/user/onboarding/skip', {
        method: 'POST',
        body,
      })
      if (gen !== onboardingGeneration) return state.value
      state.value = res
      loaded.value = true
      return res
    } catch (err) {
      if (gen !== onboardingGeneration) return state.value
      const conf = extractConflict(err)
      if (conf) {
        conflict.value = conf
        if (conf.state) state.value = conf.state
        return null
      }
      error.value = extractApiError(err).message || 'Failed to skip setup.'
      return null
    } finally {
      if (gen === onboardingGeneration) {
        saving.value = false
      }
    }
  }

  async function restartGuide(): Promise<OnboardingState | null> {
    const gen = onboardingGeneration
    saving.value = true
    error.value = null
    conflict.value = null
    try {
      const body: Record<string, unknown> = {}
      if (state.value?.revision) {
        body.expected_revision = state.value.revision
      }
      const res = await api.request<OnboardingState>('/v1/user/onboarding/reset', {
        method: 'POST',
        body,
      })
      if (gen !== onboardingGeneration) return state.value
      state.value = res
      loaded.value = true
      return res
    } catch (err) {
      if (gen !== onboardingGeneration) return state.value
      const conf = extractConflict(err)
      if (conf) {
        conflict.value = conf
        if (conf.state) state.value = conf.state
        return null
      }
      error.value = extractApiError(err).message || 'Failed to restart setup guide.'
      return null
    } finally {
      if (gen === onboardingGeneration) {
        saving.value = false
      }
    }
  }

  return {
    state,
    loaded,
    loading,
    saving,
    error,
    conflict,
    isTerminal,
    fetchState,
    updateProgress,
    complete,
    skip,
    restartGuide,
    reset,
  }
}
