<script setup lang="ts">
import { GITHUB_REPO_URL } from '~/data/docs'
import { classifyConnectorState, connectorStateLabel, extractConnectorOllamaModels } from '~/utils/connectors'

export type DeviceSetupIntent = 'desktop' | 'headless' | 'connected' | 'later'

const props = defineProps<{
  intent: DeviceSetupIntent
}>()

const emit = defineEmits<{
  'update:intent': [value: DeviceSetupIntent]
}>()

const api = useApi()
const toast = useToast()
const {
  connectors,
  loading,
  stale,
  hasValidSnapshot,
  discoveryState,
  modelSummary,
  refresh,
} = useConnectors()

const selfHostedFlag = ref(false)
const copiedCmd = ref<string | null>(null)
const copyError = ref<string | null>(null)

const apiServerArg = computed(() => {
  const configured = api.apiBase.value?.trim()
  if (configured) return configured
  return '<api-url>'
})

const loginCommand = computed(() => {
  const parts = ['lma auth login']
  if (props.intent === 'headless') parts.push('--device')
  if (selfHostedFlag.value) parts.push(`--server ${apiServerArg.value}`)
  return parts.join(' ')
})

const connectCommand = 'lma connect --ollama'

async function copyCommand(cmd: string) {
  copyError.value = null
  try {
    if (!navigator?.clipboard?.writeText) {
      throw new Error('Clipboard API unavailable.')
    }
    await navigator.clipboard.writeText(cmd)
    copiedCmd.value = cmd
    toast.add({ title: 'Copied command', description: cmd, color: 'success' })
    setTimeout(() => {
      if (copiedCmd.value === cmd) copiedCmd.value = null
    }, 2000)
  } catch (err) {
    const msg = err instanceof Error ? err.message : 'Unable to copy.'
    copyError.value = `Could not copy "${cmd}". ${msg} Select the text manually.`
  }
}

const intentOptions: Array<{ value: DeviceSetupIntent; label: string; description: string; icon: string }> = [
  {
    value: 'desktop',
    label: 'Desktop or laptop',
    description: 'Browser-approved login on a workstation running Ollama.',
    icon: 'i-lucide-laptop',
  },
  {
    value: 'headless',
    label: 'Headless server or Kubernetes',
    description: 'Device-code login for SSH hosts, GPU servers, or containers.',
    icon: 'i-lucide-server',
  },
  {
    value: 'connected',
    label: 'Already connected or using shared models',
    description: 'Check live model readiness from your own or shared connectors.',
    icon: 'i-lucide-check-circle-2',
  },
  {
    value: 'later',
    label: 'Configure later',
    description: 'Continue without connecting a machine right now.',
    icon: 'i-lucide-clock',
  },
]

