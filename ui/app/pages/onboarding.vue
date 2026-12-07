<script setup lang="ts">
import type { OnboardingFeatureId, OnboardingStepId, RetentionPolicy } from '~/types/api'
import { ONBOARDING_STEPS, ONBOARDING_STEP_ORDER } from '~/composables/useOnboarding'
import type { DeviceSetupIntent } from '~/components/onboarding/DeviceStep.vue'

definePageMeta({
  layout: 'onboarding',
})

usePageSeo({
  title: 'Setup Guide — Local Model Anywhere',
  description: 'Optional, resumable first-run setup guide for Local Model Anywhere.',
  path: '/onboarding',
  type: 'website',
})

const { user } = useAuth()
const {
  state,
  loading,
  saving,
  error,
  conflict,
  isTerminal,
  fetchState,
  updateProgress,
  complete,
  skip,
  restartGuide,
} = useOnboarding()
const { refresh: refreshConnectors, connectEvents, disconnectEvents } = useConnectors()
const { refreshAll: refreshWorkspaces } = useWorkspaceContext()
const toast = useToast()

const activeStepIndex = ref(0)
const stepContainerRef = ref<HTMLElement | null>(null)
const deviceIntent = ref<DeviceSetupIntent>('desktop')
const selectedFeatures = ref<OnboardingFeatureId[]>([])
const loadedRetention = ref<RetentionPolicy | null>(null)
const effectiveReliabilityMode = ref('off')
const skipError = ref<string | null>(null)
const finishError = ref<string | null>(null)
const stepBusy = ref(false)

const workspaceStepRef = ref<{ applyStepChanges: () => Promise<boolean>; saving: boolean } | null>(null)
const memoryStepRef = ref<{ applyStepChanges: () => Promise<boolean>; saving: boolean } | null>(null)
const reliabilityStepRef = ref<{ applyStepChanges: () => Promise<boolean>; saving: boolean } | null>(null)

const currentStepMeta = computed(() => ONBOARDING_STEPS[activeStepIndex.value] ?? ONBOARDING_STEPS[0]!)
const currentStepId = computed<OnboardingStepId>(() => currentStepMeta.value.id)
const isFirstStep = computed(() => activeStepIndex.value === 0)
const isLastStep = computed(() => activeStepIndex.value === ONBOARDING_STEPS.length - 1)

const stepperItems = computed(() =>
  ONBOARDING_STEPS.map(step => ({
    title: step.shortTitle,
    icon: step.icon,
    value: step.id,
  })),
)

const progressAnnouncement = computed(() =>
  `Step ${activeStepIndex.value + 1} of ${ONBOARDING_STEPS.length}: ${currentStepMeta.value.title}`,
)

function syncFromServerState() {
  if (!state.value) return
  selectedFeatures.value = [...state.value.selected_features]
  if (!isTerminal.value) {
    const idx = ONBOARDING_STEP_ORDER.indexOf(state.value.current_step)
    activeStepIndex.value = idx >= 0 ? idx : 0
  }
}

async function hydrate() {
  if (!user.value) return
  await Promise.allSettled([
    fetchState(true),
    refreshConnectors(),
    refreshWorkspaces(),
  ])
  syncFromServerState()
  connectEvents()
}

onMounted(() => {
  void hydrate()
})

onBeforeUnmount(() => {
  disconnectEvents()
})

watch(() => user.value?.id, (id, prevId) => {
  if (id && id !== prevId) {
    void hydrate()
  }
})

async function focusStepHeading() {
  await nextTick()
  const heading = stepContainerRef.value?.querySelector('h1')
  if (heading instanceof HTMLElement) {
    heading.focus()
  }
}

function goToStepIndex(nextIdx: number) {
  const clamped = Math.max(0, Math.min(ONBOARDING_STEPS.length - 1, nextIdx))
  activeStepIndex.value = clamped
  void focusStepHeading()
}

function buildUpdatedStepLists(stepId: OnboardingStepId, outcome: 'completed' | 'skipped') {
  const completed = new Set<OnboardingStepId>(state.value?.completed_steps ?? [])
  const skipped = new Set<OnboardingStepId>(state.value?.skipped_steps ?? [])
  if (outcome === 'completed') {
    skipped.delete(stepId)
    completed.add(stepId)
  } else {
    completed.delete(stepId)
    skipped.add(stepId)
  }
  return {
    completed_steps: Array.from(completed),
    skipped_steps: Array.from(skipped),
  }
}

async function handleBack() {
  if (isFirstStep.value || saving.value || stepBusy.value) return
  goToStepIndex(activeStepIndex.value - 1)
}

async function handleSkipStep() {
  if (isLastStep.value || saving.value || stepBusy.value) return
  const nextIdx = activeStepIndex.value + 1
  const nextStepId = ONBOARDING_STEP_ORDER[nextIdx] ?? 'finish'

  if (!isTerminal.value && state.value) {
    const lists = buildUpdatedStepLists(currentStepId.value, 'skipped')
    const ok = await updateProgress({
      current_step: nextStepId,
      completed_steps: lists.completed_steps,
      skipped_steps: lists.skipped_steps,
      selected_features: selectedFeatures.value,
    })
    if (!ok) return
  }
  goToStepIndex(nextIdx)
}

