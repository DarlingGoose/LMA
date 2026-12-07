<script setup lang="ts">
import type { ConversationSummary } from '~/types/api'

defineProps<{
  conversations: ConversationSummary[]
  loading: boolean
  error: string | null
}>()

const emit = defineEmits<{
  retry: []
}>()

const { isLocalOffline } = useWorkspaceContext()
</script>

<template>
  <UCard class="lma-panel">
    <template #header>
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-message-square" class="size-4 text-primary" />
          <h2 class="text-sm font-semibold text-highlighted">Recent conversations</h2>
        </div>
        <UButton to="/" size="xs" color="neutral" variant="outline" label="Open Chat" />
      </div>
    </template>

    <div class="space-y-2.5 text-xs">
      <div v-if="isLocalOffline" class="rounded-lg border border-warning/40 bg-warning/10 p-3 space-y-1">
        <p class="font-medium text-highlighted">Local private data store is offline</p>
        <p class="text-muted">
          Conversations for this project are stored on your local machine. Reconnect your data connector (<code class="font-mono">lma data connect</code>) to view them; LMA will not fall back to hosted storage.
        </p>
      </div>

      <div v-else-if="error" class="py-3 text-center space-y-2">
        <p class="text-error">{{ error }}</p>
        <UButton size="xs" color="neutral" variant="outline" icon="i-lucide-refresh-cw" label="Retry" :loading="loading" @click="emit('retry')" />
      </div>

      <div v-else-if="loading && conversations.length === 0" class="py-4 text-center text-muted">
        Loading recent conversations…
      </div>

      <div v-else-if="conversations.length === 0" class="py-4 text-center space-y-2 text-muted">
        <p>No conversations in this project yet.</p>
        <UButton to="/" size="xs" color="primary" variant="soft" icon="i-lucide-plus" label="Start a chat" />
      </div>

      <ul v-else class="space-y-1.5">
        <li v-for="conv in conversations" :key="conv.id">
          <NuxtLink
            :to="{ path: '/', query: { conversation: conv.id } }"
            class="flex items-center justify-between gap-2 rounded-lg border border-muted bg-default px-3 py-2.5 hover:border-primary/50 transition-colors focus-visible:outline-2 focus-visible:outline-primary"
          >
            <span class="font-medium text-highlighted truncate">{{ conv.title || 'Untitled conversation' }}</span>
            <span v-if="conv.updated_at" class="text-[11px] text-muted shrink-0">
              {{ new Date(conv.updated_at).toLocaleDateString() }}
            </span>
          </NuxtLink>
        </li>
      </ul>
    </div>
  </UCard>
</template>
