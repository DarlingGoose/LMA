<script setup lang="ts">
import { GITHUB_REPO_URL } from '~/data/docs'
import { resolvePostAuthDestination, sanitizePostAuthRedirect } from '~/utils/routing'

definePageMeta({
  layout: 'auth',
})

const route = useRoute()
const { user, login, register, verifyTotp, registrationPolicy, registrationPolicyStatus, fetchRegistrationPolicy } = useAuth()
const { fetchState: fetchOnboardingState } = useOnboarding()
const { fetchPreferences: fetchUserPrefs, getLastVisited } = useUserPreferences()
const { activeTheme, themes, setTheme } = useTheme()

const hasInviteParam = computed(() =>
  typeof route.query.invite === 'string' && route.query.invite.trim().length > 0,
)

usePageSeo({
  title: () => hasInviteParam.value
    ? "You're invited to Local Model Anywhere"
    : 'Sign in — Local Model Anywhere',
  description: () => hasInviteParam.value
    ? 'Use this invite link to create your account on Local Model Anywhere and reach shared local Ollama models, MCP tools, and workspaces.'
    : 'Sign in or create an account to reach your local Ollama models, MCP tools, and private data stores.',
  path: '/login',
  type: 'website',
})

const initialInvite = typeof route.query.invite === 'string' ? route.query.invite.trim() : ''
const mode = ref<'login' | 'register' | 'totp'>(
  route.query.mode === 'register' || initialInvite ? 'register' : 'login',
)
const username = ref('')
const password = ref('')
const inviteCode = ref(initialInvite)
const discoverable = ref(false)
const totpCode = ref('')
const challengeToken = ref('')
const submitting = ref(false)
const errorMessage = ref('')

onMounted(async () => {
  const policy = await fetchRegistrationPolicy()
  if (!policy.registration_enabled && mode.value === 'register') {
    mode.value = 'login'
  }
})

watch(
  () => [route.query.mode, route.query.invite] as const,
  ([nextMode, nextInvite]) => {
    if (typeof nextInvite === 'string' && nextInvite.trim()) {
      inviteCode.value = nextInvite.trim()
    }
    if (mode.value !== 'totp') {
      const wantsRegister = nextMode === 'register' || (typeof nextInvite === 'string' && nextInvite.trim().length > 0)
      mode.value = wantsRegister && registrationPolicy.value.registration_enabled ? 'register' : 'login'
    }
  },
)

const redirectTarget = computed(() => {
  return sanitizePostAuthRedirect(route.query.redirect) || '/'
})

const highlights = [
  {
    icon: 'i-lucide-cable',
    title: 'Outbound GPU tunnel',
    description: 'Connect your home Ollama instance without opening inbound firewall ports.',
  },
  {
    icon: 'i-lucide-wrench',
    title: 'MCP tools & sandboxed files',
    description: 'Use local MCP servers and policy-scoped files from the browser or CLI.',
  },
  {
    icon: 'i-lucide-hard-drive',
    title: 'Local or hosted private data',
    description: 'Keep chats, search, memories, and instructions on your own device if you choose.',
  },
  {
    icon: 'i-lucide-layers',
    title: 'Projects & workspaces',
    description: 'Separate personal projects and shared workspaces with clear context boundaries.',
  },
]

const quickGuides = [
  { label: 'Quickstart', to: '/doc/getting-started', icon: 'i-lucide-rocket' },
  { label: 'Ollama Connector', to: '/doc/ollama-connector', icon: 'i-lucide-cpu' },
  { label: 'MCP Tools', to: '/doc/mcp-tools', icon: 'i-lucide-wrench' },
  { label: 'Local Private Data', to: '/doc/private-data', icon: 'i-lucide-hard-drive' },
]

async function navigateAfterAuth() {
  const safeExplicit = sanitizePostAuthRedirect(route.query.redirect)
  if (safeExplicit && safeExplicit !== '/') {
    await navigateTo(safeExplicit)
    return
  }

  let onboardingEligible = false
  let startPage: 'chat' | 'overview' | 'last_visited' = 'overview'
  try {
    const [onbRes, prefRes] = await Promise.allSettled([
      fetchOnboardingState(true),
      fetchUserPrefs(true),
    ])
    if (onbRes.status === 'fulfilled' && onbRes.value) {
      onboardingEligible = Boolean(onbRes.value.eligible_for_auto_prompt)
    }
    if (prefRes.status === 'fulfilled' && prefRes.value?.start_page) {
      startPage = prefRes.value.start_page
    }
  } catch {
    // Onboarding/preference lookup errors must never block access to LMA.
  }

  const dest = resolvePostAuthDestination({
    explicitRedirect: safeExplicit,
    onboardingEligible,
    startPage,
    lastVisitedPath: getLastVisited(user.value?.id),
  })
  await navigateTo(dest)
}