const readinessBadge = computed(() => {
  switch (discoveryState.value) {
    case 'available':
      return { color: 'success' as const, label: `${modelSummary.value.totalRoutes} model ${modelSummary.value.totalRoutes === 1 ? 'route' : 'routes'} ready` }
    case 'at_capacity':
      return { color: 'warning' as const, label: 'Connected · busy / queued' }
    case 'no_models':
      return { color: 'warning' as const, label: 'Connected · no Ollama models' }
    case 'offline':
      return { color: 'neutral' as const, label: 'Registered devices offline' }
    case 'unreachable':
      return { color: 'error' as const, label: 'Status unavailable' }
    case 'loading':
      return { color: 'neutral' as const, label: 'Checking status…' }
    default:
      return { color: 'neutral' as const, label: 'No devices connected' }
  }
})
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-2">
      <p class="text-xs font-semibold uppercase tracking-wider text-primary">Step 2 of 7</p>
      <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted focus:outline-none" tabindex="-1">
        Connect your local compute
      </h1>
      <p class="text-sm text-muted leading-relaxed max-w-2xl">
        <strong>Ollama</strong> runs models on your machine, the <strong>lma CLI</strong> opens an outbound authenticated tunnel, and the <strong>LMA gateway</strong> brokers requests from your browser. You can connect a device now or defer this step and finish setup without hardware.
      </p>
    </div>

    <!-- Setup environment selector -->
    <fieldset class="space-y-2.5">
      <legend class="text-xs font-semibold text-highlighted">How do you plan to run models?</legend>
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
        <button
          v-for="opt in intentOptions"
          :key="opt.value"
          type="button"
          class="text-left rounded-xl border p-3.5 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
          :class="props.intent === opt.value
            ? 'border-primary bg-primary/10'
            : 'border-muted bg-elevated/50 hover:border-default'"
          :aria-pressed="props.intent === opt.value"
          @click="emit('update:intent', opt.value)"
        >
          <div class="flex items-start gap-2.5">
            <UIcon :name="opt.icon" class="size-4 text-primary mt-0.5 shrink-0" />
            <div class="space-y-0.5 min-w-0">
              <p class="text-xs font-semibold text-highlighted">{{ opt.label }}</p>
              <p class="text-[11px] text-muted leading-relaxed">{{ opt.description }}</p>
            </div>
          </div>
        </button>
      </div>
    </fieldset>

    <!-- CLI instructions for desktop / headless -->
    <div
      v-if="props.intent === 'desktop' || props.intent === 'headless'"
      class="rounded-xl border border-muted bg-elevated/60 p-4 sm:p-5 space-y-4 text-xs"
    >
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="space-y-0.5">
          <h2 class="text-sm font-semibold text-highlighted">
            {{ props.intent === 'headless' ? 'Headless / Kubernetes enrollment' : 'Desktop / laptop enrollment' }}
          </h2>
          <p class="text-muted">
            Prerequisite: install and start Ollama with at least one model, and download the <code class="font-mono">lma</code> CLI from
            <a :href="`${GITHUB_REPO_URL}/releases`" target="_blank" rel="noopener noreferrer" class="text-primary hover:underline">GitHub Releases</a>
            (verify <code class="font-mono">SHA256SUMS</code>).
          </p>
        </div>
        <UCheckbox
          v-model="selfHostedFlag"
          label="Self-hosted server (--server)"
        />
      </div>

      <UAlert
        v-if="copyError"
        color="warning"
        variant="soft"
        icon="i-lucide-alert-triangle"
        :title="copyError"
      />

      <div class="space-y-3">
        <div class="rounded-lg border border-muted bg-default p-3 space-y-1.5">
          <div class="flex items-center justify-between gap-2">
            <p class="font-medium text-highlighted">1. Authenticate this machine</p>
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              :icon="copiedCmd === loginCommand ? 'i-lucide-check' : 'i-lucide-copy'"
              :label="copiedCmd === loginCommand ? 'Copied' : 'Copy'"
              @click="copyCommand(loginCommand)"
            />
          </div>
          <pre class="rounded bg-elevated/70 border border-muted px-2.5 py-1.5 font-mono text-[11px] overflow-x-auto text-default">{{ loginCommand }}</pre>
          <p class="text-muted">
            <template v-if="props.intent === 'headless'">
              Displays a short device code to approve from any signed-in browser.
            </template>
            <template v-else>
              Opens a browser approval prompt and saves a device-scoped credential locally (never stored in onboarding metadata).
            </template>
            <template v-if="selfHostedFlag">
              Replace <code class="font-mono">{{ apiServerArg }}</code> with your API server origin (not necessarily the UI URL).
            </template>
          </p>
        </div>

        <div class="rounded-lg border border-muted bg-default p-3 space-y-1.5">
          <div class="flex items-center justify-between gap-2">
            <p class="font-medium text-highlighted">2. Connect your local Ollama instance</p>
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              :icon="copiedCmd === connectCommand ? 'i-lucide-check' : 'i-lucide-copy'"
              :label="copiedCmd === connectCommand ? 'Copied' : 'Copy'"
              @click="copyCommand(connectCommand)"
            />
          </div>
          <pre class="rounded bg-elevated/70 border border-muted px-2.5 py-1.5 font-mono text-[11px] overflow-x-auto text-default">{{ connectCommand }}</pre>
          <p class="text-muted">
            Starts an outbound TLS tunnel. Once connected and Ollama has a model pulled, it appears below automatically.
          </p>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-3 pt-1">
        <NuxtLink to="/doc/ollama-connector" target="_blank" class="inline-flex items-center gap-1 text-primary hover:underline">
          <span>Ollama setup &amp; model pulling guide</span>
          <UIcon name="i-lucide-external-link" class="size-3" />
        </NuxtLink>
        <NuxtLink to="/doc/getting-started" target="_blank" class="inline-flex items-center gap-1 text-primary hover:underline">
          <span>CLI &amp; headless docs</span>
          <UIcon name="i-lucide-external-link" class="size-3" />
        </NuxtLink>
      </div>
    </div>

    <!-- Live readiness panel -->
    <div class="rounded-xl border border-muted bg-default p-4 space-y-3 text-xs">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <h2 class="text-sm font-semibold text-highlighted">Live device &amp; model readiness</h2>
          <UBadge :color="readinessBadge.color" variant="soft" size="xs">
            {{ readinessBadge.label }}
          </UBadge>
          <UBadge v-if="stale && hasValidSnapshot" color="warning" variant="subtle" size="xs">
            Stale
          </UBadge>
        </div>
        <div class="flex items-center gap-2">
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            label="Refresh"
            :loading="loading"
            @click="refresh()"
          />
          <UButton
            to="/devices"
            target="_blank"
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-external-link"
            label="Open Devices"
          />
        </div>
      </div>

      <p v-if="discoveryState === 'unreachable'" class="text-error">
        Unable to reach connector status right now. You can retry or continue setup and check Devices later.
      </p>
      <p v-else-if="discoveryState === 'loading'" class="text-muted">
        Checking authorized connectors…
      </p>
      <p v-else-if="discoveryState === 'empty'" class="text-muted">
        No connectors are registered yet. You can continue setup now and connect a machine whenever you are ready.
      </p>
      <p v-else-if="discoveryState === 'no_models'" class="text-muted">
        At least one connector is online (for example files-only or MCP-only), but no usable Ollama models are currently available. Ensure Ollama is running with a model installed.
      </p>

      <ul v-if="connectors.length > 0" class="space-y-2" aria-label="Authorized connectors">
        <li
          v-for="c in connectors"
          :key="c.id"
          class="rounded-lg border border-muted bg-elevated/40 p-3 flex flex-wrap items-center justify-between gap-2"
        >
          <div class="space-y-0.5 min-w-0">
            <div class="flex items-center gap-1.5">
              <span class="font-medium text-highlighted truncate">{{ c.device_name || c.id }}</span>
              <UBadge v-if="c.shared" color="info" variant="soft" size="xs">Shared</UBadge>
              <UBadge v-else color="neutral" variant="soft" size="xs">Owned</UBadge>
            </div>
            <p class="text-[11px] text-muted">
              <template v-if="extractConnectorOllamaModels(c).length > 0">
                {{ extractConnectorOllamaModels(c).length }} Ollama {{ extractConnectorOllamaModels(c).length === 1 ? 'model' : 'models' }}:
                <span class="font-mono text-default">
                  {{ extractConnectorOllamaModels(c).slice(0, 3).map(m => m.name).join(', ') }}
                  <template v-if="extractConnectorOllamaModels(c).length > 3">
                    +{{ extractConnectorOllamaModels(c).length - 3 }} more
                  </template>
                </span>
              </template>
              <template v-else>
                No Ollama models reported on this connector
              </template>
            </p>
          </div>
          <UBadge
            :color="classifyConnectorState(c) === 'available' ? 'success' : classifyConnectorState(c) === 'offline' ? 'neutral' : 'warning'"
            variant="soft"
            size="xs"
          >
            {{ connectorStateLabel(classifyConnectorState(c)) }}
          </UBadge>
        </li>
      </ul>

      <div v-if="discoveryState === 'available'" class="pt-1 flex items-center justify-between gap-2 text-muted">
        <span>
          {{ modelSummary.ownedRoutes }} owned · {{ modelSummary.sharedRoutes }} shared model routes available.
        </span>
        <NuxtLink to="/" target="_blank" class="text-primary hover:underline">
          Test in Chat
        </NuxtLink>
      </div>
    </div>
  </div>
</template>
