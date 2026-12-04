<script setup lang="ts">
import type { MemoryRecord, RetentionPolicy, UserInstructions } from '~/types/api'

const route = useRoute()
const api = useApi()
const toast = useToast()
const { themes, activeTheme, setTheme } = useTheme()
const { storageMode, activeProjectId, refreshStorageMode } = useWorkspaceContext()

type SettingsTab = 'appearance' | 'instructions' | 'memory' | 'storage' | 'sharing'
const activeTab = ref<SettingsTab>('appearance')

const tabItems: Array<{ id: SettingsTab; label: string; icon: string }> = [
  { id: 'appearance', label: 'Appearance & Themes', icon: 'i-lucide-palette' },
  { id: 'instructions', label: 'Custom Instructions', icon: 'i-lucide-sliders-horizontal' },
  { id: 'memory', label: 'Memory (Opt-in)', icon: 'i-lucide-brain' },
  { id: 'storage', label: 'Storage & Retention', icon: 'i-lucide-database' },
  { id: 'sharing', label: 'Sharing & Apps', icon: 'i-lucide-share-2' },
]

// Custom instructions state
const instructions = ref<UserInstructions>({
  background: '',
  tone: '',
  guidance: '',
  enabled: true,
})
const savingInstructions = ref(false)

// Memory state
const memories = ref<MemoryRecord[]>([])
const memorySearch = ref('')
const memoryLoading = ref(false)

// Retention & storage state
const retention = ref<RetentionPolicy>({
  chat_retention_days: 90,
  memory_retention_days: 180,
  memory_opt_in: false,
})
const savingRetention = ref(false)
const purgeScope = ref<'chats' | 'memories' | 'all'>('chats')
const purgeOlderThanDays = ref(30)
const purging = ref(false)

async function loadInstructions() {
  try {
    instructions.value = await api.request<UserInstructions>('/v1/chat/instructions')
  } catch {
    // Keep defaults if offline.
  }
}

