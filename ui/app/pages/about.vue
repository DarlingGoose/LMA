<script setup lang="ts">
import { GITHUB_REPO_URL } from '~/data/docs'
import { FEATURE_PILLARS, getFeaturesByPillar } from '~/data/features'

definePageMeta({
  layout: 'public',
})

usePageSeo({
  title: 'Local Model Anywhere — Your AI. Your hardware. Anywhere.',
  description: 'Connect local Ollama models to an open-source AI workspace for chat, code, collaboration, MCP tools, and configurable reliability.',
  path: '/about',
  type: 'website',
})

const { user, registrationPolicy, registrationPolicyStatus, fetchRegistrationPolicy } = useAuth()
const api = useApi()
const toast = useToast()

onMounted(() => {
  if (!user.value) {
    void fetchRegistrationPolicy()
  }
})

const policyMode = computed(() => {
  if (registrationPolicyStatus.value !== 'loaded') return 'unknown'
  return registrationPolicy.value.registration_mode
})

const primaryCta = computed(() => {
  if (user.value) {
    return { label: 'Open LMA', to: '/', icon: 'i-lucide-arrow-right' }
  }
  if (policyMode.value === 'open' && registrationPolicy.value.registration_enabled) {
    return { label: 'Get started', to: '/login?mode=register', icon: 'i-lucide-rocket' }
  }
  return { label: 'Sign in', to: '/login', icon: 'i-lucide-log-in' }
})

const policyNotice = computed(() => {
  if (user.value) return ''
  switch (policyMode.value) {
    case 'open':
      return 'Open registration is enabled on this server.'
    case 'invite':
      return 'This server is invite-only. Sign in with an existing account, redeem an invite link, or self-host your own instance.'
    case 'allowlist':
      return 'Registration on this server is restricted to pre-approved usernames. Sign in or self-host your own instance.'
    case 'closed':
      return 'Self-registration is disabled on this server. Sign in with an existing account or self-host LMA.'
    default:
      return 'Account availability depends on server registration policy. Sign in with an existing account or self-host LMA.'
  }
})

const selfHostedApiPlaceholder = computed(() => {
  const configured = api.apiBase.value?.trim()
  if (configured) return configured
  return '<your-api-url>'
})

const quickstartCommands = computed(() => [
  {
    id: 'login',
    label: '1. Authenticate the CLI',
    command: 'lma auth login',
    note: `Approves the device in your browser. For a self-hosted server use: lma auth login --server ${selfHostedApiPlaceholder.value}`,
  },
  {
    id: 'connect',
    label: '2. Connect your local Ollama instance',
    command: 'lma connect --ollama',
    note: 'Opens an outbound TLS tunnel from your machine to the LMA gateway — no inbound firewall ports required.',
  },
])

const copiedId = ref<string | null>(null)
const copyError = ref<string | null>(null)

async function copyCommand(id: string, cmd: string) {
  copyError.value = null
  try {
    if (!navigator?.clipboard?.writeText) {
      throw new Error('Clipboard API is unavailable in this browser context.')
    }
    await navigator.clipboard.writeText(cmd)
    copiedId.value = id
    toast.add({ title: 'Copied command', description: cmd, color: 'success' })
    setTimeout(() => {
      if (copiedId.value === id) copiedId.value = null
    }, 2000)
  } catch (err) {
    const message = err instanceof Error ? err.message : 'Unable to copy to clipboard.'
    copyError.value = `Could not copy "${cmd}". ${message} Select the command text manually.`
    toast.add({ title: 'Copy failed', description: 'Select and copy the command manually.', color: 'warning' })
  }
}

