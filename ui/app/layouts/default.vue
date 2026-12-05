<script setup lang="ts">
import { GITHUB_REPO_URL } from '~/data/docs'

const route = useRoute()
const { user, logout } = useAuth()
const { refresh: refreshConnectors, connectEvents, disconnectEvents } = useConnectors()
const { storageMode, isLocalOffline, refreshAll: refreshWorkspaces } = useWorkspaceContext()

const mobileNavOpen = ref(false)
const onboardingOpen = useState<boolean>('lma-onboarding-open', () => false)

const navItems = [
  { label: 'Chat', to: '/', icon: 'i-lucide-message-square' },
  { label: 'Devices', to: '/devices', icon: 'i-lucide-laptop' },
  { label: 'MCP', to: '/mcp', icon: 'i-lucide-wrench' },
  { label: 'Plugins', to: '/plugins', icon: 'i-lucide-blocks' },
  { label: 'Files', to: '/files', icon: 'i-lucide-folder-open' },
  { label: 'OpenCode', to: '/opencode', icon: 'i-lucide-terminal' },
  { label: 'Workspaces', to: '/workspaces', icon: 'i-lucide-layers' },
  { label: 'Settings', to: '/settings', icon: 'i-lucide-settings' },
  { label: 'Docs', to: '/doc', icon: 'i-lucide-book-open' },
]

function isNavActive(to: string): boolean {
  if (to === '/doc') {
    return route.path === '/doc' || route.path.startsWith('/doc/')
  }
  return route.path === to
}

const accountMenuItems = computed(() => [
  [
    { label: user.value?.username ? `Signed in as ${user.value.username}` : 'Account', disabled: true },
  ],
  [
    { label: 'Setup guide', icon: 'i-lucide-rocket', onSelect: () => { onboardingOpen.value = true } },
    { label: 'Custom instructions', icon: 'i-lucide-sliders-horizontal', to: '/settings?tab=instructions' },
    { label: 'Sharing & Apps', icon: 'i-lucide-share-2', to: '/settings?tab=sharing' },
    { label: 'Theme & Appearance', icon: 'i-lucide-palette', to: '/settings?tab=appearance' },
    { label: 'About & Guides', icon: 'i-lucide-book-open', to: '/doc' },
    { label: 'GitHub', icon: 'i-lucide-github', to: GITHUB_REPO_URL, target: '_blank' },
  ],
  [
    { label: 'Sign out', icon: 'i-lucide-log-out', color: 'error' as const, onSelect: () => logout() },
  ],
])

function dismissOnboarding() {
  if (import.meta.client && user.value?.id) {
    try {
      localStorage.setItem(`lma-onboarding-dismissed:${user.value.id}`, '1')
    } catch {
      // Ignore storage failures.
    }
  }
}

let initializedForUserId = ''

async function initAuthenticatedState() {
  if (!user.value || initializedForUserId === user.value.id) return
  initializedForUserId = user.value.id
  const list = await refreshConnectors()
  await refreshWorkspaces()
  connectEvents()
  try {
    const dismissed = localStorage.getItem(`lma-onboarding-dismissed:${user.value.id}`) === '1'
    if (!dismissed && list.length === 0) {
      onboardingOpen.value = true
    }
  } catch {
    // Ignore storage failures.
  }
}

onMounted(async () => {
  await initAuthenticatedState()
})

watch(
  () => user.value?.id,
  async (id) => {
    if (id) {
      await initAuthenticatedState()
    } else {
      initializedForUserId = ''
      disconnectEvents()
    }
  },
)

onBeforeUnmount(() => {
  disconnectEvents()
})

watch(() => route.path, () => {
  mobileNavOpen.value = false
})
</script>