async function saveInstructions() {
  savingInstructions.value = true
  try {
    instructions.value = await api.request<UserInstructions>('/v1/chat/instructions', {
      method: 'PUT',
      body: {
        background: instructions.value.background,
        tone: instructions.value.tone,
        guidance: instructions.value.guidance,
        enabled: instructions.value.enabled,
      },
    })
    toast.add({ title: 'Custom instructions saved', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Save failed', description: String(e), color: 'error' })
  } finally {
    savingInstructions.value = false
  }
}

async function clearInstructionsHistory() {
  try {
    await api.request('/v1/chat/instructions/history', { method: 'DELETE' })
    instructions.value = { background: '', tone: '', guidance: '', enabled: false }
    toast.add({ title: 'Instruction text and history cleared', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Clear failed', description: String(e), color: 'error' })
  }
}

async function loadRetention() {
  try {
    retention.value = await api.request<RetentionPolicy>('/v1/chat/retention', {
      query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined,
    })
  } catch {
    // Keep defaults.
  }
}

async function saveRetention() {
  savingRetention.value = true
  try {
    await api.request('/v1/chat/retention', {
      method: 'PUT',
      body: {
        project_id: activeProjectId.value || undefined,
        chat_retention_days: Number(retention.value.chat_retention_days),
        memory_retention_days: Number(retention.value.memory_retention_days),
        memory_opt_in: retention.value.memory_opt_in,
      },
    })
    toast.add({ title: 'Retention & memory preferences saved', color: 'success' })
    await loadRetention()
    await loadMemories()
  } catch (e) {
    toast.add({ title: 'Save failed', description: String(e), color: 'error' })
  } finally {
    savingRetention.value = false
  }
}

async function loadMemories() {
  memoryLoading.value = true
  try {
    const endpoint = memorySearch.value.trim() ? '/v1/chat/memories/search' : '/v1/chat/memories'
    const res = await api.request<{ memories?: MemoryRecord[]; hits?: MemoryRecord[] } | MemoryRecord[]>(endpoint, {
      query: {
        project_id: activeProjectId.value || undefined,
        q: memorySearch.value.trim() || undefined,
      },
    })
    memories.value = Array.isArray(res) ? res : (res.memories ?? res.hits ?? [])
  } catch {
    memories.value = []
  } finally {
    memoryLoading.value = false
  }
}

async function updateMemoryStatus(id: string, status: 'confirmed' | 'rejected') {
  try {
    await api.request(`/v1/chat/memories/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: { status, project_id: activeProjectId.value || undefined },
    })
    toast.add({ title: `Memory ${status}`, color: 'success' })
    await loadMemories()
  } catch (e) {
    toast.add({ title: 'Update failed', description: String(e), color: 'error' })
  }
}

async function forgetMemory(id: string) {
  try {
    await api.request(`/v1/chat/memories/${encodeURIComponent(id)}`, {
      method: 'DELETE',
      query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined,
    })
    toast.add({ title: 'Memory forgotten', color: 'success' })
    await loadMemories()
  } catch (e) {
    toast.add({ title: 'Forget failed', description: String(e), color: 'error' })
  }
}

async function runBulkPurge() {
  purging.value = true
  try {
    await api.request('/v1/chat/retention/purge', {
      method: 'POST',
      body: {
        project_id: activeProjectId.value || undefined,
        scope: purgeScope.value,
        older_than_days: Number(purgeOlderThanDays.value),
      },
    })
    toast.add({
      title: 'Bulk deletion completed',
      description: `Purged ${purgeScope.value} older than ${purgeOlderThanDays.value} days.`,
      color: 'success',
    })
    await loadMemories()
  } catch (e) {
    toast.add({ title: 'Bulk deletion failed', description: String(e), color: 'error' })
  } finally {
    purging.value = false
  }
}

watch(
  () => route.query.tab,
  (tab) => {
    if (typeof tab === 'string' && tabItems.some(t => t.id === tab)) {
      activeTab.value = tab as SettingsTab
    }
  },
  { immediate: true },
)

onMounted(async () => {
  await Promise.allSettled([loadInstructions(), loadRetention(), loadMemories(), refreshStorageMode()])
})
</script>

<template>
  <div class="max-w-6xl w-full mx-auto p-4 sm:p-6 space-y-6">
    <div>
      <h1 class="text-xl font-semibold text-highlighted">Settings</h1>
      <p class="text-sm text-muted">
        Customize your theme, global chat instructions, opt-in long-term memory, storage mode, and retention rules.
      </p>
    </div>

    <!-- Section tabs -->
    <div class="flex flex-wrap gap-1.5 border-b border-muted pb-3" role="tablist" aria-label="Settings sections">
      <UButton
        v-for="tab in tabItems"
        :key="tab.id"
        role="tab"
        :aria-selected="activeTab === tab.id"
        :icon="tab.icon"
        :label="tab.label"
        size="sm"
        :color="activeTab === tab.id ? 'primary' : 'neutral'"
        :variant="activeTab === tab.id ? 'soft' : 'ghost'"
        @click="activeTab = tab.id"
      />
    </div>

    <!-- 1. Appearance & 16 Themes -->
    <section v-if="activeTab === 'appearance'" class="space-y-4">
      <div class="flex items-center justify-between gap-2">
        <div>
          <h2 class="text-base font-semibold text-highlighted">Color Themes</h2>
          <p class="text-xs text-muted">
            All 16 semantic themes persist locally without hydration flash. Default: Vintage Paper.
          </p>
        </div>
        <UBadge color="primary" variant="soft" size="sm">
          Active: {{ themes.find(t => t.id === activeTheme)?.name }}
        </UBadge>
      </div>

      <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <button
          v-for="t in themes"
          :key="t.id"
          type="button"
          class="text-left rounded-xl border p-3.5 transition-all focus-visible:outline-2 focus-visible:outline-primary"
          :class="activeTheme === t.id
            ? 'border-primary bg-accented/40 ring-1 ring-primary'
            : 'border-muted bg-elevated hover:border-default'"
          :aria-pressed="activeTheme === t.id"
          @click="setTheme(t.id)"
        >
          <div class="flex items-center justify-between gap-2 mb-2">
            <span class="text-sm font-semibold text-highlighted truncate">{{ t.name }}</span>
            <UBadge color="neutral" variant="subtle" size="xs">
              {{ t.dark ? 'Dark' : 'Light' }}
            </UBadge>
          </div>
          <div class="flex items-center gap-1.5 mb-2" aria-hidden="true">
            <span
              v-for="(hex, idx) in t.colors"
              :key="idx"
              class="size-5 rounded-full border border-default/30"
              :style="{ backgroundColor: hex }"
            />
          </div>
          <p v-if="t.description" class="text-xs text-muted line-clamp-2">
            {{ t.description }}
          </p>
        </button>
      </div>
    </section>

    <!-- 2. Custom Instructions -->
    <section v-else-if="activeTab === 'instructions'" class="max-w-3xl space-y-4">
      <UCard class="lma-panel">
        <template #header>
          <div class="flex items-center justify-between gap-2">
            <div>
              <h2 class="text-base font-semibold text-highlighted">Custom Instructions</h2>
              <p class="text-xs text-muted">
                Applied across new chats unless overridden or disabled per conversation.
              </p>
            </div>
            <USwitch v-model="instructions.enabled" label="Enabled" />
          </div>
        </template>

        <form class="space-y-4" @submit.prevent="saveInstructions">
          <UFormField label="Background" hint="Role, domain, tools, or context you want the model to know.">
            <UTextarea
              v-model="instructions.background"
              :rows="3"
              placeholder="e.g. Systems engineer working in Go, Linux, and MariaDB…"
              class="w-full"
            />
          </UFormField>

          <UFormField label="Tone &amp; Style" hint="How responses should sound and be formatted.">
            <UTextarea
              v-model="instructions.tone"
              :rows="2"
              placeholder="e.g. Concise, direct, prefer code examples over prose…"
              class="w-full"
            />
          </UFormField>

          <UFormField label="Other Guidance" hint="Additional constraints or formatting rules.">
            <UTextarea
              v-model="instructions.guidance"
              :rows="3"
              placeholder="e.g. Call out assumptions explicitly before suggesting destructive commands…"
              class="w-full"
            />
          </UFormField>

          <div class="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-muted">
            <div class="text-xs text-muted">
              <span v-if="instructions.revision_id">Revision: <code class="font-mono">{{ instructions.revision_id }}</code></span>
              <span v-else>Not saved yet</span>
            </div>
            <div class="flex items-center gap-2">
              <UButton
                type="button"
                color="error"
                variant="soft"
                size="sm"
                label="Clear history"
                @click="clearInstructionsHistory"
              />
              <UButton
                type="submit"
                color="primary"
                size="sm"
                :loading="savingInstructions"
                label="Save instructions"
              />
            </div>
          </div>
        </form>
      </UCard>
    </section>

    <!-- 3. Opt-in Memory -->
    <section v-else-if="activeTab === 'memory'" class="space-y-4">
      <UCard class="lma-panel">
        <template #header>
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 class="text-base font-semibold text-highlighted">Long-Term Memory (Opt-in)</h2>
              <p class="text-xs text-muted">
                Disabled by default. When opted in, review candidate memories, search recalled facts, inspect provenance, or forget entries anytime.
              </p>
            </div>
            <div class="flex items-center gap-3">
              <USwitch v-model="retention.memory_opt_in" label="Enable memory" />
              <UButton size="xs" color="primary" :loading="savingRetention" label="Apply" @click="saveRetention" />
            </div>
          </div>
        </template>

        <div class="space-y-4">
          <form class="flex gap-2" @submit.prevent="loadMemories">
            <UInput
              v-model="memorySearch"
              placeholder="Search memories…"
              icon="i-lucide-search"
              class="flex-1"
              aria-label="Search memories"
            />
            <UButton type="submit" color="neutral" variant="outline" label="Search" :loading="memoryLoading" />
          </form>

          <div v-if="!retention.memory_opt_in" class="rounded-lg border border-muted bg-muted/40 p-4 text-xs text-muted">
            Memory is currently turned off. Toggle <strong>Enable memory</strong> and click <strong>Apply</strong> to allow memory candidates and recall.
          </div>

          <div v-else-if="memories.length === 0" class="py-6 text-center text-xs text-muted">
            No memories found for this project.
          </div>

          <ul v-else class="space-y-2.5">
            <li
              v-for="mem in memories"
              :key="mem.id"
              class="rounded-lg border border-muted bg-default p-3 text-xs space-y-2"
            >
              <div class="flex items-start justify-between gap-2">
                <p class="text-default flex-1">{{ mem.content }}</p>
                <UBadge
                  :color="mem.status === 'confirmed' ? 'success' : mem.status === 'candidate' ? 'warning' : 'neutral'"
                  variant="soft"
                  size="xs"
                >
                  {{ mem.status }}
                </UBadge>
              </div>
              <div class="flex flex-wrap items-center justify-between gap-2 text-muted">
                <span>
                  Created {{ mem.created_at }}
                  <template v-if="mem.source_conversation_id"> · Source chat {{ mem.source_conversation_id.slice(0, 8) }}</template>
                  <template v-if="mem.expires_at"> · Expires {{ mem.expires_at }}</template>
                </span>
                <div class="flex items-center gap-1.5">
                  <UButton
                    v-if="mem.status === 'candidate'"
                    size="xs"
                    color="success"
                    variant="soft"
                    label="Confirm"
                    @click="updateMemoryStatus(mem.id, 'confirmed')"
                  />
                  <UButton
                    size="xs"
                    color="error"
                    variant="ghost"
                    label="Forget"
                    @click="forgetMemory(mem.id)"
                  />
                </div>
              </div>
            </li>
          </ul>
        </div>
      </UCard>
    </section>

    <!-- 4. Storage & Retention -->
    <section v-else-if="activeTab === 'storage'" class="grid gap-6 lg:grid-cols-2">
      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-base font-semibold text-highlighted">Data Store Mode</h2>
        </template>

        <div class="space-y-3 text-xs">
          <div class="rounded-lg border border-muted bg-default p-3 space-y-1">
            <p class="font-medium text-highlighted">
              Active mode: {{ storageMode?.mode === 'local' ? 'Local Private Data Store' : 'Hosted MariaDB Store' }}
            </p>
            <p class="text-muted">
              Status: {{ storageMode?.online ? 'Online' : 'Offline (unsaved browser-session-only fallback for local mode)' }}
            </p>
            <p v-if="storageMode?.connector_name" class="text-muted">
              Data connector: {{ storageMode.connector_name }}
            </p>
          </div>

          <UButton
            color="neutral"
            variant="outline"
            size="sm"
            icon="i-lucide-download"
            label="Export project data (JSON)"
            :to="api.resolveUrl('/v1/storage/export')"
            target="_blank"
            external
          />
        </div>
      </UCard>

      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-base font-semibold text-highlighted">Retention &amp; Bulk Deletion</h2>
        </template>

        <form class="space-y-4" @submit.prevent="saveRetention">
          <div class="grid gap-3 sm:grid-cols-2">
            <UFormField label="Chat retention (days)">
              <UInput v-model.number="retention.chat_retention_days" type="number" min="1" max="3650" class="w-full" />
            </UFormField>
            <UFormField label="Memory retention (days)">
              <UInput v-model.number="retention.memory_retention_days" type="number" min="1" max="3650" class="w-full" />
            </UFormField>
          </div>

          <UButton type="submit" color="primary" size="sm" :loading="savingRetention" label="Save retention policy" />
        </form>

        <div class="mt-5 pt-4 border-t border-muted space-y-3">
          <p class="text-xs font-semibold text-highlighted">Bulk Purge Old Records</p>
          <div class="grid gap-2 sm:grid-cols-3">
            <select
              v-model="purgeScope"
              aria-label="Bulk purge scope"
              class="rounded-md border border-default bg-default px-2 py-1.5 text-xs text-default"
            >
              <option value="chats">Chats only</option>
              <option value="memories">Memories only</option>
              <option value="all">Chats &amp; memories</option>
            </select>
            <UInput
              v-model.number="purgeOlderThanDays"
              type="number"
              min="0"
              size="sm"
              aria-label="Older than days"
            />
            <UButton
              color="error"
              variant="soft"
              size="sm"
              :loading="purging"
              label="Purge now"
              @click="runBulkPurge"
            />
          </div>
        </div>
      </UCard>
    </section>

    <!-- 5. Sharing & Apps (Context prepared for Tasks 13 & 14) -->
    <section v-else class="grid gap-6 lg:grid-cols-2">
      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-base font-semibold text-highlighted">Owner Shares &amp; Incoming Shared Connectors</h2>
        </template>
        <p class="text-xs text-muted">
          Manage connectors you share with teammates and view incoming shared connections assigned to your account. Full sharing grant workflows arrive in Task 13.
        </p>
      </UCard>

      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-base font-semibold text-highlighted">Connected Apps &amp; OAuth Consent</h2>
        </template>
        <p class="text-xs text-muted">
          Review external applications authorized to call your models or MCP tools with scoped tokens. Delegated app consent flows arrive in Task 14.
        </p>
      </UCard>
    </section>
  </div>
</template>
