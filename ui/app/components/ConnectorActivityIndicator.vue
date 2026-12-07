<script setup lang="ts">
import { classifyConnectorState, connectorStateLabel } from '~/utils/connectors'
import type { ConnectorStatusState } from '~/types/api'

const { connectors, stale, hasValidSnapshot, loading, aggregate, activeRoute, refresh } = useConnectors()

function badgeColor(state: ConnectorStatusState): 'success' | 'primary' | 'warning' | 'error' | 'neutral' {
  switch (state) {
    case 'available':
      return 'success'
    case 'working':
      return 'primary'
    case 'at_capacity':
    case 'queued':
      return 'warning'
    case 'offline':
      return 'neutral'
  }
}

const isUnreachable = computed(() => !hasValidSnapshot.value && stale.value)
const isInitialLoading = computed(() => !hasValidSnapshot.value && !stale.value)

const statusAnnouncement = computed(() => {
  if (isUnreachable.value) {
    return 'Connector status unavailable'
  }
  if (isInitialLoading.value) {
    return 'Checking connector status'
  }
  const agg = aggregate.value
  const base = `${agg.online} of ${agg.total} connectors online, status ${connectorStateLabel(agg.headlineState)}`
  return stale.value ? `${base}, connection status is stale` : base
})
</script>

<template>
  <div class="inline-flex items-center">
    <span class="sr-only" role="status" aria-live="polite">{{ statusAnnouncement }}</span>

    <UPopover :content="{ align: 'end', sideOffset: 8 }">
      <UButton
        color="neutral"
        variant="outline"
        size="sm"
        :aria-label="`Connector activity: ${statusAnnouncement}`"
        class="gap-2"
      >
        <span
          class="size-2 rounded-full shrink-0"
          :class="{
            'bg-success': aggregate.headlineState === 'available',
            'bg-primary animate-pulse': aggregate.headlineState === 'working',
            'bg-warning': aggregate.headlineState === 'at_capacity' || aggregate.headlineState === 'queued',
            'bg-muted': aggregate.headlineState === 'offline',
          }"
          aria-hidden="true"
        />
        <span class="hidden sm:inline text-xs font-medium">
          <template v-if="isUnreachable">Unavailable</template>
          <template v-else-if="isInitialLoading">Checking…</template>
          <template v-else>{{ connectorStateLabel(aggregate.headlineState) }}</template>
        </span>
        <UBadge
          v-if="hasValidSnapshot"
          :color="badgeColor(aggregate.headlineState)"
          variant="soft"
          size="xs"
        >
          {{ aggregate.online }}/{{ aggregate.total }}
        </UBadge>
        <UBadge
          v-if="isUnreachable"
          color="error"
          variant="subtle"
          size="xs"
        >
          Error
        </UBadge>
        <UBadge
          v-else-if="stale"
          color="warning"
          variant="subtle"
          size="xs"
        >
          Stale
        </UBadge>
      </UButton>

      <template #content>
        <div class="w-80 max-w-[92vw] p-3.5 space-y-3">
          <div class="flex items-center justify-between gap-2">
            <div>
              <p class="text-sm font-semibold text-highlighted">
                Connector Activity
              </p>
              <p class="text-xs text-muted">
                {{ stale ? 'Live stream disconnected — showing last known state' : 'Live connector status' }}
              </p>
            </div>
            <UButton
              icon="i-lucide-refresh-cw"
              color="neutral"
              variant="ghost"
              size="xs"
              aria-label="Refresh connectors"
              @click="refresh()"
            />
          </div>

          <div v-if="activeRoute" class="rounded-lg border border-muted bg-muted/40 p-2.5 text-xs space-y-1">
            <p class="font-medium text-highlighted flex items-center gap-1.5">
              <UIcon name="i-lucide-route" class="size-3.5 text-primary" />
              Current chat route
            </p>
            <p class="text-muted">
              {{ activeRoute.connectorName }} · <span class="font-mono text-default">{{ activeRoute.model }}</span>
            </p>
          </div>

          <div v-if="isUnreachable" class="py-4 text-center text-xs text-muted space-y-2">
            <p class="text-error font-medium">Unable to load connector status.</p>
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-refresh-cw"
              label="Retry"
              :loading="loading"
              @click="refresh()"
            />
          </div>

          <div v-else-if="isInitialLoading" class="py-4 text-center text-xs text-muted">
            Checking authorized connectors…
          </div>

          <div v-else-if="connectors.length === 0" class="py-4 text-center text-xs text-muted">
            No authorized connectors yet.
            <NuxtLink to="/devices" class="block mt-1 text-primary underline">
              Connect a local machine
            </NuxtLink>
          </div>

          <ul v-else class="space-y-2 max-h-64 overflow-y-auto" aria-label="Authorized connectors">
            <li
              v-for="c in connectors"
              :key="c.id"
              class="rounded-lg border border-muted bg-default p-2.5 text-xs space-y-1"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="font-medium text-highlighted truncate">
                  {{ c.device_name || c.id }}
                  <span v-if="c.shared" class="text-muted font-normal">(shared)</span>
                </span>
                <UBadge
                  :color="badgeColor(classifyConnectorState(c))"
                  variant="soft"
                  size="xs"
                >
                  {{ connectorStateLabel(classifyConnectorState(c)) }}
                </UBadge>
              </div>
              <div class="flex items-center justify-between text-muted">
                <span>
                  Active: {{ c.active_count }}/{{ c.capacity || 1 }}
                  <template v-if="(c.queued_count ?? 0) > 0">
                    · Your queued: {{ c.queued_count }}
                  </template>
                </span>
                <span v-if="c.active_model" class="font-mono truncate max-w-32">
                  {{ c.active_model }}
                </span>
              </div>
            </li>
          </ul>
        </div>
      </template>
    </UPopover>
  </div>
</template>
