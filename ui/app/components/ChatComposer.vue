<script setup lang="ts">
import type { AttachmentRef, ConnectorFileEntry, PendingFollowUp } from '~/types/api'

const props = defineProps<{
  streaming: boolean
  disabled?: boolean
  pendingFollowUps: PendingFollowUp[]
  queuePaused?: boolean
  draftAttachments: AttachmentRef[]
  effectiveInstructionsPreview?: string
  prefillPrompt?: string
}>()

const emit = defineEmits<{
  send: [content: string]
  queueFollowUp: [content: string]
  updateFollowUp: [id: string, content: string]
  removeFollowUp: [id: string]
  moveFollowUp: [index: number, direction: -1 | 1]
  pauseQueue: []
  resumeQueue: []
  clearQueue: []
  stop: []
  addAttachment: [att: AttachmentRef]
  removeAttachment: [fileId: string]
  openAttach: []
}>()

const api = useApi()
const draft = ref(props.prefillPrompt || '')
const editingId = ref<string | null>(null)
const editingText = ref('')
const textareaRef = ref<HTMLTextAreaElement | null>(null)

watch(() => props.prefillPrompt, (next) => {
  if (next && next.trim()) {
    draft.value = next
    nextTick(() => {
      textareaRef.value?.focus()
    })
  }
})

// Slack-style @username mention autocomplete
const mentionResults = ref<Array<{ username: string }>>([])
const mentionOpen = ref(false)
const mentionActiveIndex = ref(0)
const mentionRange = ref<{ start: number; end: number } | null>(null)
let mentionTimer: ReturnType<typeof setTimeout> | null = null

function updateMentionTrigger() {
  const el = textareaRef.value
  const pos = el?.selectionStart ?? draft.value.length
  const before = draft.value.slice(0, pos)
  const match = before.match(/(?:^|\s)@([a-zA-Z0-9._-]*)$/)
  if (!match) {
    mentionOpen.value = false
    mentionResults.value = []
    mentionRange.value = null
    return
  }
  const q = match[1] ?? ''
  const atOffset = before.lastIndexOf('@')
  mentionRange.value = { start: atOffset, end: pos }
  if (mentionTimer) clearTimeout(mentionTimer)
  mentionTimer = setTimeout(async () => {
    try {
      const res = await api.request<{ users?: Array<{ username: string }> }>('/v1/users/search', {
        query: { q },
      })
      mentionResults.value = res.users ?? []
      mentionActiveIndex.value = 0
      mentionOpen.value = mentionResults.value.length > 0
    } catch {
      mentionResults.value = []
      mentionOpen.value = false
    }
  }, 150)
}

function insertMention(username: string) {
  const range = mentionRange.value
  if (!range) return
  const replacement = `@${username} `
  draft.value = draft.value.slice(0, range.start) + replacement + draft.value.slice(range.end)
  mentionOpen.value = false
  mentionResults.value = []
  mentionRange.value = null
  const nextPos = range.start + replacement.length
  nextTick(() => {
    textareaRef.value?.focus()
    textareaRef.value?.setSelectionRange(nextPos, nextPos)
  })
}

onBeforeUnmount(() => {
  if (mentionTimer) clearTimeout(mentionTimer)
})

function handleSubmit() {
  const text = draft.value.trim()
  if (!text) return
  mentionOpen.value = false
  mentionResults.value = []
  if (props.streaming) {
    emit('queueFollowUp', text)
  } else {
    emit('send', text)
  }
  draft.value = ''
  nextTick(() => textareaRef.value?.focus())
}

