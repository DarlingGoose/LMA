<script setup lang="ts">
import type { RetentionPolicy } from '~/types/api'

defineProps<{
  retention: RetentionPolicy | null
  retentionError: string | null
}>()

const { connectors, hasValidSnapshot } = useConnectors()
const { storageMode, isLocalOffline } = useWorkspaceContext()
const { prefs: relPrefs, supported: relSupported, error: relError } = useReliabilityPreferences()

const onlineConnectors = computed(() => connectors.value.filter(c => c.connected && c.healthy))
const opencodeCount = computed(() => onlineConnectors.value.filter(c => c.capabilities?.opencode?.enabled).length)
const mcpCount = computed(() => onlineConnectors.value.reduce((acc, c) => acc + (c.capabilities?.mcp?.servers?.length ?? 0), 0))
const filesCount = computed(() => onlineConnectors.value.filter(c => c.capabilities?.files?.enabled).length)
</script>

<template>
  <UCard class="lma-panel">
    <template #header>
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-sliders-horizontal" class="size-4 text-primary" />
          <h2 class="text-sm font-semibold text-highlighted">Configuration &amp; capabilities</h2>
        </div>
        <UButton to="/settings" size="xs" color="neutral" variant="outline" label="Settings" />
      </div>
    </template>

    <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5 text-xs">
      <NuxtLink to="/settings?tab=memory" class="rounded-lg border border-muted bg-default p-3 hover:border-primary/50 transition-colors space-y-0.5">
        <p class="font-medium text-highlighted">Long-term memory</p>
        <p class="text-[11px] text-muted">
          <template v-if="isLocalOffline">Offline (local data store)</template>
          <template v-else-if="retentionError">Unavailable</template>
          <template v-else-if="!retention">Loading…</template>
          <template v-else-if="retention.memory_opt_in">
            Enabled · {{ retention.memory_auto_confirm ? 'Auto-confirm' : 'Candidate review' }}
          </template>
          <template v-else>Off (opt-in)</template>
        </p>
      </NuxtLink>

      <NuxtLink to="/settings?tab=reliability" class="rounded-lg border border-muted bg-default p-3 hover:border-primary/50 transition-colors space-y-0.5">
        <p class="font-medium text-highlighted">Reliability mode</p>
        <p class="text-[11px] text-muted capitalize">
          <template v-if="!relSupported">Not supported on server</template>
          <template v-else-if="relError">Unavailable</template>
          <template v-else-if="!relPrefs">Loading…</template>
          <template v-else>{{ relPrefs.effective.mode }}</template>
        </p>
      </NuxtLink>

      <NuxtLink to="/settings?tab=storage" class="rounded-lg border border-muted bg-default p-3 hover:border-primary/50 transition-colors space-y-0.5">
        <p class="font-medium text-highlighted">Project storage</p>
        <p class="text-[11px] text-muted">
          {{ storageMode?.mode === 'local' ? (storageMode.online ? 'Local private store (online)' : 'Local private store (offline)') : 'Hosted storage' }}
        </p>
      </NuxtLink>

      <NuxtLink to="/opencode" class="rounded-lg border border-muted bg-default p-3 hover:border-primary/50 transition-colors space-y-0.5">
        <p class="font-medium text-highlighted">OpenCode, MCP &amp; Files</p>
        <p class="text-[11px] text-muted">
          <template v-if="!hasValidSnapshot">Status not checked</template>
          <template v-else>
            OpenCode: {{ opencodeCount }} · MCP: {{ mcpCount }} · Files: {{ filesCount }}
          </template>
        </p>
      </NuxtLink>
    </div>
  </UCard>
</template>
