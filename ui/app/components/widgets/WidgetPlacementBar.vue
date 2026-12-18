<script setup lang="ts">
import type { WidgetPlacement } from '~/utils/widgetLayout'

defineProps<{ placement: WidgetPlacement; dashboardDestination: string; dashboards: Array<{ id: string; name: string }> }>()
const emit = defineEmits<{ place: [placement: WidgetPlacement]; pinDashboard: []; 'update:dashboardDestination': [value: string] }>()
</script>

<template>
  <nav aria-label="Widget placement" class="flex flex-wrap items-center gap-1.5 rounded-lg border border-default/60 bg-elevated/30 p-1.5 text-xs">
    <UButton v-if="placement !== 'canvas'" size="xs" color="neutral" variant="ghost" icon="i-lucide-panel-right-open" label="Canvas" @click="emit('place', 'canvas')" />
    <UButton v-if="placement !== 'side_panel'" size="xs" color="neutral" variant="ghost" icon="i-lucide-pin" label="Pin right" @click="emit('place', 'side_panel')" />
    <UButton v-if="placement !== 'chat'" size="xs" color="neutral" variant="ghost" icon="i-lucide-message-circle" label="Chat" @click="emit('place', 'chat')" />
    <span class="mx-0.5 h-4 w-px bg-default" aria-hidden="true" />
      <select :value="dashboardDestination" aria-label="Dashboard destination" class="max-w-32 rounded-md border border-default bg-default px-2 py-1 text-xs text-default" @change="emit('update:dashboardDestination', ($event.target as HTMLSelectElement).value)">
        <option value="overview">Overview</option>
        <option v-for="target in dashboards" :key="target.id" :value="target.id">{{ target.name }}</option>
      </select>
    <UButton size="xs" color="primary" variant="soft" icon="i-lucide-layout-dashboard" label="Add" aria-label="Add widget to dashboard" @click="emit('pinDashboard')" />
  </nav>
</template>
