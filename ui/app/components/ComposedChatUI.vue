<script setup lang="ts">
import type { ComposedUIBlock } from '~/types/api'

defineProps<{ block: ComposedUIBlock }>()
</script>

<template>
  <section class="lma-panel space-y-3 p-4" :aria-label="block.title">
    <h3 class="text-base font-semibold text-highlighted">{{ block.title }}</h3>
    <template v-for="(component, index) in block.components" :key="`${block.id}-${index}`">
      <p v-if="component.type === 'text'" class="whitespace-pre-wrap text-sm text-default">{{ component.text }}</p>
      <div v-else-if="component.type === 'metric'" class="rounded-lg border border-default bg-elevated px-3 py-2">
        <div class="text-xs text-muted">{{ component.label }}</div>
        <div class="text-lg font-semibold text-highlighted">{{ component.value }}</div>
      </div>
      <WidgetsWidgetInstance v-else-if="component.type === 'widget' && component.widget" :block="component.widget" size="normal" />
    </template>
  </section>
</template>
