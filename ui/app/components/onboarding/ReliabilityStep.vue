<script setup lang="ts">
import type { ReliabilityMode } from '~/types/api'
import { GITHUB_REPO_URL } from '~/data/docs'

const emit = defineEmits<{
  'effective-mode': [mode: string]
}>()

const { user } = useAuth()
const { activeProjectId } = useWorkspaceContext()
const {
  prefs,
  loading,
  supported,
  error: loadError,
  fetchPreferences,
  savePreference,
} = useReliabilityPreferences()

const selectedMode = ref<ReliabilityMode>('off')
const dirty = ref(false)
const saving = ref(false)
const saveError = ref<string | null>(null)

async function load() {
  const res = await fetchPreferences(activeProjectId.value || undefined)
  if (res) {
    selectedMode.value = res.user?.override?.mode ?? res.effective.mode ?? 'off'
    dirty.value = false
    emit('effective-mode', res.effective.mode)
  }
}

onMounted(() => {
  void load()
})

const modeCards: Array<{
  mode: ReliabilityMode
  title: string
  badge?: string
  badgeColor?: 'neutral' | 'primary' | 'info' | 'warning'
  summary: string
  tradeoff: string
}> = [
  {
    mode: 'off',
    title: 'Off',
    badge: 'Server default',
    badgeColor: 'neutral',
    summary: 'Normal inference with no additional reliability checks.',
    tradeoff: 'Existing authentication, permissions, and tool security guards still apply.',
  },
  {
    mode: 'fast',
    title: 'Fast',
    badge: 'Recommended start',
    badgeColor: 'primary',
    summary: 'Deterministic validation of configured evidence, citations, structure, and tool receipts.',
    tradeoff: 'Zero extra model calls or verification latency.',
  },
  {
    mode: 'balanced',
    title: 'Balanced',
    badge: 'Adaptive',
    badgeColor: 'info',
    summary: 'Adds model-assisted semantic checks and bounded repair when needed.',
    tradeoff: 'Uses more inference budget; same-model fallback may be allowed by policy.',
  },
  {
    mode: 'strict',
    title: 'Strict',
    badge: 'Independent verifier',
    badgeColor: 'warning',
    summary: 'Requires an independent authorized verifier model with rejection/abstention behavior.',
    tradeoff: 'Requires an eligible verifier; responses may be withheld when prerequisites are unavailable.',
  },
]

const serverMaxMode = computed(() => prefs.value?.server_caps?.max_mode)
const modelVerificationAllowed = computed(() => prefs.value?.server_caps?.allow_model_verification ?? true)
const effectiveMode = computed(() => prefs.value?.effective?.mode ?? 'off')

function selectMode(mode: ReliabilityMode) {
  selectedMode.value = mode
  dirty.value = true
  saveError.value = null
}

async function applyStepChanges(): Promise<boolean> {
  saveError.value = null
  if (!dirty.value || !supported.value || !prefs.value) {
    return true
  }
  const currentSaved = prefs.value.user?.override?.mode ?? prefs.value.effective.mode ?? 'off'
  if (selectedMode.value === currentSaved) {
    dirty.value = false
    return true
  }

  saving.value = true
  try {
    // Preserve all existing user-level overrides (delivery, verifier strategy, budgets, etc.).
    const existing = prefs.value.user
    const res = await savePreference({
      scope_kind: 'user',
      scope_id: existing?.scope_id || user.value?.id || '',
      override: {
        ...(existing?.override ?? {}),
        mode: selectedMode.value,
      },
      delivery: existing?.delivery,
      verifier_strategy: existing?.verifier_strategy,
      verifier_model: existing?.verifier_model,
      allow_repair: existing?.allow_repair,
    })
    dirty.value = false
    emit('effective-mode', res.effective.mode)
    return true
  } catch (err) {
    saveError.value = extractApiError(err).message || 'Could not save reliability mode.'
    return false
  } finally {
    saving.value = false
  }
}

