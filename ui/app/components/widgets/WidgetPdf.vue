<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'

const props = defineProps<{ resourceId?: string; label?: string; allowDownload?: boolean; loadResource?: (id: string) => Promise<{ url: string; mime: string }> }>()
const url = ref('')
const error = ref('')
const loading = ref(false)
const page = ref(1)
const zoom = ref(100)
const confirmDownload = ref(false)
let generation = 0
const frameUrl = computed(() => url.value ? `${url.value}#page=${page.value}&zoom=${zoom.value}` : '')
function release() { if (url.value) URL.revokeObjectURL(url.value); url.value = '' }
async function open() {
  if (!props.resourceId || !props.loadResource || loading.value) return
  const current = ++generation
  loading.value = true
  error.value = ''
  release()
  try {
    const resource = await props.loadResource(props.resourceId)
    if (current !== generation) { URL.revokeObjectURL(resource.url); return }
    if (resource.mime !== 'application/pdf') { URL.revokeObjectURL(resource.url); throw new Error('Resource is not a PDF') }
    url.value = resource.url
  } catch { if (current === generation) error.value = 'PDF unavailable. Check access and try again.' }
  finally { if (current === generation) loading.value = false }
}
async function download() {
  if (!confirmDownload.value) { confirmDownload.value = true; return }
  if (!props.resourceId || !props.loadResource) return
  confirmDownload.value = false
  try {
    const resource = await props.loadResource(props.resourceId)
    if (resource.mime !== 'application/pdf') { URL.revokeObjectURL(resource.url); throw new Error('Resource is not a PDF') }
    const link = document.createElement('a')
    link.href = resource.url
    link.download = `${(props.label || 'document').replace(/[^A-Za-z0-9._-]/g, '_').slice(0, 80)}.pdf`
    link.click()
    setTimeout(() => URL.revokeObjectURL(resource.url), 60_000)
  } catch { error.value = 'Download unavailable. Check access and try again.' }
}
onUnmounted(() => { generation++; release() })
</script>

<template>
  <section class="w-full min-w-0 space-y-2" :aria-label="label || 'PDF document'">
    <div class="flex flex-wrap items-center gap-2 text-sm">
      <button v-if="!url" type="button" class="rounded border border-default px-3 py-1" :disabled="loading" @click="open">{{ loading ? 'Loading PDF…' : 'Open PDF' }}</button>
      <template v-else>
        <button type="button" class="rounded border border-default px-2 py-1" :disabled="page <= 1" aria-label="Previous page" @click="page--">Previous</button>
        <span>Page {{ page }}</span>
        <button type="button" class="rounded border border-default px-2 py-1" :disabled="page >= 1000" aria-label="Next page" @click="page++">Next</button>
        <button type="button" class="rounded border border-default px-2 py-1" :disabled="zoom <= 50" aria-label="Zoom out" @click="zoom -= 25">−</button>
        <span>{{ zoom }}%</span>
        <button type="button" class="rounded border border-default px-2 py-1" :disabled="zoom >= 200" aria-label="Zoom in" @click="zoom += 25">+</button>
        <a :href="url" target="_blank" rel="noopener noreferrer" class="text-primary underline">Open in browser</a>
        <button v-if="allowDownload" type="button" class="rounded border border-default px-2 py-1" @click="download">{{ confirmDownload ? 'Confirm download' : 'Download' }}</button>
        <button v-if="confirmDownload" type="button" class="text-muted underline" @click="confirmDownload = false">Cancel</button>
      </template>
    </div>
    <p v-if="error" role="status" class="text-sm text-error">{{ error }}</p>
    <iframe v-if="url" :src="frameUrl" :title="label || 'PDF viewer'" class="h-[min(70vh,50rem)] min-h-80 w-full rounded border border-default" sandbox="allow-scripts" />
    <p v-if="url" class="text-xs text-muted">If the PDF viewer is unavailable, use Open in browser.</p>
  </section>
</template>
