<script setup lang="ts">
const props = defineProps<{
  hasUnsavedSession?: boolean
  savingUnsaved?: boolean
}>()

const emit = defineEmits<{
  saveUnsaved: []
  discardUnsaved: []
}>()

const { storageMode, isLocalOffline, activeProject } = useWorkspaceContext()

const canSaveRecoveredSession = computed(() =>
  Boolean(props.hasUnsavedSession && storageMode.value?.mode === 'local' && storageMode.value?.online),
)
</script>

<template>
  <div class="space-y-2">
    <UAlert
      v-if="isLocalOffline"
      color="warning"
      variant="soft"
      icon="i-lucide-hard-drive-download"
      title="Local data store offline — Unsaved browser-session-only mode"
      description="New chats stream from your Ollama connector but are NOT saved to hosted storage. Refreshing or closing this tab will lose unsaved messages until your local data connector reconnects."
    />

    <UAlert
      v-else-if="canSaveRecoveredSession"
      color="primary"
      variant="soft"
      icon="i-lucide-save"
      title="Local data store reconnected"
      description="You have an unsaved browser-only chat session. Review and choose whether to save it to your local data store now."
    >
      <template #actions>
        <div class="flex items-center gap-2">
          <UButton
            color="primary"
            size="xs"
            :loading="savingUnsaved"
            label="Save session to local store"
            @click="emit('saveUnsaved')"
          />
          <UButton
            color="neutral"
            variant="ghost"
            size="xs"
            label="Keep unsaved"
            @click="emit('discardUnsaved')"
          />
        </div>
      </template>
    </UAlert>

    <UAlert
      v-if="activeProject?.contributor_storage_notice"
      color="info"
      variant="subtle"
      icon="i-lucide-info"
      :title="`Shared project storage: ${activeProject.storage_mode === 'local' ? 'Local data store' : 'Hosted storage'}`"
      :description="activeProject.contributor_storage_notice"
    />
  </div>
</template>
