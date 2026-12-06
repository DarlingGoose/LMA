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
const { workspaces, refreshAll: refreshWorkspaces } = useWorkspaceContext()

interface FileLocationShare {
  id: string
  owner_user_id: string
  connector_id: string
  path_prefix: string
  target_kind: 'user' | 'workspace'
  target_id: string
  target_label: string
  can_read: boolean
  can_write: boolean
  created_at: string
}

const shareModalOpen = ref(false)
const outgoingFileShares = ref<FileLocationShare[]>([])
const incomingFileShares = ref<FileLocationShare[]>([])
const sharePathPrefix = ref('')
const shareTargetKind = ref<'workspace' | 'user'>('workspace')
const shareTargetWorkspaceId = ref('')
const shareTargetUsername = ref('')
const shareCanRead = ref(true)
const shareCanWrite = ref(false)
const savingFileShare = ref(false)

const sharedWorkspaces = computed(() =>
  workspaces.value.filter(w => w.kind === 'shared'),
)

async function loadFileShares() {
  try {
    const res = await api.request<{ outgoing?: FileLocationShare[]; incoming?: FileLocationShare[] }>('/v1/files/shares')
    outgoingFileShares.value = res.outgoing ?? []
    incomingFileShares.value = res.incoming ?? []
  } catch {
    outgoingFileShares.value = []
    incomingFileShares.value = []
  }
}

function openShareLocationModal(overridePath?: string) {
  sharePathPrefix.value = overridePath !== undefined ? overridePath : (currentPath.value || '.')
  if (!shareTargetWorkspaceId.value && sharedWorkspaces.value.length > 0) {
    shareTargetWorkspaceId.value = sharedWorkspaces.value[0]?.id ?? ''
  }
  shareModalOpen.value = true
  void loadFileShares()
}

async function createFileLocationShare() {
  if (!selectedConnectorId.value) return
  savingFileShare.value = true
  try {
    await api.request('/v1/files/shares', {
      method: 'POST',
      body: {
        connector_id: selectedConnectorId.value,
        path_prefix: sharePathPrefix.value.trim() || '.',
        target_kind: shareTargetKind.value,
        target_workspace_id: shareTargetKind.value === 'workspace' ? shareTargetWorkspaceId.value : undefined,
        target_username: shareTargetKind.value === 'user' ? shareTargetUsername.value.trim() : undefined,
        can_read: shareCanRead.value,
        can_write: shareCanWrite.value,
      },
    })
    toast.add({ title: 'File location shared', color: 'success' })
    shareTargetUsername.value = ''
    await loadFileShares()
  } catch (e) {
    toast.add({ title: 'Could not share location', description: String(e), color: 'error' })
  } finally {
    savingFileShare.value = false
  }
}

async function revokeFileLocationShare(id: string) {
  try {
    await api.request(`/v1/files/shares/${encodeURIComponent(id)}`, { method: 'DELETE' })
    toast.add({ title: 'File share revoked', color: 'success' })
    await loadFileShares()
  } catch (e) {
    toast.add({ title: 'Revoke failed', description: String(e), color: 'error' })
  }
}

async function openIncomingFileShare(sh: FileLocationShare) {
  selectedConnectorId.value = sh.connector_id
  await browse(sh.path_prefix === '.' ? '' : sh.path_prefix)
}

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

// Default save location preferences (applies to Chat tools, sandbox exports, and Live Canvas)
const defaultSaveConnectorId = ref('')
const defaultSaveDir = ref('')
const savingFilePrefs = ref(false)

async function loadFilePreferences() {
  try {
    const prefs = await api.request<{ default_connector_id?: string; default_save_dir?: string }>('/v1/files/preferences')
    defaultSaveConnectorId.value = prefs.default_connector_id || ''
    defaultSaveDir.value = prefs.default_save_dir || ''
  } catch {
    // Ignore if preferences endpoint unavailable
  }
}

