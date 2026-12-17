<script setup lang="ts">
import type { WidgetBlock, WidgetDefinition } from '~/types/widgets'
import { resolvePlacedWidget } from '~/utils/widgetPlacement'

const props = defineProps<{ block: WidgetBlock; size?: 'compact' | 'normal' | 'wide'; refreshGeneration?: number; canvasDocument?: { content: string; language: string; title: string } | null }>()
const { user } = useAuth()
const { connectors, refresh, hasValidSnapshot } = useConnectors()
const definition = computed<WidgetDefinition | null>(() => resolvePlacedWidget(connectors.value, props.block))
const useCustomView = ref(false)
const viewPreferenceKey = computed(() => `lma-widget-view:${props.block.connector_id}:${props.block.plugin_id}:${props.block.widget_id}:${definition.value?.view?.digest || ''}`)
onMounted(() => {
  if (!hasValidSnapshot.value) void refresh()
  useCustomView.value = localStorage.getItem(viewPreferenceKey.value) === 'custom'
})
watch(viewPreferenceKey, key => {
  if (import.meta.client) useCustomView.value = localStorage.getItem(key) === 'custom'
})
function toggleView() {
  useCustomView.value = !useCustomView.value
  localStorage.setItem(viewPreferenceKey.value, useCustomView.value ? 'custom' : 'standard')
}
</script>

<template>
  <div v-if="definition" class="space-y-2">
    <div v-if="definition.view" class="flex flex-wrap items-center justify-between gap-2 text-xs text-muted"><span>Package {{ definition.view.package_id }} · {{ definition.view.version }} · {{ definition.view.capabilities?.join(', ') || 'parameters only' }}</span><button type="button" class="rounded border border-default px-2 py-1 hover:bg-elevated" :aria-label="useCustomView ? 'Use standard widget view' : 'Enable custom widget view'" :aria-pressed="useCustomView" @click="toggleView">{{ useCustomView ? 'Use standard view' : 'Enable custom view' }}</button></div>
    <template v-if="definition.view && useCustomView"><WidgetsWidgetPackageFrame :block="block" :definition="definition" :size="size || block.preferred_size || 'normal'" /><WidgetsWidgetHost v-if="definition.actions?.some(action => action.host_button)" host-actions-only :instance-id="block.instance_id" :connector-id="block.connector_id" :plugin-id="block.plugin_id" :definition="definition" :parameters="block.parameters" :mode="block.mode" :snapshot="block.snapshot" :size="size || block.preferred_size || 'normal'" :canvas-document="canvasDocument" :authorization-id="user?.id" :refresh-generation="refreshGeneration" /></template>
    <WidgetsWidgetHost v-else :instance-id="block.instance_id" :connector-id="block.connector_id" :plugin-id="block.plugin_id" :definition="definition" :parameters="block.parameters" :mode="block.mode" :snapshot="block.snapshot" :size="size || block.preferred_size || 'normal'" :canvas-document="canvasDocument" :authorization-id="user?.id" :refresh-generation="refreshGeneration" />
  </div>
  <section v-else class="lma-panel p-4 text-sm text-muted" :aria-label="block.label">
    <p class="font-medium text-highlighted">{{ block.label }}</p>
    <p>Widget unavailable: the device, plugin, or saved revision cannot be reached.</p>
    <details v-if="block.mode === 'snapshot' && block.snapshot" class="mt-2"><summary>Saved snapshot</summary><pre class="max-h-56 overflow-auto whitespace-pre-wrap break-all text-xs">{{ JSON.stringify(block.snapshot, null, 2) }}</pre></details>
  </section>
</template>
