<script setup lang="ts">
const {
  workspaces,
  projects,
  pendingInvitations,
  activeWorkspace,
  activeProject,
  storageMode,
  isLocalOffline,
  loading,
  refreshAll,
} = useWorkspaceContext()
</script>

<template>
  <UCard class="lma-panel">
    <template #header>
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-layers" class="size-4 text-primary" />
          <h2 class="text-sm font-semibold text-highlighted">Workspaces &amp; projects</h2>
        </div>
        <div class="flex items-center gap-1.5">
          <UButton size="xs" color="neutral" variant="ghost" icon="i-lucide-refresh-cw" aria-label="Refresh workspaces" :loading="loading" @click="refreshAll()" />
          <UButton to="/workspaces" size="xs" color="neutral" variant="outline" label="Manage" />
        </div>
      </div>
    </template>

    <div class="space-y-3 text-xs">
      <UAlert
        v-if="pendingInvitations.length > 0"
        color="info"
        variant="soft"
        icon="i-lucide-mail"
        :title="`${pendingInvitations.length} pending workspace ${pendingInvitations.length === 1 ? 'invitation' : 'invitations'}`"
      >
        <template #actions>
          <UButton to="/workspaces" size="xs" color="neutral" variant="outline" label="Review" />
        </template>
      </UAlert>

      <div class="rounded-lg border border-muted bg-default p-3 space-y-1">
        <div class="flex items-center justify-between gap-2">
          <span class="font-medium text-highlighted">
            {{ activeWorkspace?.name || 'Personal workspace' }} / {{ activeProject?.name || 'Default' }}
          </span>
          <UBadge
            :color="isLocalOffline ? 'warning' : (storageMode?.mode === 'local' ? 'primary' : 'neutral')"
            variant="soft"
            size="xs"
          >
            {{ storageMode?.mode === 'local' ? (storageMode.online ? 'Local store' : 'Local offline') : 'Hosted store' }}
          </UBadge>
        </div>
        <p class="text-[11px] text-muted">
          {{ workspaces.length }} accessible {{ workspaces.length === 1 ? 'workspace' : 'workspaces' }} · {{ projects.length }} {{ projects.length === 1 ? 'project' : 'projects' }}
        </p>
      </div>

      <p v-if="isLocalOffline" class="text-[11px] text-warning">
        This project's local data connector is offline. Private conversations stay on your device and will not fall back to hosted storage.
      </p>
    </div>
  </UCard>
</template>