async function saveFilePreferences(overrideConnectorId?: string, overrideDir?: string) {
  savingFilePrefs.value = true
  const connId = overrideConnectorId !== undefined ? overrideConnectorId : defaultSaveConnectorId.value
  const dir = overrideDir !== undefined ? overrideDir : defaultSaveDir.value
  try {
    const saved = await api.request<{ default_connector_id?: string; default_save_dir?: string }>('/v1/files/preferences', {
      method: 'PUT',
      body: {
        default_connector_id: connId,
        default_save_dir: dir.trim().replace(/^\/+|\/+$/g, ''),
      },
    })
    defaultSaveConnectorId.value = saved.default_connector_id || ''
    defaultSaveDir.value = saved.default_save_dir || ''
    toast.add({
      title: 'Default save location updated',
      description: defaultSaveDir.value ? `Saves will default to /${defaultSaveDir.value}` : 'Saves will default to sandbox root.',
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: 'Could not save default location', description: String(e), color: 'error' })
  } finally {
    savingFilePrefs.value = false
  }
}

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
  await Promise.allSettled([refreshConnectors(), refreshWorkspaces(), loadFilePreferences(), loadFileShares()])
  const preferred = fileConnectors.value.find(c => c.id === defaultSaveConnectorId.value)
  const first = preferred ?? fileConnectors.value[0]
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
          icon="i-lucide-share-2"
          :label="outgoingFileShares.length > 0 ? `Share (${outgoingFileShares.length})` : 'Share location'"
          :disabled="!selectedConnectorId"
          @click="openShareLocationModal()"
        />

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

    <!-- Incoming shared file locations from other users / shared workspaces -->
    <div
      v-if="incomingFileShares.length > 0"
      class="lma-panel px-3.5 py-2.5 flex flex-wrap items-center gap-2 text-xs"
    >
      <span class="font-medium text-highlighted flex items-center gap-1.5 shrink-0">
        <UIcon name="i-lucide-folder-heart" class="size-3.5 text-primary" />
        Shared with you:
      </span>
      <UButton
        v-for="sh in incomingFileShares"
        :key="sh.id"
        size="xs"
        :color="selectedConnectorId === sh.connector_id && currentPath === (sh.path_prefix === '.' ? '' : sh.path_prefix) ? 'primary' : 'neutral'"
        :variant="selectedConnectorId === sh.connector_id && currentPath === (sh.path_prefix === '.' ? '' : sh.path_prefix) ? 'soft' : 'outline'"
        icon="i-lucide-folder"
        :label="`${sh.path_prefix} (${sh.can_write ? 'read/write' : 'read'} · ${sh.target_label})`"
        @click="openIncomingFileShare(sh)"
      />
    </div>

    <!-- Default Save Location bar (applies across Chat tools, sandbox outputs, and Live Canvas) -->
    <div
      v-if="fileConnectors.length > 0"
      class="rounded-xl border border-muted bg-elevated/60 px-3 py-2 flex flex-wrap items-center justify-between gap-2 text-xs"
    >
      <div class="flex flex-wrap items-center gap-2">
        <UIcon name="i-lucide-folder-check" class="size-4 text-primary shrink-0" />
        <span class="font-medium text-highlighted">Default save location:</span>
        <select
          v-model="defaultSaveConnectorId"
          aria-label="Default file save device"
          class="rounded-md border border-default bg-default px-2 py-1 text-xs text-default"
        >
          <option value="">First writable device (auto)</option>
          <option v-for="c in fileConnectors" :key="c.id" :value="c.id">
            {{ c.device_name || c.id.slice(0, 8) }}
          </option>
        </select>
        <UInput
          v-model="defaultSaveDir"
          size="xs"
          placeholder="Default folder (e.g. outputs or downloads)"
          class="w-56"
          aria-label="Default save folder"
        />
        <UButton
          size="xs"
          color="primary"
          variant="soft"
          icon="i-lucide-save"
          :loading="savingFilePrefs"
          label="Save default"
          @click="saveFilePreferences()"
        />
      </div>
      <UButton
        v-if="selectedConnectorId && (selectedConnectorId !== defaultSaveConnectorId || (currentPath || '') !== defaultSaveDir)"
        size="xs"
        color="neutral"
        variant="ghost"
        icon="i-lucide-star"
        label="Use current folder"
        @click="saveFilePreferences(selectedConnectorId, currentPath)"
      />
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
    <!-- Share File / Folder Location Modal -->
    <UModal v-model:open="shareModalOpen" title="Share File Storage Location" :ui="{ content: 'max-w-xl' }">
      <template #body>
        <div class="space-y-4 text-xs">
          <p class="text-muted">
            Grant a specific user or shared workspace scoped access to a folder or file (e.g. <code class="font-mono">family</code>, <code class="font-mono">docs/recipes</code>, or <code class="font-mono">notes/list.md</code>). Recipients can only access paths inside the granted prefix.
          </p>

          <form class="space-y-3 rounded-lg border border-muted bg-muted/25 p-3" @submit.prevent="createFileLocationShare">
            <UFormField label="Folder or file path prefix" hint="Use '.' for the entire connector, or a relative path like 'family/recipes'">
              <UInput v-model="sharePathPrefix" size="sm" placeholder="family/recipes" class="w-full font-mono" required />
            </UFormField>

            <div class="grid gap-3 sm:grid-cols-2">
              <UFormField label="Share with">
                <select
                  v-model="shareTargetKind"
                  aria-label="Share target type"
                  class="w-full rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
                >
                  <option value="workspace">Shared Workspace</option>
                  <option value="user">Specific User (@username)</option>
                </select>
              </UFormField>

              <UFormField v-if="shareTargetKind === 'workspace'" label="Workspace">
                <select
                  v-model="shareTargetWorkspaceId"
                  aria-label="Target workspace"
                  class="w-full rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
                >
                  <option value="" disabled>Select shared workspace…</option>
                  <option v-for="ws in sharedWorkspaces" :key="ws.id" :value="ws.id">
                    {{ ws.name }}
                  </option>
                </select>
              </UFormField>

              <UFormField v-else label="Username">
                <UInput v-model="shareTargetUsername" size="sm" placeholder="@username" class="w-full" />
              </UFormField>
            </div>

            <div class="flex flex-wrap items-center justify-between gap-2 pt-1">
              <div class="flex items-center gap-4">
                <label class="flex items-center gap-1.5 cursor-pointer text-default">
                  <input v-model="shareCanRead" type="checkbox" class="rounded border-default" :disabled="shareCanWrite">
                  <span>Read access</span>
                </label>
                <label class="flex items-center gap-1.5 cursor-pointer text-default">
                  <input v-model="shareCanWrite" type="checkbox" class="rounded border-default" @change="shareCanWrite && (shareCanRead = true)">
                  <span>Write access</span>
                </label>
              </div>
              <UButton
                type="submit"
                size="xs"
                color="primary"
                icon="i-lucide-share-2"
                :loading="savingFileShare"
                :disabled="(shareTargetKind === 'workspace' && !shareTargetWorkspaceId) || (shareTargetKind === 'user' && !shareTargetUsername.trim())"
                label="Grant access"
              />
            </div>
          </form>

          <div class="space-y-2">
            <h3 class="font-semibold text-highlighted">Active Shared Locations ({{ outgoingFileShares.length }})</h3>
            <p v-if="outgoingFileShares.length === 0" class="text-muted">
              No folders or files are shared yet.
            </p>
            <ul v-else class="space-y-1.5 max-h-56 overflow-y-auto pr-1">
              <li
                v-for="sh in outgoingFileShares"
                :key="sh.id"
                class="flex items-center justify-between gap-2 rounded-lg border border-muted bg-default px-2.5 py-2"
              >
                <div class="min-w-0 space-y-0.5">
                  <p class="font-mono font-medium text-highlighted truncate">{{ sh.path_prefix }}</p>
                  <p class="text-[11px] text-muted">
                    {{ sh.target_kind === 'workspace' ? 'Workspace' : 'User' }}: <strong class="text-default">{{ sh.target_label }}</strong>
                    · {{ sh.can_write ? 'Read & Write' : 'Read only' }}
                  </p>
                </div>
                <UButton
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-trash-2"
                  label="Revoke"
                  @click="revokeFileLocationShare(sh.id)"
                />
              </li>
            </ul>
          </div>
        </div>
      </template>
    </UModal>
  </div>
</template>
