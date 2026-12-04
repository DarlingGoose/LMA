<script setup lang="ts">
const props = withDefaults(defineProps<{
  size?: 'sm' | 'md' | 'lg'
  format?: 'svg' | 'png'
  showWordmark?: boolean
  label?: string
}>(), {
  size: 'md',
  format: 'svg',
  showWordmark: false,
  label: 'Local Model Anywhere',
})

const src = computed(() =>
  props.format === 'png' ? '/local-model-anywhere.png' : '/local-model-anywhere.svg',
)

const sizeClass = computed(() => {
  if (props.size === 'sm') return 'size-7'
  if (props.size === 'lg') return 'size-12'
  return 'size-9'
})
</script>

<template>
  <span class="inline-flex items-center gap-2.5 select-none">
    <img
      :src="src"
      :alt="label"
      :class="[sizeClass, 'aspect-square shrink-0 object-contain']"
      decoding="async"
    >
    <span v-if="showWordmark" class="font-semibold tracking-tight text-highlighted truncate">
      {{ label }}
    </span>
  </span>
</template>