const reliabilityModes = [
  {
    mode: 'Off',
    badge: 'Default',
    badgeColor: 'neutral' as const,
    summary: 'Standard inference with no additional reliability verification checks.',
    tradeoff: 'Existing authentication, permissions, and tool guards remain active.',
  },
  {
    mode: 'Fast',
    badge: 'Recommended start',
    badgeColor: 'primary' as const,
    summary: 'Deterministic validation of configured citations, tool receipts, and structured schemas.',
    tradeoff: 'No extra model calls or verification latency.',
  },
  {
    mode: 'Balanced',
    badge: 'Adaptive',
    badgeColor: 'info' as const,
    summary: 'Combines deterministic checks with model-assisted semantic verification and bounded repair.',
    tradeoff: 'Uses additional inference budget; same-model fallback may be permitted by policy.',
  },
  {
    mode: 'Strict',
    badge: 'Independent verifier',
    badgeColor: 'warning' as const,
    summary: 'Requires an authorized independent verifier model and abstains or rejects drafts when checks fail.',
    tradeoff: 'Requires an eligible verifier; may withhold responses when prerequisites are unavailable.',
  },
]

const faqItems = [
  {
    label: 'What hardware or software do I need to use LMA?',
    content: 'You can sign in, explore workspaces, read history, and configure preferences from any modern browser without connected hardware. To run local inference, install Ollama and the lma CLI on a desktop, laptop, or GPU server with at least one pulled model.',
  },
  {
    label: 'How does remote access work without opening firewall ports?',
    content: 'The lma CLI opens an authenticated outbound TLS tunnel from your machine to the LMA gateway. Your browser communicates with the gateway, which brokers requests to your authorized connectors. No inbound port forwarding on your home or lab network is required.',
  },
  {
    label: 'What happens when my machine is offline?',
    content: 'Your account, navigation, workspaces, settings, and hosted conversation history remain accessible. If a project uses a local private data store, its chats stay on your machine and appear offline rather than silently falling back to hosted storage.',
  },
  {
    label: 'Where does my data live?',
    content: 'Model inference executes on your connected Ollama hardware, while prompts, control-plane traffic, and responses traverse the LMA gateway you connect to. Project conversations and opt-in memories can be stored in hosted gateway storage or on a local data connector with optional local encryption.',
  },
  {
    label: 'Are coding tools, MCP servers, files, or memory enabled automatically?',
    content: 'No. Long-term memory is opt-in with automatic confirmation off by default. OpenCode repositories, sandboxed folders, MCP tool policies, plugins, model sharing, and external OAuth apps all require explicit local or user authorization.',
  },
  {
    label: 'How does registration work?',
    content: 'Server operators choose between open registration, invite-only links, username allowlists, or closed registration. You can also self-host the entire stack using Docker Compose or Kubernetes.',
  },
  {
    label: 'What license is Local Model Anywhere released under?',
    content: 'Local Model Anywhere is open-source software licensed under the Apache License 2.0. Source code, releases, and security disclosures are published on GitHub.',
  },
]
</script>

