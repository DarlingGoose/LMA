<script setup lang="ts">
import { getFeatureById } from '~/data/features'

const props = defineProps<{
  permittedModelRoutes: number
  hidden: boolean
}>()

const emit = defineEmits<{
  hide: []
  show: []
}>()

const { state, loading, error, isTerminal, fetchState } = useOnboarding()
const { activeProject } = useWorkspaceContext()

const statusLabel = computed(() => {
  switch (state.value?.status) {
    case 'completed':
      return { text: 'Guide completed', color: 'success' as const }
    case 'skipped':
      return { text: 'Guide skipped', color: 'neutral' as const }
    case 'in_progress':
      return { text: 'In progress', color: 'primary' as const }
    case 'not_started':
      return { text: 'Not started', color: 'info' as const }
    default:
      return { text: 'Status unavailable', color: 'warning' as const }
  }
})

const coreItems = computed(() => [
  {
    label: 'Account created',
    done: true,
    detail: 'Signed in and ready to organize projects and settings.',
  },
  {
    label: 'Usable local or shared Ollama model',
    done: props.permittedModelRoutes > 0,
    detail: props.permittedModelRoutes > 0
      ? `${props.permittedModelRoutes} permitted model route(s) online.`
      : 'Optional until you want to run local inference.',
    to: '/devices',
    actionLabel: 'Connect device',
  },
  {
    label: 'Workspace & project selected',
    done: Boolean(activeProject.value),
    detail: activeProject.value ? `Active project: ${activeProject.value.name}` : 'Select or create a project.',
    to: '/workspaces',
    actionLabel: 'Workspaces',
  },
  {
    label: 'Preferences reviewed',
    done: Boolean(
      state.value?.completed_steps.includes('storage-memory')
      || state.value?.completed_steps.includes('reliability')
      || state.value?.status === 'completed',
    ),
    detail: 'Memory is opt-in and reliability defaults to Off until changed.',
    to: '/settings',
    actionLabel: 'Settings',
  },
])

const optionalTasks = computed(() =>
  (state.value?.selected_features ?? [])
    .map(id => getFeatureById(id))
    .filter((f): f is NonNullable<typeof f> => Boolean(f && f.optional)),
)
</script>

<template>
  <div v-if="hidden && isTerminal" class="flex items-center justify-end">
    <UButton
      size="xs"
      color="neutral"
      variant="ghost"
      icon="i-lucide-list-checks"
      label="Show getting started checklist"
      @click="emit('show')"
    />
  </div>

  <UCard v-else class="lma-panel">
    <template #header>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-rocket" class="size-4 text-primary" />
          <h2 class="text-sm font-semibold text-highlighted">Getting started</h2>
          <UBadge :color="statusLabel.color" variant="soft" size="xs">
            {{ statusLabel.text }}
          </UBadge>
        </div>

        <div class="flex items-center gap-2">
          <UButton
            to="/onboarding"
            size="xs"
            color="primary"
            variant="soft"
            :label="state?.status === 'in_progress' ? 'Resume guide' : isTerminal ? 'Revisit guide' : 'Start setup guide'"
          />
          <UButton
            v-if="isTerminal"
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-x"
            aria-label="Hide getting started checklist"
            @click="emit('hide')"
          />
        </div>
      </div>
    </template>

    <div class="space-y-4 text-xs">
      <UAlert
        v-if="error"
        color="warning"
        variant="soft"
        icon="i-lucide-alert-triangle"
        :title="error"
      >
        <template #actions>
          <UButton size="xs" color="neutral" variant="outline" label="Retry" :loading="loading" @click="fetchState(true)" />
        </template>
      </UAlert>

      <ul class="space-y-2.5">
        <li
          v-for="item in coreItems"
          :key="item.label"
          class="flex items-start justify-between gap-3 rounded-lg border border-muted bg-default p-3"
        >
          <div class="flex items-start gap-2.5 min-w-0">
            <UIcon
              :name="item.done ? 'i-lucide-check-circle-2' : 'i-lucide-circle'"
              class="size-4 mt-0.5 shrink-0"
              :class="item.done ? 'text-success' : 'text-muted'"
            />
            <div class="min-w-0">
              <p class="font-medium text-highlighted">{{ item.label }}</p>
              <p class="text-[11px] text-muted">{{ item.detail }}</p>
            </div>
          </div>
          <UButton
            v-if="!item.done && item.to"
            :to="item.to"
            size="xs"
            color="neutral"
            variant="outline"
            :label="item.actionLabel"
            class="shrink-0"
          />
        </li>
      </ul>

      <div v-if="optionalTasks.length > 0" class="pt-2 border-t border-muted space-y-2">
        <p class="font-medium text-highlighted">Bookmarked optional capabilities</p>
        <div class="flex flex-wrap gap-2">
          <UButton
            v-for="feat in optionalTasks"
            :key="feat.id"
            :to="feat.appRoute"
            size="xs"
            color="neutral"
            variant="outline"
            :icon="feat.icon"
            :label="feat.title"
          />
        </div>
      </div>
    </div>
  </UCard>
</template>
