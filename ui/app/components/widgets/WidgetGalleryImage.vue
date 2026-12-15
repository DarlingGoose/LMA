<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import type { WidgetContext } from '~/types/widgets'

const props = defineProps<{ resourceId: string; itemId: string; alt: string; context: WidgetContext; reader?: boolean; zoom?: number }>()
const imageUrl = ref('')
const error = ref('')
const loading = ref(false)
const mounted = ref(false)
let generation = 0
function release() {
  if (imageUrl.value) URL.revokeObjectURL(imageUrl.value)
  imageUrl.value = ''
}
async function load() {
  const current = ++generation
  release()
  error.value = ''
  if (!mounted.value) return
  if (!props.context.resourceLoader) { error.value = 'Image unavailable'; return }
  loading.value = true
  try {
    const resource = await props.context.resourceLoader(props.resourceId, props.itemId)
    if (current !== generation) { URL.revokeObjectURL(resource.url); return }
    if (!['image/png', 'image/jpeg', 'image/webp', 'image/gif'].includes(resource.mime)) {
      URL.revokeObjectURL(resource.url)
      throw new Error('Invalid image type')
    }
    imageUrl.value = resource.url
  } catch {
    if (current === generation) error.value = 'Image unavailable'
  } finally {
    if (current === generation) loading.value = false
  }
}
watch(() => [props.resourceId, props.itemId, props.context.resourceLoader], () => { if (mounted.value) void load() })
onMounted(() => { mounted.value = true; void load() })
onUnmounted(() => { generation++; release() })
</script>

<template>
  <div class="flex min-h-32 items-center justify-center overflow-auto rounded-lg bg-elevated">
    <p v-if="loading" role="status" class="p-4 text-sm text-muted">Loading image…</p>
    <div v-else-if="error" class="space-y-2 p-4 text-center"><p role="status" class="text-sm text-muted">{{ error }}</p><button type="button" class="rounded border border-default px-2 py-1 text-xs" @click="load">Retry</button></div>
    <img v-else-if="imageUrl" :src="imageUrl" :alt="alt" loading="lazy" class="block h-auto max-w-full object-contain" :style="reader ? { width: `${zoom || 100}%`, maxWidth: 'none' } : undefined">
  </div>
</template>
