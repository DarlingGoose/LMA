<script setup lang="ts">
import type { AttachmentRef } from '~/types/api'
import { isSvgMarkup } from '~/utils/markdown'

const props = defineProps<{
  attachment: AttachmentRef
}>()

const api = useApi()
const previewOpen = ref(false)
const previewLoading = ref(false)
const previewError = ref('')
const previewText = ref('')
const previewImageUrl = ref('')
const previewAudioUrl = ref('')

const isSvg = computed(() =>
  props.attachment.content_type === 'image/svg+xml'
  || props.attachment.name.toLowerCase().endsWith('.svg'),
)
const isXml = computed(() =>
  !isSvg.value && (
    props.attachment.content_type === 'application/xml'
    || props.attachment.content_type === 'text/xml'
    || props.attachment.content_type.endsWith('+xml')
    || props.attachment.name.toLowerCase().endsWith('.xml')
  ),
)
const isHtml = computed(() =>
  props.attachment.content_type === 'text/html'
  || props.attachment.name.toLowerCase().endsWith('.html')
  || props.attachment.name.toLowerCase().endsWith('.htm'),
)
const isImage = computed(() => props.attachment.content_type.startsWith('image/') && !isSvg.value)
const isAudio = computed(() => props.attachment.content_type.startsWith('audio/'))
const isTextOrMarkdown = computed(() =>
  isHtml.value
  || isSvg.value
  || isXml.value
  || props.attachment.content_type.startsWith('text/')
  || props.attachment.content_type === 'application/json'
  || props.attachment.name.endsWith('.md'),
)
const isPdf = computed(() => props.attachment.content_type === 'application/pdf')

const isBlocked = computed(() =>
  props.attachment.auth_state === 'revoked' || props.attachment.auth_state === 'offline',
)

const attachmentPath = computed(() => props.attachment.path || props.attachment.name)

const downloadHref = computed(() =>
  api.resolveUrl(
    `/v1/connectors/${encodeURIComponent(props.attachment.connector_id)}/files/download?path=${encodeURIComponent(attachmentPath.value)}`,
  ),
)

const textPreviewHref = computed(() =>
  api.resolveUrl(
    `/v1/connectors/${encodeURIComponent(props.attachment.connector_id)}/files/download?path=${encodeURIComponent(attachmentPath.value)}&preview=1`,
  ),
)

function formatBytes(n: number): string {
  if (!n || n < 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}

// Never fetch a preview until the user explicitly clicks Preview.
async function togglePreview() {
  if (previewOpen.value) {
    previewOpen.value = false
    return
  }
  if (isBlocked.value) return
  previewOpen.value = true

  if (previewText.value || previewImageUrl.value || previewAudioUrl.value) return

  if (isImage.value) {
    previewImageUrl.value = downloadHref.value
    return
  }

  if (isAudio.value) {
    previewAudioUrl.value = downloadHref.value
    return
  }

  if (isTextOrMarkdown.value) {
    previewLoading.value = true
    previewError.value = ''
    try {
      const resp = await fetch(textPreviewHref.value, { credentials: 'include' })
      if (!resp.ok) {
        throw new Error(resp.status === 403 ? 'File permission revoked' : 'Connector unavailable')
      }
      const raw = await resp.text()
      previewText.value = raw.length > 16000 ? `${raw.slice(0, 16000)}\n\n… (preview truncated)` : raw
    } catch (e) {
      previewError.value = e instanceof Error ? e.message : 'Unable to load preview'
    } finally {
      previewLoading.value = false
    }
  }
}
</script>

<template>
  <div class="rounded-lg border border-muted bg-elevated p-3 text-xs space-y-2">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2 min-w-0">
        <UIcon
          :name="isImage ? 'i-lucide-image' : isAudio ? 'i-lucide-audio-lines' : isPdf ? 'i-lucide-file-text' : 'i-lucide-paperclip'"
          class="size-4 text-primary shrink-0"
        />
        <div class="min-w-0">
          <p class="font-medium text-highlighted truncate">
            {{ attachment.name }}
          </p>
          <p class="text-muted truncate">
            {{ attachment.content_type || 'application/octet-stream' }} · {{ formatBytes(attachment.size_bytes) }} · connector {{ attachment.connector_id.slice(0, 8) }}
          </p>
        </div>
      </div>

      <div class="flex items-center gap-1.5">
        <UBadge
          v-if="attachment.auth_state === 'revoked'"
          color="error"
          variant="soft"
          size="xs"
        >
          Access revoked
        </UBadge>
        <UBadge
          v-else-if="attachment.auth_state === 'offline'"
          color="warning"
          variant="soft"
          size="xs"
        >
          Connector offline
        </UBadge>
        <UBadge v-else color="success" variant="soft" size="xs">
          Permitted
        </UBadge>

        <UButton
          v-if="!isBlocked && (isImage || isAudio || isTextOrMarkdown)"
          size="xs"
          color="neutral"
          variant="outline"
          :label="previewOpen ? 'Hide preview' : (isAudio ? 'Play audio' : 'Preview')"
          :aria-expanded="previewOpen"
          @click="togglePreview"
        />
        <UButton
          v-if="!isBlocked"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-download"
          :to="downloadHref"
          target="_blank"
          external
          aria-label="Download attached file"
        />
      </div>
    </div>

    <div v-if="isBlocked" class="rounded bg-muted/60 px-2.5 py-1.5 text-muted">
      {{ attachment.auth_state === 'revoked'
        ? 'File access has been revoked. Preview and download are unavailable.'
        : 'The file connector is currently offline. Reconnect your CLI to preview or download.' }}
    </div>

    <div v-else-if="isPdf" class="text-muted">
      PDF inline rendering is disabled for safety; use download to open locally.
    </div>

    <div v-if="previewOpen && !isBlocked" class="pt-1 border-t border-muted">
      <p v-if="previewLoading" class="text-muted">Loading bounded preview…</p>
      <p v-else-if="previewError" class="text-error">{{ previewError }}</p>
      <img
        v-else-if="previewImageUrl"
        :src="previewImageUrl"
        :alt="attachment.name"
        class="max-h-72 rounded border border-muted object-contain"
        loading="lazy"
      >
      <audio
        v-else-if="previewAudioUrl"
        :src="previewAudioUrl"
        controls
        preload="none"
        class="w-full max-w-md"
      />
      <HtmlArtifactPreview
        v-else-if="(isHtml || isSvg || (isXml && isSvgMarkup(previewText))) && previewText"
        :code="previewText"
        :language="(isSvg || (isXml && isSvgMarkup(previewText))) ? 'svg' : 'html'"
        :title="attachment.name"
      />
      <XmlTreeViewer
        v-else-if="isXml && previewText"
        :code="previewText"
        :title="attachment.name"
      />
      <MarkdownRenderer
        v-else-if="attachment.name.endsWith('.md') && previewText"
        :content="previewText"
      />
      <pre
        v-else-if="previewText"
        class="max-h-64 overflow-auto rounded bg-muted p-2.5 font-mono text-xs text-default"
      >{{ previewText }}</pre>
    </div>
  </div>
</template>
