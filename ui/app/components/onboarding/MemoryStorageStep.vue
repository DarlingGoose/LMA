<script setup lang="ts">
import type { OnboardingFeatureId, RetentionPolicy } from '~/types/api'

const props = defineProps<{
  selectedFeatures: OnboardingFeatureId[]
}>()

const emit = defineEmits<{
  'update:selectedFeatures': [value: OnboardingFeatureId[]]
  'loaded-retention': [value: RetentionPolicy | null]
}>()

const api = useApi()
const toast = useToast()
const { storageMode, activeProject, activeProjectId, isLocalOffline } = useWorkspaceContext()

const loadedPolicy = ref<RetentionPolicy | null>(null)
const loadError = ref<string | null>(null)
const loading = ref(false)
const saving = ref(false)
const saveError = ref<string | null>(null)

const memoryOptIn = ref(false)
const memoryAutoConfirm = ref(false)
const dirty = ref(false)

const wantLocalStorageLater = computed({
  get: () => props.selectedFeatures.includes('local-storage'),
  set: (v: boolean) => toggleFeature('local-storage', v),
})

const wantInstructionsLater = computed({
  get: () => props.selectedFeatures.includes('custom-instructions'),
  set: (v: boolean) => toggleFeature('custom-instructions', v),
})

function toggleFeature(id: OnboardingFeatureId, enabled: boolean) {
  const next = new Set(props.selectedFeatures)
  if (enabled) next.add(id)
  else next.delete(id)
  emit('update:selectedFeatures', Array.from(next))
}

async function loadRetention() {
  loading.value = true
  loadError.value = null
  try {
    const res = await api.request<RetentionPolicy>('/v1/chat/retention', {
      query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined,
    })
    loadedPolicy.value = res
    memoryOptIn.value = Boolean(res.memory_opt_in)
    memoryAutoConfirm.value = Boolean(res.memory_auto_confirm)
    dirty.value = false
    emit('loaded-retention', res)
  } catch (err) {
    loadError.value = extractApiError(err).message || 'Could not load current memory settings.'
    emit('loaded-retention', null)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void loadRetention()
})

function onMemoryModeChange(enabled: boolean) {
  memoryOptIn.value = enabled
  if (!enabled) {
    memoryAutoConfirm.value = false
  }
  dirty.value = true
  saveError.value = null
}

function onConfirmModeChange(autoConfirm: boolean) {
  memoryAutoConfirm.value = autoConfirm
  dirty.value = true
  saveError.value = null
}

async function copyCmd(cmd: string) {
  try {
    await navigator.clipboard.writeText(cmd)
    toast.add({ title: 'Copied command', description: cmd, color: 'success' })
  } catch {
    toast.add({ title: 'Copy failed', description: 'Select the command manually.', color: 'warning' })
  }
}

