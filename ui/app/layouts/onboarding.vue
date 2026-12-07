<script setup lang="ts">
const { user } = useAuth()
const { activeTheme, themes, setTheme } = useTheme()
</script>

<template>
  <div class="min-h-screen flex flex-col bg-default text-default">
    <header class="sticky top-0 z-40 h-14 border-b border-muted bg-elevated/95 backdrop-blur">
      <div class="h-full max-w-5xl mx-auto px-4 sm:px-6 flex items-center justify-between gap-3">
        <NuxtLink
          to="/overview"
          class="flex items-center gap-2 focus-visible:outline-2 focus-visible:outline-primary rounded-md"
        >
          <BrandMark size="sm" show-wordmark />
          <UBadge color="neutral" variant="soft" size="xs" class="hidden sm:inline-flex">
            Setup guide
          </UBadge>
        </NuxtLink>

        <div class="flex items-center gap-2 sm:gap-3">
          <div class="hidden sm:flex items-center gap-1.5 text-xs text-muted">
            <label for="onboarding-theme-select" class="sr-only">Theme</label>
            <select
              id="onboarding-theme-select"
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
            to="/doc/getting-started"
            target="_blank"
            color="neutral"
            variant="ghost"
            size="sm"
            icon="i-lucide-help-circle"
            label="Help"
          />

          <div v-if="user" class="hidden md:flex items-center gap-1.5 text-xs text-muted pl-1 border-l border-muted">
            <UserAvatar :username="user.username" :avatar-url="user.avatar_url" size="xs" />
            <span class="max-w-28 truncate">{{ user.username }}</span>
          </div>
        </div>
      </div>
    </header>

    <main class="flex-1 w-full max-w-5xl mx-auto px-4 sm:px-6 py-6 sm:py-10">
      <slot />
    </main>
  </div>
</template>