function handleKeydown(ev: KeyboardEvent) {
  if (mentionOpen.value && mentionResults.value.length > 0) {
    if (ev.key === 'ArrowDown') {
      ev.preventDefault()
      mentionActiveIndex.value = (mentionActiveIndex.value + 1) % mentionResults.value.length
      return
    }
    if (ev.key === 'ArrowUp') {
      ev.preventDefault()
      mentionActiveIndex.value = (mentionActiveIndex.value - 1 + mentionResults.value.length) % mentionResults.value.length
      return
    }
    if (ev.key === 'Enter' || ev.key === 'Tab') {
      const picked = mentionResults.value[mentionActiveIndex.value]
      if (picked) {
        ev.preventDefault()
        insertMention(picked.username)
        return
      }
    }
    if (ev.key === 'Escape') {
      ev.preventDefault()
      mentionOpen.value = false
      return
    }
  }
  if (ev.key === 'Enter' && !ev.shiftKey) {
    ev.preventDefault()
    handleSubmit()
  }
}

function startEdit(item: PendingFollowUp) {
  editingId.value = item.id
  editingText.value = item.content
}

function commitEdit(id: string) {
  const next = editingText.value.trim()
  if (next) {
    emit('updateFollowUp', id, next)
  }
  editingId.value = null
  editingText.value = ''
}

// Slide-up inline attachment tray state
const toast = useToast()
const { connectors } = useConnectors()
const attachTrayOpen = ref(false)
const attachConnectorId = ref('')
const attachPath = ref('')
const attachSearch = ref('')
const attachEntries = ref<ConnectorFileEntry[]>([])
const attachLoading = ref(false)
const attachUploading = ref(false)
const attachError = ref('')

const onlineFileConnectors = computed(() =>
  connectors.value.filter(c => c.connected && (c.capabilities?.files?.enabled || !c.shared)),
)

async function loadAttachFiles(path = attachPath.value) {
  if (!attachConnectorId.value) return
  attachLoading.value = true
  attachError.value = ''
  attachPath.value = path
  try {
    const res = await api.request<{ entries?: ConnectorFileEntry[] }>(
      `/v1/connectors/${encodeURIComponent(attachConnectorId.value)}/files`,
      { query: { path: path || undefined, search: attachSearch.value.trim() || undefined, limit: 30 } },
    )
    attachEntries.value = (res.entries ?? []).map(e => ({ ...e, connector_id: attachConnectorId.value }))
  } catch (e) {
    attachEntries.value = []
    attachError.value = e instanceof Error ? e.message : 'File connector unavailable. Run `lma files setup` and `lma connect`.'
  } finally {
    attachLoading.value = false
  }
}

async function toggleAttachTray() {
  attachTrayOpen.value = !attachTrayOpen.value
  if (attachTrayOpen.value) {
    if (!attachConnectorId.value && onlineFileConnectors.value.length > 0) {
      attachConnectorId.value = onlineFileConnectors.value[0]?.id ?? ''
    }
    if (attachConnectorId.value) {
      await loadAttachFiles('')
    }
  }
}

function pickEntry(entry: ConnectorFileEntry) {
  if (entry.is_dir) {
    loadAttachFiles(entry.path)
    return
  }
  emit('addAttachment', {
    file_id: entry.id,
    connector_id: entry.connector_id || attachConnectorId.value,
    name: entry.path || entry.name,
    content_type: entry.content_type || 'application/octet-stream',
    size_bytes: entry.size_bytes,
    path: entry.path,
    auth_state: 'permitted',
  })
  attachTrayOpen.value = false
}

async function handleTrayUpload(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file || !attachConnectorId.value) return
  attachUploading.value = true
  const targetPath = attachPath.value ? `${attachPath.value}/${file.name}` : file.name
  try {
    const resp = await fetch(
      api.resolveUrl(`/v1/connectors/${encodeURIComponent(attachConnectorId.value)}/files/upload?path=${encodeURIComponent(targetPath)}`),
      {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': file.type || 'application/octet-stream' },
        body: file,
      },
    )
    if (!resp.ok) {
      throw new Error((await resp.text()) || `Upload failed (${resp.status})`)
    }
    const created = await resp.json() as ConnectorFileEntry
    emit('addAttachment', {
      file_id: created.id || targetPath,
      connector_id: attachConnectorId.value,
      name: created.path || targetPath,
      content_type: created.content_type || file.type || 'application/octet-stream',
      size_bytes: created.size_bytes || file.size,
      path: created.path || targetPath,
      auth_state: 'permitted',
    })
    toast.add({ title: `Attached ${file.name}`, color: 'success' })
    attachTrayOpen.value = false
  } catch (e) {
    toast.add({ title: 'Upload failed', description: e instanceof Error ? e.message : String(e), color: 'error' })
  } finally {
    attachUploading.value = false
    input.value = ''
  }
}

