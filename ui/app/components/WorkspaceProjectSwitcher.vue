<script setup lang="ts">
const { workspaces, projects, activeProject, activeWorkspace, selectProject } = useWorkspaceContext()

const groupedProjects = computed(() => {
  return workspaces.value.map(ws => ({
    workspace: ws,
    projects: projects.value.filter(p => p.workspace_id === ws.id),
  }))
})
</script>

<template>
  <UPopover :content="{ align: 'start', sideOffset: 6 }">
    <UButton
      color="neutral"
      variant="outline"
      size="sm"
      class="w-full justify-between"
      aria-label="Switch workspace or project"
    >
      <span class="flex items-center gap-2 min-w-0">
        <UIcon name="i-lucide-folder-kanban" class="size-4 text-primary shrink-0" />
        <span class="truncate text-xs font-medium text-highlighted">
          {{ activeProject?.name || 'Default' }}
        </span>
      </span>
      <span class="flex items-center gap-1 shrink-0">
        <UBadge
          v-if="activeProject"
          :color="activeProject.storage_mode === 'local' ? 'primary' : 'neutral'"
          variant="soft"
          size="xs"
        >
          {{ activeProject.storage_mode === 'local' ? 'Local' : 'Hosted' }}
        </UBadge>
        <UIcon name="i-lucide-chevrons-up-down" class="size-3.5 text-muted" />
      </span>
    </UButton>

    <template #content>
      <div class="w-72 p-3 space-y-3">
        <div class="flex items-center justify-between">
          <p class="text-xs font-semibold text-highlighted">
            Workspaces &amp; Projects
          </p>
          <NuxtLink to="/workspaces" class="text-xs text-primary hover:underline">
            Manage
          </NuxtLink>
        </div>

        <div v-if="groupedProjects.length === 0" class="text-xs text-muted py-2">
          Personal Default project active.
        </div>

        <div v-else class="space-y-2.5 max-h-64 overflow-y-auto">
          <div v-for="group in groupedProjects" :key="group.workspace.id" class="space-y-1">
            <p class="text-[11px] font-semibold uppercase tracking-wide text-muted px-1">
              {{ group.workspace.name }}
              <span class="font-normal">({{ group.workspace.kind }})</span>
            </p>
            <button
              v-for="proj in group.projects"
              :key="proj.id"
              type="button"
              class="w-full flex items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-muted focus-visible:outline-2 focus-visible:outline-primary"
              :class="{ 'bg-accented font-medium text-highlighted': proj.id === activeProject?.id }"
              @click="selectProject(proj.id)"
            >
              <span class="truncate">{{ proj.name }}</span>
              <span class="flex items-center gap-1 shrink-0 text-[11px] text-muted">
                <span>{{ proj.my_role || 'owner' }}</span>
                <span>·</span>
                <span>{{ proj.storage_mode }}</span>
              </span>
            </button>
          </div>
        </div>

        <div v-if="activeWorkspace" class="pt-2 border-t border-muted text-[11px] text-muted">
          Workspace: <span class="text-default font-medium">{{ activeWorkspace.name }}</span>
        </div>
      </div>
    </template>
  </UPopover>
</template>