<template>
  <div class="min-h-screen flex flex-col bg-default text-default">
    <header class="sticky top-0 z-40 h-14 border-b border-muted bg-elevated/95 backdrop-blur">
      <div class="h-full max-w-[1600px] mx-auto px-3 sm:px-4 flex items-center justify-between gap-2">
        <!-- Left: mobile menu + brand + primary navigation -->
        <div class="flex items-center gap-2 sm:gap-4 min-w-0">
          <UButton
            class="lg:hidden"
            icon="i-lucide-menu"
            color="neutral"
            variant="ghost"
            size="sm"
            aria-label="Open navigation menu"
            @click="mobileNavOpen = true"
          />

          <NuxtLink
            to="/"
            class="flex items-center gap-2 focus-visible:outline-2 focus-visible:outline-primary rounded-md"
          >
            <BrandMark size="sm" show-wordmark />
          </NuxtLink>

          <nav class="hidden lg:flex items-center gap-1" aria-label="Main navigation">
            <UButton
              v-for="item in navItems"
              :key="item.to"
              :to="item.to"
              :icon="item.icon"
              :label="item.label"
              size="sm"
              :color="isNavActive(item.to) ? 'primary' : 'neutral'"
              :variant="isNavActive(item.to) ? 'soft' : 'ghost'"
            />
          </nav>
        </div>

        <!-- Right: storage badge, compact connector activity indicator, account -->
        <div class="flex items-center gap-2 shrink-0">
          <NuxtLink
            v-if="storageMode"
            to="/settings?tab=storage"
            class="hidden md:inline-flex"
            aria-label="Data storage mode status"
          >
            <UBadge
              :color="isLocalOffline ? 'warning' : (storageMode.mode === 'local' ? 'primary' : 'neutral')"
              variant="soft"
              size="sm"
              class="gap-1"
            >
              <UIcon :name="storageMode.mode === 'local' ? 'i-lucide-hard-drive' : 'i-lucide-cloud'" class="size-3.5" />
              <span>
                {{ storageMode.mode === 'local'
                  ? (storageMode.online ? 'Local store' : 'Local offline · Unsaved')
                  : 'Hosted store' }}
              </span>
            </UBadge>
          </NuxtLink>

          <NotificationsPopover />

          <ConnectorActivityIndicator />

          <UDropdownMenu v-if="user" :items="accountMenuItems">
            <UButton
              color="neutral"
              variant="ghost"
              size="sm"
              class="gap-2"
              aria-label="Account menu"
            >
              <UserAvatar :username="user.username" :avatar-url="user.avatar_url" size="xs" />
              <span class="hidden sm:inline text-xs font-medium">{{ user.username }}</span>
            </UButton>
          </UDropdownMenu>
        </div>
      </div>
    </header>

    <!-- Mobile slideover navigation -->
    <USlideover v-model:open="mobileNavOpen" side="left" title="Navigation">
      <template #body>
        <nav class="flex flex-col gap-1.5" aria-label="Mobile navigation">
          <UButton
            v-for="item in navItems"
            :key="item.to"
            :to="item.to"
            :icon="item.icon"
            :label="item.label"
            block
            class="justify-start"
            :color="isNavActive(item.to) ? 'primary' : 'neutral'"
            :variant="isNavActive(item.to) ? 'soft' : 'ghost'"
          />
        </nav>

        <div class="mt-6 pt-4 border-t border-muted space-y-2 text-xs text-muted">
          <p class="font-semibold text-highlighted">Resources &amp; Account</p>
          <NuxtLink to="/doc" class="block py-1 hover:text-primary">
            About LMA &amp; Documentation
          </NuxtLink>
          <NuxtLink to="/doc/getting-started" class="block py-1 hover:text-primary">
            Quickstart &amp; CLI Guides
          </NuxtLink>
          <a
            :href="GITHUB_REPO_URL"
            target="_blank"
            rel="noopener noreferrer"
            class="block py-1 hover:text-primary"
          >
            GitHub Repository
          </a>
          <NuxtLink to="/settings?tab=sharing" class="block py-1 hover:text-primary">
            Owner shares &amp; incoming shared connectors
          </NuxtLink>
          <NuxtLink to="/settings?tab=sharing" class="block py-1 hover:text-primary">
            Connected Apps &amp; OAuth consent
          </NuxtLink>
        </div>
      </template>
    </USlideover>

    <main class="flex-1 flex flex-col min-h-0">
      <slot />
    </main>

    <OnboardingChecklist
      v-model:open="onboardingOpen"
      @dismiss="dismissOnboarding"
    />
  </div>
</template>