async function handleContinue() {
  if (saving.value || stepBusy.value) return
  stepBusy.value = true
  try {
    // Only apply explicit setting changes on Continue (never on Skip or Back).
    if (currentStepId.value === 'workspaces' && workspaceStepRef.value) {
      const ok = await workspaceStepRef.value.applyStepChanges()
      if (!ok) return
    } else if (currentStepId.value === 'storage-memory' && memoryStepRef.value) {
      const ok = await memoryStepRef.value.applyStepChanges()
      if (!ok) return
    } else if (currentStepId.value === 'reliability' && reliabilityStepRef.value) {
      const ok = await reliabilityStepRef.value.applyStepChanges()
      if (!ok) return
    }

    // If user chose desktop/headless/later on devices, record compute interest without claiming a device exists.
    if (currentStepId.value === 'devices' && deviceIntent.value !== 'connected') {
      if (!selectedFeatures.value.includes('ollama-compute')) {
        selectedFeatures.value = [...selectedFeatures.value, 'ollama-compute']
      }
    }

    const nextIdx = activeStepIndex.value + 1
    const nextStepId = ONBOARDING_STEP_ORDER[nextIdx] ?? 'finish'

    if (!isTerminal.value && state.value) {
      const lists = buildUpdatedStepLists(currentStepId.value, 'completed')
      const ok = await updateProgress({
        current_step: nextStepId,
        completed_steps: lists.completed_steps,
        skipped_steps: lists.skipped_steps,
        selected_features: selectedFeatures.value,
      })
      if (!ok) return
    }

    goToStepIndex(nextIdx)
  } finally {
    stepBusy.value = false
  }
}

async function handleFinish() {
  if (saving.value || stepBusy.value) return
  finishError.value = null

  if (isTerminal.value) {
    await navigateTo('/overview')
    return
  }

  const lists = buildUpdatedStepLists('finish', 'completed')
  const res = await complete({
    completed_steps: lists.completed_steps,
    skipped_steps: lists.skipped_steps,
    selected_features: selectedFeatures.value,
  })
  if (res) {
    toast.add({ title: 'Setup complete', description: 'You can revisit this guide anytime from your account menu.', color: 'success' })
    await navigateTo('/overview')
  } else {
    finishError.value = error.value || conflict.value?.message || 'Unable to save setup completion.'
  }
}

async function handleSkipAll() {
  if (saving.value || stepBusy.value) return
  skipError.value = null

  if (isTerminal.value) {
    await navigateTo('/overview')
    return
  }

  const res = await skip()
  if (res) {
    await navigateTo('/overview')
  } else {
    skipError.value = error.value || conflict.value?.message || 'Unable to save skip right now.'
  }
}

async function handleRestartGuide() {
  const res = await restartGuide()
  if (res) {
    syncFromServerState()
    toast.add({
      title: 'Setup guide restarted',
      description: 'Your actual workspaces, devices, and settings were not changed.',
      color: 'info',
    })
    goToStepIndex(0)
  }
}

async function handleReloadLatest() {
  await fetchState(true)
  syncFromServerState()
}
</script>