defineExpose({ applyStepChanges, saving })
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-2">
      <p class="text-xs font-semibold uppercase tracking-wider text-primary">Step 5 of 7</p>
      <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted focus:outline-none" tabindex="-1">
        Reliability &amp; verification
      </h1>
      <p class="text-sm text-muted leading-relaxed max-w-2xl">
        Choose your default account-level verification mode. <strong>Fast</strong> is a practical starting point with zero extra model calls, while the initial server default remains <strong>Off</strong> until you explicitly save a change.
      </p>
    </div>

    <UAlert
      v-if="!supported"
      color="neutral"
      variant="soft"
      icon="i-lucide-info"
      title="Reliability preferences are not supported on this server version"
      description="You can skip this step safely; standard chat and security controls continue to work."
    />

    <UAlert
      v-else-if="loadError"
      color="warning"
      variant="soft"
      icon="i-lucide-alert-triangle"
      title="Unable to load current reliability preferences"
      :description="loadError"
    >
      <template #actions>
        <UButton size="xs" color="neutral" variant="outline" icon="i-lucide-refresh-cw" label="Retry" :loading="loading" @click="load()" />
      </template>
    </UAlert>

    <UAlert
      v-if="saveError"
      color="error"
      variant="soft"
      icon="i-lucide-alert-circle"
      title="Failed to save reliability mode"
      :description="saveError"
    />

    <template v-if="supported && prefs">
      <div class="rounded-xl border border-muted bg-default p-4 flex flex-wrap items-center justify-between gap-2 text-xs">
        <div class="space-y-0.5">
          <p class="font-medium text-highlighted">
            Current effective mode: <span class="capitalize text-primary">{{ effectiveMode }}</span>
          </p>
          <p class="text-muted">
            <template v-if="serverMaxMode">
              Server policy cap: <span class="capitalize text-default">{{ serverMaxMode }}</span>.
            </template>
            <template v-if="!modelVerificationAllowed">
              Model-assisted verification is disabled by server policy.
            </template>
            <template v-else>
              Cross-device verification remains off unless explicitly authorized in Settings.
            </template>
          </p>
        </div>
        <NuxtLink to="/settings?tab=reliability" target="_blank" class="text-primary hover:underline">
          Advanced reliability settings
        </NuxtLink>
      </div>

      <fieldset class="space-y-2.5">
        <legend class="text-xs font-semibold text-highlighted">Select your default account mode</legend>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <button
            v-for="card in modeCards"
            :key="card.mode"
            type="button"
            class="text-left rounded-xl border p-4 transition-colors focus-visible:outline-2 focus-visible:outline-primary space-y-1.5"
            :class="selectedMode === card.mode ? 'border-primary bg-primary/10' : 'border-muted bg-elevated/50 hover:border-default'"
            :aria-pressed="selectedMode === card.mode"
            @click="selectMode(card.mode)"
          >
            <div class="flex items-center justify-between gap-2">
              <span class="text-sm font-semibold text-highlighted">{{ card.title }}</span>
              <UBadge v-if="card.badge" :color="card.badgeColor || 'neutral'" variant="soft" size="xs">
                {{ card.badge }}
              </UBadge>
            </div>
            <p class="text-xs text-default leading-relaxed">{{ card.summary }}</p>
            <p class="text-[11px] text-muted leading-relaxed">{{ card.tradeoff }}</p>
          </button>
        </div>
      </fieldset>

      <UAlert
        v-if="selectedMode === 'strict'"
        color="warning"
        variant="soft"
        icon="i-lucide-shield-alert"
        title="Strict mode requires an authorized independent verifier"
        description="If no eligible independent verifier model is configured or online, Strict mode will abstain or reject drafts rather than silently downgrading. Configure verifier preferences in Settings → Reliability."
      />

      <div class="rounded-xl border border-muted bg-elevated/40 p-4 text-xs text-muted space-y-1.5">
        <p class="font-medium text-highlighted">Important limitations</p>
        <p class="leading-relaxed">
          Reliability checks evaluate configured structure, receipts, citations, and (in Balanced/Strict) semantic alignment against available evidence. Passing configured checks is not proof of factual truth, and false positives or false rejections can still occur.
        </p>
        <a
          :href="`${GITHUB_REPO_URL}/blob/main/docs/RELIABILITY.md`"
          target="_blank"
          rel="noopener noreferrer"
          class="inline-flex items-center gap-1 text-primary hover:underline pt-1"
        >
          <span>Read Reliability Engine documentation</span>
          <UIcon name="i-lucide-external-link" class="size-3" />
        </a>
      </div>
    </template>
  </div>
</template>
