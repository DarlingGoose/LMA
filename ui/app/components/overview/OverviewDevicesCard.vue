<script setup lang="ts">
import { classifyConnectorState, connectorStateLabel, extractConnectorOllamaModels } from '~/utils/connectors'

const { connectors, stale, hasValidSnapshot, loading, discoveryState, refresh } = useConnectors()

function badgeColor(state: ReturnType<typeof classifyConnectorState>): 'success' | 'primary' | 'warning' | 'neutral' {
  switch (state) {
    case 'available':
      return 'success'
    case 'working':
      return 'primary'
    case 'at_capacity':
    case 'queued':
      return 'warning'
    default:
      return 'neutral'
  }
}
</script>

<template>
  <UCard class="lma-panel">
    <template #header>
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-laptop" class="size-4 text-primary" />
          <h2 class="text-sm font-semibold text-highlighted">Devices &amp; models</h2>
          <UBadge v-if="stale && hasValidSnapshot" color="warning" variant="subtle" size="xs">Stale</UBadge>
        </div>
        <div class="flex items-center gap-1.5">
          <UButton size="xs" color="neutral" variant="ghost" icon="i-lucide-refresh-cw" aria-label="Refresh devices" :loading="loading" @click="refresh()" />
          <UButton to="/devices" size="xs" color="neutral" variant="outline" label="Manage" />
        </div>
      </div>
    </template>

    <div class="space-y-3 text-xs">
      <div v-if="discoveryState === 'unreachable'" class="space-y-2 text-center py-4">
        <p class="text-error font-medium">Device status unavailable right now.</p>
        <UButton size="xs" color="neutral" variant="outline" icon="i-lucide-refresh-cw" label="Retry" :loading="loading" @click="refresh()" />
      </div>

      <div v-else-if="discoveryState === 'loading'" class="py-4 text-center text-muted">
        Checking authorized connectors…
      </div>

      <div v-else-if="connectors.length === 0" class="space-y-2.5 py-4 text-center">
        <p class="text-muted">No inference devices connected yet.</p>
        <div class="flex flex-wrap items-center justify-center gap-2">
          <UButton to="/devices" size="xs" color="primary" icon="i-lucide-laptop" label="Connect a machine" />
          <UButton to="/doc/getting-started" size="xs" color="neutral" variant="outline" icon="i-lucide-book-open" label="Quickstart docs" />
        </div>
      </div>

      <ul v-else class="space-y-2">
        <li
          v-for="c in connectors.slice(0, 6)"
          :key="c.id"
          class="rounded-lg border border-muted bg-default p-3 flex items-center justify-between gap-2"
        >
          <div class="min-w-0 space-y-0.5">
            <div class="flex items-center gap-1.5">
              <span class="font-medium text-highlighted truncate">{{ c.device_name || c.id }}</span>
              <UBadge :color="c.shared ? 'info' : 'neutral'" variant="soft" size="xs">
                {{ c.shared ? 'Shared' : 'Owned' }}
              </UBadge>
            </div>
            <p class="text-[11px] text-muted">
              {{ extractConnectorOllamaModels(c).length }} Ollama {{ extractConnectorOllamaModels(c).length === 1 ? 'model' : 'models' }}
              <template v-if="c.connected && c.healthy">
                · Active {{ c.active_count }}/{{ c.capacity || 1 }}
                <template v-if="(c.queued_count ?? 0) > 0">· Queued {{ c.queued_count }}</template>
              </template>
            </p>
          </div>
          <UBadge :color="badgeColor(classifyConnectorState(c))" variant="soft" size="xs">
            {{ connectorStateLabel(classifyConnectorState(c)) }}
          </UBadge>
        </li>
      </ul>
    </div>
  </UCard>
</template>