<template>
  <div class="space-y-6">
    <!-- Screen-reader step progress announcement -->
    <p class="sr-only" role="status" aria-live="polite">
      {{ progressAnnouncement }}
    </p>

    <!-- Top utility bar: review mode / skip setup -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex items-center gap-2 text-xs text-muted">
        <span class="font-medium text-highlighted">
          Step {{ activeStepIndex + 1 }} of {{ ONBOARDING_STEPS.length }}
        </span>
        <span aria-hidden="true">·</span>
        <span>{{ currentStepMeta.title }}</span>
      </div>

      <div class="flex items-center gap-2">
        <UButton
          v-if="isTerminal"
          size="xs"
          color="neutral"
          variant="outline"
          icon="i-lucide-rotate-ccw"
          label="Restart guide"
          :loading="saving"
          @click="handleRestartGuide"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          :label="isTerminal ? 'Back to Overview' : 'Skip setup'"
          :loading="saving"
          @click="handleSkipAll"
        />
      </div>
    </div>

    <!-- Review mode banner for completed/skipped revisits -->
    <UAlert
      v-if="isTerminal"
      color="info"
      variant="soft"
      icon="i-lucide-eye"
      :title="state?.status === 'completed' ? 'Reviewing completed setup guide' : 'Reviewing skipped setup guide'"
      description="Browsing steps here will not change your setup status. Use Restart guide if you want to walk through and track progress again — restarting never changes your actual settings or data."
    />

    <!-- Conflict recovery banner -->
    <UAlert
      v-if="conflict"
      color="warning"
      variant="soft"
      icon="i-lucide-git-compare"
      title="Setup progress changed in another tab"
      :description="conflict.message"
    >
      <template #actions>
        <UButton size="xs" color="primary" label="Reload latest progress" @click="handleReloadLatest" />
      </template>
    </UAlert>

    <!-- Non-blocking skip error fallback -->
    <UAlert
      v-if="skipError"
      color="warning"
      variant="soft"
      icon="i-lucide-alert-triangle"
      title="Could not save skip"
      :description="`${skipError} You can retry or continue to LMA now (dismissal was not saved).`"
    >
      <template #actions>
        <div class="flex flex-wrap gap-2 mt-2">
          <UButton size="xs" color="primary" :loading="saving" label="Retry skip" @click="handleSkipAll" />
          <UButton size="xs" color="neutral" variant="outline" to="/overview" label="Continue to Overview" />
        </div>
      </template>
    </UAlert>

    <!-- Desktop Stepper -->
    <div class="hidden md:block">
      <UStepper
        v-model="activeStepIndex"
        :items="stepperItems"
        size="sm"
        color="primary"
        @update:model-value="focusStepHeading()"
      />
    </div>

    <!-- Compact mobile progress bar -->
    <div class="md:hidden space-y-2">
      <div class="h-1.5 w-full rounded-full bg-muted overflow-hidden" role="progressbar" :aria-valuenow="activeStepIndex + 1" :aria-valuemin="1" :aria-valuemax="ONBOARDING_STEPS.length">
        <div
          class="h-full bg-primary transition-all"
          :style="{ width: `${Math.round(((activeStepIndex + 1) / ONBOARDING_STEPS.length) * 100)}%` }"
        />
      </div>
      <div class="flex flex-wrap gap-1">
        <UButton
          v-for="(step, idx) in ONBOARDING_STEPS"
          :key="step.id"
          size="xs"
          :color="idx === activeStepIndex ? 'primary' : 'neutral'"
          :variant="idx === activeStepIndex ? 'soft' : 'ghost'"
          :label="`${idx + 1}. ${step.shortTitle}`"
          @click="goToStepIndex(idx)"
        />
      </div>
    </div>

    <!-- Active step content -->
    <UCard class="lma-panel">
      <div ref="stepContainerRef" class="py-1 sm:py-2">
        <div v-if="loading && !state" class="py-12 text-center text-xs text-muted">
          Loading setup guide…
        </div>

        <OnboardingWelcomeStep v-else-if="currentStepId === 'welcome'" />

        <OnboardingDeviceStep
          v-else-if="currentStepId === 'devices'"
          v-model:intent="deviceIntent"
        />

        <OnboardingWorkspaceStep
          v-else-if="currentStepId === 'workspaces'"
          ref="workspaceStepRef"
        />

        <OnboardingMemoryStorageStep
          v-else-if="currentStepId === 'storage-memory'"
          ref="memoryStepRef"
          v-model:selected-features="selectedFeatures"
          @loaded-retention="loadedRetention = $event"
        />

        <OnboardingReliabilityStep
          v-else-if="currentStepId === 'reliability'"
          ref="reliabilityStepRef"
          @effective-mode="effectiveReliabilityMode = $event"
        />

        <OnboardingCapabilitiesStep
          v-else-if="currentStepId === 'capabilities'"
          v-model:selected-features="selectedFeatures"
        />

        <OnboardingFinishStep
          v-else-if="currentStepId === 'finish'"
          :onboarding-state="state"
          :selected-features="selectedFeatures"
          :retention-policy="loadedRetention"
          :effective-reliability-mode="effectiveReliabilityMode"
          :finish-error="finishError"
          :saving="saving"
          @retry-finish="handleFinish"
          @continue-without-saving="navigateTo('/overview')"
        />
      </div>

      <!-- Footer navigation controls -->
      <template #footer>
        <div class="flex flex-wrap items-center justify-between gap-3">
          <UButton
            v-if="!isFirstStep"
            color="neutral"
            variant="outline"
            size="sm"
            icon="i-lucide-arrow-left"
            label="Back"
            :disabled="saving || stepBusy"
            @click="handleBack"
          />
          <span v-else />

          <div class="flex flex-wrap items-center gap-2">
            <UButton
              v-if="!isLastStep"
              color="neutral"
              variant="ghost"
              size="sm"
              label="Skip step"
              :disabled="saving || stepBusy"
              @click="handleSkipStep"
            />
            <UButton
              v-if="!isLastStep"
              color="primary"
              size="sm"
              trailing-icon="i-lucide-arrow-right"
              label="Continue"
              :loading="saving || stepBusy"
              @click="handleContinue"
            />
            <UButton
              v-else
              color="primary"
              size="sm"
              icon="i-lucide-check"
              :label="isTerminal ? 'Go to Overview' : 'Finish setup'"
              :loading="saving || stepBusy"
              @click="handleFinish"
            />
          </div>
        </div>
      </template>
    </UCard>
  </div>
</template>