defineExpose({
  focus: () => textareaRef.value?.focus(),
})
</script>

<template>
  <div class="space-y-2.5">
    <!-- Pending follow-up queue (editable in order while streaming) -->
    <div
      v-if="pendingFollowUps.length > 0"
      class="rounded-lg border border-muted bg-muted/40 p-2.5 space-y-2"
      aria-label="Pending follow-up messages"
    >
      <div class="flex flex-wrap items-center justify-between gap-2 text-xs">
        <span class="font-medium text-highlighted flex items-center gap-1.5">
          <UIcon name="i-lucide-list-ordered" class="size-3.5 text-primary" />
          Pending follow-ups ({{ pendingFollowUps.length }})
          <UBadge v-if="queuePaused" color="warning" variant="soft" size="xs">Paused</UBadge>
        </span>
        <div class="flex items-center gap-1.5">
          <UButton
            v-if="queuePaused"
            size="xs"
            color="primary"
            variant="soft"
            label="Resume"
            @click="emit('resumeQueue')"
          />
          <UButton
            v-else
            size="xs"
            color="neutral"
            variant="outline"
            label="Pause"
            @click="emit('pauseQueue')"
          />
          <UButton
            size="xs"
            color="error"
            variant="ghost"
            label="Clear all"
            @click="emit('clearQueue')"
          />
        </div>
      </div>

      <ol class="space-y-1.5">
        <li
          v-for="(item, idx) in pendingFollowUps"
          :key="item.id"
          class="rounded-md border border-muted bg-default p-2 text-xs"
        >
          <div v-if="editingId === item.id" class="space-y-1.5">
            <UTextarea
              v-model="editingText"
              :rows="2"
              size="xs"
              aria-label="Edit queued follow-up message"
            />
            <div class="flex items-center justify-end gap-1.5">
              <UButton size="xs" color="neutral" variant="ghost" label="Cancel" @click="editingId = null" />
              <UButton size="xs" color="primary" label="Save" @click="commitEdit(item.id)" />
            </div>
          </div>

          <div v-else class="flex items-start justify-between gap-2">
            <p class="text-default whitespace-pre-wrap break-words flex-1">
              <span class="text-muted mr-1.5">{{ idx + 1 }}.</span>{{ item.content }}
            </p>
            <div class="flex items-center gap-1 shrink-0">
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-arrow-up"
                :disabled="idx === 0"
                aria-label="Move follow-up earlier"
                @click="emit('moveFollowUp', idx, -1)"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-arrow-down"
                :disabled="idx === pendingFollowUps.length - 1"
                aria-label="Move follow-up later"
                @click="emit('moveFollowUp', idx, 1)"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-pencil"
                aria-label="Edit queued follow-up"
                @click="startEdit(item)"
              />
              <UButton
                size="xs"
                color="error"
                variant="ghost"
                icon="i-lucide-trash-2"
                aria-label="Remove queued follow-up"
                @click="emit('removeFollowUp', item.id)"
              />
            </div>
          </div>
        </li>
      </ol>
    </div>

    <!-- Concise effective instructions preview before sending -->
    <p
      v-if="effectiveInstructionsPreview"
      class="text-xs text-muted truncate px-1"
      :title="effectiveInstructionsPreview"
    >
      <span class="font-medium text-default">Effective instructions:</span>
      {{ effectiveInstructionsPreview }}
    </p>

    <!-- Draft attachments -->
    <div v-if="draftAttachments.length > 0" class="flex flex-wrap gap-1.5 px-1">
      <UBadge
        v-for="att in draftAttachments"
        :key="att.file_id"
        color="neutral"
        variant="subtle"
        size="sm"
        class="gap-1.5"
      >
        <UIcon name="i-lucide-paperclip" class="size-3" />
        <span>{{ att.name }}</span>
        <button
          type="button"
          class="ml-0.5 hover:text-error focus-visible:outline-2 focus-visible:outline-primary rounded"
          :aria-label="`Remove attachment ${att.name}`"
          @click="emit('removeAttachment', att.file_id)"
        >
          ×
        </button>
      </UBadge>
    </div>

    <!-- Composer box (stays enabled during streaming for queued follow-ups) -->
    <form
      class="relative rounded-xl border border-default bg-elevated p-2.5 focus-within:border-primary transition-colors"
      @submit.prevent="handleSubmit"
    >
      <!-- Slide-up inline attachment tray above the chat bar -->
      <Transition
        enter-active-class="transition duration-150 ease-out"
        enter-from-class="opacity-0 translate-y-2"
        enter-to-class="opacity-100 translate-y-0"
        leave-active-class="transition duration-100 ease-in"
        leave-from-class="opacity-100 translate-y-0"
        leave-to-class="opacity-0 translate-y-2"
      >
        <div
          v-if="attachTrayOpen"
          class="absolute left-0 right-0 bottom-full mb-2 z-50 rounded-xl border border-default bg-elevated shadow-xl p-3 space-y-2.5 text-xs"
          role="region"
          aria-label="Attach file"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex items-center gap-2 min-w-0">
              <span class="font-semibold text-highlighted">Attach file</span>
              <select
                v-if="onlineFileConnectors.length > 0"
                v-model="attachConnectorId"
                aria-label="File connector"
                class="rounded border border-default bg-default px-2 py-0.5 text-xs text-default max-w-40"
                @change="loadAttachFiles('')"
              >
                <option v-for="c in onlineFileConnectors" :key="c.id" :value="c.id">
                  {{ c.device_name || c.id }}
                </option>
              </select>
            </div>

            <div class="flex items-center gap-1.5">
              <label v-if="attachConnectorId" class="inline-flex">
                <input
                  type="file"
                  class="sr-only"
                  :disabled="attachUploading"
                  @change="handleTrayUpload"
                >
                <UButton
                  as="span"
                  size="xs"
                  color="primary"
                  variant="soft"
                  icon="i-lucide-upload"
                  :loading="attachUploading"
                  label="Upload"
                  class="cursor-pointer"
                />
              </label>
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-external-link"
                aria-label="Open full file browser"
                @click="attachTrayOpen = false; emit('openAttach')"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-x"
                aria-label="Close attachment tray"
                @click="attachTrayOpen = false"
              />
            </div>
          </div>

          <div v-if="onlineFileConnectors.length === 0" class="py-3 text-center text-muted">
            No online file connector. Run <code class="font-mono">lma files setup</code> and <code class="font-mono">lma connect</code>.
          </div>

          <template v-else>
            <div class="flex items-center gap-1.5">
              <UButton
                v-if="attachPath"
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-arrow-left"
                aria-label="Parent folder"
                @click="loadAttachFiles(attachPath.split('/').slice(0, -1).join('/'))"
              />
              <UInput
                v-model="attachSearch"
                size="xs"
                icon="i-lucide-search"
                placeholder="Filter files…"
                class="flex-1"
                @keydown.enter.prevent="loadAttachFiles(attachPath)"
              />
              <UButton size="xs" color="neutral" variant="outline" label="Go" @click="loadAttachFiles(attachPath)" />
            </div>

            <p v-if="attachError" class="text-warning">{{ attachError }}</p>
            <p v-else-if="attachLoading" class="text-muted py-2 text-center">Loading files…</p>
            <p v-else-if="attachEntries.length === 0" class="text-muted py-2 text-center">No permitted files here. Upload one above.</p>
            <ul v-else class="max-h-44 overflow-y-auto divide-y divide-muted/60">
              <li v-for="entry in attachEntries" :key="entry.path">
                <button
                  type="button"
                  class="w-full py-1.5 px-2 flex items-center justify-between gap-2 text-left hover:bg-muted/60 rounded transition-colors"
                  @click="pickEntry(entry)"
                >
                  <span class="flex items-center gap-2 min-w-0">
                    <UIcon
                      :name="entry.is_dir ? 'i-lucide-folder' : 'i-lucide-file'"
                      class="size-3.5 shrink-0"
                      :class="entry.is_dir ? 'text-primary' : 'text-muted'"
                    />
                    <span class="truncate text-default font-medium">{{ entry.name }}</span>
                  </span>
                  <span class="text-[11px] text-muted shrink-0">
                    {{ entry.is_dir ? 'Open' : `${entry.size_bytes} B` }}
                  </span>
                </button>
              </li>
            </ul>
          </template>
        </div>
      </Transition>

      <!-- Slack-style @mention autocomplete popover -->
      <div
        v-if="mentionOpen && mentionResults.length > 0"
        role="listbox"
        aria-label="Mention a public user"
        class="absolute left-2.5 right-2.5 bottom-full mb-1.5 z-50 max-h-48 overflow-y-auto rounded-lg border border-muted bg-elevated shadow-lg divide-y divide-muted"
      >
        <button
          v-for="(u, idx) in mentionResults"
          :key="u.username"
          type="button"
          role="option"
          :aria-selected="idx === mentionActiveIndex"
          class="w-full text-left px-3 py-1.5 text-xs flex items-center justify-between gap-2 transition-colors"
          :class="idx === mentionActiveIndex ? 'bg-accented/60 text-highlighted' : 'hover:bg-muted/60 text-default'"
          @mousedown.prevent="insertMention(u.username)"
        >
          <span class="flex items-center gap-2 min-w-0">
            <UserAvatar :username="u.username" size="xs" />
            <span class="font-medium truncate">@{{ u.username }}</span>
          </span>
          <span class="text-[11px] text-muted shrink-0">Public</span>
        </button>
      </div>

      <textarea
        ref="textareaRef"
        v-model="draft"
        rows="2"
        :disabled="disabled"
        :placeholder="streaming
          ? 'Type a follow-up to queue while the model finishes… (Enter to queue)'
          : 'Message your local model… (Enter to send, Shift+Enter for newline)'"
        aria-label="Chat message composer"
        class="w-full resize-none bg-transparent text-base sm:text-sm text-default placeholder:text-dimmed focus:outline-none"
        @input="updateMentionTrigger"
        @click="updateMentionTrigger"
        @keydown="handleKeydown"
      />

      <div class="mt-2 flex items-center justify-between gap-2">
        <div class="flex items-center gap-1.5">
          <UButton
            type="button"
            :color="attachTrayOpen ? 'primary' : 'neutral'"
            :variant="attachTrayOpen ? 'soft' : 'ghost'"
            size="xs"
            icon="i-lucide-paperclip"
            label="Attach file"
            :aria-expanded="attachTrayOpen"
            @click="toggleAttachTray"
          />
        </div>

        <div class="flex items-center gap-2">
          <UButton
            v-if="streaming"
            type="button"
            color="error"
            variant="soft"
            size="sm"
            icon="i-lucide-square"
            label="Stop"
            aria-label="Stop generating response"
            @click="emit('stop')"
          />
          <UButton
            type="submit"
            color="primary"
            size="sm"
            :disabled="!draft.trim() || disabled"
            :icon="streaming ? 'i-lucide-list-plus' : 'i-lucide-send'"
            :label="streaming ? 'Queue follow-up' : 'Send'"
          />
        </div>
      </div>
    </form>
  </div>
</template>
