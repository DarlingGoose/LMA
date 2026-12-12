<script setup lang="ts">
import type { WidgetBlock, WidgetDefinition } from '~/types/widgets'
import { resolvePlacedWidget } from '~/utils/widgetPlacement'

const props = defineProps<{ block: WidgetBlock; size?: 'compact' | 'normal' | 'wide' }>()
const { connectors, refresh, hasValidSnapshot } = useConnectors()
const definition = computed<WidgetDefinition | null>(() => resolvePlacedWidget(connectors.value, props.block))
onMounted(() => { if (!hasValidSnapshot.value) void refresh() })
</script>

<template>
  <WidgetsWidgetHost v-if="definition" :connector-id="block.connector_id" :plugin-id="block.plugin_id" :definition="definition" :parameters="block.parameters" :mode="block.mode" :snapshot="block.snapshot" :size="size || 'normal'" />
  <section v-else class="lma-panel p-4 text-sm text-muted" :aria-label="block.label">
    <p class="font-medium text-highlighted">{{ block.label }}</p>
    <p>Widget unavailable: the device, plugin, or saved revision cannot be reached.</p>
    <details v-if="block.mode === 'snapshot' && block.snapshot" class="mt-2"><summary>Saved snapshot</summary><pre class="max-h-56 overflow-auto whitespace-pre-wrap break-all text-xs">{{ JSON.stringify(block.snapshot, null, 2) }}</pre></details>
  </section>
</template>
