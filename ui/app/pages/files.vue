<script setup lang="ts">
import type { ConnectorFileEntry } from '~/types/api'

interface QuotaInfo {
  friendly_root_name: string
  used_bytes: number
  max_total_bytes: number
  remaining_bytes: number
  file_count: number
  max_file_count: number
  max_file_bytes: number
}

interface FileAuditEntry {
  timestamp: string
  actor_user_id: string
  operation: string
  relative_path?: string
  bytes?: number
  outcome: string
  error?: string
}

const api = useApi()
const toast = useToast()
const { connectors, refresh: refreshConnectors } = useConnectors()

const selectedConnectorId = ref('')
const currentPath = ref('')
const searchQuery = ref('')
const sortBy = ref<'name' | 'size' | 'modified'>('name')
const entries = ref<ConnectorFileEntry[]>([])
const quota = ref<QuotaInfo | null>(null)
const auditEntries = ref<FileAuditEntry[]>([])
const loading = ref(false)
const refreshing = ref(false)
const uploading = ref(false)
const errorNotice = ref('')
const showAudit = ref(false)

// Explorer sidebar folder tree state
const sidebarOpen = ref(true)
const treeExpanded = ref<Record<string, boolean>>({})
const treeChildren = ref<Record<string, Array<{ name: string; path: string }>>>({})
const treeLoading = ref<Record<string, boolean>>({})
let browseSeq = 0

function treeKey(connectorId: string, path: string): string {
  return `${connectorId}::${path}`
}

async function loadTreeChildren(connectorId: string, path: string, force = false) {
  if (!connectorId) return
  const key = treeKey(connectorId, path)
  if (!force && Object.prototype.hasOwnProperty.call(treeChildren.value, key)) {
    return
  }
  if (treeLoading.value[key]) return
  treeLoading.value = { ...treeLoading.value, [key]: true }
  try {
    const res = await api.request<{ entries?: ConnectorFileEntry[] }>(
      `/v1/connectors/${encodeURIComponent(connectorId)}/files`,
      {
        query: {
          path: path || undefined,
          sort: 'name',
          limit: 200,
          offset: 0,
        },
      },
    )
    const dirs = (res.entries ?? [])
      .filter(e => e.is_dir)
      .map(e => ({ name: e.name, path: e.path }))
    treeChildren.value = { ...treeChildren.value, [key]: dirs }
  } catch {
    if (!Object.prototype.hasOwnProperty.call(treeChildren.value, key)) {
      treeChildren.value = { ...treeChildren.value, [key]: [] }
    }
  } finally {
    const next = { ...treeLoading.value }
    delete next[key]
    treeLoading.value = next
  }
}

async function toggleTreeNode(connectorId: string, path: string) {
  const key = treeKey(connectorId, path)
  const nextExpanded = !treeExpanded.value[key]
  treeExpanded.value = { ...treeExpanded.value, [key]: nextExpanded }
  if (nextExpanded) {
    await loadTreeChildren(connectorId, path)
  }
}

async function selectTreeNode(connectorId: string, path: string) {
  const switchedConnector = selectedConnectorId.value !== connectorId
  selectedConnectorId.value = connectorId
  const key = treeKey(connectorId, path)
  if (!treeExpanded.value[key]) {
    treeExpanded.value = { ...treeExpanded.value, [key]: true }
  }
  await browse(path, true, { silent: false })
  if (switchedConnector || !Object.prototype.hasOwnProperty.call(treeChildren.value, key)) {
    void loadTreeChildren(connectorId, path)
  }
}

function expandAncestors(connectorId: string, path: string) {
  if (!connectorId) return
  const updates: Record<string, boolean> = { [treeKey(connectorId, '')]: true }
  const parts = path.split('/').filter(Boolean)
  let acc = ''
  for (const part of parts) {
    acc = acc ? `${acc}/${part}` : part
    updates[treeKey(connectorId, acc)] = true
  }
  treeExpanded.value = { ...treeExpanded.value, ...updates }
}

async function refreshTree() {
  const expandedKeys = Object.keys(treeExpanded.value).filter(k => treeExpanded.value[k])
  await Promise.all(
    expandedKeys.map((k) => {
      const idx = k.indexOf('::')
      if (idx === -1) return Promise.resolve()
      return loadTreeChildren(k.slice(0, idx), k.slice(idx + 2), true)
    }),
  )
}

