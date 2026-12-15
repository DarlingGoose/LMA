<script setup lang="ts">
import type { WidgetBlock } from '~/types/widgets'
import { useApi } from '~/composables/useApi'

const route = useRoute()
const api = useApi()
const loading = ref(true)
const error = ref('')
const block = ref<WidgetBlock | null>(null)
onMounted(async () => {
  try {
    const id = String(route.params.id || '')
    const result = await api.request<{ instance_id: string; connector_id: string; plugin_id: string; widget_id: string; revision: number; parameters?: Record<string, unknown>; mode: 'live' | 'snapshot'; name: string; placement?: WidgetBlock['placement']; preferred_size?: WidgetBlock['preferred_size']; snapshot?: WidgetBlock['snapshot'] }>(`/v1/widget-instances/${encodeURIComponent(id)}`)
    block.value = { instance_id: result.instance_id, connector_id: result.connector_id, plugin_id: result.plugin_id, widget_id: result.widget_id, revision: result.revision, parameters: result.parameters, mode: result.mode, label: result.name, placement: result.placement, preferred_size: result.preferred_size, snapshot: result.snapshot }
  } catch { error.value = 'Widget instance is unavailable.' }
  finally { loading.value = false }
})
</script>

<template>
  <main class="mx-auto max-w-4xl space-y-4 p-4">
    <h1 class="text-xl font-semibold">Widget</h1>
    <p v-if="loading" role="status">Loading widget…</p>
    <p v-else-if="error" role="alert">{{ error }}</p>
    <WidgetsWidgetInstance v-else-if="block" :block="block" size="wide" />
  </main>
</template>
