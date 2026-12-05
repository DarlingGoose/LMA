<script setup lang="ts">
import { DOC_CATEGORIES, DOC_GUIDES, GITHUB_REPO_URL, getGuidesByCategory } from '~/data/docs'

definePageMeta({
  layout: 'docs',
  alias: ['/about', '/docs'],
})

usePageSeo({
  title: 'About — Local Model Anywhere',
  description: 'Open-source, self-hostable service for connecting your local Ollama models, MCP tools, sandboxed files, and private data stores anywhere.',
  path: '/doc',
  type: 'website',
})

const { user, registrationPolicy } = useAuth()

const goals = [
  {
    icon: 'i-lucide-cable',
    title: 'Home GPU, anywhere',
    description: 'Reach your local Ollama instance through an authenticated outbound tunnel — no inbound firewall ports required.',
  },
  {
    icon: 'i-lucide-shield-check',
    title: 'Under your control',
    description: 'Model inference and local files stay on your hardware with a self-hostable service instead of a third-party model provider.',
  },
  {
    icon: 'i-lucide-hard-drive',
    title: 'Optional local private data',
    description: 'Store chats, search, memories, and custom instructions on your own device via the CLI data connector, or use hosted storage.',
  },
  {
    icon: 'i-lucide-layers',
    title: 'Projects & workspaces',
    description: 'Keep personal chats and opt-in memories scoped to personal projects, or organize collaboration inside shared workspaces.',
  },
  {
    icon: 'i-lucide-wrench',
    title: 'MCP tools & sandboxed files',
    description: 'Register local MCP servers, call tools from chat, bridge tools via lma mcp serve, and expose policy-scoped directories.',
  },
  {
    icon: 'i-lucide-share-2',
    title: 'Intentional sharing',
    description: 'Decide which people and external applications may use each connected model or tool, and under what limits.',
  },
]

const howItWorksSteps = [
  {
    step: '01',
    title: 'Run or connect to an LMA server',
    description: 'Self-host the Go API and Nuxt UI with Docker Compose or sign in to an existing LMA instance.',
  },
  {
    step: '02',
    title: 'Approve your local device',
    description: 'Run lma auth login on the machine with your GPU, tools, or files, then approve the device in the browser.',
  },
  {
    step: '03',
    title: 'Chat, run tools, and organize',
    description: 'Start lma ollama connect (and optional MCP, files, or data connectors) and use your setup from any browser or CLI.',
  },
]
</script>

