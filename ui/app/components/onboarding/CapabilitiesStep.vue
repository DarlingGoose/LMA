<script setup lang="ts">
import type { OnboardingFeatureId } from '~/types/api'
import { getFeaturesByPillar } from '~/data/features'

const props = defineProps<{
  selectedFeatures: OnboardingFeatureId[]
}>()

const emit = defineEmits<{
  'update:selectedFeatures': [value: OnboardingFeatureId[]]
}>()

const toast = useToast()
const { connectors, hasValidSnapshot } = useConnectors()

const capabilityItems = computed(() => getFeaturesByPillar('capabilities'))

function isSelected(id: OnboardingFeatureId): boolean {
  return props.selectedFeatures.includes(id)
}

function toggleInterest(id: OnboardingFeatureId) {
  const next = new Set(props.selectedFeatures)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  emit('update:selectedFeatures', Array.from(next))
}

function liveCapabilityStatus(id: OnboardingFeatureId): { label: string; color: 'success' | 'neutral' } {
  if (!hasValidSnapshot.value) {
    return { label: 'Status not checked', color: 'neutral' }
  }
  const online = connectors.value.filter(c => c.connected && c.healthy)
  switch (id) {
    case 'opencode': {
      const count = online.filter(c => c.capabilities?.opencode?.enabled).length
      return count > 0
        ? { label: `Configured on ${count} online connector(s)`, color: 'success' }
        : { label: 'Not configured', color: 'neutral' }
    }
    case 'mcp-tools': {
      const servers = online.reduce((acc, c) => acc + (c.capabilities?.mcp?.servers?.length ?? 0), 0)
      return servers > 0
        ? { label: `${servers} MCP server(s) online`, color: 'success' }
        : { label: 'No MCP servers online', color: 'neutral' }
    }
    case 'plugins': {
      const plugins = online.reduce((acc, c) => acc + (c.capabilities?.plugins?.installed?.length ?? 0), 0)
      return plugins > 0
        ? { label: `${plugins} plugin(s) installed`, color: 'success' }
        : { label: 'No connector plugins installed', color: 'neutral' }
    }
    case 'sandboxed-files': {
      const count = online.filter(c => c.capabilities?.files?.enabled).length
      return count > 0
        ? { label: `Enabled on ${count} online connector(s)`, color: 'success' }
        : { label: 'Not configured', color: 'neutral' }
    }
    case 'external-apps':
      return { label: 'Manage in Settings', color: 'neutral' }
    default:
      return { label: 'Optional', color: 'neutral' }
  }
}

async function copyCmd(cmd: string) {
  try {
    await navigator.clipboard.writeText(cmd)
    toast.add({ title: 'Copied command', description: cmd, color: 'success' })
  } catch {
    toast.add({ title: 'Copy failed', description: 'Select the command manually.', color: 'warning' })
  }
}
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-2">
      <p class="text-xs font-semibold uppercase tracking-wider text-primary">Step 6 of 7</p>
      <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted focus:outline-none" tabindex="-1">
        Optional tools &amp; coding workflows
      </h1>
      <p class="text-sm text-muted leading-relaxed max-w-2xl">
        Bookmark any capabilities you want to set up later on your Overview checklist. Selecting a card here <strong>does not</strong> install plugins, grant folder or repository access, approve MCP tools, or authorize external apps.
      </p>
    </div>

    <div class="space-y-3.5">
      <div
        v-for="item in capabilityItems"
        :key="item.id"
        class="rounded-xl border p-4 space-y-3 transition-colors"
        :class="isSelected(item.id) ? 'border-primary bg-primary/5' : 'border-muted bg-elevated/50'"
      >
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="flex items-start gap-3 min-w-0 flex-1">
            <div class="p-2 rounded-lg bg-default border border-muted text-primary shrink-0">
              <UIcon :name="item.icon" class="size-4" />
            </div>
            <div class="space-y-1 min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <h2 class="text-sm font-semibold text-highlighted">{{ item.title }}</h2>
                <UBadge
                  :color="liveCapabilityStatus(item.id).color"
                  variant="soft"
                  size="xs"
                >
                  {{ liveCapabilityStatus(item.id).label }}
                </UBadge>
              </div>
              <p class="text-xs text-muted leading-relaxed">{{ item.description }}</p>
              <p v-if="item.permissionNote" class="text-[11px] text-muted">
                <span class="font-medium text-default">Security boundary:</span> {{ item.permissionNote }}
              </p>
            </div>
          </div>

          <UCheckbox
            :model-value="isSelected(item.id)"
            label="Add to setup list"
            @update:model-value="toggleInterest(item.id)"
          />
        </div>

        <div v-if="item.setupCommands?.length" class="space-y-1.5 pt-1">
          <div
            v-for="cmd in item.setupCommands"
            :key="cmd"
            class="flex items-center justify-between gap-2 rounded-lg border border-muted bg-default px-3 py-1.5 text-[11px]"
          >
            <code class="font-mono text-default overflow-x-auto">{{ cmd }}</code>
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-lucide-copy"
              :aria-label="`Copy ${cmd}`"
              @click="copyCmd(cmd)"
            />
          </div>
        </div>

        <div class="flex flex-wrap items-center gap-3 pt-1 text-xs">
          <NuxtLink :to="item.appRoute" target="_blank" class="inline-flex items-center gap-1 text-primary hover:underline">
            <span>Open {{ item.title.split(' ')[0] }} page</span>
            <UIcon name="i-lucide-external-link" class="size-3" />
          </NuxtLink>
          <a
            v-if="item.docsExternal"
            :href="item.docsUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex items-center gap-1 text-muted hover:text-primary"
          >
            <span>Documentation</span>
            <UIcon name="i-lucide-external-link" class="size-3" />
          </a>
          <NuxtLink
            v-else
            :to="item.docsUrl"
            target="_blank"
            class="inline-flex items-center gap-1 text-muted hover:text-primary"
          >
            <span>Setup guide</span>
            <UIcon name="i-lucide-external-link" class="size-3" />
          </NuxtLink>
        </div>
      </div>
    </div>
  </div>
</template>
