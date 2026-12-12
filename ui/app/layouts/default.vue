<script setup lang="ts">
import { GITHUB_REPO_URL } from '~/data/docs'

const route = useRoute()
const { user, logout } = useAuth()
const { refresh: refreshConnectors, connectEvents, disconnectEvents, reset: resetConnectors } = useConnectors()
const { storageMode, isLocalOffline, refreshAll: refreshWorkspaces, reset: resetWorkspaces } = useWorkspaceContext()
const { reset: resetOnboarding } = useOnboarding()
const { reset: resetReliability } = useReliabilityPreferences()
const { reset: resetWorkflow } = useWorkflow()
const { recordLastVisited, reset: resetUserPrefs } = useUserPreferences()

const mobileNavOpen = ref(false)
const sidebarPreference = ref<boolean | null>(null)
const sidebarCollapsed = computed(() => sidebarPreference.value ?? route.path === '/')

function toggleSidebar() {
  sidebarPreference.value = !sidebarCollapsed.value
  try {
    localStorage.setItem('lma-navigation-collapsed', String(sidebarPreference.value))
  } catch { /* Navigation still works when local storage is unavailable. */ }
}

const mainNavItems = [
  { label: 'Overview', to: '/overview', icon: 'i-lucide-layout-dashboard' },
  { label: 'Chat', to: '/', icon: 'i-lucide-message-square' },
  { label: 'Work', to: '/work', icon: 'i-lucide-workflow' },
  { label: 'Devices', to: '/devices', icon: 'i-lucide-laptop' },
  { label: 'Files', to: '/files', icon: 'i-lucide-folder-open' },
  { label: 'Workspaces', to: '/workspaces', icon: 'i-lucide-layers' },
]

const toolNavItems = [
  { label: 'MCP servers & tools', to: '/mcp', icon: 'i-lucide-wrench' },
  { label: 'Plugin Store', to: '/plugins', icon: 'i-lucide-blocks' },
  { label: 'Installed', to: '/widgets', icon: 'i-lucide-panels-top-left' },
]

const insightNavItems = [
  { label: 'Usage & Stats', to: '/stats', icon: 'i-lucide-bar-chart-3' },
  { label: 'Docs & guides', to: '/doc', icon: 'i-lucide-book-open' },
]

const workNavItems = [
  { label: 'Runs', to: '/work', icon: 'i-lucide-list' },
  { label: 'Templates & Builder', to: '/work/templates', icon: 'i-lucide-blocks' },
  { label: 'Integrations & Vault', to: '/work/integrations', icon: 'i-lucide-key-round' },
]

function isNavActive(to: string): boolean {
  if (to === '/work') {
    return route.path === '/work' || route.path.startsWith('/work/')
  }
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
    { label: 'Setup guide', icon: 'i-lucide-rocket', to: '/onboarding' },
    { label: 'Settings', icon: 'i-lucide-settings', to: '/settings' },
    { label: 'Custom instructions', icon: 'i-lucide-sliders-horizontal', to: '/settings?tab=instructions' },
    { label: 'Sharing & Apps', icon: 'i-lucide-share-2', to: '/settings?tab=sharing' },
    { label: 'Theme & Appearance', icon: 'i-lucide-palette', to: '/settings?tab=appearance' },
    { label: 'GitHub', icon: 'i-lucide-github', to: GITHUB_REPO_URL, target: '_blank' },
  ],
  [
    { label: 'Sign out', icon: 'i-lucide-log-out', color: 'error' as const, onSelect: () => logout() },
  ],
])

let initializedForUserId = ''

async function initAuthenticatedState() {
  const currentUserId = user.value?.id || ''
  if (!currentUserId || initializedForUserId === currentUserId) return
  if (initializedForUserId && initializedForUserId !== currentUserId) {
    resetConnectors()
    resetWorkspaces()
    resetOnboarding()
    resetReliability()
    resetWorkflow()
    resetUserPrefs()
  }
  initializedForUserId = currentUserId
  await refreshConnectors()
  if (user.value?.id !== currentUserId) return
  await refreshWorkspaces()
  if (user.value?.id !== currentUserId) return
  connectEvents()
}

onMounted(async () => {
  try {
    const saved = localStorage.getItem('lma-navigation-collapsed')
    if (saved === 'true' || saved === 'false') sidebarPreference.value = saved === 'true'
  } catch { /* Use the route default. */ }
  await initAuthenticatedState()
  if (user.value?.id) {
    recordLastVisited(user.value.id, route.fullPath)
  }
})

