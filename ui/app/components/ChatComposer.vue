<script setup lang="ts">
import type { AttachmentRef, ConnectorFileEntry, PendingFollowUp, ReliabilityDelivery, ReliabilityMode, TurnReliabilityOverride } from '~/types/api'

export interface SlashCommandItem {
  command: string
  usage: string
  description: string
  category: 'Help & Docs' | 'Tools' | 'Actions' | 'Skills' | 'MCP Prompts' | 'MCP Plugins'
  icon: string
  immediate?: boolean
}

const props = defineProps<{
  streaming: boolean
  disabled?: boolean
  pendingFollowUps: PendingFollowUp[]
  queuePaused?: boolean
  queueAvailable?: boolean
  draftAttachments: AttachmentRef[]
  effectiveInstructionsPreview?: string
  prefillPrompt?: string
  slashCommands?: SlashCommandItem[]
  reliabilityOverride?: TurnReliabilityOverride
  effectiveReliabilityMode?: ReliabilityMode
}>()

const emit = defineEmits<{
  send: [content: string]
  slashCommand: [command: string, args: string]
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
  updateReliabilityOverride: [override: TurnReliabilityOverride]
}>()

const reliabilityMenuOpen = ref(false)
const activeRelLabel = computed(() => {
  const mode = props.reliabilityOverride?.mode
  if (!mode) return `Reliability: ${props.effectiveReliabilityMode || 'off'}`
  return `Reliability: ${mode} (override)`
})

function setRelMode(mode: ReliabilityMode | undefined) {
  emit('updateReliabilityOverride', {
    ...props.reliabilityOverride,
    mode,
  })
}

function setRelDelivery(delivery: ReliabilityDelivery | undefined) {
  emit('updateReliabilityOverride', {
    ...props.reliabilityOverride,
    delivery,
  })
}

const api = useApi()
const draft = ref(props.prefillPrompt || '')
const editingId = ref<string | null>(null)
const editingText = ref('')
const queueExpanded = ref(false)
const textareaRef = ref<HTMLTextAreaElement | null>(null)

function autoResizeTextarea() {
  const el = textareaRef.value
  if (!el) return
  el.style.height = 'auto'
  el.style.height = `${Math.min(el.scrollHeight, 132)}px`
}

watch(draft, () => {
  nextTick(autoResizeTextarea)
})

