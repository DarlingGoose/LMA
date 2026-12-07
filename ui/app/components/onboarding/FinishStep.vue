<script setup lang="ts">
import type { OnboardingFeatureId, OnboardingState, RetentionPolicy } from '~/types/api'
import { getFeatureById } from '~/data/features'

const props = defineProps<{
  onboardingState: OnboardingState | null
  selectedFeatures: OnboardingFeatureId[]
  retentionPolicy: RetentionPolicy | null
  effectiveReliabilityMode: string
  finishError?: string | null
  saving?: boolean
}>()

const emit = defineEmits<{
  retryFinish: []
  continueWithoutSaving: []
}>()

const { discoveryState, modelSummary, connectors } = useConnectors()
const { activeWorkspace, activeProject, storageMode } = useWorkspaceContext()

const selectedFeatureItems = computed(() =>
  props.selectedFeatures
    .map(id => getFeatureById(id))
    .filter((item): item is NonNullable<typeof item> => Boolean(item)),
)

const deviceReadyLabel = computed(() => {
  if (discoveryState.value === 'available') {
    return `${modelSummary.value.totalRoutes} model ${modelSummary.value.totalRoutes === 1 ? 'route' : 'routes'} ready`
  }
  if (discoveryState.value === 'at_capacity') {
    return 'Models connected (currently busy)'
  }
  if (discoveryState.value === 'no_models') {
    return 'Connector online, no Ollama models detected'
  }
  if (discoveryState.value === 'offline') {
    return `${connectors.value.length} registered connector(s) offline`
  }
  if (discoveryState.value === 'unreachable') {
    return 'Device status temporarily unavailable'
  }
  if (discoveryState.value === 'loading') {
    return 'Checking devices…'
  }
  return 'No device connected yet (you can connect anytime)'
})
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-2">
      <p class="text-xs font-semibold uppercase tracking-wider text-primary">Step 7 of 7</p>
      <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted focus:outline-none" tabindex="-1">
        You are ready to explore LMA
      </h1>
      <p class="text-sm text-muted leading-relaxed max-w-2xl">
        Review your current saved settings and any optional setup tasks you marked for later. Finishing this guide never grants tool permissions, connects hardware, or changes settings you skipped.
      </p>
    </div>

    <UAlert
      v-if="finishError"
      color="warning"
      variant="soft"
      icon="i-lucide-alert-triangle"
      title="Could not save setup completion"
      :description="`${finishError} You can retry saving or continue to LMA now (your dismissal was not persisted yet).`"
    >
      <template #actions>
        <div class="flex flex-wrap gap-2 mt-2">
          <UButton
            size="xs"
            color="primary"
            :loading="saving"
            label="Retry save"
            @click="emit('retryFinish')"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            label="Continue to LMA anyway"
            @click="emit('continueWithoutSaving')"
          />
        </div>
      </template>
    </UAlert>

    <!-- Actual saved state summary -->
    <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
      <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-2 text-xs">
        <div class="flex items-center justify-between gap-2">
          <p class="font-semibold text-highlighted flex items-center gap-1.5">
            <UIcon name="i-lucide-cpu" class="size-4 text-primary" />
            Compute &amp; model readiness
          </p>
          <UBadge
            :color="discoveryState === 'available' ? 'success' : 'neutral'"
            variant="soft"
            size="xs"
          >
            {{ discoveryState === 'available' ? 'Ready' : 'Pending' }}
          </UBadge>
        </div>
        <p class="text-muted">{{ deviceReadyLabel }}</p>
        <NuxtLink to="/devices" class="inline-flex items-center gap-1 text-primary hover:underline">
          <span>Manage devices</span>
          <UIcon name="i-lucide-arrow-right" class="size-3" />
        </NuxtLink>
      </div>

      <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-2 text-xs">
        <p class="font-semibold text-highlighted flex items-center gap-1.5">
          <UIcon name="i-lucide-layers" class="size-4 text-primary" />
          Active workspace &amp; project
        </p>
        <p class="text-muted">
          {{ activeWorkspace?.name || 'Personal workspace' }} / {{ activeProject?.name || 'Default project' }}
        </p>
        <NuxtLink to="/workspaces" class="inline-flex items-center gap-1 text-primary hover:underline">
          <span>Open workspaces</span>
          <UIcon name="i-lucide-arrow-right" class="size-3" />
        </NuxtLink>
      </div>

      <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-2 text-xs">
        <p class="font-semibold text-highlighted flex items-center gap-1.5">
          <UIcon name="i-lucide-hard-drive" class="size-4 text-primary" />
          Storage &amp; memory
        </p>
        <p class="text-muted">
          Storage: <span class="text-default font-medium">{{ storageMode?.mode === 'local' ? 'Local data store' : 'Hosted storage' }}</span>
          · Memory:
          <span class="text-default font-medium">
            {{ retentionPolicy ? (retentionPolicy.memory_opt_in ? (retentionPolicy.memory_auto_confirm ? 'Opt-in (auto-confirm)' : 'Opt-in (review candidates)') : 'Off') : 'Unchanged' }}
          </span>
        </p>
        <NuxtLink to="/settings?tab=memory" class="inline-flex items-center gap-1 text-primary hover:underline">
          <span>Review memory &amp; storage settings</span>
          <UIcon name="i-lucide-arrow-right" class="size-3" />
        </NuxtLink>
      </div>

      <div class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-2 text-xs">
        <p class="font-semibold text-highlighted flex items-center gap-1.5">
          <UIcon name="i-lucide-shield-check" class="size-4 text-primary" />
          Effective reliability mode
        </p>
        <p class="text-muted capitalize">
          Current effective mode: <span class="text-default font-medium">{{ effectiveReliabilityMode || 'off' }}</span>
        </p>
        <NuxtLink to="/settings?tab=reliability" class="inline-flex items-center gap-1 text-primary hover:underline">
          <span>Configure advanced reliability</span>
          <UIcon name="i-lucide-arrow-right" class="size-3" />
        </NuxtLink>
      </div>
    </div>

    <!-- Optional pending tasks selected during guide -->
    <div class="rounded-xl border border-muted bg-default p-4 space-y-3 text-xs">
      <div class="flex items-center justify-between gap-2">
        <h2 class="text-sm font-semibold text-highlighted">Optional capabilities marked to explore later</h2>
        <UBadge color="neutral" variant="soft" size="xs">
          {{ selectedFeatureItems.length }} selected
        </UBadge>
      </div>
      <p v-if="selectedFeatureItems.length === 0" class="text-muted">
        No optional capabilities were bookmarked. You can still configure OpenCode, MCP tools, sandboxed files, plugins, or external apps anytime from the navigation bar or Overview.
      </p>
      <ul v-else class="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
        <li
          v-for="feat in selectedFeatureItems"
          :key="feat.id"
          class="rounded-lg border border-muted bg-elevated/50 p-3 flex items-center justify-between gap-2"
        >
          <div class="flex items-center gap-2 min-w-0">
            <UIcon :name="feat.icon" class="size-4 text-primary shrink-0" />
            <span class="font-medium text-highlighted truncate">{{ feat.title }}</span>
          </div>
          <NuxtLink :to="feat.appRoute" class="text-primary hover:underline shrink-0">
            Configure
          </NuxtLink>
        </li>
      </ul>
    </div>
  </div>
</template>
