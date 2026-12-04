<script setup lang="ts">
import { DOC_CATEGORIES, GITHUB_REPO_URL, getGuidesByCategory } from '~/data/docs'

const route = useRoute()
const { user, registrationPolicy, fetchRegistrationPolicy } = useAuth()
const { activeTheme, themes, setTheme } = useTheme()

const mobileNavOpen = ref(false)

onMounted(() => {
  if (!user.value) {
    fetchRegistrationPolicy()
  }
})

const isAboutActive = computed(() =>
  route.path === '/doc' || route.path === '/about' || route.path === '/docs',
)

function isGuideActive(slug: string): boolean {
  return route.path === `/doc/${slug}` || route.path === `/docs/${slug}`
}

watch(() => route.path, () => {
  mobileNavOpen.value = false
})
</script>

<template>
  <div class="min-h-screen flex flex-col bg-default text-default">
    <header class="sticky top-0 z-40 h-14 border-b border-muted bg-elevated/95 backdrop-blur">
      <div class="h-full max-w-6xl mx-auto px-3 sm:px-6 flex items-center justify-between gap-3">
        <!-- Left: mobile nav toggle + brand + primary doc nav -->
        <div class="flex items-center gap-2 sm:gap-4 min-w-0">
          <UButton
            class="lg:hidden"
            icon="i-lucide-menu"
            color="neutral"
            variant="ghost"
            size="sm"
            aria-label="Open documentation navigation"
            @click="mobileNavOpen = true"
          />

          <NuxtLink
            :to="user ? '/' : '/doc'"
            class="flex items-center gap-2 focus-visible:outline-2 focus-visible:outline-primary rounded-md"
          >
            <BrandMark size="sm" show-wordmark />
          </NuxtLink>

          <nav class="hidden sm:flex items-center gap-1" aria-label="Documentation navigation">
            <UButton
              to="/doc"
              icon="i-lucide-info"
              label="About"
              size="sm"
              :color="isAboutActive ? 'primary' : 'neutral'"
              :variant="isAboutActive ? 'soft' : 'ghost'"
            />
            <UButton
              to="/doc/getting-started"
              icon="i-lucide-book-open"
              label="Guides"
              size="sm"
              :color="!isAboutActive ? 'primary' : 'neutral'"
              :variant="!isAboutActive ? 'soft' : 'ghost'"
            />
          </nav>
        </div>

        <!-- Right: compact theme picker + auth actions -->
        <div class="flex items-center gap-2 shrink-0">
          <div class="hidden md:flex items-center gap-1.5 text-xs text-muted">
            <label for="docs-theme-select" class="sr-only">Theme</label>
            <select
              id="docs-theme-select"
              :value="activeTheme"
              aria-label="Theme"
              class="rounded-md border border-muted bg-default px-2 py-1 text-xs text-default focus-visible:outline-2 focus-visible:outline-primary"
              @change="setTheme(($event.target as HTMLSelectElement).value as any)"
            >
              <option v-for="t in themes" :key="t.id" :value="t.id">
                {{ t.name }}
              </option>
            </select>
          </div>

          <UButton
            :to="GITHUB_REPO_URL"
            target="_blank"
            rel="noopener noreferrer"
            color="neutral"
            variant="ghost"
            size="sm"
            icon="i-lucide-github"
            aria-label="Local Model Anywhere on GitHub"
          />

          <template v-if="user">
            <UButton
              to="/"
              color="primary"
              variant="solid"
              size="sm"
              icon="i-lucide-message-square"
              label="Open Chat"
            />
          </template>
          <template v-else>
            <UButton
              to="/login"
              :color="registrationPolicy.registration_enabled ? 'neutral' : 'primary'"
              :variant="registrationPolicy.registration_enabled ? 'ghost' : 'solid'"
              size="sm"
              label="Sign in"
            />
            <UButton
              v-if="registrationPolicy.registration_enabled"
              to="/login?mode=register"
              color="primary"
              variant="solid"
              size="sm"
              label="Create account"
            />
          </template>
        </div>
      </div>
    </header>

    <!-- Mobile slideover sidebar -->
    <USlideover v-model:open="mobileNavOpen" side="left" title="About & Guides">
      <template #body>
        <div class="space-y-5">
          <div>
            <p class="px-2 mb-1.5 text-xs font-semibold uppercase tracking-wider text-muted">
              Overview
            </p>
            <UButton
              to="/doc"
              icon="i-lucide-info"
              label="About Local Model Anywhere"
              block
              class="justify-start"
              :color="isAboutActive ? 'primary' : 'neutral'"
              :variant="isAboutActive ? 'soft' : 'ghost'"
            />
          </div>

          <div v-for="category in DOC_CATEGORIES" :key="category.id" class="space-y-1">
            <p class="px-2 mb-1.5 text-xs font-semibold uppercase tracking-wider text-muted">
              {{ category.id }}
            </p>
            <UButton
              v-for="guide in getGuidesByCategory(category.id)"
              :key="guide.slug"
              :to="`/doc/${guide.slug}`"
              :icon="guide.icon"
              :label="guide.title"
              block
              class="justify-start"
              :color="isGuideActive(guide.slug) ? 'primary' : 'neutral'"
              :variant="isGuideActive(guide.slug) ? 'soft' : 'ghost'"
            />
          </div>

          <div class="pt-4 border-t border-muted space-y-2">
            <label for="docs-theme-select-mobile" class="block text-xs font-medium text-muted">
              Theme
            </label>
            <select
              id="docs-theme-select-mobile"
              :value="activeTheme"
              class="w-full rounded-md border border-muted bg-default px-2.5 py-1.5 text-xs text-default focus-visible:outline-2 focus-visible:outline-primary"
              @change="setTheme(($event.target as HTMLSelectElement).value as any)"
            >
              <option v-for="t in themes" :key="t.id" :value="t.id">
                {{ t.name }} ({{ t.dark ? 'Dark' : 'Light' }})
              </option>
            </select>
          </div>
        </div>
      </template>
    </USlideover>

    <!-- Main two-column shell -->
    <div class="flex-1 w-full max-w-6xl mx-auto px-4 sm:px-6 py-6 sm:py-8 lg:grid lg:grid-cols-[240px_minmax(0,1fr)] lg:gap-8">
      <!-- Desktop left navigation sidebar -->
      <aside class="hidden lg:block" aria-label="Documentation sections">
        <div class="sticky top-20 space-y-5 max-h-[calc(100vh-6rem)] overflow-y-auto pr-2">
          <div>
            <p class="px-2.5 mb-1.5 text-xs font-semibold uppercase tracking-wider text-muted">
              Overview
            </p>
            <UButton
              to="/doc"
              icon="i-lucide-info"
              label="About LMA"
              block
              size="sm"
              class="justify-start"
              :color="isAboutActive ? 'primary' : 'neutral'"
              :variant="isAboutActive ? 'soft' : 'ghost'"
            />
          </div>

          <div v-for="category in DOC_CATEGORIES" :key="category.id" class="space-y-0.5">
            <p class="px-2.5 mb-1.5 text-xs font-semibold uppercase tracking-wider text-muted">
              {{ category.id }}
            </p>
            <UButton
              v-for="guide in getGuidesByCategory(category.id)"
              :key="guide.slug"
              :to="`/doc/${guide.slug}`"
              :icon="guide.icon"
              :label="guide.title"
              block
              size="sm"
              class="justify-start"
              :color="isGuideActive(guide.slug) ? 'primary' : 'neutral'"
              :variant="isGuideActive(guide.slug) ? 'soft' : 'ghost'"
            />
          </div>
        </div>
      </aside>

      <!-- Page body -->
      <main class="min-w-0">
        <slot />
      </main>
    </div>

    <footer class="border-t border-muted bg-elevated/60">
      <div class="max-w-6xl mx-auto px-4 sm:px-6 py-5 flex flex-col sm:flex-row items-center justify-between gap-3 text-xs text-muted">
        <div class="flex items-center gap-2">
          <BrandMark size="sm" />
          <span>Local Model Anywhere · Open source (Apache-2.0)</span>
        </div>
        <div class="flex flex-wrap items-center gap-4">
          <NuxtLink to="/doc" class="hover:text-primary transition-colors">About</NuxtLink>
          <NuxtLink to="/doc/getting-started" class="hover:text-primary transition-colors">Quickstart</NuxtLink>
          <NuxtLink to="/doc/self-hosting" class="hover:text-primary transition-colors">Self-Hosting</NuxtLink>
          <a
            :href="GITHUB_REPO_URL"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex items-center gap-1 hover:text-primary transition-colors"
          >
            <UIcon name="i-lucide-github" class="size-3.5" />
            <span>GitHub</span>
          </a>
          <NuxtLink :to="user ? '/' : '/login'" class="hover:text-primary transition-colors">
            {{ user ? 'Open Chat' : 'Sign in' }}
          </NuxtLink>
        </div>
      </div>
    </footer>
  </div>
</template>