function toggleSidebar() {
  sidebarOpen.value = !sidebarOpen.value
  if (import.meta.client) {
    try {
      localStorage.setItem('lma-files-sidebar-open', sidebarOpen.value ? '1' : '0')
    } catch {
      // Ignore storage failures.
    }
  }
}

const parentPath = computed<string | null>(() => {
  const parts = currentPath.value.split('/').filter(Boolean)
  if (parts.length === 0) return null
  parts.pop()
  return parts.join('/')
})

// Preview modal
const previewOpen = ref(false)
const previewTitle = ref('')
const previewText = ref('')
const previewImageUrl = ref('')
const previewTruncated = ref(false)

const fileConnectors = computed(() =>
  connectors.value.filter(c => c.capabilities?.files?.enabled || c.connected),
)

const selectedFileConnector = computed(() =>
  connectors.value.find(c => c.id === selectedConnectorId.value) ?? null,
)

const breadcrumbs = computed(() => {
  const parts = currentPath.value.split('/').filter(Boolean)
  const items = [{ label: quota.value?.friendly_root_name || 'Root', path: '' }]
  let acc = ''
  for (const part of parts) {
    acc = acc ? `${acc}/${part}` : part
    items.push({ label: part, path: acc })
  }
  return items
})

function formatBytes(n: number): string {
  if (!n || n < 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}

async function loadQuota(silent = false) {
  if (!selectedConnectorId.value) return
  try {
    quota.value = await api.request<QuotaInfo>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/files/quota`,
    )
  } catch {
    if (!silent) {
      quota.value = null
    }
  }
}

async function loadAudit() {
  if (!selectedConnectorId.value) return
  try {
    const res = await api.request<{ entries?: FileAuditEntry[] }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/files/audit`,
      { query: { limit: 50 } },
    )
    auditEntries.value = res.entries ?? []
  } catch {
    auditEntries.value = []
  }
}

const pageSize = ref(24)
const currentPage = ref(1)
const totalEntries = ref(0)

const totalPages = computed(() => Math.max(1, Math.ceil(totalEntries.value / pageSize.value)))
const pageStart = computed(() => (totalEntries.value === 0 ? 0 : (currentPage.value - 1) * pageSize.value + 1))
const pageEnd = computed(() => Math.min(totalEntries.value, (currentPage.value - 1) * pageSize.value + entries.value.length))

async function browse(path = currentPath.value, resetPage = false, opts?: { silent?: boolean }) {
  if (!selectedConnectorId.value) return
  const silent = Boolean(opts?.silent)
  if (resetPage || path !== currentPath.value) {
    currentPage.value = 1
  }
  const seq = ++browseSeq
  const connectorId = selectedConnectorId.value
  if (silent) {
    refreshing.value = true
  } else {
    loading.value = true
    errorNotice.value = ''
  }
  currentPath.value = path
  if (!silent) {
    expandAncestors(connectorId, path)
  }
  try {
    const offset = (currentPage.value - 1) * pageSize.value
    const res = await api.request<{ entries?: ConnectorFileEntry[]; total?: number }>(
      `/v1/connectors/${encodeURIComponent(connectorId)}/files`,
      {
        query: {
          path: path || undefined,
          search: searchQuery.value.trim() || undefined,
          sort: sortBy.value,
          limit: pageSize.value,
          offset,
        },
      },
    )
    if (seq !== browseSeq) return
    const nextEntries = (res.entries ?? []).map(e => ({
      ...e,
      connector_id: connectorId,
    }))
    entries.value = nextEntries
    totalEntries.value = typeof res.total === 'number' ? res.total : nextEntries.length
    errorNotice.value = ''

    // Keep the Explorer sidebar folder cache in sync when browsing page 1 without search
    if (!searchQuery.value.trim() && currentPage.value === 1 && totalEntries.value <= pageSize.value) {
      const dirs = nextEntries
        .filter(e => e.is_dir)
        .map(e => ({ name: e.name, path: e.path }))
      treeChildren.value = { ...treeChildren.value, [treeKey(connectorId, path)]: dirs }
    }

    if (currentPage.value > 1 && entries.value.length === 0 && totalEntries.value > 0) {
      currentPage.value = Math.max(1, Math.ceil(totalEntries.value / pageSize.value))
      await browse(path, false, { silent })
      return
    }
    await loadQuota(silent)
  } catch (e) {
    if (seq !== browseSeq) return
    if (!silent) {
      entries.value = []
      totalEntries.value = 0
      errorNotice.value = e instanceof Error
        ? e.message
        : 'File connector is offline or unavailable. Run `lma connect` on your machine.'
    }
  } finally {
    if (seq === browseSeq) {
      loading.value = false
      refreshing.value = false
    }
  }
}

