<script setup lang="ts">
export interface ChatPluginSuggestion {
  id: string
  slug: string
  name: string
  description: string
  kind: 'skill' | 'command' | 'mcp' | string
  tags?: string[]
  yaml_manifest?: string
  manifest_sha256?: string
  author_username?: string
  trust_tier: 'official' | 'verified' | 'community' | string
  install_count?: number
  installed?: boolean
  installed_where?: string
  example_prompts?: string[]
  dependencies?: string[]
}

const props = defineProps<{
  query?: string
  plugins: ChatPluginSuggestion[]
}>()

const emit = defineEmits<{
  (e: 'try-prompt', prompt: string): void
  (e: 'installed', slug: string): void
}>()

const api = useApi()
const toast = useToast()
const { openArtifact } = useChatArtifact()
const { connectors, refresh: refreshConnectors } = useConnectors()

function openInCanvas(p: ChatPluginSuggestion) {
  if (!p.yaml_manifest) return
  openArtifact({
    id: `plugin-store:${p.slug}`,
    kind: 'code',
    language: 'yaml',
    title: `${p.slug}.yaml`,
    content: p.yaml_manifest,
  })
}

const remoteCapableConnectors = computed(() =>
  connectors.value.filter(c => !c.shared && c.connected && c.healthy && c.capabilities?.plugins?.allow_remote_install),
)

const selectedConnectorId = ref('')
watch(
  remoteCapableConnectors,
  (list) => {
    if (!selectedConnectorId.value && list.length > 0) {
      selectedConnectorId.value = list[0]?.id ?? ''
    } else if (selectedConnectorId.value && !list.some(c => c.id === selectedConnectorId.value)) {
      selectedConnectorId.value = list[0]?.id ?? ''
    }
  },
  { immediate: true },
)

const installingSlug = ref<string | null>(null)
const locallyInstalled = reactive<Record<string, string>>({})
const expandedManifest = reactive<Record<string, boolean>>({})

function isInstalled(p: ChatPluginSuggestion): boolean {
  return Boolean(p.installed || locallyInstalled[p.slug])
}

function installedLabel(p: ChatPluginSuggestion): string {
  const where = locallyInstalled[p.slug] || p.installed_where
  return where ? `Installed (${where})` : 'Installed'
}

function trustBadgeColor(tier: string): 'success' | 'primary' | 'neutral' {
  if (tier === 'official') return 'success'
  if (tier === 'verified') return 'primary'
  return 'neutral'
}

function kindIcon(kind: string): string {
  if (kind === 'skill') return 'i-lucide-sparkles'
  if (kind === 'command') return 'i-lucide-terminal'
  return 'i-lucide-plug'
}

async function installPlugin(p: ChatPluginSuggestion) {
  installingSlug.value = p.slug
  try {
    if (p.kind === 'skill') {
      await api.request(`/v1/plugins/store/${encodeURIComponent(p.slug)}/install`, {
        method: 'POST',
      })
      locallyInstalled[p.slug] = 'account'
      toast.add({
        title: `Skill "${p.name}" installed`,
        description: 'Ready to use in this chat immediately.',
        color: 'success',
      })
      emit('installed', p.slug)
      return
    }

    if (!selectedConnectorId.value) {
      toast.add({
        title: 'No remote-installable connector online',
        description: 'Enable allow_remote_install on a connected device or install from the Plugin Store.',
        color: 'warning',
      })
      return
    }
    const targetConn = remoteCapableConnectors.value.find(c => c.id === selectedConnectorId.value)
    await api.request(`/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/plugins/manage`, {
      method: 'POST',
      body: {
        action: 'install',
        slug: p.slug,
        plugin_id: p.slug,
      },
    })
    locallyInstalled[p.slug] = targetConn?.device_name || 'connector'
    await refreshConnectors()
    toast.add({
      title: `"${p.name}" installed`,
      description: targetConn ? `Installed on ${targetConn.device_name}` : 'Installed on connector',
      color: 'success',
    })
    emit('installed', p.slug)
  } catch (err) {
    toast.add({
      title: `Failed to install ${p.name}`,
      description: String(err),
      color: 'error',
    })
  } finally {
    installingSlug.value = null
  }
}
</script>

