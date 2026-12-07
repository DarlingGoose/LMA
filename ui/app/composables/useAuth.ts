import type { AuthUser, RegistrationPolicy } from '~/types/api'

export function useAuth() {
  const api = useApi()
  const user = useState<AuthUser | null>('lma-auth-user', () => null)
  const authLoaded = useState<boolean>('lma-auth-loaded', () => false)
  const loading = useState<boolean>('lma-auth-loading', () => false)
  const registrationPolicy = useState<RegistrationPolicy>('lma-registration-policy', () => ({
    registration_mode: 'invite',
    invite_required: true,
    registration_enabled: true,
  }))
  const registrationPolicyStatus = useState<'idle' | 'loaded' | 'error'>('lma-registration-policy-status', () => 'idle')

  async function fetchRegistrationPolicy(): Promise<RegistrationPolicy> {
    if (import.meta.server && !api.apiBase.value) {
      return registrationPolicy.value
    }
    try {
      const policy = await api.request<RegistrationPolicy>('/user/registration-policy')
      if (policy && policy.registration_mode) {
        registrationPolicy.value = policy
        registrationPolicyStatus.value = 'loaded'
      } else {
        registrationPolicyStatus.value = 'error'
      }
    } catch {
      registrationPolicyStatus.value = 'error'
    }
    return registrationPolicy.value
  }

  async function fetchUser(force = false): Promise<AuthUser | null> {
    if (authLoaded.value && !force) {
      return user.value
    }
    if (import.meta.server) {
      const cookieHeader = useRequestHeaders(['cookie']).cookie || ''
      // Without a session cookie on the UI host or without an external apiBase,
      // skip SSR loopback fetch. When an external apiBase is configured (e.g.
      // https://lma-api.example.com), the session cookie lives on the API host
      // and must be verified client-side with credentials: 'include'.
      if (!cookieHeader.includes('session=') || !api.apiBase.value) {
        user.value = null
        authLoaded.value = !api.apiBase.value && !cookieHeader.includes('session=')
        return null
      }
    }
    loading.value = true
    try {
      const me = await api.request<AuthUser>('/user')
      user.value = me
      return me
    } catch {
      user.value = null
      return null
    } finally {
      authLoaded.value = true
      loading.value = false
    }
  }

  async function login(username: string, password: string): Promise<{ totpRequired?: boolean; challengeToken?: string }> {
    const res = await api.request<{ totp_required?: boolean; challenge_token?: string } | null>('/user/login', {
      method: 'POST',
      body: { username, password },
    })
    if (res && res.totp_required) {
      return { totpRequired: true, challengeToken: res.challenge_token }
    }
    await fetchUser(true)
    return { totpRequired: false }
  }

  async function verifyTotp(code: string, challengeToken?: string): Promise<void> {
    await api.request('/user/login/totp', {
      method: 'POST',
      body: { code, challenge_token: challengeToken },
    })
    await fetchUser(true)
  }

  async function register(username: string, password: string, inviteCode?: string, discoverable = false): Promise<void> {
    const body: Record<string, unknown> = { username, password, discoverable }
    if (inviteCode && inviteCode.trim()) {
      body.invite_code = inviteCode.trim()
    }
    await api.request('/user/register', {
      method: 'POST',
      body,
    })
    await login(username, password)
  }

  async function logout(): Promise<void> {
    try {
      await api.request('/user/logout', { method: 'POST' })
    } catch {
      // Clear local session state even if server logout fails.
    }
    user.value = null
    authLoaded.value = true
    useConnectors().reset()
    useOnboarding().reset()
    useWorkspaceContext().reset()
    useReliabilityPreferences().reset()
    useUserPreferences().reset()
    await navigateTo('/login')
  }

  return {
    user,
    authLoaded,
    loading,
    registrationPolicy,
    registrationPolicyStatus,
    fetchUser,
    fetchRegistrationPolicy,
    login,
    verifyTotp,
    register,
    logout,
  }
}
