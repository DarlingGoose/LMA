<script setup lang="ts">
import type { WidgetPlacement } from '~/utils/widgetLayout'

defineProps<{ placement: WidgetPlacement; dashboardDestination: string; dashboards: Array<{ id: string; name: string }> }>()
const emit = defineEmits<{ place: [placement: WidgetPlacement]; pinDashboard: []; 'update:dashboardDestination': [value: string] }>()
</script>

<template>
  <nav aria-label="Widget placement" class="flex flex-wrap items-center gap-2 text-xs">
    <button v-if="placement !== 'canvas'" type="button" class="rounded border border-default px-2 py-1 hover:bg-elevated" @click="emit('place', 'canvas')">Open in Canvas</button>
    <button v-if="placement !== 'side_panel'" type="button" class="rounded border border-default px-2 py-1 hover:bg-elevated" @click="emit('place', 'side_panel')">Pin right</button>
    <button v-if="placement !== 'chat'" type="button" class="rounded border border-default px-2 py-1 hover:bg-elevated" @click="emit('place', 'chat')">Return to chat</button>
    <label class="flex items-center gap-1">Pin to
      <select :value="dashboardDestination" aria-label="Dashboard destination" class="rounded border border-default bg-default p-1" @change="emit('update:dashboardDestination', ($event.target as HTMLSelectElement).value)">
        <option value="overview">Overview</option>
        <option v-for="target in dashboards" :key="target.id" :value="target.id">{{ target.name }}</option>
      </select>
    </label>
    <button type="button" class="rounded border border-default px-2 py-1 hover:bg-elevated" @click="emit('pinDashboard')">Pin dashboard</button>
  </nav>
</template>