<template>
  <div class="mt-2.5 rounded-xl border border-default/70 bg-elevated/35 p-3 space-y-2.5">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-1.5 text-xs font-medium text-default">
        <UIcon name="i-lucide-blocks" class="w-4 h-4 text-primary" />
        <span>Suggested Plugins from LMA Store</span>
        <span v-if="query" class="text-muted font-normal">for "{{ query }}"</span>
      </div>
      <div v-if="remoteCapableConnectors.length > 1" class="flex items-center gap-1.5 text-[11px] text-muted">
        <span>Target device:</span>
        <select
          v-model="selectedConnectorId"
          class="rounded border border-default bg-default px-1.5 py-0.5 text-[11px] text-default"
        >
          <option v-for="c in remoteCapableConnectors" :key="c.id" :value="c.id">
            {{ c.device_name }}
          </option>
        </select>
      </div>
    </div>

    <div class="space-y-2">
      <div
        v-for="p in plugins"
        :key="p.slug"
        class="rounded-lg border border-default/60 bg-default/70 p-2.5 space-y-2"
      >
        <div class="flex flex-wrap items-start justify-between gap-2">
          <div class="min-w-0 flex-1 space-y-1">
            <div class="flex flex-wrap items-center gap-1.5">
              <UIcon :name="kindIcon(p.kind)" class="w-3.5 h-3.5 text-primary shrink-0" />
              <span class="text-xs font-semibold text-default">{{ p.name }}</span>
              <code class="text-[10px] text-muted">{{ p.slug }}</code>
              <UBadge size="xs" variant="subtle" color="neutral">{{ p.kind }}</UBadge>
              <UBadge size="xs" variant="subtle" :color="trustBadgeColor(p.trust_tier)">
                {{ p.trust_tier }}
              </UBadge>
            </div>
            <p class="text-xs text-muted leading-snug">
              {{ p.description }}
            </p>
            <div v-if="p.dependencies && p.dependencies.length > 0" class="flex flex-wrap items-center gap-1 text-[10px] text-muted">
              <span>Requires:</span>
              <code v-for="dep in p.dependencies" :key="dep" class="px-1 py-0.5 rounded bg-elevated text-default">{{ dep }}</code>
            </div>
          </div>

          <div class="flex items-center gap-1.5 shrink-0">
            <UButton
              v-if="p.yaml_manifest"
              size="xs"
              variant="ghost"
              color="neutral"
              icon="i-lucide-panel-right-open"
              title="Open YAML in Live Canvas to inspect or customize"
              @click="openInCanvas(p)"
            >
              Canvas
            </UButton>
            <UButton
              v-if="p.yaml_manifest"
              size="xs"
              variant="ghost"
              color="neutral"
              icon="i-lucide-file-code"
              @click="expandedManifest[p.slug] = !expandedManifest[p.slug]"
            >
              {{ expandedManifest[p.slug] ? 'Hide YAML' : 'YAML' }}
            </UButton>

            <UBadge v-if="isInstalled(p)" size="sm" color="success" variant="subtle">
              {{ installedLabel(p) }}
            </UBadge>
            <UButton
              v-else-if="p.kind === 'skill' || remoteCapableConnectors.length > 0"
              size="xs"
              color="primary"
              variant="solid"
              icon="i-lucide-download"
              :loading="installingSlug === p.slug"
              @click="installPlugin(p)"
            >
              Install
            </UButton>
            <UButton
              v-else
              size="xs"
              color="neutral"
              variant="outline"
              to="/plugins"
              icon="i-lucide-external-link"
            >
              Open Store
            </UButton>
          </div>
        </div>

        <div v-if="isInstalled(p) && p.example_prompts && p.example_prompts.length > 0" class="flex flex-wrap gap-1.5 pt-0.5">
          <UButton
            v-for="(prompt, idx) in p.example_prompts.slice(0, 2)"
            :key="idx"
            size="xs"
            variant="soft"
            color="primary"
            icon="i-lucide-play"
            @click="emit('try-prompt', prompt)"
          >
            Try: {{ prompt.length > 48 ? prompt.slice(0, 48) + '…' : prompt }}
          </UButton>
        </div>

        <pre
          v-if="expandedManifest[p.slug] && p.yaml_manifest"
          class="text-[11px] font-mono bg-elevated/80 border border-default/60 rounded-md p-2 overflow-x-auto max-h-56 text-default"
        >{{ p.yaml_manifest }}</pre>
      </div>
    </div>
  </div>
</template>
