<script setup lang="ts">
usePageSeo({
  title: 'Overview — Local Model Anywhere',
  description: 'Overview of your connected local models, workspaces, configuration, and recent conversations.',
  path: '/overview',
  type: 'website',
})

const { user } = useAuth()
const { connectors } = useConnectors()
const { activeProjectId } = useWorkspaceContext()
const {
  retention,
  retentionError,
  recentConversations,
  conversationsLoading,
  conversationsError,
  checklistHidden,
  permittedModels,
  activeRequestsTotal,
  queuedRequestsTotal,
  loadRecentConversations,
  refreshAll,
  refreshProjectScoped,
  hideChecklist,
  showChecklist,
} = useOverview()

const hasOpenCode = computed(() =>
  connectors.value.some(c => c.connected && c.healthy && c.capabilities?.opencode?.enabled),
)

onMounted(() => {
  if (user.value) {
    void refreshAll()
  }
})

watch(() => user.value?.id, (id, prevId) => {
  if (id && id !== prevId) {
    void refreshAll()
  }
})

watch(() => activeProjectId.value, (id, prevId) => {
  if (id && id !== prevId) {
    void refreshProjectScoped()
  }
})
</script>

<template>
  <div class="w-full max-w-6xl mx-auto px-4 sm:px-6 py-6 sm:py-8 space-y-6">
    <!-- Header -->
    <div class="flex flex-wrap items-center justify-between gap-4">
      <div class="space-y-1">
        <h1 class="text-2xl font-semibold tracking-tight text-highlighted">
          Your AI environment
        </h1>
        <p class="text-xs sm:text-sm text-muted">
          Monitor local compute, workspaces, configuration, and setup progress in one place.
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <WorkspaceProjectSwitcher />
        <UButton
          to="/"
          color="primary"
          size="sm"
          icon="i-lucide-message-square-plus"
          label="Start chat"
        />
      </div>
    </div>

    <!-- Summary cards -->
    <OverviewSummaryCards
      :permitted-model-routes="permittedModels.totalRoutes"
      :owned-model-routes="permittedModels.ownedRoutes"
      :shared-model-routes="permittedModels.sharedRoutes"
      :active-requests="activeRequestsTotal"
      :queued-requests="queuedRequestsTotal"
    />

    <!-- Quick actions -->
    <div class="flex flex-wrap items-center gap-2" aria-label="Quick actions">
      <UButton to="/" size="xs" color="neutral" variant="outline" icon="i-lucide-message-square-plus" label="New chat" />
      <UButton to="/devices" size="xs" color="neutral" variant="outline" icon="i-lucide-laptop" label="Connect device" />
      <UButton to="/workspaces" size="xs" color="neutral" variant="outline" icon="i-lucide-folder-plus" label="New project" />
      <UButton
        :to="hasOpenCode ? '/opencode' : '/onboarding'"
        size="xs"
        color="neutral"
        variant="outline"
        icon="i-lucide-code-2"
        :label="hasOpenCode ? 'Coding session' : 'Set up OpenCode'"
      />
      <UButton to="/settings" size="xs" color="neutral" variant="outline" icon="i-lucide-settings" label="Settings" />
      <UButton
        v-if="retention?.stats_opt_in"
        to="/stats"
        size="xs"
        color="neutral"
        variant="outline"
        icon="i-lucide-bar-chart-3"
        label="Usage stats"
      />
    </div>

    <!-- Getting started checklist -->
    <OverviewChecklistCard
      :permitted-model-routes="permittedModels.totalRoutes"
      :hidden="checklistHidden"
      @hide="hideChecklist"
      @show="showChecklist"
    />

    <!-- Optional workspace usage stats card -->
    <OverviewUsageCard :retention="retention" />

    <!-- Main dashboard grid -->
    <div class="grid grid-cols-1 lg:grid-cols-2 gap-5">
      <OverviewDevicesCard />
      <OverviewWorkspacesCard />
      <OverviewConfigCard
        :retention="retention"
        :retention-error="retentionError"
      />
      <OverviewRecentConversationsCard
        :conversations="recentConversations"
        :loading="conversationsLoading"
        :error="conversationsError"
        @retry="loadRecentConversations()"
      />
    </div>
  </div>
</template>
