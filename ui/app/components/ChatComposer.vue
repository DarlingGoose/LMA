<script setup lang="ts">
import type { AttachmentRef, PendingFollowUp } from '~/types/api'

const props = defineProps<{
  streaming: boolean
  disabled?: boolean
  pendingFollowUps: PendingFollowUp[]
  queuePaused?: boolean
  draftAttachments: AttachmentRef[]
  effectiveInstructionsPreview?: string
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
  removeAttachment: [fileId: string]
  openAttach: []
}>()

const draft = ref('')
const editingId = ref<string | null>(null)
const editingText = ref('')
const textareaRef = ref<HTMLTextAreaElement | null>(null)

function handleSubmit() {
  const text = draft.value.trim()
  if (!text) return
  if (props.streaming) {
    emit('queueFollowUp', text)
  } else {
    emit('send', text)
  }
  draft.value = ''
  nextTick(() => textareaRef.value?.focus())
}

function handleKeydown(ev: KeyboardEvent) {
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
      class="rounded-xl border border-default bg-elevated p-2.5 focus-within:border-primary transition-colors"
      @submit.prevent="handleSubmit"
    >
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
        @keydown="handleKeydown"
      />

      <div class="mt-2 flex items-center justify-between gap-2">
        <div class="flex items-center gap-1.5">
          <UButton
            type="button"
            color="neutral"
            variant="ghost"
            size="xs"
            icon="i-lucide-paperclip"
            label="Attach file"
            @click="emit('openAttach')"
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