<template>
  <div class="space-y-10 pb-8">
    <!-- Hero -->
    <section class="lma-panel p-6 sm:p-8 space-y-5">
      <div class="flex flex-wrap items-center gap-3">
        <BrandMark size="lg" />
        <div class="space-y-1">
          <div class="flex flex-wrap items-center gap-2">
            <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
              Local Model Anywhere
            </h1>
            <UBadge color="primary" variant="soft" size="sm">
              Open Source · Apache-2.0
            </UBadge>
          </div>
          <p class="text-sm text-muted">
            Use your local Ollama models, MCP tools, and private files from anywhere.
          </p>
        </div>
      </div>

      <p class="text-sm sm:text-base leading-relaxed text-default max-w-3xl">
        LMA is an open source, self-hostable service that connects your local Ollama instance, MCP servers,
        and sandboxed files to a remote web UI and CLI through an authenticated outbound tunnel. One Go binary
        runs the API server or acts as a device connector, keeping inference and private data under your control.
      </p>

      <div class="flex flex-wrap items-center gap-2.5 pt-1">
        <template v-if="user">
          <UButton
            to="/"
            color="primary"
            variant="solid"
            icon="i-lucide-message-square"
            label="Open Chat"
          />
          <UButton
            to="/devices"
            color="neutral"
            variant="outline"
            icon="i-lucide-laptop"
            label="Manage Devices"
          />
        </template>
        <template v-else>
          <UButton
            to="/login"
            color="primary"
            variant="solid"
            icon="i-lucide-log-in"
            label="Sign in"
          />
          <UButton
            v-if="registrationPolicy.registration_enabled"
            to="/login?mode=register"
            color="neutral"
            variant="outline"
            icon="i-lucide-user-plus"
            label="Create account"
          />
        </template>
        <UButton
          to="/doc/getting-started"
          color="neutral"
          variant="ghost"
          icon="i-lucide-rocket"
          label="Quickstart guide"
        />
        <UButton
          to="/doc/self-hosting"
          color="neutral"
          variant="ghost"
          icon="i-lucide-server"
          label="Self-Host (Docker / K8s)"
        />
        <UButton
          :to="GITHUB_REPO_URL"
          target="_blank"
          rel="noopener noreferrer"
          color="neutral"
          variant="ghost"
          icon="i-lucide-github"
          trailing-icon="i-lucide-external-link"
          label="GitHub"
        />
      </div>
    </section>

    <!-- Core Goals -->
    <section class="space-y-4">
      <div class="space-y-1">
        <h2 class="text-lg font-semibold text-highlighted">
          Why Local Model Anywhere?
        </h2>
        <p class="text-sm text-muted">
          Built so you can use a GPU at home while away — without handing your prompts or files to a third-party provider.
        </p>
      </div>

      <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <UCard v-for="goal in goals" :key="goal.title" class="bg-elevated">
          <div class="flex items-start gap-3">
            <div class="p-2 rounded-lg bg-muted text-primary shrink-0">
              <UIcon :name="goal.icon" class="size-5" />
            </div>
            <div class="space-y-1 min-w-0">
              <h3 class="text-sm font-semibold text-highlighted">
                {{ goal.title }}
              </h3>
              <p class="text-xs sm:text-sm text-muted leading-relaxed">
                {{ goal.description }}
              </p>
            </div>
          </div>
        </UCard>
      </div>
    </section>

    <!-- How it works -->
    <section class="space-y-4">
      <div class="space-y-1">
        <h2 class="text-lg font-semibold text-highlighted">
          How it works
        </h2>
        <p class="text-sm text-muted">
          Three steps from local hardware to anywhere-access.
        </p>
      </div>

      <div class="grid grid-cols-1 md:grid-cols-3 gap-4">
        <div
          v-for="item in howItWorksSteps"
          :key="item.step"
          class="rounded-xl border border-muted bg-elevated p-4 space-y-2"
        >
          <span class="inline-flex items-center justify-center rounded-md bg-muted px-2 py-0.5 text-xs font-mono font-semibold text-primary">
            {{ item.step }}
          </span>
          <h3 class="text-sm font-semibold text-highlighted">
            {{ item.title }}
          </h3>
          <p class="text-xs sm:text-sm text-muted leading-relaxed">
            {{ item.description }}
          </p>
        </div>
      </div>
    </section>

    <!-- Documentation & Guides index -->
    <section id="guides" class="space-y-6">
      <div class="flex flex-wrap items-end justify-between gap-2">
        <div class="space-y-1">
          <h2 class="text-lg font-semibold text-highlighted">
            Guides &amp; Documentation
          </h2>
          <p class="text-sm text-muted">
            Guides covering setup, connectors, chat tools, plugins, privacy, sharing, and self-hosting under <code class="px-1 py-0.5 rounded bg-muted text-xs">/doc/*</code>.
          </p>
        </div>
        <UBadge color="primary" variant="soft" size="sm">
          {{ DOC_GUIDES.length }} guides
        </UBadge>
      </div>

      <div class="space-y-6">
        <div v-for="category in DOC_CATEGORIES" :key="category.id" class="space-y-3">
          <div class="flex items-center gap-2">
            <UIcon :name="category.icon" class="size-4 text-primary" />
            <h3 class="text-sm font-semibold text-highlighted">
              {{ category.id }}
            </h3>
            <span class="text-xs text-muted hidden sm:inline">
              — {{ category.description }}
            </span>
          </div>

          <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <NuxtLink
              v-for="guide in getGuidesByCategory(category.id)"
              :key="guide.slug"
              :to="`/doc/${guide.slug}`"
              class="group rounded-xl border border-muted bg-elevated p-4 transition-colors hover:border-accented hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-primary flex flex-col justify-between gap-3"
            >
              <div class="space-y-1.5">
                <div class="flex items-center justify-between gap-2">
                  <div class="flex items-center gap-2 min-w-0">
                    <UIcon :name="guide.icon" class="size-4 text-primary shrink-0" />
                    <span class="text-sm font-semibold text-highlighted group-hover:text-primary transition-colors truncate">
                      {{ guide.title }}
                    </span>
                  </div>
                  <UBadge
                    v-if="guide.status === 'stub'"
                    color="neutral"
                    variant="subtle"
                    size="xs"
                  >
                    Stub
                  </UBadge>
                </div>
                <p class="text-xs text-muted leading-relaxed">
                  {{ guide.summary }}
                </p>
              </div>

              <div class="flex items-center justify-between text-xs text-muted pt-1">
                <span>{{ guide.readingTime }}</span>
                <span class="inline-flex items-center gap-1 text-primary font-medium">
                  Read guide
                  <UIcon name="i-lucide-arrow-right" class="size-3.5 transition-transform group-hover:translate-x-0.5" />
                </span>
              </div>
            </NuxtLink>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>
