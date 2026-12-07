<script setup lang="ts">
import { GITHUB_REPO_URL } from '~/data/docs'

const { user, registrationPolicy, registrationPolicyStatus, fetchRegistrationPolicy } = useAuth()
const { activeTheme, themes, setTheme } = useTheme()

const mobileNavOpen = ref(false)
const route = useRoute()

onMounted(() => {
  if (!user.value) {
    void fetchRegistrationPolicy()
  }
})

watch(() => route.path, () => {
  mobileNavOpen.value = false
})

const isOpenSignup = computed(
  () => registrationPolicyStatus.value === 'loaded' && registrationPolicy.value.registration_mode === 'open' && registrationPolicy.value.registration_enabled,
)
</script>

<template>
  <div class="min-h-screen flex flex-col bg-default text-default">
    <header class="sticky top-0 z-40 h-14 border-b border-muted bg-elevated/95 backdrop-blur">
      <div class="h-full max-w-6xl mx-auto px-4 sm:px-6 flex items-center justify-between gap-3">
        <div class="flex items-center gap-3 min-w-0">
          <UButton
            class="md:hidden"
            icon="i-lucide-menu"
            color="neutral"
            variant="ghost"
            size="sm"
            aria-label="Open public navigation"
            @click="mobileNavOpen = true"
          />

          <NuxtLink
            to="/about"
            class="flex items-center gap-2 focus-visible:outline-2 focus-visible:outline-primary rounded-md"
          >
            <BrandMark size="sm" show-wordmark />
          </NuxtLink>

          <nav class="hidden md:flex items-center gap-1" aria-label="Public navigation">
            <UButton
              to="/about"
              label="Overview"
              size="sm"
              :color="route.path === '/about' ? 'primary' : 'neutral'"
              :variant="route.path === '/about' ? 'soft' : 'ghost'"
            />
            <UButton
              to="/doc/getting-started"
              label="Quickstart"
              size="sm"
              color="neutral"
              variant="ghost"
            />
            <UButton
              to="/doc"
              label="Docs"
              size="sm"
              color="neutral"
              variant="ghost"
            />
            <UButton
              to="/doc/self-hosting"
              label="Self-host"
              size="sm"
              color="neutral"
              variant="ghost"
            />
          </nav>
        </div>

        <div class="flex items-center gap-2 shrink-0">
          <div class="hidden lg:flex items-center gap-1.5 text-xs text-muted">
            <label for="public-theme-select" class="sr-only">Theme</label>
            <select
              id="public-theme-select"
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
              icon="i-lucide-arrow-right"
              label="Open LMA"
            />
          </template>
          <template v-else>
            <UButton
              to="/login"
              :color="isOpenSignup ? 'neutral' : 'primary'"
              :variant="isOpenSignup ? 'ghost' : 'solid'"
              size="sm"
              label="Sign in"
            />
            <UButton
              v-if="isOpenSignup"
              to="/login?mode=register"
              color="primary"
              variant="solid"
              size="sm"
              label="Get started"
            />
          </template>
        </div>
      </div>
    </header>

    <USlideover v-model:open="mobileNavOpen" side="left" title="Local Model Anywhere">
      <template #body>
        <nav class="flex flex-col gap-1.5" aria-label="Mobile public navigation">
          <UButton to="/about" icon="i-lucide-info" label="Overview" block class="justify-start" color="neutral" variant="ghost" />
          <UButton to="/doc/getting-started" icon="i-lucide-rocket" label="Quickstart" block class="justify-start" color="neutral" variant="ghost" />
          <UButton to="/doc" icon="i-lucide-book-open" label="Docs & guides" block class="justify-start" color="neutral" variant="ghost" />
          <UButton to="/doc/self-hosting" icon="i-lucide-server" label="Self-host LMA" block class="justify-start" color="neutral" variant="ghost" />
          <UButton
            :to="GITHUB_REPO_URL"
            target="_blank"
            rel="noopener noreferrer"
            icon="i-lucide-github"
            label="GitHub"
            block
            class="justify-start"
            color="neutral"
            variant="ghost"
          />

          <div class="pt-4 mt-2 border-t border-muted space-y-2">
            <label for="public-theme-select-mobile" class="block text-xs font-medium text-muted">Theme</label>
            <select
              id="public-theme-select-mobile"
              :value="activeTheme"
              class="w-full rounded-md border border-muted bg-default px-2.5 py-1.5 text-xs text-default focus-visible:outline-2 focus-visible:outline-primary"
              @change="setTheme(($event.target as HTMLSelectElement).value as any)"
            >
              <option v-for="t in themes" :key="t.id" :value="t.id">
                {{ t.name }} ({{ t.dark ? 'Dark' : 'Light' }})
              </option>
            </select>
          </div>
        </nav>
      </template>
    </USlideover>

    <main class="flex-1">
      <slot />
    </main>

    <footer class="border-t border-muted bg-elevated/60">
      <div class="max-w-6xl mx-auto px-4 sm:px-6 py-6 flex flex-col sm:flex-row items-center justify-between gap-4 text-xs text-muted">
        <div class="flex items-center gap-2">
          <BrandMark size="sm" />
          <span>Local Model Anywhere · Open source under Apache-2.0</span>
        </div>
        <div class="flex flex-wrap items-center justify-center gap-4">
          <a
            :href="GITHUB_REPO_URL"
            target="_blank"
            rel="noopener noreferrer"
            class="hover:text-primary transition-colors"
          >
            GitHub
          </a>
          <a
            :href="`${GITHUB_REPO_URL}/releases`"
            target="_blank"
            rel="noopener noreferrer"
            class="hover:text-primary transition-colors"
          >
            Releases
          </a>
          <NuxtLink to="/doc" class="hover:text-primary transition-colors">
            Docs
          </NuxtLink>
          <a
            :href="`${GITHUB_REPO_URL}/blob/main/SECURITY.md`"
            target="_blank"
            rel="noopener noreferrer"
            class="hover:text-primary transition-colors"
          >
            Security
          </a>
          <a
            :href="`${GITHUB_REPO_URL}/blob/main/LICENSE`"
            target="_blank"
            rel="noopener noreferrer"
            class="hover:text-primary transition-colors"
          >
            License
          </a>
        </div>
      </div>
    </footer>
  </div>
</template>