async function handleSubmit() {
  errorMessage.value = ''
  submitting.value = true
  try {
    if (mode.value === 'totp') {
      await verifyTotp(totpCode.value.trim(), challengeToken.value)
      await navigateAfterAuth()
      return
    }
    if (mode.value === 'register') {
      await register(username.value.trim(), password.value, inviteCode.value, discoverable.value)
      await navigateAfterAuth()
      return
    }
    const result = await login(username.value.trim(), password.value)
    if (result.totpRequired) {
      challengeToken.value = result.challengeToken || ''
      mode.value = 'totp'
      return
    }
    await navigateAfterAuth()
  } catch (e) {
    errorMessage.value = e instanceof Error ? e.message : 'Authentication failed. Check your credentials.'
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="w-full max-w-5xl py-4 sm:py-8">
    <div class="grid grid-cols-1 lg:grid-cols-12 gap-8 lg:gap-10 items-center">
      <!-- Left: Product overview & links to About / Guides -->
      <section class="lg:col-span-7 space-y-6 order-2 lg:order-1">
        <div class="space-y-3">
          <div class="flex items-center gap-3">
            <BrandMark size="lg" />
            <div>
              <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
                Local Model Anywhere
              </h1>
              <p class="text-xs sm:text-sm text-muted">
                Open-source, self-hostable access to your local models and tools.
              </p>
            </div>
          </div>

          <p class="text-sm sm:text-base text-default leading-relaxed">
            Use a GPU at home from anywhere through an authenticated outbound connection.
            Keep model inference, local files, and optional private chat storage under your own control.
          </p>
        </div>

        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div
            v-for="item in highlights"
            :key="item.title"
            class="rounded-xl border border-muted bg-elevated/80 p-3.5 flex items-start gap-3"
          >
            <div class="p-1.5 rounded-lg bg-muted text-primary shrink-0 mt-0.5">
              <UIcon :name="item.icon" class="size-4" />
            </div>
            <div class="min-w-0 space-y-0.5">
              <h2 class="text-sm font-semibold text-highlighted">
                {{ item.title }}
              </h2>
              <p class="text-xs text-muted leading-relaxed">
                {{ item.description }}
              </p>
            </div>
          </div>
        </div>

        <!-- About & Guides links -->
        <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-3">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <p class="text-sm font-semibold text-highlighted">
                New to Local Model Anywhere?
              </p>
              <p class="text-xs text-muted">
                Explore the architecture, capabilities, and self-hosting options before signing in.
              </p>
            </div>
            <UButton
              to="/about"
              color="primary"
              variant="soft"
              size="sm"
              icon="i-lucide-info"
              trailing-icon="i-lucide-arrow-right"
              label="Product overview"
            />
          </div>

          <div class="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-muted">
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-xs text-muted mr-1">Guides:</span>
              <UButton
                v-for="guide in quickGuides"
                :key="guide.to"
                :to="guide.to"
                :icon="guide.icon"
                :label="guide.label"
                color="neutral"
                variant="ghost"
                size="xs"
              />
            </div>

            <UButton
              :to="GITHUB_REPO_URL"
              target="_blank"
              rel="noopener noreferrer"
              color="neutral"
              variant="ghost"
              size="xs"
              icon="i-lucide-github"
              trailing-icon="i-lucide-external-link"
              label="GitHub"
            />
          </div>
        </div>
      </section>

      <!-- Right: Auth form card -->
      <section class="lg:col-span-5 w-full max-w-md mx-auto space-y-4 order-1 lg:order-2">
        <div class="text-center lg:text-left space-y-1">
          <h2 class="text-xl font-semibold tracking-tight text-highlighted">
            {{ mode === 'register' ? 'Create your account' : mode === 'totp' ? 'Two-factor verification' : 'Sign in' }}
          </h2>
          <p class="text-xs sm:text-sm text-muted">
            {{ mode === 'register'
              ? 'Register to connect your local Ollama models, MCP tools, and private data stores.'
              : mode === 'totp'
                ? 'Enter the 6-digit code from your authenticator app.'
                : 'Sign in to reach your local Ollama models, MCP tools, and private data stores.' }}
          </p>
        </div>

        <UCard class="lma-panel">
          <form class="space-y-4" @submit.prevent="handleSubmit">
            <UAlert
              v-if="mode === 'register' && hasInviteParam && !errorMessage"
              color="primary"
              variant="soft"
              icon="i-lucide-ticket"
              title="You've been invited!"
              description="Your invite code is pre-filled below. Pick a username and password to finish creating your account."
            />

            <UAlert
              v-if="errorMessage"
              color="error"
              variant="soft"
              icon="i-lucide-alert-circle"
              :title="errorMessage"
            />

            <template v-if="mode === 'totp'">
              <UFormField label="Authenticator code" name="totp" required>
                <UInput
                  v-model="totpCode"
                  inputmode="numeric"
                  autocomplete="one-time-code"
                  placeholder="6-digit code"
                  class="w-full"
                  autofocus
                />
              </UFormField>

              <div class="flex items-center justify-between gap-2">
                <UButton
                  type="button"
                  color="neutral"
                  variant="ghost"
                  label="Back"
                  @click="mode = 'login'"
                />
                <UButton
                  type="submit"
                  color="primary"
                  :loading="submitting"
                  label="Verify &amp; sign in"
                />
              </div>
            </template>

            <template v-else>
              <UFormField label="Username" name="username" required>
                <UInput
                  v-model="username"
                  autocomplete="username"
                  placeholder="Enter username"
                  class="w-full"
                  autofocus
                />
              </UFormField>

              <UFormField label="Password" name="password" required>
                <UInput
                  v-model="password"
                  type="password"
                  :autocomplete="mode === 'register' ? 'new-password' : 'current-password'"
                  placeholder="Enter password"
                  class="w-full"
                />
              </UFormField>

              <UFormField
                v-if="mode === 'register' && registrationPolicy.invite_required"
                label="Invite code"
                name="invite_code"
                required
                description="This server is invite-only. Ask the server admin for an invite code."
              >
                <UInput
                  v-model="inviteCode"
                  autocomplete="off"
                  placeholder="lma_inv_..."
                  class="w-full font-mono"
                />
              </UFormField>

              <p
                v-else-if="mode === 'register' && registrationPolicy.registration_mode === 'allowlist'"
                class="text-xs text-muted"
              >
                Registration on this server is restricted to pre-approved usernames.
              </p>

              <div v-if="mode === 'register'" class="rounded-lg border border-muted bg-default/60 p-3">
                <UCheckbox
                  v-model="discoverable"
                  label="Allow others on this server to find me by @username"
                  description="Off by default. Lets people search for you when sharing a device. You can change this anytime in Settings."
                />
              </div>

              <UButton
                type="submit"
                color="primary"
                block
                :loading="submitting"
                :label="mode === 'register' ? 'Create account' : 'Sign in'"
              />

              <p
                v-if="registrationPolicyStatus === 'error'"
                class="text-center text-xs text-muted pt-1"
              >
                Unable to verify server registration policy. You can still sign in with an existing account.
              </p>
              <div v-else-if="registrationPolicy.registration_enabled" class="text-center text-xs text-muted pt-1">
                <button
                  type="button"
                  class="text-primary hover:underline focus-visible:outline-2 focus-visible:outline-primary rounded"
                  @click="mode = mode === 'login' ? 'register' : 'login'; errorMessage = ''"
                >
                  {{ mode === 'login'
                    ? (registrationPolicy.invite_required ? 'Have an invite? Create account' : 'Need an account? Register')
                    : 'Already have an account? Sign in' }}
                </button>
              </div>
              <p v-else class="text-center text-xs text-muted pt-1">
                Self-registration is disabled on this server.
              </p>
            </template>
          </form>
        </UCard>

        <!-- Quick theme selector & About link -->
        <div class="flex flex-wrap items-center justify-between gap-2 text-xs text-muted px-1">
          <div class="flex items-center gap-2">
            <label for="login-theme-select">Theme:</label>
            <select
              id="login-theme-select"
              :value="activeTheme"
              class="rounded-md border border-muted bg-elevated px-2 py-1 text-xs text-default focus-visible:outline-2 focus-visible:outline-primary"
              @change="setTheme(($event.target as HTMLSelectElement).value as any)"
            >
              <option v-for="t in themes" :key="t.id" :value="t.id">
                {{ t.name }} ({{ t.dark ? 'Dark' : 'Light' }})
              </option>
            </select>
          </div>

          <NuxtLink
            to="/about"
            class="inline-flex items-center gap-1 text-primary hover:underline focus-visible:outline-2 focus-visible:outline-primary rounded"
          >
            <UIcon name="i-lucide-info" class="size-3.5" />
            <span>About LMA</span>
          </NuxtLink>
        </div>
      </section>
    </div>
  </div>
</template>
