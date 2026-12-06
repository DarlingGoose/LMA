<script setup lang="ts">
import { GITHUB_REPO_URL } from '~/data/docs'

const route = useRoute()
const { user, logout } = useAuth()
const { refresh: refreshConnectors, connectEvents, disconnectEvents } = useConnectors()
const { storageMode, isLocalOffline, refreshAll: refreshWorkspaces } = useWorkspaceContext()

const mobileNavOpen = ref(false)
const onboardingOpen = useState<boolean>('lma-onboarding-open', () => false)

const primaryNavItems = [
  { label: 'Chat', to: '/', icon: 'i-lucide-message-square' },
  { label: 'Devices', to: '/devices', icon: 'i-lucide-laptop' },
  { label: 'Files', to: '/files', icon: 'i-lucide-folder-open' },
  { label: 'Workspaces', to: '/workspaces', icon: 'i-lucide-layers' },
]

const toolNavItems = [
  { label: 'MCP servers & tools', to: '/mcp', icon: 'i-lucide-wrench' },
  { label: 'Plugin Store', to: '/plugins', icon: 'i-lucide-blocks' },
]

const moreNavItems = [
  { label: 'Settings', to: '/settings', icon: 'i-lucide-settings' },
  { label: 'Docs & guides', to: '/doc', icon: 'i-lucide-book-open' },
]

const toolMenuItems = [toolNavItems]
const moreMenuItems = [moreNavItems]
const isToolsActive = computed(() => toolNavItems.some(item => isNavActive(item.to)))
const isMoreActive = computed(() => moreNavItems.some(item => isNavActive(item.to)))

function isNavActive(to: string): boolean {
  if (to === '/workspaces') {
    return route.path === '/workspaces' || route.path.startsWith('/workspaces/')
  }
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
    { label: 'Settings', icon: 'i-lucide-settings', to: '/settings' },
    { label: 'Custom instructions', icon: 'i-lucide-sliders-horizontal', to: '/settings?tab=instructions' },
    { label: 'Sharing & Apps', icon: 'i-lucide-share-2', to: '/settings?tab=sharing' },
    { label: 'Theme & Appearance', icon: 'i-lucide-palette', to: '/settings?tab=appearance' },
    { label: 'Docs & guides', icon: 'i-lucide-book-open', to: '/doc' },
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
      <div class="h-full w-full px-3 sm:px-5 flex items-center justify-between gap-2">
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
              v-for="item in primaryNavItems"
              :key="item.to"
              :to="item.to"
              :icon="item.icon"
              :label="item.label"
              size="sm"
              :color="isNavActive(item.to) ? 'primary' : 'neutral'"
              :variant="isNavActive(item.to) ? 'soft' : 'ghost'"
            />
            <UDropdownMenu :items="toolMenuItems">
              <UButton
                icon="i-lucide-wrench"
                label="Tools"
                trailing-icon="i-lucide-chevron-down"
                size="sm"
                :color="isToolsActive ? 'primary' : 'neutral'"
                :variant="isToolsActive ? 'soft' : 'ghost'"
              />
            </UDropdownMenu>
            <UDropdownMenu :items="moreMenuItems">
              <UButton
                icon="i-lucide-ellipsis"
                label="More"
                trailing-icon="i-lucide-chevron-down"
                size="sm"
                :color="isMoreActive ? 'primary' : 'neutral'"
                :variant="isMoreActive ? 'soft' : 'ghost'"
              />
            </UDropdownMenu>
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
            v-for="item in primaryNavItems"
            :key="item.to"
            :to="item.to"
            :icon="item.icon"
            :label="item.label"
            block
            class="justify-start"
            :color="isNavActive(item.to) ? 'primary' : 'neutral'"
            :variant="isNavActive(item.to) ? 'soft' : 'ghost'"
          />
          <div class="pt-3 mt-2 border-t border-muted space-y-1.5">
            <p class="px-2 text-xs font-semibold text-muted">Tools</p>
            <UButton
              v-for="item in toolNavItems"
              :key="item.to"
              :to="item.to"
              :icon="item.icon"
              :label="item.label"
              block
              class="justify-start"
              :color="isNavActive(item.to) ? 'primary' : 'neutral'"
              :variant="isNavActive(item.to) ? 'soft' : 'ghost'"
            />
          </div>
          <div class="pt-3 mt-2 border-t border-muted space-y-1.5">
            <p class="px-2 text-xs font-semibold text-muted">More</p>
            <UButton
              v-for="item in moreNavItems"
              :key="item.to"
              :to="item.to"
              :icon="item.icon"
              :label="item.label"
              block
              class="justify-start"
              :color="isNavActive(item.to) ? 'primary' : 'neutral'"
              :variant="isNavActive(item.to) ? 'soft' : 'ghost'"
            />
          </div>
        </nav>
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