async function applyStepChanges(): Promise<boolean> {
  saveError.value = null
  if (!dirty.value || !loadedPolicy.value) {
    return true
  }
  // Check if anything actually changed relative to loaded values.
  if (
    memoryOptIn.value === Boolean(loadedPolicy.value.memory_opt_in)
    && memoryAutoConfirm.value === Boolean(loadedPolicy.value.memory_auto_confirm)
  ) {
    dirty.value = false
    return true
  }

  saving.value = true
  try {
    await api.request('/v1/chat/retention', {
      method: 'PUT',
      body: {
        project_id: activeProjectId.value || undefined,
        chat_retention_days: Number(loadedPolicy.value.chat_retention_days),
        memory_retention_days: Number(loadedPolicy.value.memory_retention_days),
        memory_opt_in: memoryOptIn.value,
        memory_auto_confirm: memoryOptIn.value ? memoryAutoConfirm.value : false,
        memory_extractor_model: loadedPolicy.value.memory_extractor_model || '',
        memory_embedding_model: loadedPolicy.value.memory_embedding_model || '',
      },
    })
    // Also record agent-memory feature interest if enabled.
    if (memoryOptIn.value && !props.selectedFeatures.includes('agent-memory')) {
      toggleFeature('agent-memory', true)
    }
    await loadRetention()
    return true
  } catch (err) {
    saveError.value = extractApiError(err).message || 'Could not save memory preferences.'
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
      <p class="text-xs font-semibold uppercase tracking-wider text-primary">Step 4 of 7</p>
      <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted focus:outline-none" tabindex="-1">
        Storage &amp; opt-in memory
      </h1>
      <p class="text-sm text-muted leading-relaxed max-w-2xl">
        Review where project conversations live and decide whether to enable opt-in long-term memory. Local inference does not automatically mean local-only storage — requests still traverse the gateway, and project storage is configured per project.
      </p>
    </div>

    <UAlert
      v-if="saveError"
      color="error"
      variant="soft"
      icon="i-lucide-alert-circle"
      title="Failed to save memory preference"
      :description="saveError"
    />

    <!-- Storage residency section -->
    <div class="rounded-xl border border-muted bg-elevated/60 p-4 sm:p-5 space-y-3 text-xs">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-hard-drive" class="size-4 text-primary" />
          <h2 class="text-sm font-semibold text-highlighted">Project storage residency</h2>
        </div>
        <UBadge
          :color="isLocalOffline ? 'warning' : (storageMode?.mode === 'local' ? 'primary' : 'neutral')"
          variant="soft"
          size="xs"
        >
          {{ storageMode?.mode === 'local' ? (storageMode.online ? 'Local store · Online' : 'Local store · Offline') : 'Hosted storage' }}
        </UBadge>
      </div>

      <p class="text-muted leading-relaxed">
        Current project (<span class="text-default font-medium">{{ activeProject?.name || 'Default' }}</span>) uses
        <strong>{{ storageMode?.mode === 'local' ? 'a local private data connector' : 'hosted server storage' }}</strong>.
        LMA never silently migrates data or falls back to hosted storage when a local store is offline. If you choose local storage later, you manage your own encryption passphrase and backups.
      </p>

      <div class="rounded-lg border border-muted bg-default p-3 space-y-2">
        <p class="font-medium text-highlighted">Optional: set up an encrypted local data store on your machine</p>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
          <div class="flex items-center justify-between gap-2 rounded border border-muted bg-elevated/50 px-2.5 py-1.5">
            <code class="font-mono text-[11px] truncate">lma data setup --encrypt</code>
            <UButton size="xs" color="neutral" variant="ghost" icon="i-lucide-copy" aria-label="Copy lma data setup command" @click="copyCmd('lma data setup --encrypt')" />
          </div>
          <div class="flex items-center justify-between gap-2 rounded border border-muted bg-elevated/50 px-2.5 py-1.5">
            <code class="font-mono text-[11px] truncate">lma data connect</code>
            <UButton size="xs" color="neutral" variant="ghost" icon="i-lucide-copy" aria-label="Copy lma data connect command" @click="copyCmd('lma data connect')" />
          </div>
        </div>
        <div class="flex flex-wrap items-center justify-between gap-2 pt-1">
          <UCheckbox
            v-model="wantLocalStorageLater"
            label="Add local private data store to my setup checklist"
          />
          <div class="flex items-center gap-3">
            <NuxtLink to="/settings?tab=storage" target="_blank" class="text-primary hover:underline">
              Storage settings
            </NuxtLink>
            <NuxtLink to="/doc/private-data" target="_blank" class="text-primary hover:underline">
              Local data guide
            </NuxtLink>
          </div>
        </div>
      </div>
    </div>

    <!-- Opt-in memory section -->
    <div class="rounded-xl border border-muted bg-default p-4 sm:p-5 space-y-4 text-xs">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 class="text-sm font-semibold text-highlighted flex items-center gap-1.5">
            <UIcon name="i-lucide-brain" class="size-4 text-primary" />
            Long-term agent memory (opt-in)
          </h2>
          <p class="text-muted mt-0.5">
            Off by default. Disabling memory stops new extractions without deleting previously confirmed memories; chat and memory retention are managed separately.
          </p>
        </div>
        <UButton
          v-if="loadError"
          size="xs"
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          label="Retry"
          :loading="loading"
          @click="loadRetention()"
        />
      </div>

      <UAlert
        v-if="loadError"
        color="warning"
        variant="soft"
        icon="i-lucide-alert-triangle"
        :title="loadError"
        description="You can retry loading memory settings or skip this step without changing your existing configuration."
      />

      <template v-else-if="loadedPolicy">
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <button
            type="button"
            class="text-left rounded-xl border p-3.5 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
            :class="!memoryOptIn ? 'border-primary bg-primary/10' : 'border-muted bg-elevated/50 hover:border-default'"
            :aria-pressed="!memoryOptIn"
            @click="onMemoryModeChange(false)"
          >
            <p class="font-semibold text-highlighted">Keep memory off (default)</p>
            <p class="text-[11px] text-muted mt-0.5">Conversations stay scoped to each chat without automatic memory extraction.</p>
          </button>

          <button
            type="button"
            class="text-left rounded-xl border p-3.5 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
            :class="memoryOptIn ? 'border-primary bg-primary/10' : 'border-muted bg-elevated/50 hover:border-default'"
            :aria-pressed="memoryOptIn"
            @click="onMemoryModeChange(true)"
          >
            <p class="font-semibold text-highlighted">Enable opt-in memory</p>
            <p class="text-[11px] text-muted mt-0.5">Extract candidate memories for recall inside authorized scope.</p>
          </button>
        </div>

        <div v-if="memoryOptIn" class="rounded-lg border border-muted bg-elevated/40 p-3.5 space-y-2.5">
          <p class="font-medium text-highlighted">How should extracted memory candidates be confirmed?</p>
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            <button
              type="button"
              class="text-left rounded-lg border p-3 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
              :class="!memoryAutoConfirm ? 'border-primary bg-primary/10' : 'border-muted bg-default'"
              :aria-pressed="!memoryAutoConfirm"
              @click="onConfirmModeChange(false)"
            >
              <p class="font-semibold text-highlighted">Review candidates (recommended)</p>
              <p class="text-[11px] text-muted mt-0.5">Candidates wait for your approval in Settings → Memory before recall.</p>
            </button>
            <button
              type="button"
              class="text-left rounded-lg border p-3 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
              :class="memoryAutoConfirm ? 'border-primary bg-primary/10' : 'border-muted bg-default'"
              :aria-pressed="memoryAutoConfirm"
              @click="onConfirmModeChange(true)"
            >
              <p class="font-semibold text-highlighted">Automatic confirmation</p>
              <p class="text-[11px] text-muted mt-0.5">Automatically confirms extracted memories without manual review.</p>
            </button>
          </div>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-2 pt-1 text-muted">
          <UCheckbox
            v-model="wantInstructionsLater"
            label="Bookmark Custom Instructions to configure later"
          />
          <div class="flex items-center gap-3">
            <NuxtLink to="/settings?tab=memory" target="_blank" class="text-primary hover:underline">
              Memory settings
            </NuxtLink>
            <NuxtLink to="/settings?tab=instructions" target="_blank" class="text-primary hover:underline">
              Custom instructions
            </NuxtLink>
          </div>
        </div>
      </template>
    </div>
  </div>
</template>