watch(() => props.prefillPrompt, (next) => {
  if (next && next.trim()) {
    draft.value = next
    nextTick(() => {
      autoResizeTextarea()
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

// Slash command autocomplete (triggers when draft starts with '/')
const slashActiveIndex = ref(0)
const slashDismissed = ref(false)

const slashQuery = computed<string | null>(() => {
  if (slashDismissed.value) return null
  const val = draft.value
  if (!val.startsWith('/')) return null
  // Show menu only while typing the command token (before the first space/newline).
  if (/[\s\n]/.test(val)) return null
  return val.slice(1).toLowerCase()
})

const filteredSlashCommands = computed<SlashCommandItem[]>(() => {
  if (slashQuery.value === null) return []
  const list = props.slashCommands ?? []
  const q = slashQuery.value
  if (!q) return list
  return list.filter(item =>
    item.command.toLowerCase().includes(q)
    || item.description.toLowerCase().includes(q)
    || item.category.toLowerCase().includes(q),
  )
})

const slashOpen = computed(() => slashQuery.value !== null && filteredSlashCommands.value.length > 0)

watch(slashQuery, () => {
  slashActiveIndex.value = 0
})

watch(draft, (val) => {
  if (!val.startsWith('/')) {
    slashDismissed.value = false
  }
})

function selectSlashCommand(item: SlashCommandItem) {
  if (item.immediate) {
    draft.value = ''
    slashDismissed.value = false
    emit('slashCommand', item.command, '')
    nextTick(() => textareaRef.value?.focus())
    return
  }
  draft.value = `/${item.command} `
  slashDismissed.value = false
  nextTick(() => {
    textareaRef.value?.focus()
    const pos = draft.value.length
    textareaRef.value?.setSelectionRange(pos, pos)
  })
}

function handleSubmit() {
  const text = draft.value.trim()
  if (!text) return
  mentionOpen.value = false
  mentionResults.value = []
  slashDismissed.value = false

  if (text.startsWith('/')) {
    const match = text.match(/^\/([a-zA-Z0-9._-]+)(?:\s+([\s\S]*))?$/)
    if (match && match[1]) {
      const cmdName = match[1].toLowerCase()
      const cmdArgs = (match[2] ?? '').trim()
      const known = (props.slashCommands ?? []).some(c => c.command.toLowerCase() === cmdName)
      if (known || cmdName === 'help' || cmdName === 'about') {
        draft.value = ''
        emit('slashCommand', cmdName, cmdArgs)
        nextTick(() => textareaRef.value?.focus())
        return
      }
    }
  }

  if (props.streaming) {
    if (!props.queueAvailable) return
    emit('queueFollowUp', text)
  } else {
    emit('send', text)
  }
  draft.value = ''
  nextTick(() => textareaRef.value?.focus())
}

function handleKeydown(ev: KeyboardEvent) {
  if (slashOpen.value && filteredSlashCommands.value.length > 0) {
    if (ev.key === 'ArrowDown') {
      ev.preventDefault()
      slashActiveIndex.value = (slashActiveIndex.value + 1) % filteredSlashCommands.value.length
      return
    }
    if (ev.key === 'ArrowUp') {
      ev.preventDefault()
      slashActiveIndex.value = (slashActiveIndex.value - 1 + filteredSlashCommands.value.length) % filteredSlashCommands.value.length
      return
    }
    if (ev.key === 'Tab' || (ev.key === 'Enter' && !ev.shiftKey)) {
      const picked = filteredSlashCommands.value[slashActiveIndex.value]
      if (picked) {
        ev.preventDefault()
        selectSlashCommand(picked)
        return
      }
    }
    if (ev.key === 'Escape') {
      ev.preventDefault()
      slashDismissed.value = true
      return
    }
  }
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
  restoreDraft: (text: string) => { draft.value = text },
})
</script>

<template>
  <div class="space-y-2.5">
    <!-- Pending follow-up queue (editable in order while streaming) -->
    <div
      v-if="pendingFollowUps.length > 0"
      class="rounded-lg border border-muted bg-muted/40 px-2.5 py-1.5 space-y-1.5"
      aria-label="Pending follow-up messages"
    >
      <div class="flex flex-wrap items-center justify-between gap-2 text-xs">
        <button type="button" class="min-w-0 font-medium text-highlighted flex items-center gap-1.5 text-left" :aria-expanded="queueExpanded" @click="queueExpanded = !queueExpanded">
          <UIcon :name="queueExpanded ? 'i-lucide-chevron-down' : 'i-lucide-chevron-right'" class="size-3.5 text-primary shrink-0" />
          <span class="shrink-0">Queued ({{ pendingFollowUps.length }})</span>
          <UBadge v-if="queuePaused" color="warning" variant="soft" size="xs">Paused</UBadge>
          <span v-if="!queueExpanded" class="truncate text-muted font-normal">{{ pendingFollowUps[0]?.content }}</span>
        </button>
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

      <ol v-if="queueExpanded" class="space-y-1.5 max-h-48 overflow-y-auto">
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
                :disabled="idx === 0 || item.status === 'sending'"
                aria-label="Move follow-up earlier"
                @click="emit('moveFollowUp', idx, -1)"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-arrow-down"
                :disabled="idx === pendingFollowUps.length - 1 || item.status === 'sending'"
                aria-label="Move follow-up later"
                @click="emit('moveFollowUp', idx, 1)"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-pencil"
                :disabled="item.status === 'sending'"
                aria-label="Edit queued follow-up"
                @click="startEdit(item)"
              />
              <UButton
                size="xs"
                color="error"
                variant="ghost"
                icon="i-lucide-trash-2"
                :disabled="item.status === 'sending'"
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
      class="relative rounded-2xl sm:rounded-xl border border-default bg-elevated px-2 py-1.5 sm:p-2.5 focus-within:border-primary transition-colors"
      @submit.prevent="handleSubmit"
    >
      <!-- Slash command autocomplete popup (above composer) -->
      <div
        v-if="slashOpen"
        class="absolute left-0 right-0 bottom-full mb-2 z-50 rounded-xl border border-default bg-elevated shadow-xl overflow-hidden text-xs"
        role="listbox"
        aria-label="Slash commands"
      >
        <div class="px-3 py-1.5 border-b border-muted bg-muted/40 flex items-center justify-between text-[11px] text-muted">
          <span class="font-semibold text-highlighted">Slash commands &amp; tools</span>
          <span>↑/↓ navigate · Enter/Tab select · Esc close</span>
        </div>
        <div class="max-h-64 overflow-y-auto divide-y divide-muted/50">
          <button
            v-for="(item, idx) in filteredSlashCommands"
            :key="item.command"
            type="button"
            role="option"
            :aria-selected="idx === slashActiveIndex"
            class="w-full px-3 py-2 text-left flex items-center justify-between gap-3 transition-colors"
            :class="idx === slashActiveIndex ? 'bg-accented/70 text-highlighted' : 'hover:bg-muted/50 text-default'"
            @mousedown.prevent="selectSlashCommand(item)"
          >
            <div class="flex items-start gap-2.5 min-w-0">
              <UIcon :name="item.icon" class="size-4 text-primary shrink-0 mt-0.5" />
              <div class="min-w-0">
                <p class="font-mono font-semibold text-highlighted truncate">
                  /{{ item.usage }}
                </p>
                <p class="text-[11px] text-muted truncate">
                  {{ item.description }}
                </p>
              </div>
            </div>
            <UBadge color="neutral" variant="subtle" size="xs" class="shrink-0">
              {{ item.category }}
            </UBadge>
          </button>
        </div>
      </div>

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

      <!-- Single-row compact pill on mobile; spacious 2-row composer on sm+ -->
      <div class="flex items-end gap-1.5 sm:block">
        <!-- Mobile inline attach icon button -->
        <UButton
          type="button"
          :color="attachTrayOpen ? 'primary' : 'neutral'"
          :variant="attachTrayOpen ? 'soft' : 'ghost'"
          size="xs"
          icon="i-lucide-paperclip"
          aria-label="Attach file"
          :aria-expanded="attachTrayOpen"
          class="sm:hidden shrink-0 mb-0.5"
          @click="toggleAttachTray"
        />

        <textarea
          ref="textareaRef"
          v-model="draft"
          rows="1"
          enterkeyhint="send"
          :disabled="disabled"
          :placeholder="streaming
            ? (queueAvailable ? 'Queue follow-up…' : 'Queue unavailable while storage is offline')
            : 'Message your local model…'"
          aria-label="Chat message composer"
          class="flex-1 w-full resize-none bg-transparent py-1 sm:py-0 text-base sm:text-sm leading-snug text-default placeholder:text-dimmed focus:outline-none max-h-32 overflow-y-auto sm:min-h-[2.75rem]"
          @input="updateMentionTrigger(); autoResizeTextarea()"
          @click="updateMentionTrigger"
          @keydown="handleKeydown"
        />

        <!-- Mobile inline Stop / Send icon buttons -->
        <div class="flex sm:hidden items-center gap-1 shrink-0 mb-0.5">
          <UButton
            v-if="streaming"
            type="button"
            color="error"
            variant="soft"
            size="xs"
            icon="i-lucide-square"
            aria-label="Stop generating response"
            class="rounded-full"
            @click="emit('stop')"
          />
          <UButton
            type="submit"
            color="primary"
            size="xs"
            :disabled="!draft.trim() || disabled || (streaming && !queueAvailable)"
            :icon="streaming ? 'i-lucide-list-plus' : 'i-lucide-arrow-up'"
            :aria-label="streaming ? 'Queue follow-up' : 'Send message'"
            class="rounded-full"
          />
        </div>
      </div>

      <!-- Desktop toolbar row (hidden on mobile to keep the 1-row pill compact) -->
      <div class="hidden sm:flex mt-2 items-center justify-between gap-2">
        <div class="flex items-center gap-1.5 relative">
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
          <UButton
            type="button"
            :color="reliabilityOverride?.mode && reliabilityOverride.mode !== 'off' ? 'primary' : 'neutral'"
            :variant="reliabilityMenuOpen || (reliabilityOverride?.mode && reliabilityOverride.mode !== 'off') ? 'soft' : 'ghost'"
            size="xs"
            icon="i-lucide-shield-check"
            :label="activeRelLabel"
            :aria-expanded="reliabilityMenuOpen"
            aria-label="Per-turn reliability override"
            @click="reliabilityMenuOpen = !reliabilityMenuOpen"
          />
          <div
            v-if="reliabilityMenuOpen"
            role="dialog"
            aria-label="Per-turn reliability settings"
            class="absolute left-0 bottom-full mb-2 z-50 w-72 rounded-xl border border-default bg-elevated p-3 shadow-xl text-xs space-y-2.5"
          >
            <div class="flex items-center justify-between">
              <span class="font-medium text-highlighted">Turn reliability override</span>
              <button
                type="button"
                class="text-muted hover:text-highlighted cursor-pointer"
                aria-label="Close reliability override"
                @click="reliabilityMenuOpen = false"
              >
                <UIcon name="i-lucide-x" class="size-3.5" />
              </button>
            </div>
            <p class="text-[11px] text-muted">
              Fast adds deterministic checks (0 extra model calls). Balanced and Strict add verification/repair latency and use only your authorized connectors.
            </p>
            <div class="space-y-1">
              <div class="text-[11px] font-medium text-toned">Mode</div>
              <div class="grid grid-cols-5 gap-1">
                <button
                  v-for="opt in [undefined, 'off', 'fast', 'balanced', 'strict'] as Array<ReliabilityMode | undefined>"
                  :key="opt ?? 'inherit'"
                  type="button"
                  class="rounded px-1.5 py-1 text-[11px] border transition cursor-pointer"
                  :class="reliabilityOverride?.mode === opt ? 'border-primary bg-primary/15 text-primary font-medium' : 'border-default/60 text-muted hover:text-highlighted'"
                  @click="setRelMode(opt)"
                >
                  {{ opt ?? 'Auto' }}
                </button>
              </div>
            </div>
            <div class="space-y-1">
              <div class="text-[11px] font-medium text-toned">Delivery</div>
              <div class="grid grid-cols-4 gap-1">
                <button
                  v-for="opt in [undefined, 'live', 'provisional', 'verified_only'] as Array<ReliabilityDelivery | undefined>"
                  :key="opt ?? 'inherit'"
                  type="button"
                  class="rounded px-1.5 py-1 text-[10px] border transition cursor-pointer"
                  :class="reliabilityOverride?.delivery === opt ? 'border-primary bg-primary/15 text-primary font-medium' : 'border-default/60 text-muted hover:text-highlighted'"
                  @click="setRelDelivery(opt)"
                >
                  {{ opt === 'verified_only' ? 'Verified' : (opt ?? 'Auto') }}
                </button>
              </div>
            </div>
          </div>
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
            :disabled="!draft.trim() || disabled || (streaming && !queueAvailable)"
            :icon="streaming ? 'i-lucide-list-plus' : 'i-lucide-send'"
            :label="streaming ? 'Queue follow-up' : 'Send'"
          />
        </div>
      </div>
    </form>
  </div>
</template>
