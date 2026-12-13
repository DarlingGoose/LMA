<script setup lang="ts">
import type { NamedDashboardSummary } from '~/composables/useNamedWidgetDashboards'

usePageSeo({ title: 'Widget dashboards — Local Model Anywhere', description: 'Your saved widget dashboards.', path: '/dashboards', type: 'website' })
const { activeProjectId, activeProject } = useWorkspaceContext()
const { items, list, create, get, remove } = useNamedWidgetDashboards()
const newName = ref('')
const busy = ref(false)
const error = ref('')
const deleting = ref<NamedDashboardSummary | null>(null)
const confirmName = ref('')
watch(activeProjectId, async id => {
  deleting.value = null
  error.value = ''
  try { await list(id) } catch (reason) { error.value = extractApiError(reason).message }
}, { immediate: true })
async function createDashboard() {
  if (!activeProjectId.value || !newName.value.trim()) return
  busy.value = true
  error.value = ''
  try {
    const created = await create(activeProjectId.value, newName.value.trim())
    newName.value = ''
    await navigateTo('/dashboards/' + created.id)
  } catch (reason) { error.value = extractApiError(reason).message }
  finally { busy.value = false }
}
async function deleteDashboard() {
  if (!deleting.value || confirmName.value !== deleting.value.name || !activeProjectId.value) return
  busy.value = true
  error.value = ''
  try {
    const dashboard = await get(activeProjectId.value, deleting.value.id)
    await remove(dashboard)
    deleting.value = null
    confirmName.value = ''
  } catch (reason) { error.value = extractApiError(reason).message }
  finally { busy.value = false }
}
</script>

<template>
  <main class="mx-auto max-w-5xl space-y-6 p-4 sm:p-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div><h1 class="text-2xl font-semibold">Widget dashboards</h1><p class="text-sm text-muted">{{ activeProject?.name || 'Choose a project' }} · {{ items.length }} saved dashboards</p></div>
      <UButton to="/overview" color="neutral" variant="outline" icon="i-lucide-arrow-left" label="Overview" />
    </div>
    <p v-if="error" role="alert" class="text-sm text-error">{{ error }}</p>
    <section class="lma-panel space-y-3 p-4" aria-label="Create dashboard">
      <h2 class="font-medium">Create a dashboard</h2>
      <div class="flex flex-wrap gap-2"><input v-model="newName" maxlength="80" class="min-w-48 flex-1 rounded border border-default bg-default p-2" placeholder="Dashboard name" aria-label="Dashboard name" @keyup.enter="createDashboard"><UButton label="Create" icon="i-lucide-plus" :loading="busy" :disabled="!activeProjectId || !newName.trim() || items.length >= 20" @click="createDashboard" /></div>
    </section>
    <p v-if="!items.length" class="text-sm text-muted">No named dashboards yet. Create one to arrange widgets separately from Overview.</p>
    <div class="grid gap-3 sm:grid-cols-2">
      <section v-for="item in items" :key="item.id" class="lma-panel space-y-2 p-4">
        <div class="flex items-start justify-between gap-3"><div><h2 class="font-medium">{{ item.name }}</h2><p class="text-xs text-muted">{{ item.widget_count }} widgets · Updated {{ new Date(item.updated_at).toLocaleString() }}</p></div><UButton :to="'/dashboards/' + item.id" size="xs" label="Open" /></div>
        <button type="button" class="text-xs text-error hover:underline" @click="deleting = item; confirmName = ''">Delete dashboard</button>
      </section>
    </div>
    <section v-if="deleting" class="lma-panel space-y-3 border-error p-4" aria-label="Confirm dashboard deletion">
      <p>Delete <strong>{{ deleting.name }}</strong>? Its widgets will be removed from this dashboard. Plugins, Overview widgets and chat messages stay available.</p>
      <label class="block text-sm">Type the dashboard name to confirm<input v-model="confirmName" class="mt-1 w-full rounded border border-default bg-default p-2" :placeholder="deleting.name"></label>
      <div class="flex gap-2"><UButton color="error" label="Delete dashboard" :disabled="confirmName !== deleting.name" :loading="busy" @click="deleteDashboard" /><UButton color="neutral" variant="outline" label="Cancel" @click="deleting = null" /></div>
    </section>
  </main>
</template>