<template>
  <div class="pb-16">
    <!-- Hero -->
    <section class="border-b border-muted bg-elevated/40">
      <div class="max-w-6xl mx-auto px-4 sm:px-6 py-14 sm:py-20">
        <div class="max-w-3xl space-y-6">
          <div class="inline-flex items-center gap-2 rounded-full border border-muted bg-default px-3 py-1 text-xs text-muted">
            <UIcon name="i-lucide-sparkles" class="size-3.5 text-primary" />
            <span>Open-source · Bring your own local Ollama compute</span>
          </div>

          <h1 class="text-3xl sm:text-5xl font-bold tracking-tight text-highlighted leading-tight">
            Your AI. Your hardware. Anywhere.
          </h1>

          <p class="text-base sm:text-lg text-muted leading-relaxed">
            Connect local models to an AI workspace for chat, code, collaboration, and tools — brokered over authenticated outbound tunnels without opening inbound firewall ports.
          </p>

          <div class="flex flex-wrap items-center gap-3 pt-1">
            <UButton
              :to="primaryCta.to"
              :icon="primaryCta.icon"
              :label="primaryCta.label"
              color="primary"
              size="lg"
            />
            <UButton
              v-if="!user && policyMode === 'invite' && registrationPolicy.registration_enabled"
              to="/login?mode=register"
              icon="i-lucide-ticket"
              label="Redeem invite"
              color="neutral"
              variant="outline"
              size="lg"
            />
            <UButton
              to="/doc/self-hosting"
              icon="i-lucide-server"
              label="Self-host LMA"
              color="neutral"
              variant="outline"
              size="lg"
            />
            <UButton
              :to="GITHUB_REPO_URL"
              target="_blank"
              rel="noopener noreferrer"
              icon="i-lucide-github"
              trailing-icon="i-lucide-external-link"
              label="GitHub"
              color="neutral"
              variant="ghost"
              size="lg"
            />
          </div>

          <p v-if="policyNotice" class="text-xs text-muted">
            {{ policyNotice }}
          </p>
        </div>
      </div>
    </section>

    <div class="max-w-6xl mx-auto px-4 sm:px-6 space-y-16 pt-14">
      <!-- 1. Architecture -->
      <section aria-labelledby="architecture-heading" class="space-y-6">
        <div class="max-w-2xl space-y-2">
          <p class="text-xs font-semibold uppercase tracking-wider text-primary">Architecture</p>
          <h2 id="architecture-heading" class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
            Local inference, brokered securely from anywhere
          </h2>
          <p class="text-sm text-muted leading-relaxed">
            Your browser or authorized client talks to the LMA gateway. Your own machines connect outbound to the gateway using device-scoped credentials. Inference runs on your hardware, while control-plane traffic and hosted storage (when chosen) pass through the gateway.
          </p>
        </div>

        <div class="rounded-2xl border border-muted bg-elevated/60 p-4 sm:p-7 space-y-5">
          <figure class="space-y-4">
            <svg
              viewBox="0 0 760 280"
              role="img"
              aria-labelledby="arch-svg-title arch-svg-desc"
              class="w-full h-auto max-h-72 text-highlighted select-none"
              font-family="ui-sans-serif, system-ui, -apple-system, Segoe UI, Helvetica, Arial, sans-serif"
            >
              <title id="arch-svg-title">Local Model Anywhere architecture diagram</title>
              <desc id="arch-svg-desc">
                Browsers and authorized OAuth apps connect over HTTPS to the central LMA Gateway. Outbound authenticated TLS connectors on your home GPU workstation and GPU servers connect into the LMA Gateway to run local Ollama inference and optional local tools or encrypted data storage.
              </desc>

              <!-- Outer subtle container frame -->
              <rect
                x="10"
                y="12"
                width="740"
                height="256"
                rx="16"
                fill="var(--ui-primary)"
                fill-opacity="0.04"
                stroke="var(--ui-primary)"
                stroke-opacity="0.35"
                stroke-width="1.25"
              />

              <!-- Section column headers -->
              <text x="115" y="38" text-anchor="middle" fill="currentColor" opacity="0.65" font-size="11" font-weight="600" letter-spacing="0.06em">
                CLIENTS (HTTPS)
              </text>
              <text x="645" y="38" text-anchor="middle" fill="currentColor" opacity="0.65" font-size="11" font-weight="600" letter-spacing="0.06em">
                YOUR HARDWARE (OUTBOUND TLS)
              </text>

              <!-- Left node 1: Browser / Web UI -->
              <rect
                x="34"
                y="56"
                width="162"
                height="68"
                rx="12"
                fill="var(--ui-primary)"
                fill-opacity="0.08"
                stroke="currentColor"
                stroke-opacity="0.22"
                stroke-width="1.25"
              />
              <text x="115" y="84" text-anchor="middle" fill="currentColor" font-size="14" font-weight="600">
                Laptop &amp; Phone
              </text>
              <text x="115" y="105" text-anchor="middle" fill="currentColor" opacity="0.72" font-size="11.5">
                Chat, Workspaces, Code
              </text>

              <!-- Left node 2: External OAuth Apps -->
              <rect
                x="34"
                y="152"
                width="162"
                height="68"
                rx="12"
                fill="var(--ui-primary)"
                fill-opacity="0.08"
                stroke="currentColor"
                stroke-opacity="0.22"
                stroke-width="1.25"
              />
              <text x="115" y="180" text-anchor="middle" fill="currentColor" font-size="14" font-weight="600">
                Authorized Apps
              </text>
              <text x="115" y="201" text-anchor="middle" fill="currentColor" opacity="0.72" font-size="11.5">
                OAuth + allowlists &amp; budgets
              </text>

              <!-- Right node 1: Home GPU / Workstation -->
              <rect
                x="564"
                y="56"
                width="162"
                height="68"
                rx="12"
                fill="var(--ui-primary)"
                fill-opacity="0.08"
                stroke="currentColor"
                stroke-opacity="0.22"
                stroke-width="1.25"
              />
              <text x="645" y="84" text-anchor="middle" fill="currentColor" font-size="14" font-weight="600">
                Home GPU
              </text>
              <text x="645" y="105" text-anchor="middle" fill="currentColor" opacity="0.72" font-size="11.5">
                Ollama · OpenCode · Files
              </text>

              <!-- Right node 2: GPU Server / K8s -->
              <rect
                x="564"
                y="152"
                width="162"
                height="68"
                rx="12"
                fill="var(--ui-primary)"
                fill-opacity="0.08"
                stroke="currentColor"
                stroke-opacity="0.22"
                stroke-width="1.25"
              />
              <text x="645" y="180" text-anchor="middle" fill="currentColor" font-size="14" font-weight="600">
                GPU Server
              </text>
              <text x="645" y="201" text-anchor="middle" fill="currentColor" opacity="0.72" font-size="11.5">
                Ollama · MCP · Local Data
              </text>

              <!-- Dashed curved connectors -->
              <g stroke="var(--ui-primary)" stroke-width="2" fill="none" stroke-dasharray="5 4" stroke-linecap="round">
                <path d="M196 90 H236 Q252 90 252 106 V122 H292" />
                <path d="M196 186 H236 Q252 186 252 170 V154 H292" />
                <path d="M564 90 H524 Q508 90 508 106 V122 H468" />
                <path d="M564 186 H524 Q508 186 508 170 V154 H468" />
              </g>

              <!-- Directional arrowheads pointing into the gateway -->
              <g fill="var(--ui-primary)">
                <polygon points="290,117 300,122 290,127" />
                <polygon points="290,149 300,154 290,159" />
                <polygon points="470,117 460,122 470,127" />
                <polygon points="470,149 460,154 470,159" />
              </g>

              <!-- Center hub: LMA Gateway -->
              <rect
                x="300"
                y="92"
                width="160"
                height="92"
                rx="14"
                fill="var(--ui-primary)"
              />
              <text x="380" y="130" text-anchor="middle" fill="#ffffff" font-size="22" font-weight="700" letter-spacing="-0.01em">
                LMA
              </text>
              <text x="380" y="151" text-anchor="middle" fill="#ffffff" fill-opacity="0.92" font-size="12.5" font-weight="600">
                Gateway
              </text>
              <text x="380" y="170" text-anchor="middle" fill="#ffffff" fill-opacity="0.82" font-size="10.5">
                Hosted or self-hosted
              </text>

              <!-- Bottom summary caption inside frame -->
              <text x="380" y="248" text-anchor="middle" fill="currentColor" opacity="0.72" font-size="12">
                Authenticated outbound tunnels · Model routing &amp; reliability · Optional hosted or local storage
              </text>
            </svg>

            <figcaption class="grid grid-cols-1 md:grid-cols-3 gap-3 pt-3 border-t border-muted text-xs">
              <div class="space-y-0.5">
                <p class="font-semibold text-highlighted">Browsers &amp; clients</p>
                <p class="text-muted">Access chat, workspaces, settings, and authorized OAuth apps over standard HTTPS.</p>
              </div>
              <div class="space-y-0.5">
                <p class="font-semibold text-highlighted">LMA Gateway</p>
                <p class="text-muted">Handles auth, RBAC, routing, queues, reliability checks, and optional hosted project storage.</p>
              </div>
              <div class="space-y-0.5">
                <p class="font-semibold text-highlighted">Your hardware</p>
                <p class="text-muted">Connects outbound over TLS (no inbound ports) to run local Ollama inference and opt-in tools or encrypted local storage.</p>
              </div>
            </figcaption>
          </figure>
        </div>
      </section>

      <!-- 2. Features by pillar -->
      <section aria-labelledby="pillars-heading" class="space-y-8">
        <div class="max-w-2xl space-y-2">
          <p class="text-xs font-semibold uppercase tracking-wider text-primary">Four pillars</p>
          <h2 id="pillars-heading" class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
            Compute, Context, Capabilities, and Trust
          </h2>
          <p class="text-sm text-muted">
            Start with simple local chat and enable only the workflows your projects need.
          </p>
        </div>

        <div class="space-y-8">
          <div v-for="pillar in FEATURE_PILLARS" :key="pillar.id" class="space-y-3">
            <div class="flex items-start gap-3">
              <div class="p-2 rounded-lg bg-elevated border border-muted text-primary shrink-0">
                <UIcon :name="pillar.icon" class="size-5" />
              </div>
              <div>
                <h3 class="text-lg font-semibold text-highlighted">{{ pillar.title }}</h3>
                <p class="text-xs sm:text-sm text-muted">{{ pillar.tagline }}</p>
              </div>
            </div>

            <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
              <div
                v-for="item in getFeaturesByPillar(pillar.id)"
                :key="item.id"
                class="rounded-xl border border-muted bg-elevated/60 p-4 flex flex-col justify-between gap-3"
              >
                <div class="space-y-2">
                  <div class="flex items-center justify-between gap-2">
                    <div class="flex items-center gap-2 min-w-0">
                      <UIcon :name="item.icon" class="size-4 text-primary shrink-0" />
                      <h4 class="text-sm font-semibold text-highlighted truncate">{{ item.title }}</h4>
                    </div>
                    <UBadge v-if="item.optional" color="neutral" variant="soft" size="xs">
                      Optional
                    </UBadge>
                  </div>
                  <p class="text-xs text-muted leading-relaxed">
                    {{ item.description }}
                  </p>
                </div>

                <div class="pt-2 border-t border-muted/70 flex items-center justify-between gap-2 text-xs">
                  <a
                    v-if="item.docsExternal"
                    :href="item.docsUrl"
                    target="_blank"
                    rel="noopener noreferrer"
                    class="inline-flex items-center gap-1 text-primary hover:underline"
                  >
                    <span>Read documentation</span>
                    <UIcon name="i-lucide-external-link" class="size-3" />
                  </a>
                  <NuxtLink
                    v-else
                    :to="item.docsUrl"
                    class="inline-flex items-center gap-1 text-primary hover:underline"
                  >
                    <span>Read guide</span>
                    <UIcon name="i-lucide-arrow-right" class="size-3" />
                  </NuxtLink>
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>

      <!-- 3. Product preview (labeled schematic) -->
      <section aria-labelledby="preview-heading" class="space-y-6">
        <div class="max-w-2xl space-y-2">
          <div class="flex items-center gap-2">
            <p class="text-xs font-semibold uppercase tracking-wider text-primary">Workspace layout</p>
            <UBadge color="neutral" variant="subtle" size="xs">Schematic illustration</UBadge>
          </div>
          <h2 id="preview-heading" class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
            One workspace for chat, projects, and local tools
          </h2>
          <p class="text-sm text-muted">
            Switch projects, pick an online connector and model, inspect tool receipts and reliability reports, or open an authorized OpenCode repository session from the same interface.
          </p>
        </div>

        <div class="rounded-2xl border border-muted bg-elevated/50 p-4 sm:p-6 space-y-4">
          <div class="flex flex-wrap items-center justify-between gap-2 pb-3 border-b border-muted text-xs">
            <div class="flex items-center gap-2">
              <BrandMark size="sm" show-wordmark />
              <UBadge color="neutral" variant="soft" size="xs">Personal Workspace / Default Project</UBadge>
            </div>
            <div class="flex items-center gap-2">
              <UBadge color="primary" variant="soft" size="xs">Hosted or Local Store</UBadge>
              <UBadge color="success" variant="soft" size="xs">Connector Status</UBadge>
            </div>
          </div>

          <div class="grid grid-cols-1 md:grid-cols-3 gap-4 text-xs">
            <div class="rounded-xl border border-muted bg-default p-4 space-y-2">
              <p class="font-semibold text-highlighted flex items-center gap-1.5">
                <UIcon name="i-lucide-message-square" class="size-4 text-primary" />
                Model Chat &amp; Queues
              </p>
              <p class="text-muted leading-relaxed">
                Stream responses from owned or shared Ollama connectors, queue follow-ups, attach files, and review inline activity timelines.
              </p>
            </div>
            <div class="rounded-xl border border-muted bg-default p-4 space-y-2">
              <p class="font-semibold text-highlighted flex items-center gap-1.5">
                <UIcon name="i-lucide-code-2" class="size-4 text-primary" />
                OpenCode &amp; Tool Approvals
              </p>
              <p class="text-muted leading-relaxed">
                Work inside an explicitly approved repository with reviewed diffs, per-tool MCP policies, and command execution disabled by default.
              </p>
            </div>
            <div class="rounded-xl border border-muted bg-default p-4 space-y-2">
              <p class="font-semibold text-highlighted flex items-center gap-1.5">
                <UIcon name="i-lucide-shield-check" class="size-4 text-primary" />
                Reliability Reports
              </p>
              <p class="text-muted leading-relaxed">
                Inspect which deterministic or verifier checks ran, what remained unchecked, and any bounded repair attempts on a turn.
              </p>
            </div>
          </div>
          <p class="text-[11px] text-muted">
            Schematic overview of shipped LMA screens. Actual model availability, storage mode, and tool capabilities depend on your account and connected machines.
          </p>
        </div>
      </section>

      <!-- 4. Reliability -->
      <section aria-labelledby="reliability-heading" class="space-y-6">
        <div class="max-w-2xl space-y-2">
          <p class="text-xs font-semibold uppercase tracking-wider text-primary">Reliability &amp; verification</p>
          <h2 id="reliability-heading" class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
            Configurable verification with honest boundaries
          </h2>
          <p class="text-sm text-muted leading-relaxed">
            Choose how much verification to apply per account, project, or conversation. Passing configured checks improves grounding and structure, but is not proof of factual truth.
          </p>
        </div>

        <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
          <div
            v-for="item in reliabilityModes"
            :key="item.mode"
            class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-2.5"
          >
            <div class="flex items-center justify-between gap-2">
              <h3 class="text-sm font-semibold text-highlighted">{{ item.mode }}</h3>
              <UBadge :color="item.badgeColor" variant="soft" size="xs">{{ item.badge }}</UBadge>
            </div>
            <p class="text-xs text-default leading-relaxed">{{ item.summary }}</p>
            <p class="text-[11px] text-muted leading-relaxed">{{ item.tradeoff }}</p>
          </div>
        </div>

        <div class="flex flex-wrap items-center gap-3 text-xs text-muted">
          <a
            :href="`${GITHUB_REPO_URL}/blob/main/docs/RELIABILITY.md`"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex items-center gap-1 text-primary hover:underline"
          >
            <span>Read Reliability Engine documentation</span>
            <UIcon name="i-lucide-external-link" class="size-3.5" />
          </a>
        </div>
      </section>

      <!-- 5. Deployment -->
      <section aria-labelledby="deployment-heading" class="space-y-6">
        <div class="max-w-2xl space-y-2">
          <p class="text-xs font-semibold uppercase tracking-wider text-primary">Deployment &amp; residency</p>
          <h2 id="deployment-heading" class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
            Hosted gateway or full self-hosting
          </h2>
          <p class="text-sm text-muted">
            LMA does not assume hosted GPU inference — you bring your own compute in both models.
          </p>
        </div>

        <div class="grid grid-cols-1 md:grid-cols-2 gap-5">
          <div class="rounded-xl border border-muted bg-elevated/60 p-5 space-y-3">
            <div class="flex items-center gap-2">
              <UIcon name="i-lucide-cloud" class="size-5 text-primary" />
              <h3 class="text-base font-semibold text-highlighted">Use a hosted gateway + your compute</h3>
            </div>
            <p class="text-xs sm:text-sm text-muted leading-relaxed">
              Sign in to an existing LMA server and connect your own Ollama machines via outbound tunnels. Keep project history in hosted storage or enable an encrypted local data connector (<code class="font-mono">lma data setup --encrypt</code>) on your own host.
            </p>
            <NuxtLink to="/doc/private-data" class="inline-flex items-center gap-1 text-xs text-primary hover:underline">
              <span>Learn about hosted vs local private storage</span>
              <UIcon name="i-lucide-arrow-right" class="size-3.5" />
            </NuxtLink>
          </div>

          <div class="rounded-xl border border-muted bg-elevated/60 p-5 space-y-3">
            <div class="flex items-center gap-2">
              <UIcon name="i-lucide-server" class="size-5 text-primary" />
              <h3 class="text-base font-semibold text-highlighted">Self-host the LMA server</h3>
            </div>
            <p class="text-xs sm:text-sm text-muted leading-relaxed">
              Run the API gateway, Nuxt UI, and MariaDB yourself using the documented Docker Compose or Kubernetes manifests. Control registration policy, retention, RBAC, and network boundaries end to end.
            </p>
            <NuxtLink to="/doc/self-hosting" class="inline-flex items-center gap-1 text-xs text-primary hover:underline">
              <span>Read the self-hosting guide</span>
              <UIcon name="i-lucide-arrow-right" class="size-3.5" />
            </NuxtLink>
          </div>
        </div>
      </section>

      <!-- 6. Quickstart -->
      <section aria-labelledby="quickstart-heading" class="space-y-6">
        <div class="max-w-2xl space-y-2">
          <p class="text-xs font-semibold uppercase tracking-wider text-primary">Quickstart</p>
          <h2 id="quickstart-heading" class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
            Connect your first Ollama machine in minutes
          </h2>
          <p class="text-sm text-muted leading-relaxed">
            Install and start <a href="https://ollama.com" target="_blank" rel="noopener noreferrer" class="text-primary hover:underline">Ollama</a> with at least one model, download the <code class="font-mono">lma</code> CLI from
            <a :href="`${GITHUB_REPO_URL}/releases`" target="_blank" rel="noopener noreferrer" class="text-primary hover:underline">GitHub Releases</a>
            (verify <code class="font-mono">SHA256SUMS</code>), then run:
          </p>
        </div>

        <UAlert
          v-if="copyError"
          color="warning"
          variant="soft"
          icon="i-lucide-alert-triangle"
          :title="copyError"
        />

        <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
          <div
            v-for="step in quickstartCommands"
            :key="step.id"
            class="rounded-xl border border-muted bg-elevated/60 p-4 space-y-2.5"
          >
            <div class="flex items-center justify-between gap-2">
              <p class="text-xs font-semibold text-highlighted">{{ step.label }}</p>
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                :icon="copiedId === step.id ? 'i-lucide-check' : 'i-lucide-copy'"
                :label="copiedId === step.id ? 'Copied' : 'Copy'"
                @click="copyCommand(step.id, step.command)"
              />
            </div>
            <pre class="rounded-lg border border-muted bg-default px-3 py-2 font-mono text-xs overflow-x-auto text-default">{{ step.command }}</pre>
            <p class="text-xs text-muted leading-relaxed">{{ step.note }}</p>
          </div>
        </div>

        <div class="flex flex-wrap items-center gap-3">
          <UButton
            to="/doc/getting-started"
            color="primary"
            variant="soft"
            size="sm"
            icon="i-lucide-book-open"
            label="Full quickstart guide"
          />
          <UButton
            to="/doc/ollama-connector"
            color="neutral"
            variant="outline"
            size="sm"
            icon="i-lucide-cpu"
            label="Ollama connector guide"
          />
          <UButton
            :to="`${GITHUB_REPO_URL}/releases`"
            target="_blank"
            rel="noopener noreferrer"
            color="neutral"
            variant="ghost"
            size="sm"
            icon="i-lucide-download"
            trailing-icon="i-lucide-external-link"
            label="CLI Releases &amp; SHA256SUMS"
          />
        </div>
      </section>

      <!-- 7. FAQ -->
      <section aria-labelledby="faq-heading" class="space-y-6">
        <div class="max-w-2xl space-y-2">
          <p class="text-xs font-semibold uppercase tracking-wider text-primary">FAQ</p>
          <h2 id="faq-heading" class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
            Frequently asked questions
          </h2>
        </div>

        <div class="rounded-xl border border-muted bg-elevated/40 px-4 sm:px-6 py-2">
          <UAccordion :items="faqItems" />
        </div>
      </section>
    </div>
  </div>
</template>
