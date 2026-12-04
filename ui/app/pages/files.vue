<script setup lang="ts">
import type { ConnectorFileEntry } from '~/types/api'

const api = useApi()
const toast = useToast()
const { connectors, refresh: refreshConnectors } = useConnectors()

const selectedConnectorId = ref('')
const currentPath = ref('/')
const entries = ref<ConnectorFileEntry[]>([])
const loading = ref(false)
const errorNotice = ref('')

const fileConnectors = computed(() =>
  connectors.value.filter(c => c.capabilities?.files?.enabled || c.connected),
)

const breadcrumbs = computed(() => {
  const parts = currentPath.value.split('/').filter(Boolean)
  const items = [{ label: 'Root', path: '/' }]
  let acc = ''
  for (const part of parts) {
    acc += `/${part}`
    items.push({ label: part, path: acc })
  }
  return items
})

async function browse(path = currentPath.value) {
  if (!selectedConnectorId.value) return
  loading.value = true
  errorNotice.value = ''
  currentPath.value = path
  try {
    const res = await api.request<{ entries?: ConnectorFileEntry[] } | ConnectorFileEntry[]>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/files`,
      { query: { path } },
    )
    entries.value = Array.isArray(res) ? res : (res.entries ?? [])
  } catch (e) {
    entries.value = []
    errorNotice.value = e instanceof Error
      ? e.message
      : 'File browsing is unavailable on this connector. Ensure the CLI file connector is enabled and online.'
  } finally {
    loading.value = false
  }
}

function attachToChat(entry: ConnectorFileEntry) {
  const pendingAttach = useState('lma-pending-file-attach', () => null as ConnectorFileEntry | null)
  pendingAttach.value = entry
  toast.add({
    title: `Prepared ${entry.name} for chat`,
    description: 'Opening chat with this file ready to attach.',
    color: 'success',
  })
  navigateTo('/')
}

onMounted(async () => {
  await refreshConnectors()
  const first = fileConnectors.value[0]
  if (first) {
    selectedConnectorId.value = first.id
    await browse('/')
  }
})
</script>

<template>
  <div class="max-w-5xl w-full mx-auto p-4 sm:p-6 space-y-5">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-highlighted">Connected Files</h1>
        <p class="text-sm text-muted">
          Browse folders explicitly shared by your CLI connector and attach permitted files to chat.
        </p>
      </div>

      <div class="flex items-center gap-2">
        <select
          v-model="selectedConnectorId"
          aria-label="Select file connector"
          class="rounded-md border border-default bg-elevated px-2.5 py-1.5 text-xs text-default"
          @change="browse('/')"
        >
          <option value="" disabled>Select connector…</option>
          <option v-for="c in fileConnectors" :key="c.id" :value="c.id">
            {{ c.device_name || c.id }} ({{ c.connected ? 'Online' : 'Offline' }})
          </option>
        </select>
        <UButton
          icon="i-lucide-refresh-cw"
          color="neutral"
          variant="outline"
          size="sm"
          label="Refresh"
          :loading="loading"
          @click="browse(currentPath)"
        />
      </div>
    </div>

    <UCard class="lma-panel">
      <template #header>
        <nav class="flex flex-wrap items-center gap-1 text-xs" aria-label="Folder breadcrumb">
          <template v-for="(crumb, idx) in breadcrumbs" :key="crumb.path">
            <span v-if="idx > 0" class="text-muted">/</span>
            <button
              type="button"
              class="rounded px-1.5 py-0.5 hover:bg-muted text-default font-medium focus-visible:outline-2 focus-visible:outline-primary"
              @click="browse(crumb.path)"
            >
              {{ crumb.label }}
            </button>
          </template>
        </nav>
      </template>

      <UAlert
        v-if="errorNotice"
        color="warning"
        variant="soft"
        icon="i-lucide-folder-lock"
        title="Connector folder unavailable"
        :description="errorNotice"
      />

      <div v-else-if="loading" class="py-8 text-center text-xs text-muted">
        Loading folder contents…
      </div>

      <div v-else-if="entries.length === 0" class="py-8 text-center text-sm text-muted">
        No exposed files in this folder. Expose a sandboxed directory via your CLI connector to browse and attach files.
      </div>

      <ul v-else class="divide-y divide-muted">
        <li
          v-for="entry in entries"
          :key="entry.path"
          class="py-2.5 flex items-center justify-between gap-3 text-xs"
        >
          <button
            v-if="entry.is_dir"
            type="button"
            class="flex items-center gap-2 text-left font-medium text-highlighted hover:text-primary"
            @click="browse(entry.path)"
          >
            <UIcon name="i-lucide-folder" class="size-4 text-primary" />
            <span>{{ entry.name }}</span>
          </button>

          <div v-else class="flex items-center gap-2 min-w-0">
            <UIcon name="i-lucide-file" class="size-4 text-muted shrink-0" />
            <div class="min-w-0">
              <p class="font-medium text-highlighted truncate">{{ entry.name }}</p>
              <p class="text-muted">{{ entry.content_type || 'file' }} · {{ entry.size_bytes }} B</p>
            </div>
          </div>

          <UButton
            v-if="!entry.is_dir"
            size="xs"
            color="primary"
            variant="soft"
            icon="i-lucide-paperclip"
            label="Attach to chat"
            @click="attachToChat(entry)"
          />
        </li>
      </ul>
    </UCard>
  </div>
</template>