watch(
  () => user.value?.id,
  async (id, prevId) => {
    if (prevId && id !== prevId) {
      initializedForUserId = ''
      resetConnectors()
      resetWorkspaces()
      resetOnboarding()
      resetReliability()
      resetUserPrefs()
    }
    if (id) {
      await initAuthenticatedState()
    } else {
      initializedForUserId = ''
      resetConnectors()
      resetWorkspaces()
      resetOnboarding()
      resetReliability()
      resetUserPrefs()
    }
  },
)

onBeforeUnmount(() => {
  disconnectEvents()
})

watch(() => route.fullPath, (fullPath) => {
  mobileNavOpen.value = false
  if (user.value?.id) {
    recordLastVisited(user.value.id, fullPath)
  }
})
</script>

<template>
  <div class="min-h-screen flex flex-col bg-default text-default">
    <header class="sticky top-0 z-40 h-14 border-b border-muted bg-elevated/95 backdrop-blur">
      <div class="h-full w-full px-3 sm:px-5 flex items-center justify-between gap-2">
        <div class="flex min-w-0 items-center gap-2 sm:gap-3">
          <UButton
            class="lg:hidden"
            icon="i-lucide-menu"
            color="neutral"
            variant="ghost"
            size="sm"
            aria-label="Open navigation menu"
            @click="mobileNavOpen = true"
          />
          <UButton
            class="hidden lg:inline-flex"
            :icon="sidebarCollapsed ? 'i-lucide-panel-left-open' : 'i-lucide-panel-left-close'"
            color="neutral"
            variant="ghost"
            size="sm"
            :aria-label="sidebarCollapsed ? 'Expand navigation sidebar' : 'Collapse navigation sidebar'"
            :aria-expanded="!sidebarCollapsed"
            aria-controls="app-navigation"
            @click="toggleSidebar"
          />

          <NuxtLink
            to="/"
            class="min-w-0 rounded-md focus-visible:outline-2 focus-visible:outline-primary"
            aria-label="Local Model Anywhere home"
          >
            <BrandMark size="sm" show-wordmark />
          </NuxtLink>
        </div>

        <div class="flex shrink-0 items-center gap-1 sm:gap-2">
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

    <div class="flex min-w-0 flex-1 items-stretch">
      <aside
        id="app-navigation"
        class="sticky top-14 hidden h-[calc(100dvh-3.5rem)] shrink-0 flex-col border-r border-muted bg-elevated/60 transition-[width] duration-200 lg:flex"
        :class="sidebarCollapsed ? 'w-16' : 'w-56 xl:w-60'"
        aria-label="App navigation"
      >
        <nav class="min-h-0 flex-1 space-y-5 overflow-y-auto px-2 py-4" aria-label="Main navigation">
          <div class="space-y-1">
            <p v-if="!sidebarCollapsed" class="px-3 pb-1 text-[11px] font-semibold uppercase tracking-wide text-muted">Main</p>
            <template v-for="item in mainNavItems" :key="item.to">
              <UTooltip v-if="sidebarCollapsed" :text="item.label" :content="{ side: 'right' }">
                <UButton
                  :to="item.to"
                  :icon="item.icon"
                  :aria-label="item.label"
                  :aria-current="isNavActive(item.to) ? 'page' : undefined"
                  class="w-full justify-center"
                  size="sm"
                  :color="isNavActive(item.to) ? 'primary' : 'neutral'"
                  :variant="isNavActive(item.to) ? 'soft' : 'ghost'"
                />
              </UTooltip>
              <UButton
                v-else
                :to="item.to"
                :icon="item.icon"
                :label="item.label"
                :aria-current="isNavActive(item.to) ? 'page' : undefined"
                class="w-full justify-start"
                size="sm"
                :color="isNavActive(item.to) ? 'primary' : 'neutral'"
                :variant="isNavActive(item.to) ? 'soft' : 'ghost'"
              />
              <div v-if="item.to === '/work' && isNavActive('/work') && !sidebarCollapsed" class="space-y-0.5 border-l border-muted ml-5 pl-2">
                <UButton
                  v-for="subItem in workNavItems"
                  :key="subItem.to"
                  :to="subItem.to"
                  :label="subItem.label"
                  :aria-current="route.path === subItem.to ? 'page' : undefined"
                  class="w-full justify-start text-xs"
                  size="xs"
                  :color="route.path === subItem.to ? 'primary' : 'neutral'"
                  :variant="route.path === subItem.to ? 'soft' : 'ghost'"
                />
              </div>
            </template>
          </div>

          <div class="space-y-1 border-t border-muted pt-4">
            <p v-if="!sidebarCollapsed" class="px-3 pb-1 text-[11px] font-semibold uppercase tracking-wide text-muted">Tools</p>
            <template v-for="item in toolNavItems" :key="item.to">
              <UTooltip v-if="sidebarCollapsed" :text="item.label" :content="{ side: 'right' }">
                <UButton :to="item.to" :icon="item.icon" :aria-label="item.label" :aria-current="isNavActive(item.to) ? 'page' : undefined" class="w-full justify-center" size="sm" :color="isNavActive(item.to) ? 'primary' : 'neutral'" :variant="isNavActive(item.to) ? 'soft' : 'ghost'" />
              </UTooltip>
              <UButton v-else :to="item.to" :icon="item.icon" :label="item.label" :aria-current="isNavActive(item.to) ? 'page' : undefined" class="w-full justify-start" size="sm" :color="isNavActive(item.to) ? 'primary' : 'neutral'" :variant="isNavActive(item.to) ? 'soft' : 'ghost'" />
            </template>
          </div>

          <div class="space-y-1 border-t border-muted pt-4">
            <p v-if="!sidebarCollapsed" class="px-3 pb-1 text-[11px] font-semibold uppercase tracking-wide text-muted">Explore</p>
            <template v-for="item in insightNavItems" :key="item.to">
              <UTooltip v-if="sidebarCollapsed" :text="item.label" :content="{ side: 'right' }">
                <UButton :to="item.to" :icon="item.icon" :aria-label="item.label" :aria-current="isNavActive(item.to) ? 'page' : undefined" class="w-full justify-center" size="sm" :color="isNavActive(item.to) ? 'primary' : 'neutral'" :variant="isNavActive(item.to) ? 'soft' : 'ghost'" />
              </UTooltip>
              <UButton v-else :to="item.to" :icon="item.icon" :label="item.label" :aria-current="isNavActive(item.to) ? 'page' : undefined" class="w-full justify-start" size="sm" :color="isNavActive(item.to) ? 'primary' : 'neutral'" :variant="isNavActive(item.to) ? 'soft' : 'ghost'" />
            </template>
          </div>
        </nav>

        <NuxtLink
          v-if="storageMode"
          to="/settings?tab=storage"
          class="flex items-center gap-2 border-t border-muted px-4 py-3 text-xs text-muted hover:text-default"
          :class="sidebarCollapsed ? 'justify-center' : ''"
          :aria-label="`Storage: ${storageMode.mode === 'local' ? (isLocalOffline ? 'Local offline' : 'Local') : 'Hosted'}`"
          :title="sidebarCollapsed ? 'Storage settings' : undefined"
        >
          <UIcon :name="storageMode.mode === 'local' ? 'i-lucide-hard-drive' : 'i-lucide-cloud'" class="size-4 shrink-0" />
          <span v-if="!sidebarCollapsed" class="truncate">{{ storageMode.mode === 'local' ? (isLocalOffline ? 'Local offline' : 'Local storage') : 'Hosted storage' }}</span>
        </NuxtLink>
      </aside>

      <main class="min-w-0 flex min-h-0 flex-1 flex-col">
        <slot />
      </main>
    </div>

    <USlideover v-model:open="mobileNavOpen" side="left" title="Navigation">
      <template #body>
        <nav class="flex flex-col gap-1.5" aria-label="Mobile navigation">
          <template v-for="item in mainNavItems" :key="item.to">
            <UButton :to="item.to" :icon="item.icon" :label="item.label" :aria-current="isNavActive(item.to) ? 'page' : undefined" block class="justify-start" :color="isNavActive(item.to) ? 'primary' : 'neutral'" :variant="isNavActive(item.to) ? 'soft' : 'ghost'" />
            <div v-if="item.to === '/work' && isNavActive('/work')" class="ml-5 space-y-1 border-l border-muted pl-2">
              <UButton v-for="subItem in workNavItems" :key="subItem.to" :to="subItem.to" :label="subItem.label" :aria-current="route.path === subItem.to ? 'page' : undefined" block class="justify-start" size="xs" :color="route.path === subItem.to ? 'primary' : 'neutral'" :variant="route.path === subItem.to ? 'soft' : 'ghost'" />
            </div>
          </template>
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
            <p class="px-2 text-xs font-semibold text-muted">Explore</p>
            <UButton
              v-for="item in insightNavItems"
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
          <NuxtLink v-if="storageMode" to="/settings?tab=storage" class="mt-3 flex items-center gap-2 border-t border-muted px-3 pt-4 text-xs text-muted">
            <UIcon :name="storageMode.mode === 'local' ? 'i-lucide-hard-drive' : 'i-lucide-cloud'" class="size-4" />
            {{ storageMode.mode === 'local' ? (isLocalOffline ? 'Local storage offline' : 'Local storage') : 'Hosted storage' }}
          </NuxtLink>
        </nav>
      </template>
    </USlideover>
  </div>
</template>
