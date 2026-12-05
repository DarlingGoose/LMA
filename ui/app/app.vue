<script setup lang="ts">
usePageSeo({
  title: 'Local Model Anywhere',
  description: 'Connect your local Ollama models, MCP tools, and private data stores anywhere.',
})

const { updateAvailable, latestVersion, start, stop, dismiss, refreshNow } = useAppVersionCheck()

onMounted(() => {
  start()
})

onBeforeUnmount(() => {
  stop()
})
</script>

<template>
  <UApp>
    <NuxtLayout>
      <NuxtPage />
    </NuxtLayout>

    <div
      v-if="updateAvailable"
      role="status"
      aria-live="polite"
      class="fixed bottom-4 right-4 z-50 max-w-sm rounded-xl border border-primary/40 bg-elevated/95 backdrop-blur px-4 py-3 shadow-lg flex items-center gap-3"
    >
      <UIcon name="i-lucide-sparkles" class="size-5 text-primary shrink-0" />
      <div class="min-w-0 flex-1">
        <p class="text-sm font-medium text-highlighted">
          New version deployed{{ latestVersion ? ` (${latestVersion})` : '' }}
        </p>
        <p class="text-xs text-muted">
          Refresh to load the latest LMA interface.
        </p>
      </div>
      <div class="flex items-center gap-1 shrink-0">
        <UButton
          size="xs"
          color="primary"
          variant="solid"
          icon="i-lucide-refresh-cw"
          label="Refresh"
          @click="refreshNow"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          aria-label="Dismiss update notice"
          @click="dismiss"
        />
      </div>
    </div>
  </UApp>
</template>