function goToPage(nextPage: number) {
  const clamped = Math.min(Math.max(1, nextPage), totalPages.value)
  if (clamped === currentPage.value) return
  currentPage.value = clamped
  browse(currentPath.value, false)
}

async function handleFileUpload(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file || !selectedConnectorId.value) return
  uploading.value = true
  const targetPath = currentPath.value ? `${currentPath.value}/${file.name}` : file.name
  try {
    const url = api.resolveUrl(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/files/upload?path=${encodeURIComponent(targetPath)}`,
    )
    const resp = await fetch(url, {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': file.type || 'application/octet-stream' },
      body: file,
    })
    if (!resp.ok) {
      const msg = await resp.text()
      throw new Error(msg || `Upload failed (${resp.status})`)
    }
    toast.add({ title: `Uploaded ${file.name}`, color: 'success' })
    await browse(currentPath.value)
  } catch (e) {
    toast.add({
      title: 'Upload failed',
      description: e instanceof Error ? e.message : String(e),
      color: 'error',
    })
  } finally {
    uploading.value = false
    input.value = ''
  }
}

const viewMode = ref<'list' | 'grid'>('list')

function setViewMode(mode: 'list' | 'grid') {
  viewMode.value = mode
  if (import.meta.client) {
    try {
      localStorage.setItem('lma-files-view-mode', mode)
    } catch {
      // Ignore storage failures.
    }
  }
}

function isImageEntry(entry: ConnectorFileEntry): boolean {
  if ((entry.content_type || '').startsWith('image/')) return true
  return /\.(png|jpe?g|webp|gif|svg)$/i.test(entry.name || '')
}

function fileDownloadUrl(entry: ConnectorFileEntry, preview = false): string {
  const base = `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/files/download?path=${encodeURIComponent(entry.path)}`
  return api.resolveUrl(preview ? `${base}&preview=1` : base)
}

const previewAsSlides = ref(false)
const previewCanPresent = computed(() => {
  if (!previewTitle.value.toLowerCase().endsWith('.md') || !previewText.value) return false
  return /\b(?:marp|presentation):\s*true/i.test(previewText.value) || /\n---\n/.test(previewText.value)
})

const previewArtifactLang = computed<'html' | 'svg' | null>(() => {
  const lower = previewTitle.value.toLowerCase()
  if (lower.endsWith('.html') || lower.endsWith('.htm')) return 'html'
  if (lower.endsWith('.svg')) return 'svg'
  return null
})

async function openPreview(entry: ConnectorFileEntry) {
  previewTitle.value = entry.name
  previewText.value = ''
  previewImageUrl.value = ''
  previewTruncated.value = false
  previewAsSlides.value = false
  previewOpen.value = true

  // Raster images load full binary; SVGs/HTMLs load as text and render in the sandboxed HtmlArtifactPreview.
  const isSvgFile = entry.name.toLowerCase().endsWith('.svg') || entry.content_type === 'image/svg+xml'
  if (isImageEntry(entry) && !isSvgFile) {
    previewImageUrl.value = fileDownloadUrl(entry, false)
    return
  }
  const url = fileDownloadUrl(entry, true)
  try {
    const resp = await fetch(url, { credentials: 'include' })
    if (!resp.ok) {
      throw new Error(await resp.text())
    }
    previewTruncated.value = resp.headers.get('X-LMA-Preview-Truncated') === 'true'
    previewText.value = await resp.text()
    if (entry.name.toLowerCase().endsWith('.md') && /\b(?:marp|presentation):\s*true/i.test(previewText.value)) {
      previewAsSlides.value = true
    }
  } catch (e) {
    previewText.value = `Preview unavailable: ${e instanceof Error ? e.message : String(e)}`
  }
}

async function deleteFile(entry: ConnectorFileEntry) {
  try {
    await api.request(`/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/files`, {
      method: 'DELETE',
      query: { path: entry.path },
    })
    toast.add({ title: `Deleted ${entry.name}`, color: 'success' })
    await browse(currentPath.value)
  } catch (e) {
    toast.add({ title: 'Delete failed', description: String(e), color: 'error' })
  }
}

function downloadUrl(entry: ConnectorFileEntry): string {
  return api.resolveUrl(
    `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/files/download?path=${encodeURIComponent(entry.path)}`,
  )
}

function attachToChat(entry: ConnectorFileEntry) {
  const pendingAttach = useState<ConnectorFileEntry | null>('lma-pending-file-attach', () => null)
  pendingAttach.value = { ...entry, connector_id: selectedConnectorId.value }
  toast.add({
    title: `Prepared ${entry.name} for chat`,
    description: 'Opening chat with this file ready to attach.',
    color: 'success',
  })
  navigateTo('/')
}

let pollTimer: ReturnType<typeof setInterval> | null = null

function refreshCurrentDirIfVisible() {
  if (
    import.meta.client
    && document.visibilityState === 'visible'
    && selectedConnectorId.value
    && !loading.value
    && !refreshing.value
  ) {
    browse(currentPath.value, false, { silent: true })
  }
}

watch(
  () => fileConnectors.value.map(c => `${c.id}:${c.connected}`).join('|'),
  () => {
    if (!selectedConnectorId.value && fileConnectors.value[0]) {
      selectedConnectorId.value = fileConnectors.value[0].id
      expandAncestors(fileConnectors.value[0].id, '')
      browse('')
      void loadTreeChildren(fileConnectors.value[0].id, '')
    }
  },
)

onMounted(async () => {
  if (import.meta.client) {
    try {
      const saved = localStorage.getItem('lma-files-view-mode')
      if (saved === 'grid' || saved === 'list') {
        viewMode.value = saved
      }
      const savedSidebar = localStorage.getItem('lma-files-sidebar-open')
      if (savedSidebar === '0') {
        sidebarOpen.value = false
      } else if (window.innerWidth < 1024 && savedSidebar === null) {
        sidebarOpen.value = false
      }
    } catch {
      // Ignore storage failures.
    }
  }
  await refreshConnectors()
  const first = fileConnectors.value[0]
  if (first) {
    selectedConnectorId.value = first.id
    expandAncestors(first.id, '')
    await browse('')
    void loadTreeChildren(first.id, '')
  }
  if (import.meta.client) {
    window.addEventListener('focus', refreshCurrentDirIfVisible)
    document.addEventListener('visibilitychange', refreshCurrentDirIfVisible)
    pollTimer = setInterval(refreshCurrentDirIfVisible, 15000)
  }
})

onBeforeUnmount(() => {
  if (import.meta.client) {
    window.removeEventListener('focus', refreshCurrentDirIfVisible)
    document.removeEventListener('visibilitychange', refreshCurrentDirIfVisible)
  }
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
})
</script>

<template>
  <div class="w-full max-w-7xl mx-auto p-4 sm:p-6 space-y-5">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex items-start gap-2.5">
        <UButton
          color="neutral"
          variant="outline"
          size="sm"
          :icon="sidebarOpen ? 'i-lucide-panel-left-close' : 'i-lucide-panel-left-open'"
          :aria-label="sidebarOpen ? 'Hide folder sidebar' : 'Show folder sidebar'"
          class="mt-0.5 shrink-0"
          @click="toggleSidebar"
        />
        <div>
          <h1 class="text-xl font-semibold text-highlighted">Sandboxed Files</h1>
          <p class="text-sm text-muted">
            Browse, upload, preview, and attach files from your CLI-approved local directories. Host absolute paths are never exposed.
          </p>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <select
          v-if="!sidebarOpen"
          v-model="selectedConnectorId"
          aria-label="Select file connector"
          class="rounded-md border border-default bg-elevated px-2.5 py-1.5 text-xs text-default"
          @change="selectTreeNode(selectedConnectorId, '')"
        >
          <option value="" disabled>Select connector…</option>
          <option v-for="c in fileConnectors" :key="c.id" :value="c.id">
            {{ c.device_name || c.id }} ({{ c.connected ? 'Online' : 'Offline' }})
          </option>
        </select>

        <label class="inline-flex">
          <input
            type="file"
            class="sr-only"
            :disabled="!selectedConnectorId || uploading"
            @change="handleFileUpload"
          >
          <UButton
            as="span"
            color="primary"
            size="sm"
            icon="i-lucide-upload"
            :loading="uploading"
            label="Upload file"
            class="cursor-pointer"
          />
        </label>

        <UButton
          color="neutral"
          variant="outline"
          size="sm"
          icon="i-lucide-scroll-text"
          label="Audit log"
          @click="showAudit = !showAudit; if (showAudit) loadAudit()"
        />
      </div>
    </div>

    <div class="flex flex-col lg:flex-row items-start gap-4">
      <!-- Finder-style Explorer Sidebar -->
      <aside
        v-if="sidebarOpen"
        class="w-full lg:w-64 shrink-0 rounded-xl border border-default bg-elevated/70 overflow-hidden"
        aria-label="Folder explorer"
      >
        <div class="flex items-center justify-between gap-2 px-3 py-2 border-b border-muted">
          <span class="text-[11px] font-semibold uppercase tracking-wider text-muted">
            Explorer
          </span>
          <UButton
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-refresh-cw"
            aria-label="Refresh folder tree"
            @click="refreshTree"
          />
        </div>

        <div class="p-1.5 max-h-[60vh] lg:max-h-[calc(100vh-14rem)] overflow-y-auto space-y-0.5">
          <div v-if="fileConnectors.length === 0" class="px-2 py-4 text-xs text-muted text-center">
            No file connectors online. Run <code class="font-mono">lma connect</code>.
          </div>
          <FileTreeNode
            v-for="c in fileConnectors"
            :key="c.id"
            :connector-id="c.id"
            path=""
            :label="c.device_name || c.id"
            :depth="0"
            :is-root="true"
            :online="c.connected"
            :active-connector-id="selectedConnectorId"
            :active-path="currentPath"
            :expanded-map="treeExpanded"
            :children-map="treeChildren"
            :loading-map="treeLoading"
            @select="selectTreeNode"
            @toggle="toggleTreeNode"
          />
        </div>
      </aside>

      <!-- Main Files Workspace -->
      <div class="min-w-0 flex-1 w-full space-y-4">
        <!-- Quota summary -->
        <div v-if="quota" class="rounded-lg border border-muted bg-elevated px-4 py-2.5 flex flex-wrap items-center justify-between gap-2 text-xs">
          <div class="flex flex-wrap items-center gap-2">
            <span class="font-medium text-highlighted">
              Root: {{ quota.friendly_root_name }}
            </span>
            <UBadge
              v-if="selectedFileConnector?.capabilities?.files?.allow_execute"
              color="success"
              variant="subtle"
              size="xs"
            >
              Go &amp; Python sandbox ready
            </UBadge>
            <UBadge
              v-else
              color="neutral"
              variant="subtle"
              size="xs"
              title="Enable with: lma files setup"
            >
              Code sandbox: off
            </UBadge>
          </div>
          <span class="text-muted">
            Used {{ formatBytes(quota.used_bytes) }} / {{ formatBytes(quota.max_total_bytes) }}
            ({{ formatBytes(quota.remaining_bytes) }} remaining · {{ quota.file_count }}/{{ quota.max_file_count }} files)
          </span>
        </div>

        <UCard class="lma-panel">
          <template #header>
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex items-center gap-1 min-w-0">
                <UButton
                  v-if="parentPath !== null"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-arrow-up"
                  aria-label="Parent folder"
                  @click="browse(parentPath)"
                />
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
              </div>

          <form class="flex items-center gap-1.5" @submit.prevent="browse(currentPath, true)">
            <UInput
              v-model="searchQuery"
              size="xs"
              icon="i-lucide-search"
              placeholder="Search filename…"
              aria-label="Search files by name"
            />
            <select
              v-model="sortBy"
              aria-label="Sort files"
              class="rounded-md border border-default bg-default px-2 py-1 text-xs text-default"
              @change="browse(currentPath, true)"
            >
              <option value="name">Name</option>
              <option value="size">Size</option>
              <option value="modified">Modified</option>
            </select>
            <UButton type="submit" size="xs" color="neutral" variant="outline" label="Go" />
            <div class="inline-flex items-center rounded-md border border-default p-0.5 bg-default" role="group" aria-label="View mode">
              <UButton
                type="button"
                size="xs"
                :color="viewMode === 'list' ? 'primary' : 'neutral'"
                :variant="viewMode === 'list' ? 'soft' : 'ghost'"
                icon="i-lucide-list"
                aria-label="List view"
                @click="setViewMode('list')"
              />
              <UButton
                type="button"
                size="xs"
                :color="viewMode === 'grid' ? 'primary' : 'neutral'"
                :variant="viewMode === 'grid' ? 'soft' : 'ghost'"
                icon="i-lucide-layout-grid"
                aria-label="Grid view"
                @click="setViewMode('grid')"
              />
            </div>
          </form>
        </div>
      </template>

      <UAlert
        v-if="errorNotice"
        color="warning"
        variant="soft"
        icon="i-lucide-folder-lock"
        title="File connector unavailable"
        :description="errorNotice"
      />

      <div v-else-if="loading" class="py-8 text-center text-xs text-muted">
        Loading sandboxed directory…
      </div>

      <div v-else-if="entries.length === 0" class="py-8 text-center text-sm text-muted">
        No permitted files in this folder. Upload a file or run <code class="font-mono">lma connect</code>.
      </div>

      <!-- Grid view -->
      <div
        v-else-if="viewMode === 'grid'"
        class="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-3"
      >
        <div
          v-for="entry in entries"
          :key="entry.path"
          class="rounded-xl border border-muted bg-default overflow-hidden flex flex-col justify-between text-xs hover:border-accented transition-colors"
        >
          <button
            type="button"
            class="aspect-[4/3] w-full bg-muted/40 flex items-center justify-center overflow-hidden focus-visible:outline-2 focus-visible:outline-primary"
            @click="entry.is_dir ? browse(entry.path) : openPreview(entry)"
          >
            <img
              v-if="!entry.is_dir && isImageEntry(entry)"
              :src="fileDownloadUrl(entry, false)"
              :alt="entry.name"
              loading="lazy"
              class="w-full h-full object-cover"
            >
            <UIcon
              v-else-if="entry.is_dir"
              name="i-lucide-folder"
              class="size-10 text-primary"
            />
            <UIcon
              v-else
              name="i-lucide-file-text"
              class="size-9 text-muted"
            />
          </button>

          <div class="p-2.5 space-y-2">
            <div class="min-w-0">
              <p class="font-medium text-highlighted truncate" :title="entry.name">
                {{ entry.name }}
              </p>
              <p class="text-[11px] text-muted truncate">
                {{ entry.is_dir ? 'Folder' : formatBytes(entry.size_bytes) }}
              </p>
            </div>

            <div v-if="!entry.is_dir" class="flex items-center justify-between gap-1">
              <UButton
                size="xs"
                color="primary"
                variant="soft"
                label="Attach"
                @click="attachToChat(entry)"
              />
              <div class="flex items-center gap-0.5">
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-eye"
                  aria-label="Preview file"
                  @click="openPreview(entry)"
                />
                <UButton
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-trash-2"
                  aria-label="Delete file"
                  @click="deleteFile(entry)"
                />
              </div>
            </div>
          </div>
        </div>
      </div>

      <!-- List view -->
      <ul v-else class="divide-y divide-muted">
        <li
          v-for="entry in entries"
          :key="entry.path"
          class="py-2.5 flex flex-wrap items-center justify-between gap-3 text-xs"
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
              <p class="text-muted">
                {{ entry.content_type || 'file' }} · {{ formatBytes(entry.size_bytes) }}
              </p>
            </div>
          </div>

          <div v-if="!entry.is_dir" class="flex items-center gap-1.5">
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              label="Preview"
              @click="openPreview(entry)"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-lucide-download"
              :to="downloadUrl(entry)"
              target="_blank"
              external
              aria-label="Download file"
            />
            <UButton
              size="xs"
              color="primary"
              variant="soft"
              icon="i-lucide-paperclip"
              label="Attach"
              @click="attachToChat(entry)"
            />
            <UButton
              size="xs"
              color="error"
              variant="ghost"
              icon="i-lucide-trash-2"
              aria-label="Delete file"
              @click="deleteFile(entry)"
            />
          </div>
        </li>
      </ul>

      <template v-if="totalEntries > pageSize" #footer>
        <div class="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
          <span>
            Showing <strong class="text-highlighted">{{ pageStart }}–{{ pageEnd }}</strong> of <strong class="text-highlighted">{{ totalEntries }}</strong>
          </span>
          <div class="flex items-center gap-1.5">
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-chevron-left"
              label="Prev"
              :disabled="currentPage <= 1 || loading"
              @click="goToPage(currentPage - 1)"
            />
            <span class="px-2 text-default font-medium">
              Page {{ currentPage }} / {{ totalPages }}
            </span>
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              trailing-icon="i-lucide-chevron-right"
              label="Next"
              :disabled="currentPage >= totalPages || loading"
              @click="goToPage(currentPage + 1)"
            />
          </div>
        </div>
      </template>
    </UCard>

    <!-- Local CLI Audit Log Panel -->
    <UCard v-if="showAudit" class="lma-panel">
      <template #header>
        <div class="flex items-center justify-between">
          <h2 class="text-sm font-semibold text-highlighted">Local CLI File Audit Log</h2>
          <UButton size="xs" color="neutral" variant="ghost" icon="i-lucide-refresh-cw" @click="loadAudit" />
        </div>
      </template>

      <div v-if="auditEntries.length === 0" class="text-xs text-muted py-3">
        No audit entries recorded yet.
      </div>
      <ul v-else class="space-y-1.5 max-h-64 overflow-y-auto text-xs">
        <li
          v-for="(ev, idx) in auditEntries"
          :key="idx"
          class="flex items-center justify-between gap-2 border-b border-muted pb-1.5 last:border-b-0"
        >
          <span class="truncate text-default">
            <strong>{{ ev.operation }}</strong> {{ ev.relative_path || '' }}
            <span class="text-muted ml-1">({{ ev.timestamp }})</span>
          </span>
          <UBadge :color="ev.outcome === 'allow' ? 'success' : 'error'" variant="soft" size="xs">
            {{ ev.outcome }}
          </UBadge>
        </li>
      </ul>
    </UCard>
      </div>
    </div>

    <!-- Bounded Preview Modal -->
    <UModal v-model:open="previewOpen" :title="previewTitle || 'File Preview'" :ui="{ content: previewAsSlides ? 'sm:max-w-4xl' : undefined }">
      <template #body>
        <div class="space-y-3 text-xs">
          <div v-if="previewCanPresent" class="flex justify-end">
            <UButton
              size="xs"
              :color="previewAsSlides ? 'primary' : 'neutral'"
              :variant="previewAsSlides ? 'soft' : 'outline'"
              :icon="previewAsSlides ? 'i-lucide-file-code' : 'i-lucide-presentation'"
              :label="previewAsSlides ? 'View raw Markdown' : 'Present as slides'"
              @click="previewAsSlides = !previewAsSlides"
            />
          </div>
          <img
            v-if="previewImageUrl"
            :src="previewImageUrl"
            :alt="previewTitle"
            class="max-h-96 mx-auto rounded border border-muted object-contain"
          >
          <SlideDeckViewer
            v-else-if="previewAsSlides"
            :source="previewText"
            :title="previewTitle"
          />
          <HtmlArtifactPreview
            v-else-if="previewArtifactLang && previewText"
            :code="previewText"
            :language="previewArtifactLang"
            :title="previewTitle"
          />
          <pre
            v-else
            class="max-h-96 overflow-auto rounded bg-muted p-3 font-mono text-xs text-default"
          >{{ previewText }}</pre>
          <p v-if="previewTruncated" class="text-muted">
            Preview truncated to bounded limit. Use Download for the full file.
          </p>
        </div>
      </template>
    </UModal>
  </div>
</template>
