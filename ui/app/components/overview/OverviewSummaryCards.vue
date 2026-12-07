<script setup lang="ts">
defineProps<{
  permittedModelRoutes: number
  ownedModelRoutes: number
  sharedModelRoutes: number
  activeRequests: number
  queuedRequests: number
}>()

const { aggregate, hasValidSnapshot, stale, discoveryState } = useConnectors()
const { workspaces, projects, pendingInvitations, loading: wsLoading } = useWorkspaceContext()

const isUnreachable = computed(() => !hasValidSnapshot.value && stale.value)
const isChecking = computed(() => !hasValidSnapshot.value && !stale.value)
</script>

<template>
  <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3.5">
    <!-- Connected devices -->
    <NuxtLink
      to="/devices"
      class="rounded-xl border border-muted bg-elevated/60 p-4 hover:border-primary/50 transition-colors focus-visible:outline-2 focus-visible:outline-primary space-y-1.5"
    >
      <div class="flex items-center justify-between text-xs text-muted">
        <span>Connected devices</span>
        <UIcon name="i-lucide-laptop" class="size-4 text-primary" />
      </div>
      <p class="text-2xl font-semibold text-highlighted">
        <template v-if="isUnreachable">—</template>
        <template v-else-if="isChecking">…</template>
        <template v-else>{{ aggregate.online }} / {{ aggregate.total }}</template>
      </p>
      <p class="text-[11px] text-muted">
        <template v-if="isUnreachable">Status unavailable</template>
        <template v-else-if="isChecking">Checking connectors…</template>
        <template v-else-if="aggregate.total === 0">No devices registered</template>
        <template v-else>{{ stale ? 'Stale snapshot' : `${aggregate.offline} offline` }}</template>
      </p>
    </NuxtLink>

    <!-- Permitted model routes -->
    <NuxtLink
      to="/devices"
      class="rounded-xl border border-muted bg-elevated/60 p-4 hover:border-primary/50 transition-colors focus-visible:outline-2 focus-visible:outline-primary space-y-1.5"
    >
      <div class="flex items-center justify-between text-xs text-muted">
        <span>Permitted model routes</span>
        <UIcon name="i-lucide-cpu" class="size-4 text-primary" />
      </div>
      <p class="text-2xl font-semibold text-highlighted">
        <template v-if="isUnreachable">—</template>
        <template v-else-if="isChecking">…</template>
        <template v-else>{{ permittedModelRoutes }}</template>
      </p>
      <p class="text-[11px] text-muted">
        <template v-if="isUnreachable">Model status unavailable</template>
        <template v-else-if="isChecking">Discovering models…</template>
        <template v-else-if="permittedModelRoutes === 0">
          {{ discoveryState === 'no_models' ? 'Connectors online · no Ollama models' : 'No usable Ollama models' }}
        </template>
        <template v-else>{{ ownedModelRoutes }} owned · {{ sharedModelRoutes }} shared</template>
      </p>
    </NuxtLink>

    <!-- Accessible workspaces -->
    <NuxtLink
      to="/workspaces"
      class="rounded-xl border border-muted bg-elevated/60 p-4 hover:border-primary/50 transition-colors focus-visible:outline-2 focus-visible:outline-primary space-y-1.5"
    >
      <div class="flex items-center justify-between text-xs text-muted">
        <span>Workspaces &amp; projects</span>
        <UIcon name="i-lucide-layers" class="size-4 text-primary" />
      </div>
      <p class="text-2xl font-semibold text-highlighted">
        <template v-if="wsLoading && workspaces.length === 0">…</template>
        <template v-else>{{ workspaces.length }}</template>
      </p>
      <p class="text-[11px] text-muted">
        {{ projects.length }} {{ projects.length === 1 ? 'project' : 'projects' }}
        <template v-if="pendingInvitations.length > 0">
          · {{ pendingInvitations.length }} pending {{ pendingInvitations.length === 1 ? 'invite' : 'invites' }}
        </template>
      </p>
    </NuxtLink>

    <!-- Active / queued requests -->
    <NuxtLink
      to="/devices"
      class="rounded-xl border border-muted bg-elevated/60 p-4 hover:border-primary/50 transition-colors focus-visible:outline-2 focus-visible:outline-primary space-y-1.5"
    >
      <div class="flex items-center justify-between text-xs text-muted">
        <span>Active / queued turns</span>
        <UIcon name="i-lucide-activity" class="size-4 text-primary" />
      </div>
      <p class="text-2xl font-semibold text-highlighted">
        <template v-if="isUnreachable">—</template>
        <template v-else-if="isChecking">…</template>
        <template v-else>{{ activeRequests }} / {{ queuedRequests }}</template>
      </p>
      <p class="text-[11px] text-muted">
        <template v-if="isUnreachable">Queue metrics unavailable</template>
        <template v-else-if="isChecking">Checking capacity…</template>
        <template v-else>Live across online connectors</template>
      </p>
    </NuxtLink>
  </div>
</template>
