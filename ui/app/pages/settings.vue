<script setup lang="ts">
import type { CredentialSetupField, MemoryRecord, OAuthCredentialSummary, PluginCredentialSummary, RegistrationInvite, ReliabilityDelivery, ReliabilityMode, ReliabilityVerifierStrategy, RetentionPolicy, UserInstructions } from '~/types/api'

const route = useRoute()
const router = useRouter()
const api = useApi()
const toast = useToast()
const { user, fetchUser } = useAuth()
const { themes, activeTheme, setTheme, resetToSystemDefault } = useTheme()
const {
  browserEnabled: browserNotifEnabled,
  notifyReplies: browserNotifReplies,
  permission: browserNotifPermission,
  init: initNotifications,
  setBrowserEnabled: setBrowserNotifEnabled,
  setNotifyReplies: setBrowserNotifReplies,
  sendTestNotification,
} = useNotifications()
const { manualTimezone, browserTimezone, effectiveTimezone, timezoneOptions, setTimezone } = useUserTimezone()
const { storageMode, activeProjectId, refreshStorageMode } = useWorkspaceContext()
const { prefs: uiPrefs, saving: savingStartPage, fetchPreferences: fetchUiPrefs, saveStartPage } = useUserPreferences()

async function handleStartPageChange(value: string) {
  if (value !== 'chat' && value !== 'overview' && value !== 'last_visited') return
  const res = await saveStartPage(value)
  if (res) {
    toast.add({ title: 'Start page updated', color: 'success' })
  } else {
    toast.add({ title: 'Could not save start page', color: 'error' })
  }
}

type SettingsTab = 'appearance' | 'instructions' | 'reliability' | 'memory' | 'stats' | 'storage' | 'sharing' | 'integrations' | 'invites'
const activeTab = ref<SettingsTab>('appearance')

const tabItems = computed<Array<{ id: SettingsTab; label: string; icon: string }>>(() => {
  const base: Array<{ id: SettingsTab; label: string; icon: string }> = [
    { id: 'appearance', label: 'Appearance & Themes', icon: 'i-lucide-palette' },
    { id: 'instructions', label: 'Custom Instructions', icon: 'i-lucide-sliders-horizontal' },
    { id: 'reliability', label: 'Reliability', icon: 'i-lucide-shield-check' },
    { id: 'memory', label: 'Memory (Opt-in)', icon: 'i-lucide-brain' },
    { id: 'stats', label: 'Stats (Opt-in)', icon: 'i-lucide-bar-chart-3' },
    { id: 'storage', label: 'Storage & Retention', icon: 'i-lucide-database' },
    { id: 'sharing', label: 'Sharing & Apps', icon: 'i-lucide-share-2' },
    { id: 'integrations', label: 'Integrations & OAuth', icon: 'i-lucide-key-round' },
  ]
  if (user.value?.is_admin) {
    base.push({ id: 'invites', label: 'Admin & Invites', icon: 'i-lucide-ticket' })
  }
  return base
})

const { prefs: relPrefs, supported: relSupported, fetchPreferences: fetchRelPrefs, savePreference: saveRelPref } = useReliabilityPreferences()
const relScopeKind = ref<'user' | 'project'>('user')
const relMode = ref<ReliabilityMode>('off')
const relRetrieval = ref<'disabled' | 'selective' | 'required'>('disabled')
const relDelivery = ref<ReliabilityDelivery | ''>('')
const relVerifierStrategy = ref<ReliabilityVerifierStrategy | ''>('auto')
const relVerifierModel = ref('')
const relVerifierContextTokens = ref<number | undefined>(undefined)
const relAllowRepair = ref(true)
const relAllowCrossDevice = ref(false)
const relMaxModelCalls = ref<number | undefined>(undefined)
const relMaxRepairs = ref<number | undefined>(undefined)
const relMaxTokens = ref<number | undefined>(undefined)
const relMaxRetrievalToolCalls = ref<number | undefined>(undefined)
const relSaving = ref(false)

function hydrateRelForm() {
  const src = relScopeKind.value === 'project' ? relPrefs.value?.project : relPrefs.value?.user
  relMode.value = src?.override?.mode ?? relPrefs.value?.effective.mode ?? 'off'
  relRetrieval.value = src?.override?.retrieval ?? relPrefs.value?.effective.retrieval ?? 'disabled'
  relDelivery.value = src?.delivery ?? ''
  relVerifierStrategy.value = src?.verifier_strategy ?? 'auto'
  relVerifierModel.value = src?.verifier_model ?? ''
  relVerifierContextTokens.value = src?.verifier_context_tokens || undefined
  relAllowRepair.value = src?.allow_repair ?? true
  relAllowCrossDevice.value = src?.override?.allow_cross_device_transfer ?? false
  relMaxModelCalls.value = src?.override?.budget?.max_model_calls
  relMaxRepairs.value = src?.override?.budget?.max_repairs
  relMaxTokens.value = src?.override?.budget?.max_tokens
  relMaxRetrievalToolCalls.value = src?.override?.budget?.max_retrieval_tool_calls
}

watch(relScopeKind, () => hydrateRelForm())

async function loadReliabilityPrefs() {
  await fetchRelPrefs(activeProjectId.value || undefined)
  hydrateRelForm()
}

async function saveReliabilitySettings() {
  relSaving.value = true
  try {
    const scopeId = relScopeKind.value === 'project'
      ? (activeProjectId.value || '')
      : (user.value?.id || '')
    const budget: Record<string, number> = {}
    if (typeof relMaxModelCalls.value === 'number' && !Number.isNaN(relMaxModelCalls.value)) budget.max_model_calls = relMaxModelCalls.value
    if (typeof relMaxRepairs.value === 'number' && !Number.isNaN(relMaxRepairs.value)) budget.max_repairs = relMaxRepairs.value
    if (typeof relMaxTokens.value === 'number' && !Number.isNaN(relMaxTokens.value)) budget.max_tokens = relMaxTokens.value
    if (typeof relMaxRetrievalToolCalls.value === 'number' && !Number.isNaN(relMaxRetrievalToolCalls.value)) budget.max_retrieval_tool_calls = relMaxRetrievalToolCalls.value

    await saveRelPref({
      scope_kind: relScopeKind.value,
      scope_id: scopeId,
      override: {
        mode: relMode.value,
        retrieval: relRetrieval.value,
        allow_cross_device_transfer: relAllowCrossDevice.value,
        ...(Object.keys(budget).length > 0 ? { budget } : {}),
      },
      verifier_strategy: relVerifierStrategy.value,
      verifier_model: relVerifierStrategy.value === 'exact' ? relVerifierModel.value.trim() : '',
      verifier_context_tokens: relVerifierContextTokens.value || 0,
      delivery: relDelivery.value,
      allow_repair: relAllowRepair.value,
    })
    hydrateRelForm()
    toast.add({ title: 'Reliability preferences saved', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Failed to save reliability settings', description: e instanceof Error ? e.message : String(e), color: 'error' })
  } finally {
    relSaving.value = false
  }
}

const uploadingAvatar = ref(false)

async function handleAvatarUpload(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  uploadingAvatar.value = true
  try {
    const form = new FormData()
    form.append('file', file)
    const resp = await fetch(api.resolveUrl('/v1/user/avatar'), {
      method: 'PUT',
      credentials: 'include',
      body: form,
    })
    if (!resp.ok) {
      throw new Error(await resp.text() || `Upload failed (${resp.status})`)
    }
    await fetchUser(true)
    toast.add({ title: 'Profile picture updated', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Avatar upload failed', description: e instanceof Error ? e.message : String(e), color: 'error' })
  } finally {
    uploadingAvatar.value = false
    input.value = ''
  }
}

async function removeAvatar() {
  try {
    await api.request('/v1/user/avatar', { method: 'DELETE' })
    await fetchUser(true)
    toast.add({ title: 'Profile picture removed', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Remove failed', description: String(e), color: 'error' })
  }
}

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
const memoryStatusFilter = ref<'all' | 'confirmed' | 'candidate'>('all')
const memoryCategoryFilter = ref('all')
const memoryCategories = ['general', 'preference', 'fact', 'project', 'workflow'] as const
const memoryPage = ref(1)
const memoryPageSize = ref(15)
const memoryPageSizeOptions = [10, 15, 25, 50] as const
const memoryTotal = ref(0)
const memoryServerPaginated = ref(false)
const memoryPendingCount = ref<number | null>(null)
const memoryListEl = ref<HTMLElement | null>(null)
const newMemoryContent = ref('')
const newMemoryCategory = ref('preference')
const addingMemory = ref(false)
const editingMemoryId = ref<string | null>(null)
const editingMemoryContent = ref('')
const editingMemoryCategory = ref('general')

const filteredMemories = computed(() => {
  if (memoryServerPaginated.value) return memories.value
  return memories.value.filter((m) => {
    if (memoryStatusFilter.value !== 'all' && m.status !== memoryStatusFilter.value) {
      return false
    }
    if (memoryCategoryFilter.value !== 'all' && (m.category || 'general') !== memoryCategoryFilter.value) {
      return false
    }
    return true
  })
})

const effectiveMemoryTotal = computed(() =>
  memoryServerPaginated.value ? memoryTotal.value : filteredMemories.value.length,
)

const memoryTotalPages = computed(() =>
  Math.max(1, Math.ceil(effectiveMemoryTotal.value / memoryPageSize.value)),
)

const displayedMemories = computed(() => {
  if (memoryServerPaginated.value) return memories.value
  const start = (memoryPage.value - 1) * memoryPageSize.value
  return filteredMemories.value.slice(start, start + memoryPageSize.value)
})

const memoryPageStart = computed(() =>
  effectiveMemoryTotal.value === 0 ? 0 : (memoryPage.value - 1) * memoryPageSize.value + 1,
)

const memoryPageEnd = computed(() =>
  Math.min(effectiveMemoryTotal.value, (memoryPage.value - 1) * memoryPageSize.value + displayedMemories.value.length),
)

function scrollMemoryListToTop() {
  memoryListEl.value?.scrollTo({ top: 0, behavior: 'smooth' })
}

async function goToMemoryPage(page: number) {
  const clamped = Math.min(Math.max(1, page), memoryTotalPages.value)
  if (clamped === memoryPage.value) return
  memoryPage.value = clamped
  if (memoryServerPaginated.value) {
    await loadMemories()
  }
  scrollMemoryListToTop()
}

function setMemoryStatusFilter(status: 'all' | 'confirmed' | 'candidate') {
  if (memoryStatusFilter.value === status) return
  memoryStatusFilter.value = status
  memoryPage.value = 1
  void loadMemories()
}

function setMemoryCategoryFilter(cat: string) {
  if (memoryCategoryFilter.value === cat) return
  memoryCategoryFilter.value = cat
  memoryPage.value = 1
  void loadMemories()
}

function handleMemorySearchSubmit() {
  memoryPage.value = 1
  void loadMemories()
}

function clearMemorySearch() {
  if (!memorySearch.value) return
  memorySearch.value = ''
  memoryPage.value = 1
  void loadMemories()
}

watch(memoryPageSize, () => {
  memoryPage.value = 1
  void loadMemories()
})

watch(activeProjectId, () => {
  memoryPage.value = 1
  void loadMemories()
})

async function createManualMemory() {
  if (!newMemoryContent.value.trim()) return
  addingMemory.value = true
  try {
    await api.request('/v1/chat/memories', {
      method: 'POST',
      body: {
        project_id: activeProjectId.value || undefined,
        status: 'confirmed',
        category: newMemoryCategory.value,
        content: newMemoryContent.value.trim(),
      },
    })
    newMemoryContent.value = ''
    toast.add({ title: 'Memory saved', color: 'success' })
    await loadMemories()
  } catch (e) {
    toast.add({ title: 'Could not save memory', description: String(e), color: 'error' })
  } finally {
    addingMemory.value = false
  }
}

function startEditMemory(mem: MemoryRecord) {
  editingMemoryId.value = mem.id
  editingMemoryContent.value = mem.content
  editingMemoryCategory.value = mem.category || 'general'
}

async function saveEditedMemory(id: string) {
  if (!editingMemoryContent.value.trim()) return
  try {
    await api.request(`/v1/chat/memories/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: {
        project_id: activeProjectId.value || undefined,
        content: editingMemoryContent.value.trim(),
        category: editingMemoryCategory.value,
      },
    })
    editingMemoryId.value = null
    toast.add({ title: 'Memory updated', color: 'success' })
    await loadMemories()
  } catch (e) {
    toast.add({ title: 'Update failed', description: String(e), color: 'error' })
  }
}

// Retention & storage state
const retention = ref<RetentionPolicy>({
  chat_retention_days: 90,
  memory_retention_days: 180,
  memory_opt_in: false,
  memory_auto_confirm: false,
  memory_extractor_model: '',
  stats_opt_in: false,
  stats_overview_widget: true,
})
const clearingUsageStats = ref(false)
const { clearStats: clearUsageStatsApi } = useUsageStats()

async function clearAllUsageStats() {
  if (!confirm('Clear all recorded usage stats across all projects? This cannot be undone.')) return
  clearingUsageStats.value = true
  try {
    await clearUsageStatsApi()
    toast.add({ title: 'Usage stats cleared', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Could not clear usage stats', description: extractApiError(e).message, color: 'error' })
  } finally {
    clearingUsageStats.value = false
  }
}
const pendingMemoryCount = computed(() =>
  memoryPendingCount.value !== null
    ? memoryPendingCount.value
    : memories.value.filter(m => m.status === 'candidate').length,
)
const extractorPrimaryMode = computed({
  get(): string {
    const raw = (retention.value.memory_extractor_model || '').trim()
    if (raw === 'loaded' || raw.startsWith('loaded:')) return 'loaded'
    return raw
  },
  set(next: string) {
    if (next === 'loaded') {
      const fb = extractorFallbackModel.value
      retention.value.memory_extractor_model = fb ? `loaded:${fb}` : 'loaded'
    } else {
      retention.value.memory_extractor_model = next
    }
  },
})

const extractorFallbackModel = computed({
  get(): string {
    const raw = (retention.value.memory_extractor_model || '').trim()
    if (raw.startsWith('loaded:')) {
      return raw.slice('loaded:'.length).trim()
    }
    return ''
  },
  set(next: string) {
    const clean = next.trim()
    retention.value.memory_extractor_model = clean ? `loaded:${clean}` : 'loaded'
  },
})

const extractorModelChoices = computed(() => {
  const seen = new Set<string>()
  for (const c of connectors.value) {
    for (const m of c.capabilities?.ollama?.models ?? []) {
      const name = typeof m === 'string' ? m : m?.name
      if (name) seen.add(name)
    }
  }
  return Array.from(seen).sort()
})
const savingRetention = ref(false)
const purgeScope = ref<'chats' | 'memories' | 'all'>('chats')
const purgeOlderThanDays = ref(30)
const purging = ref(false)
const loadingPurgePreview = ref(false)
const purgePreview = ref<{
  deleted_conversations: number
  deleted_memories: number
  chats_before?: string
  memories_before?: string
} | null>(null)
let purgePreviewTimer: ReturnType<typeof setTimeout> | null = null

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
        memory_auto_confirm: Boolean(retention.value.memory_auto_confirm),
        memory_extractor_model: retention.value.memory_extractor_model || '',
        memory_embedding_model: retention.value.memory_embedding_model || '',
        stats_opt_in: Boolean(retention.value.stats_opt_in),
        stats_overview_widget: retention.value.stats_overview_widget !== false,
      },
    })
    toast.add({ title: 'Preferences saved', color: 'success' })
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
    const queryText = memorySearch.value.trim()
    const endpoint = queryText ? '/v1/chat/memories/search' : '/v1/chat/memories'
    const offset = (memoryPage.value - 1) * memoryPageSize.value
    const res = await api.request<{
      memories?: MemoryRecord[]
      hits?: MemoryRecord[]
      total?: number
      pending_count?: number
    } | MemoryRecord[]>(endpoint, {
      query: {
        project_id: activeProjectId.value || undefined,
        q: queryText || undefined,
        status: memoryStatusFilter.value === 'all' ? undefined : memoryStatusFilter.value,
        category: memoryCategoryFilter.value === 'all' ? undefined : memoryCategoryFilter.value,
        limit: memoryPageSize.value,
        offset,
      },
    })
    if (Array.isArray(res)) {
      memories.value = res
      memoryServerPaginated.value = false
      memoryTotal.value = res.length
      memoryPendingCount.value = null
    } else {
      const list = res.memories ?? res.hits ?? []
      memories.value = list
      if (typeof res.total === 'number') {
        memoryServerPaginated.value = true
        memoryTotal.value = res.total
      } else {
        memoryServerPaginated.value = false
        memoryTotal.value = list.length
      }
      if (typeof res.pending_count === 'number') {
        memoryPendingCount.value = res.pending_count
      } else if (!queryText) {
        memoryPendingCount.value = null
      }
      // If deletions/filters pushed current page past the end, jump back to last valid page.
      const maxPage = Math.max(1, Math.ceil(memoryTotal.value / memoryPageSize.value))
      if (memoryPage.value > maxPage) {
        memoryPage.value = maxPage
        if (memoryServerPaginated.value) {
          await loadMemories()
          return
        }
      }
    }
  } catch {
    memories.value = []
    memoryTotal.value = 0
  } finally {
    memoryLoading.value = false
  }
}

async function updateMemoryStatus(id: string, status: 'confirmed' | 'rejected') {
  try {
    await api.request(`/v1/chat/memories/${encodeURIComponent(id)}`, {
      method: 'PUT',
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

async function loadPurgePreview() {
  loadingPurgePreview.value = true
  try {
    purgePreview.value = await api.request<{
      deleted_conversations: number
      deleted_memories: number
      chats_before?: string
      memories_before?: string
    }>('/v1/chat/retention/purge', {
      method: 'POST',
      body: {
        project_id: activeProjectId.value || undefined,
        scope: purgeScope.value,
        older_than_days: Math.max(0, Number(purgeOlderThanDays.value) || 0),
        dry_run: true,
      },
    })
  } catch {
    purgePreview.value = null
  } finally {
    loadingPurgePreview.value = false
  }
}

watch([purgeScope, purgeOlderThanDays, activeProjectId], () => {
  if (purgePreviewTimer) {
    clearTimeout(purgePreviewTimer)
  }
  purgePreviewTimer = setTimeout(() => {
    loadPurgePreview()
  }, 200)
})

const purgePreviewTotal = computed(() =>
  (purgePreview.value?.deleted_conversations || 0) + (purgePreview.value?.deleted_memories || 0),
)

const purgeCutoffLabel = computed(() => {
  const raw = purgePreview.value?.chats_before || purgePreview.value?.memories_before
  if (!raw) return ''
  return new Date(raw).toLocaleString()
})

async function runBulkPurge() {
  purging.value = true
  try {
    const rep = await api.request<{ deleted_conversations?: number; deleted_memories?: number }>('/v1/chat/retention/purge', {
      method: 'POST',
      body: {
        project_id: activeProjectId.value || undefined,
        scope: purgeScope.value,
        older_than_days: Math.max(0, Number(purgeOlderThanDays.value) || 0),
      },
    })
    const deletedChats = rep?.deleted_conversations ?? 0
    const deletedMems = rep?.deleted_memories ?? 0
    toast.add({
      title: 'Bulk deletion completed',
      description: `Deleted ${deletedChats} chat${deletedChats === 1 ? '' : 's'} and ${deletedMems} memor${deletedMems === 1 ? 'y' : 'ies'}.`,
      color: 'success',
    })
    await Promise.allSettled([loadMemories(), loadPurgePreview()])
  } catch (e) {
    toast.add({ title: 'Bulk deletion failed', description: String(e), color: 'error' })
  } finally {
    purging.value = false
  }
}

const deduplicatingMemories = ref(false)

async function deduplicateMemories() {
  deduplicatingMemories.value = true
  try {
    const res = await api.request<{ scanned?: number; kept?: number; removed?: number }>(
      '/v1/chat/memories/deduplicate',
      {
        method: 'POST',
        query: { project_id: activeProjectId.value || undefined },
      },
    )
    const removed = res?.removed ?? 0
    toast.add({
      title: removed > 0 ? `Removed ${removed} duplicate ${removed === 1 ? 'memory' : 'memories'}` : 'No duplicate memories found',
      description: removed > 0
        ? `Kept ${res?.kept ?? 0} unique memories out of ${res?.scanned ?? 0} scanned.`
        : `Scanned ${res?.scanned ?? 0} memories — all look distinct.`,
      color: removed > 0 ? 'success' : 'neutral',
    })
    if (removed > 0) {
      memoryPage.value = 1
      await loadMemories()
    }
  } catch (e) {
    toast.add({ title: 'Could not deduplicate memories', description: extractApiError(e).message, color: 'error' })
  } finally {
    deduplicatingMemories.value = false
  }
}

watch(
  () => route.query.tab,
  (tab) => {
    activeTab.value = typeof tab === 'string' && tabItems.value.some(t => t.id === tab)
      ? tab as SettingsTab
      : 'appearance'
  },
  { immediate: true },
)

function openSettingsTab(tab: SettingsTab) {
  return router.push({ path: '/settings', query: { ...route.query, tab } })
}

// Sharing state (Task 13)
interface ShareRecordUI {
  id: string
  owner_username?: string
  recipient_username?: string
  connector_id: string
  connector_name?: string
  status: string
  model_allowlist: string[]
  timezone: string
  daily_window_start?: string
  daily_window_end?: string
  daily_runtime_minutes?: number
  max_concurrency: number
  recipient_priority: number
  active_requests?: number
  daily_used_seconds?: number
}

const { connectors, refresh: refreshConnectors } = useConnectors()
const outgoingShares = ref<ShareRecordUI[]>([])
const incomingShares = ref<ShareRecordUI[]>([])
const shareConnectorId = ref('')
const shareRecipient = ref('')
const shareModels = ref<string[]>([])
const shareAvailableModels = ref<string[]>([])
const loadingShareModels = ref(false)
const shareTimezone = ref('UTC')
const shareDailyMinutes = ref(60)
const shareMaxConcurrency = ref(1)
const sharePriority = ref(50)
const shareAllowAppUse = ref(false)
const creatingShare = ref(false)
const refreshingShares = ref(false)

// Opt-in @username discoverability
const discoverable = ref(Boolean(user.value?.discoverable))
const savingDiscoverable = ref(false)

async function loadModelsForShareConnector(connectorId: string) {
  const owned = connectors.value.filter(c => !c.shared)
  const fallbackFromCaps = () => {
    const seen = new Set<string>()
    const list = connectorId ? owned.filter(c => c.id === connectorId) : owned
    for (const c of list) {
      for (const m of c.capabilities?.ollama?.models ?? []) {
        const name = typeof m === 'string' ? m : m?.name
        if (name) seen.add(name)
      }
    }
    return Array.from(seen).sort()
  }

  if (!connectorId) {
    shareAvailableModels.value = fallbackFromCaps()
    return
  }

  loadingShareModels.value = true
  try {
    const res = await api.request<{ models?: Array<{ name: string }> } | Array<{ name: string }>>(
      `/v1/connectors/${encodeURIComponent(connectorId)}/models`,
    )
    const raw = Array.isArray(res) ? res : (res.models ?? [])
    const names = raw.map(m => m.name).filter(Boolean)
    shareAvailableModels.value = names.length > 0 ? Array.from(new Set(names)).sort() : fallbackFromCaps()
  } catch {
    shareAvailableModels.value = fallbackFromCaps()
  } finally {
    loadingShareModels.value = false
  }
}

watch(shareConnectorId, (id) => {
  loadModelsForShareConnector(id)
})

watch(
  () => connectors.value,
  () => {
    loadModelsForShareConnector(shareConnectorId.value)
  },
  { immediate: true },
)

watch(
  () => user.value?.discoverable,
  (val) => {
    discoverable.value = Boolean(val)
  },
  { immediate: true },
)

async function toggleDiscoverable(next: boolean) {
  savingDiscoverable.value = true
  try {
    const res = await api.request<{ discoverable: boolean }>('/v1/user/privacy', {
      method: 'PUT',
      body: { discoverable: next },
    })
    discoverable.value = res.discoverable
    if (user.value) {
      user.value = { ...user.value, discoverable: res.discoverable }
    }
    toast.add({
      title: res.discoverable ? 'Profile is now discoverable by @username' : 'Profile hidden from @username search',
      color: 'success',
    })
  } catch (e) {
    discoverable.value = !next
    toast.add({ title: 'Failed to update privacy setting', description: String(e), color: 'error' })
  } finally {
    savingDiscoverable.value = false
  }
}

function formatUsedMinutes(seconds?: number): string {
  const s = Number(seconds || 0)
  if (s <= 0) return '0m'
  if (s < 60) return `${s}s`
  return `${(s / 60).toFixed(1)}m`
}

async function loadShares() {
  refreshingShares.value = true
  try {
    const res = await api.request<{ outgoing?: ShareRecordUI[]; incoming?: ShareRecordUI[] }>('/v1/shares')
    outgoingShares.value = res.outgoing ?? []
    incomingShares.value = res.incoming ?? []
  } catch {
    outgoingShares.value = []
    incomingShares.value = []
  } finally {
    refreshingShares.value = false
  }
}

async function createShare() {
  if (!shareConnectorId.value || !shareRecipient.value.trim()) return
  creatingShare.value = true
  try {
    await api.request('/v1/shares', {
      method: 'POST',
      body: {
        connector_id: shareConnectorId.value,
        recipient_username: shareRecipient.value.trim(),
        model_allowlist: shareModels.value,
        capabilities: {
          'model.use': { enabled: true, allow_app_use: shareAllowAppUse.value },
        },
        timezone: shareTimezone.value.trim() || 'UTC',
        daily_runtime_minutes: Number(shareDailyMinutes.value) || 0,
        max_concurrency: Number(shareMaxConcurrency.value) || 1,
        recipient_priority: Number(sharePriority.value) || 50,
      },
    })
    shareRecipient.value = ''
    shareModels.value = []
    toast.add({ title: 'Share invitation sent', color: 'success' })
    await loadShares()
  } catch (e) {
    toast.add({ title: 'Share failed', description: String(e), color: 'error' })
  } finally {
    creatingShare.value = false
  }
}

async function respondShare(id: string, decision: 'accept' | 'decline') {
  try {
    await api.request(`/v1/shares/${encodeURIComponent(id)}/respond`, {
      method: 'POST',
      body: { decision },
    })
    toast.add({ title: `Invitation ${decision}ed`, color: 'success' })
    await loadShares()
  } catch (e) {
    toast.add({ title: 'Action failed', description: String(e), color: 'error' })
  }
}

async function revokeShare(id: string) {
  try {
    await api.request(`/v1/shares/${encodeURIComponent(id)}`, { method: 'DELETE' })
    toast.add({ title: 'Share revoked', color: 'success' })
    await loadShares()
  } catch (e) {
    toast.add({ title: 'Revoke failed', description: String(e), color: 'error' })
  }
}

// External Apps state (Task 14)
interface ExternalAppGrantUI {
  id: string
  app_id: string
  app_name?: string
  app_publisher?: string
  connector_id: string
  scopes: string[]
  model_allowlist: string[]
  allow_instructions: boolean
  daily_runtime_minutes?: number
  status: string
  last_used_at?: string
}

const appGrants = ref<ExternalAppGrantUI[]>([])
const newAppName = ref('')
const newAppPublisher = ref('')
const newAppRedirect = ref('https://')
const registeringApp = ref(false)

async function loadApps() {
  try {
    const res = await api.request<{ grants?: ExternalAppGrantUI[] }>('/v1/apps')
    appGrants.value = res.grants ?? []
  } catch {
    appGrants.value = []
  }
}

async function registerApp() {
  if (!newAppName.value.trim() || !newAppPublisher.value.trim() || !newAppRedirect.value.trim()) return
  registeringApp.value = true
  try {
    await api.request('/v1/apps', {
      method: 'POST',
      body: {
        name: newAppName.value.trim(),
        publisher: newAppPublisher.value.trim(),
        client_type: 'public',
        redirect_uris: [newAppRedirect.value.trim()],
      },
    })
    newAppName.value = ''
    newAppPublisher.value = ''
    newAppRedirect.value = 'https://'
    toast.add({ title: 'External app registered', color: 'success' })
    await loadApps()
  } catch (e) {
    toast.add({ title: 'App registration failed', description: String(e), color: 'error' })
  } finally {
    registeringApp.value = false
  }
}

async function toggleAppInstructions(grant: ExternalAppGrantUI) {
  try {
    await api.request(`/v1/apps/grants/${encodeURIComponent(grant.id)}`, {
      method: 'PUT',
      body: { allow_instructions: !grant.allow_instructions },
    })
    await loadApps()
  } catch (e) {
    toast.add({ title: 'Update failed', description: String(e), color: 'error' })
  }
}

async function revokeAppGrant(id: string) {
  try {
    await api.request(`/v1/apps/grants/${encodeURIComponent(id)}`, { method: 'DELETE' })
    toast.add({ title: 'App access revoked', color: 'success' })
    await loadApps()
  } catch (e) {
    toast.add({ title: 'Revoke failed', description: String(e), color: 'error' })
  }
}

// Item Shares state (Task 22: selected chats & memories)
interface ItemShareUI {
  id: string
  owner_username?: string
  recipient_username?: string
  item_kind: string
  item_ids: string[]
  share_mode: string
  can_view_chat: boolean
  can_view_memory: boolean
  can_recall_memory: boolean
  status: string
  storage_mode?: string
  storage_online?: boolean
}

const outgoingItemShares = ref<ItemShareUI[]>([])
const incomingItemShares = ref<ItemShareUI[]>([])
const itemShareRecipient = ref('')
const itemShareKind = ref<'conversation' | 'memory'>('conversation')
const itemShareIDsText = ref('')
const itemShareRecall = ref(false)

async function loadItemShares() {
  try {
    const res = await api.request<{ outgoing?: ItemShareUI[]; incoming?: ItemShareUI[] }>('/v1/item-shares')
    outgoingItemShares.value = res.outgoing ?? []
    incomingItemShares.value = res.incoming ?? []
  } catch {
    outgoingItemShares.value = []
    incomingItemShares.value = []
  }
}

async function createItemShare() {
  const ids = itemShareIDsText.value.split(',').map(s => s.trim()).filter(Boolean)
  if (!itemShareRecipient.value.trim() || ids.length === 0) return
  try {
    await api.request('/v1/item-shares', {
      method: 'POST',
      body: {
        recipient_username: itemShareRecipient.value.trim(),
        project_id: activeProjectId.value || undefined,
        item_kind: itemShareKind.value,
        item_ids: ids,
        share_mode: 'live',
        can_view_chat: itemShareKind.value === 'conversation',
        can_view_memory: itemShareKind.value === 'memory',
        can_recall_memory: itemShareKind.value === 'memory' && itemShareRecall.value,
      },
    })
    itemShareRecipient.value = ''
    itemShareIDsText.value = ''
    toast.add({ title: 'Item share invitation sent', color: 'success' })
    await loadItemShares()
  } catch (e) {
    toast.add({ title: 'Item share failed', description: String(e), color: 'error' })
  }
}

async function respondItemShare(id: string, decision: 'accept' | 'decline') {
  try {
    await api.request(`/v1/item-shares/${encodeURIComponent(id)}/respond`, {
      method: 'POST',
      body: { decision },
    })
    toast.add({ title: `Item share ${decision}ed`, color: 'success' })
    await loadItemShares()
  } catch (e) {
    toast.add({ title: 'Action failed', description: String(e), color: 'error' })
  }
}

async function revokeItemShare(id: string) {
  try {
    await api.request(`/v1/item-shares/${encodeURIComponent(id)}`, { method: 'DELETE' })
    toast.add({ title: 'Item share revoked', color: 'success' })
    await loadItemShares()
  } catch (e) {
    toast.add({ title: 'Revoke failed', description: String(e), color: 'error' })
  }
}

// Admin registration invites state
const adminInvites = ref<RegistrationInvite[]>([])
const adminRegMode = ref('invite')
const loadingInvites = ref(false)
const creatingInvite = ref(false)
const inviteAllowedUsername = ref('')
const inviteNote = ref('')
const inviteMaxUses = ref(1)
const inviteExpiresHours = ref(168)
const latestCreatedInvite = ref<{ code: string; invite_url: string } | null>(null)

async function loadAdminInvites() {
  if (!user.value?.is_admin) return
  loadingInvites.value = true
  try {
    const res = await api.request<{ registration_mode?: string; invites?: RegistrationInvite[] }>('/v1/admin/invites')
    adminRegMode.value = res.registration_mode || 'invite'
    adminInvites.value = res.invites ?? []
  } catch {
    adminInvites.value = []
  } finally {
    loadingInvites.value = false
  }
}

async function createAdminInvite() {
  creatingInvite.value = true
  latestCreatedInvite.value = null
  try {
    const res = await api.request<{ invite: RegistrationInvite; code: string; invite_url: string }>('/v1/admin/invites', {
      method: 'POST',
      body: {
        allowed_username: inviteAllowedUsername.value.trim(),
        note: inviteNote.value.trim(),
        max_uses: inviteMaxUses.value,
        expires_in_hours: inviteExpiresHours.value,
      },
    })
    latestCreatedInvite.value = { code: res.code, invite_url: res.invite_url }
    inviteAllowedUsername.value = ''
    inviteNote.value = ''
    inviteMaxUses.value = 1
    toast.add({ title: 'Invite created', description: 'Copy the invite link now — the raw code is shown only once.', color: 'success' })
    await loadAdminInvites()
  } catch (e) {
    toast.add({ title: 'Failed to create invite', description: String(e), color: 'error' })
  } finally {
    creatingInvite.value = false
  }
}

async function revokeAdminInvite(id: string) {
  try {
    await api.request(`/v1/admin/invites/${encodeURIComponent(id)}`, { method: 'DELETE' })
    toast.add({ title: 'Invite revoked', color: 'success' })
    await loadAdminInvites()
  } catch (e) {
    toast.add({ title: 'Failed to revoke invite', description: String(e), color: 'error' })
  }
}

async function copyInviteText(value: string, label: string) {
  try {
    await navigator.clipboard.writeText(value)
    toast.add({ title: `${label} copied`, color: 'success' })
  } catch {
    toast.add({ title: 'Copy failed', color: 'error' })
  }
}

// Plugin & MCP OAuth2 integrations state
const oauthCredentials = ref<OAuthCredentialSummary[]>([])
const oauthStorageMode = ref<string>('hosted')
const oauthOffline = ref(false)
const oauthOfflineNotice = ref('')
const oauthLoading = ref(false)
const oauthStarting = ref(false)

const staticCredentials = ref<PluginCredentialSummary[]>([])
const staticCredentialFields = ref<CredentialSetupField[]>([])
const staticCredentialOffline = ref(false)
const staticCredentialSaving = ref(false)
const staticCredentialVersion = ref(0)
const staticCredentialForm = ref<Record<string, string>>({ kind: 'api_key' })

async function loadStaticCredentials() {
  try {
    const [schema, records] = await Promise.all([
      api.request<{ version: number; fields: CredentialSetupField[] }>('/v1/integrations/credentials/schema'),
      api.request<{ credentials: PluginCredentialSummary[]; connector_offline?: boolean }>('/v1/integrations/credentials'),
    ])
    staticCredentialFields.value = schema.version === 1 ? schema.fields : []
    staticCredentials.value = records.credentials || []
    staticCredentialOffline.value = Boolean(records.connector_offline)
  } catch (e) {
    staticCredentials.value = []
    toast.add({ title: 'Could not load plugin credentials', description: e instanceof Error ? e.message : String(e), color: 'error' })
  }
}

function editStaticCredential(c: PluginCredentialSummary) {
  staticCredentialVersion.value = c.version
  staticCredentialForm.value = {
    key: c.key, kind: c.kind, account_label: c.account_label || '', username: c.username || '', secret: '',
    allowed_origin: c.allowed_origin || '', project_id: c.project_id || '', connector_id: c.connector_id || '',
    trusted_connectors: (c.trusted_connectors || []).join(', '),
  }
}

async function saveStaticCredential() {
  const form = staticCredentialForm.value
  staticCredentialSaving.value = true
  try {
    await api.request('/v1/integrations/credentials', {
      method: 'PUT',
      body: {
        key: (form.key || '').trim(), kind: form.kind, account_label: (form.account_label || '').trim(),
        username: form.kind === 'basic' ? (form.username || '').trim() : '', secret: form.secret || '',
        allowed_origin: (form.allowed_origin || '').trim(), project_id: (form.project_id || '').trim(),
        connector_id: (form.connector_id || '').trim(),
        trusted_connectors: (form.trusted_connectors || '').split(',').map(v => v.trim()).filter(Boolean),
        expected_version: staticCredentialVersion.value,
      },
    })
    staticCredentialForm.value = { kind: 'api_key' }
    staticCredentialVersion.value = 0
    toast.add({ title: 'Credential saved', color: 'success' })
    await loadStaticCredentials()
  } catch (e) {
    toast.add({ title: 'Could not save credential', description: e instanceof Error ? e.message : String(e), color: 'error' })
  } finally {
    staticCredentialForm.value.secret = ''
    staticCredentialSaving.value = false
  }
}

async function deleteStaticCredential(c: PluginCredentialSummary) {
  const query = new URLSearchParams({ project_id: c.project_id || '', connector_id: c.connector_id || '' })
  try {
    await api.request(`/v1/integrations/credentials/${encodeURIComponent(c.key)}?${query}`, { method: 'DELETE' })
    toast.add({ title: 'Credential revoked', color: 'success' })
    await loadStaticCredentials()
  } catch (e) {
    toast.add({ title: 'Could not revoke credential', description: e instanceof Error ? e.message : String(e), color: 'error' })
  }
}

const newOAuthKey = ref('')
const newOAuthProvider = ref('')
const newOAuthAccountLabel = ref('')
const newOAuthResourceURL = ref('')
const newOAuthAuthURL = ref('')
const newOAuthTokenURL = ref('')
const newOAuthClientID = ref('')
const newOAuthScopes = ref('')
const trustConnectorInput = ref<Record<string, string>>({})

interface PublicOAuthProvider {
  id: string
  name: string
  configured: boolean
  enabled: boolean
  default_scopes?: string[]
}

interface AdminOAuthProvider {
  id: string
  name: string
  auth_url: string
  token_url: string
  client_id: string
  default_scopes?: string[]
  extra_auth_params?: Record<string, string>
  enabled: boolean
  has_client_secret: boolean
}

interface AdminOAuthTemplate {
  id: string
  name: string
  auth_url: string
  token_url: string
  default_scopes?: string[]
  extra_auth_params?: Record<string, string>
  docs_hint?: string
}

const publicOAuthProviders = ref<PublicOAuthProvider[]>([])
const oauthCallbackURL = ref('')
const adminOAuthProviders = ref<AdminOAuthProvider[]>([])
const adminOAuthTemplates = ref<AdminOAuthTemplate[]>([])
const adminOAuthSaving = ref(false)

const admProvID = ref('google')
const admProvName = ref('Google (Gmail / Calendar / Drive)')
const admProvAuthURL = ref('https://accounts.google.com/o/oauth2/v2/auth')
const admProvTokenURL = ref('https://oauth2.googleapis.com/token')
const admProvClientID = ref('')
const admProvClientSecret = ref('')
const admProvScopes = ref('https://www.googleapis.com/auth/gmail.readonly')
const admProvExtraParams = ref<Record<string, string>>({ access_type: 'offline', prompt: 'consent' })
const admProvHint = ref('')

function applyAdminOAuthTemplate(tpl: AdminOAuthTemplate) {
  admProvID.value = tpl.id
  admProvName.value = tpl.name
  admProvAuthURL.value = tpl.auth_url
  admProvTokenURL.value = tpl.token_url
  admProvScopes.value = (tpl.default_scopes ?? []).join(' ')
  admProvExtraParams.value = { ...(tpl.extra_auth_params ?? {}) }
  admProvHint.value = tpl.docs_hint || ''
  const existing = adminOAuthProviders.value.find(p => p.id === tpl.id)
  admProvClientID.value = existing?.client_id || ''
  admProvClientSecret.value = ''
}

function editExistingAdminOAuthProvider(p: AdminOAuthProvider) {
  admProvID.value = p.id
  admProvName.value = p.name
  admProvAuthURL.value = p.auth_url
  admProvTokenURL.value = p.token_url
  admProvClientID.value = p.client_id
  admProvClientSecret.value = ''
  admProvScopes.value = (p.default_scopes ?? []).join(' ')
  admProvExtraParams.value = { ...(p.extra_auth_params ?? {}) }
  admProvHint.value = adminOAuthTemplates.value.find(t => t.id === p.id)?.docs_hint || ''
}

async function loadPublicOAuthProviders() {
  try {
    const res = await api.request<{ providers?: PublicOAuthProvider[]; callback_url?: string }>('/v1/integrations/oauth/providers')
    publicOAuthProviders.value = res.providers ?? []
    if (res.callback_url) oauthCallbackURL.value = res.callback_url
  } catch {
    publicOAuthProviders.value = []
  }
}

async function loadAdminOAuthProviders() {
  if (!user.value?.is_admin) return
  try {
    const res = await api.request<{
      providers?: AdminOAuthProvider[]
      templates?: AdminOAuthTemplate[]
      callback_url?: string
    }>('/v1/admin/oauth-providers')
    adminOAuthProviders.value = res.providers ?? []
    adminOAuthTemplates.value = res.templates ?? []
    if (res.callback_url) oauthCallbackURL.value = res.callback_url
  } catch {
    adminOAuthProviders.value = []
  }
}

async function saveAdminOAuthProvider() {
  const id = admProvID.value.trim().toLowerCase()
  if (!id || !admProvClientID.value.trim()) {
    toast.add({ title: 'Provider ID and Client ID are required', color: 'warning' })
    return
  }
  adminOAuthSaving.value = true
  try {
    const scopes = admProvScopes.value.split(/[\s,]+/).map(s => s.trim()).filter(Boolean)
    await api.request(`/v1/admin/oauth-providers/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: {
        name: admProvName.value.trim() || id,
        auth_url: admProvAuthURL.value.trim(),
        token_url: admProvTokenURL.value.trim(),
        client_id: admProvClientID.value.trim(),
        client_secret: admProvClientSecret.value.trim() || undefined,
        default_scopes: scopes,
        extra_auth_params: admProvExtraParams.value,
        enabled: true,
      },
    })
    admProvClientSecret.value = ''
    toast.add({ title: `Saved ${id} OAuth provider`, description: 'Users can now sign in with this provider in Integrations & OAuth.', color: 'success' })
    await Promise.allSettled([loadAdminOAuthProviders(), loadPublicOAuthProviders()])
  } catch (e) {
    toast.add({ title: 'Save failed', description: e instanceof Error ? e.message : String(e), color: 'error' })
  } finally {
    adminOAuthSaving.value = false
  }
}

async function deleteAdminOAuthProvider(id: string) {
  try {
    await api.request(`/v1/admin/oauth-providers/${encodeURIComponent(id)}`, { method: 'DELETE' })
    toast.add({ title: `Removed ${id} OAuth provider`, color: 'success' })
    await Promise.allSettled([loadAdminOAuthProviders(), loadPublicOAuthProviders()])
  } catch (e) {
    toast.add({ title: 'Delete failed', description: e instanceof Error ? e.message : String(e), color: 'error' })
  }
}

async function quickConnectProvider(prov: PublicOAuthProvider) {
  try {
    const res = await api.request<{ authorize_url: string }>('/v1/integrations/oauth/start', {
      method: 'POST',
      body: {
        integration_key: prov.id,
        provider: prov.id,
      },
    })
    if (res.authorize_url) {
      window.location.href = res.authorize_url
    }
  } catch (e) {
    toast.add({ title: `Could not start ${prov.name} login`, description: e instanceof Error ? e.message : String(e), color: 'error' })
  }
}

async function loadOAuthIntegrations() {
  oauthLoading.value = true
  try {
    const res = await api.request<{
      credentials?: OAuthCredentialSummary[]
      storage_mode?: string
      connector_offline?: boolean
      offline_notice?: string
    }>('/v1/integrations/oauth')
    oauthCredentials.value = res.credentials ?? []
    oauthStorageMode.value = res.storage_mode || 'hosted'
    oauthOffline.value = Boolean(res.connector_offline)
    oauthOfflineNotice.value = res.offline_notice || ''
  } catch {
    oauthCredentials.value = []
  } finally {
    oauthLoading.value = false
  }
}

async function startOAuthIntegration() {
  if (!newOAuthKey.value.trim()) {
    toast.add({ title: 'Integration key required', description: 'Enter a provider or server ID (e.g. github, linear).', color: 'warning' })
    return
  }
  oauthStarting.value = true
  try {
    const scopes = newOAuthScopes.value
      .split(/[\s,]+/)
      .map(s => s.trim())
      .filter(Boolean)
    const res = await api.request<{ authorize_url: string }>('/v1/integrations/oauth/start', {
      method: 'POST',
      body: {
        integration_key: newOAuthKey.value.trim(),
        provider: newOAuthProvider.value.trim() || newOAuthKey.value.trim(),
        account_label: newOAuthAccountLabel.value.trim() || undefined,
        resource_url: newOAuthResourceURL.value.trim() || undefined,
        auth_url: newOAuthAuthURL.value.trim() || undefined,
        token_url: newOAuthTokenURL.value.trim() || undefined,
        client_id: newOAuthClientID.value.trim() || undefined,
        scopes: scopes.length > 0 ? scopes : undefined,
      },
    })
    if (res.authorize_url) {
      window.location.href = res.authorize_url
    }
  } catch (e) {
    toast.add({ title: 'OAuth start failed', description: e instanceof Error ? e.message : String(e), color: 'error' })
  } finally {
    oauthStarting.value = false
  }
}

async function setOAuthConnectorTrust(integrationKey: string, connectorId: string, trusted: boolean) {
  const cid = connectorId.trim()
  if (!cid) return
  try {
    await api.request(`/v1/integrations/oauth/${encodeURIComponent(integrationKey)}/trust`, {
      method: 'PUT',
      body: { connector_id: cid, trusted },
    })
    trustConnectorInput.value[integrationKey] = ''
    toast.add({
      title: trusted ? 'Shared connector trusted' : 'Shared connector trust revoked',
      description: `${integrationKey} ↔ ${cid}`,
      color: 'success',
    })
    await loadOAuthIntegrations()
  } catch (e) {
    toast.add({ title: 'Trust update failed', description: e instanceof Error ? e.message : String(e), color: 'error' })
  }
}

async function disconnectOAuthIntegration(integrationKey: string) {
  try {
    await api.request(`/v1/integrations/oauth/${encodeURIComponent(integrationKey)}`, { method: 'DELETE' })
    toast.add({ title: 'Disconnected OAuth integration', description: integrationKey, color: 'success' })
    await loadOAuthIntegrations()
  } catch (e) {
    toast.add({ title: 'Disconnect failed', description: e instanceof Error ? e.message : String(e), color: 'error' })
  }
}

onMounted(async () => {
  initNotifications()
  await Promise.allSettled([
    loadInstructions(),
    loadRetention(),
    loadMemories(),
    refreshStorageMode(),
    refreshConnectors(),
    loadShares(),
    loadApps(),
    loadItemShares(),
    loadOAuthIntegrations(),
    loadStaticCredentials(),
    loadPublicOAuthProviders(),
    loadAdminOAuthProviders(),
    loadAdminInvites(),
    loadPurgePreview(),
    loadReliabilityPrefs(),
    fetchUiPrefs(),
  ])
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

    <!-- Linkable settings sections -->
    <nav class="flex flex-wrap gap-1.5 border-b border-muted pb-3" aria-label="Settings sections">
      <UButton
        v-for="tab in tabItems"
        :key="tab.id"
        :to="{ path: '/settings', query: { ...route.query, tab: tab.id } }"
        :aria-current="activeTab === tab.id ? 'page' : undefined"
        :icon="tab.icon"
        size="sm"
        :color="activeTab === tab.id ? 'primary' : 'neutral'"
        :variant="activeTab === tab.id ? 'soft' : 'ghost'"
      >
        <span>{{ tab.label }}</span>
        <UBadge
          v-if="tab.id === 'memory' && pendingMemoryCount > 0"
          color="warning"
          variant="soft"
          size="xs"
        >
          {{ pendingMemoryCount }} to review
        </UBadge>
      </UButton>
    </nav>

    <!-- 1. Appearance & Themes -->
    <section v-if="activeTab === 'appearance'" class="space-y-4">
      <UCard class="lma-panel">
        <div class="flex flex-wrap items-center justify-between gap-4">
          <div class="flex items-center gap-3.5">
            <UserAvatar :username="user?.username" :avatar-url="user?.avatar_url" size="lg" />
            <div>
              <h2 class="text-sm font-semibold text-highlighted">Profile Picture</h2>
              <p class="text-xs text-muted">
                PNG, JPEG, or WebP up to 2 MiB. Shown in your account menu and shared project presence.
              </p>
            </div>
          </div>
          <div class="flex items-center gap-2">
            <label class="inline-flex">
              <input
                type="file"
                accept="image/png,image/jpeg,image/webp"
                class="sr-only"
                :disabled="uploadingAvatar"
                @change="handleAvatarUpload"
              >
              <UButton
                as="span"
                color="primary"
                size="xs"
                icon="i-lucide-upload"
                :loading="uploadingAvatar"
                label="Upload picture"
                class="cursor-pointer"
              />
            </label>
            <UButton
              v-if="user?.avatar_url"
              size="xs"
              color="error"
              variant="ghost"
              label="Remove"
              @click="removeAvatar"
            />
          </div>
        </div>
      </UCard>

      <UCard class="lma-panel">
        <div class="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h2 class="text-sm font-semibold text-highlighted">Start Page After Sign-in</h2>
            <p class="text-xs text-muted">
              Choose where ordinary sign-in takes you. Direct links and navigating to <code class="font-mono">/</code> directly always preserve their normal behavior.
            </p>
          </div>
          <div class="flex items-center gap-2">
            <select
              :value="uiPrefs.start_page"
              :disabled="savingStartPage"
              aria-label="Default start page after sign-in"
              class="rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
              @change="handleStartPageChange(($event.target as HTMLSelectElement).value)"
            >
              <option value="chat">Chat (default)</option>
              <option value="overview">Overview dashboard</option>
              <option value="last_visited">Last visited page (this browser)</option>
            </select>
          </div>
        </div>
      </UCard>

      <UCard class="lma-panel">
        <div class="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h2 class="text-sm font-semibold text-highlighted">Region &amp; Timezone</h2>
            <p class="text-xs text-muted">
              Used by chat tools like <code class="font-mono">current_time</code>. Defaults automatically to your browser timezone (<span class="font-mono text-default">{{ browserTimezone }}</span>).
            </p>
          </div>
          <div class="flex items-center gap-2">
            <select
              :value="manualTimezone"
              aria-label="Preferred timezone"
              class="rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
              @change="setTimezone(($event.target as HTMLSelectElement).value)"
            >
              <option value="">Auto (Browser: {{ browserTimezone }})</option>
              <option v-for="tz in timezoneOptions" :key="tz" :value="tz">
                {{ tz }}
              </option>
            </select>
            <UBadge color="neutral" variant="subtle" size="xs">
              Active: {{ effectiveTimezone }}
            </UBadge>
          </div>
        </div>
      </UCard>

      <div class="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 class="text-base font-semibold text-highlighted">Color Themes</h2>
          <p class="text-xs text-muted">
            All {{ themes.length }} semantic themes persist locally without hydration flash. Default: Sumi Ink (Light or Dark based on system preference).
          </p>
        </div>
        <div class="flex items-center gap-2">
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-monitor"
            label="Use system default"
            @click="resetToSystemDefault()"
          />
          <UBadge color="primary" variant="soft" size="sm">
            Active: {{ themes.find(t => t.id === activeTheme)?.name }}
          </UBadge>
        </div>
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

      <!-- Desktop / Browser Notifications -->
      <UCard class="lma-panel">
        <template #header>
          <div class="flex items-center justify-between gap-2">
            <div>
              <h2 class="text-base font-semibold text-highlighted">Browser &amp; Desktop Notifications</h2>
              <p class="text-xs text-muted">
                Opt-in OS alerts when a chat needs tool approval while you are in another tab or window.
              </p>
            </div>
            <UBadge
              :color="browserNotifEnabled ? 'success' : browserNotifPermission === 'denied' ? 'error' : 'neutral'"
              variant="soft"
              size="xs"
            >
              {{ browserNotifPermission === 'unsupported' ? 'Unsupported' : browserNotifPermission === 'denied' ? 'Blocked' : browserNotifEnabled ? 'Enabled' : 'Off' }}
            </UBadge>
          </div>
        </template>

        <div class="space-y-3 text-sm">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div>
              <p class="font-medium text-default">Tool approval alerts</p>
              <p class="text-xs text-muted">
                Notify when a background chat pauses and requests permission to run a tool.
              </p>
            </div>
            <div class="flex items-center gap-2">
              <UButton
                v-if="browserNotifEnabled"
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-bell-ring"
                label="Test notification"
                @click="sendTestNotification"
              />
              <UButton
                size="xs"
                :color="browserNotifEnabled ? 'neutral' : 'primary'"
                :variant="browserNotifEnabled ? 'outline' : 'solid'"
                :disabled="browserNotifPermission === 'unsupported' || browserNotifPermission === 'denied'"
                :label="browserNotifEnabled ? 'Disable' : 'Enable browser notifications'"
                @click="setBrowserNotifEnabled(!browserNotifEnabled)"
              />
            </div>
          </div>

          <label class="flex items-center justify-between gap-3 pt-2 border-t border-muted cursor-pointer">
            <div>
              <p class="font-medium text-default">Notify when background replies finish</p>
              <p class="text-xs text-muted">
                Also send a desktop notification when a long local-model generation completes while this tab is hidden.
              </p>
            </div>
            <input
              type="checkbox"
              class="rounded border-default"
              :checked="browserNotifReplies"
              :disabled="!browserNotifEnabled"
              @change="setBrowserNotifReplies(($event.target as HTMLInputElement).checked)"
            >
          </label>
        </div>
      </UCard>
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
          <!-- Memory extraction model & auto-confirm controls -->
          <div class="grid gap-3 sm:grid-cols-2 rounded-lg border border-muted bg-muted/30 p-3 text-xs">
            <div class="space-y-2.5">
              <UFormField
                label="Memory extraction model"
                hint="Optional small/fast local model for background memory extraction."
              >
                <select
                  v-model="extractorPrimaryMode"
                  aria-label="Memory extraction model"
                  class="w-full rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
                >
                  <option value="">Lightweight heuristic (no extra GPU call)</option>
                  <option value="loaded">Currently loaded model (if tool-capable)</option>
                  <option v-for="m in extractorModelChoices" :key="m" :value="m">
                    {{ m }}
                  </option>
                </select>
              </UFormField>

              <UFormField
                v-if="extractorPrimaryMode === 'loaded'"
                label="Fallback if loaded model isn't tool-capable"
                hint="Used when no currently loaded model advertises tool-calling support."
              >
                <select
                  v-model="extractorFallbackModel"
                  aria-label="Memory extraction fallback model"
                  class="w-full rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
                >
                  <option value="">Lightweight heuristic (no extra GPU call)</option>
                  <option v-for="m in extractorModelChoices" :key="m" :value="m">
                    {{ m }}
                  </option>
                </select>
              </UFormField>

              <UFormField
                label="Semantic embedding model"
                hint="Optional Ollama embed model (e.g. nomic-embed-text) for cosine similarity recall."
              >
                <select
                  v-model="retention.memory_embedding_model"
                  aria-label="Memory embedding model"
                  class="w-full rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
                >
                  <option value="">Keyword + recent recall (default)</option>
                  <option v-for="m in extractorModelChoices" :key="m" :value="m">
                    {{ m }}
                  </option>
                </select>
              </UFormField>
            </div>

            <div class="flex flex-col justify-between gap-2">
              <USwitch
                v-model="retention.memory_auto_confirm"
                label="Auto-confirm extracted memories"
                description="Skip manual candidate review and activate new memories immediately."
              />
              <div class="flex justify-end">
                <UButton size="xs" color="primary" variant="soft" :loading="savingRetention" label="Save memory settings" @click="saveRetention" />
              </div>
            </div>
          </div>

          <!-- Manual + Add memory form -->
          <form v-if="retention.memory_opt_in" class="flex flex-wrap gap-2 items-center" @submit.prevent="createManualMemory">
            <select
              v-model="newMemoryCategory"
              aria-label="New memory category"
              class="rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default capitalize"
            >
              <option v-for="cat in memoryCategories" :key="cat" :value="cat">{{ cat }}</option>
            </select>
            <UInput
              v-model="newMemoryContent"
              size="sm"
              placeholder="Add a memory manually (e.g. Prefer concise Go examples)…"
              class="flex-1 min-w-48"
              aria-label="New memory content"
            />
            <UButton type="submit" size="sm" color="primary" icon="i-lucide-plus" :loading="addingMemory" label="Add memory" />
          </form>

          <!-- Status & category filter chips -->
          <div v-if="retention.memory_opt_in" class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-1.5">
              <UButton
                v-for="cat in (['all', ...memoryCategories] as const)"
                :key="cat"
                size="xs"
                :color="memoryCategoryFilter === cat ? 'primary' : 'neutral'"
                :variant="memoryCategoryFilter === cat ? 'soft' : 'ghost'"
                :label="cat === 'all' ? 'All categories' : cat"
                class="capitalize"
                @click="setMemoryCategoryFilter(cat)"
              />
            </div>

            <div class="flex flex-wrap items-center gap-1">
              <UButton
                size="xs"
                :color="memoryStatusFilter === 'all' ? 'primary' : 'neutral'"
                :variant="memoryStatusFilter === 'all' ? 'soft' : 'ghost'"
                label="All status"
                @click="setMemoryStatusFilter('all')"
              />
              <UButton
                size="xs"
                :color="memoryStatusFilter === 'confirmed' ? 'primary' : 'neutral'"
                :variant="memoryStatusFilter === 'confirmed' ? 'soft' : 'ghost'"
                label="Confirmed"
                @click="setMemoryStatusFilter('confirmed')"
              />
              <UButton
                size="xs"
                :color="memoryStatusFilter === 'candidate' ? 'warning' : 'neutral'"
                :variant="memoryStatusFilter === 'candidate' ? 'soft' : 'ghost'"
                :label="pendingMemoryCount > 0 ? `Pending (${pendingMemoryCount})` : 'Pending'"
                @click="setMemoryStatusFilter('candidate')"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-sparkles"
                label="Clean up duplicates"
                :loading="deduplicatingMemories"
                @click="deduplicateMemories"
              />
            </div>
          </div>

          <form class="flex gap-2" @submit.prevent="handleMemorySearchSubmit">
            <UInput
              v-model="memorySearch"
              placeholder="Search memories…"
              icon="i-lucide-search"
              class="flex-1"
              aria-label="Search memories"
            />
            <UButton
              v-if="memorySearch.trim()"
              type="button"
              color="neutral"
              variant="ghost"
              icon="i-lucide-x"
              aria-label="Clear memory search"
              @click="clearMemorySearch"
            />
            <UButton type="submit" color="neutral" variant="outline" label="Search" :loading="memoryLoading" />
          </form>

          <div v-if="!retention.memory_opt_in" class="rounded-lg border border-muted bg-muted/40 p-4 text-xs text-muted">
            Memory is currently turned off. Toggle <strong>Enable memory</strong> and click <strong>Apply</strong> to allow memory candidates and recall.
          </div>

          <div v-else-if="displayedMemories.length === 0" class="py-6 text-center text-xs text-muted">
            No memories found for this project and filter.
          </div>

          <div v-else class="space-y-3">
            <div
              ref="memoryListEl"
              class="max-h-[30rem] overflow-y-auto rounded-lg border border-muted/70 bg-muted/15 p-2.5"
            >
              <ul class="space-y-2.5">
                <li
                  v-for="mem in displayedMemories"
                  :key="mem.id"
                  class="rounded-lg border border-muted bg-default p-3 text-xs space-y-2"
                >
                  <div v-if="editingMemoryId === mem.id" class="space-y-2">
                    <div class="flex gap-2">
                      <select
                        v-model="editingMemoryCategory"
                        aria-label="Edit memory category"
                        class="rounded-md border border-default bg-default px-2 py-1 text-xs text-default capitalize"
                      >
                        <option v-for="cat in memoryCategories" :key="cat" :value="cat">{{ cat }}</option>
                      </select>
                      <UInput v-model="editingMemoryContent" size="xs" class="flex-1" aria-label="Edit memory content" />
                    </div>
                    <div class="flex justify-end gap-1.5">
                      <UButton size="xs" color="neutral" variant="ghost" label="Cancel" @click="editingMemoryId = null" />
                      <UButton size="xs" color="primary" label="Save" @click="saveEditedMemory(mem.id)" />
                    </div>
                  </div>

                  <div v-else class="flex items-start justify-between gap-2">
                    <p class="text-default flex-1">{{ mem.content }}</p>
                    <div class="flex items-center gap-1 shrink-0">
                      <UBadge color="neutral" variant="subtle" size="xs" class="capitalize">
                        {{ mem.category || 'general' }}
                      </UBadge>
                      <UBadge
                        :color="mem.status === 'confirmed' ? 'success' : mem.status === 'candidate' ? 'warning' : 'neutral'"
                        variant="soft"
                        size="xs"
                      >
                        {{ mem.status }}
                      </UBadge>
                    </div>
                  </div>
                  <div class="flex flex-wrap items-center justify-between gap-2 text-muted">
                    <span>
                      Created {{ mem.created_at }}
                      <template v-if="mem.source_conversation_id"> · Source chat {{ mem.source_conversation_id.slice(0, 8) }}</template>
                      <template v-if="mem.expires_at"> · Expires {{ mem.expires_at }}</template>
                    </span>
                    <div class="flex items-center gap-1.5">
                      <UButton
                        v-if="editingMemoryId !== mem.id"
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        icon="i-lucide-pencil"
                        label="Edit"
                        @click="startEditMemory(mem)"
                      />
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

            <!-- Pagination footer -->
            <div class="flex flex-wrap items-center justify-between gap-2 text-xs text-muted">
              <span>
                Showing <strong class="text-highlighted">{{ memoryPageStart }}–{{ memoryPageEnd }}</strong> of
                <strong class="text-highlighted">{{ effectiveMemoryTotal }}</strong>
                {{ effectiveMemoryTotal === 1 ? 'memory' : 'memories' }}
              </span>

              <div class="flex flex-wrap items-center gap-2">
                <select
                  v-model.number="memoryPageSize"
                  aria-label="Memories per page"
                  class="rounded-md border border-default bg-default px-2 py-1 text-xs text-default"
                >
                  <option v-for="size in memoryPageSizeOptions" :key="size" :value="size">
                    {{ size }} / page
                  </option>
                </select>

                <div v-if="memoryTotalPages > 1" class="flex items-center gap-1.5">
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="outline"
                    icon="i-lucide-chevron-left"
                    label="Prev"
                    :disabled="memoryPage <= 1 || memoryLoading"
                    @click="goToMemoryPage(memoryPage - 1)"
                  />
                  <span class="px-1.5 text-default font-medium">
                    Page {{ memoryPage }} / {{ memoryTotalPages }}
                  </span>
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="outline"
                    trailing-icon="i-lucide-chevron-right"
                    label="Next"
                    :disabled="memoryPage >= memoryTotalPages || memoryLoading"
                    @click="goToMemoryPage(memoryPage + 1)"
                  />
                </div>
              </div>
            </div>
          </div>
        </div>
      </UCard>
    </section>

    <!-- 4. Storage & Retention -->
    <!-- Opt-in Usage & Stats -->
    <section v-else-if="activeTab === 'stats'" class="space-y-4">
      <UCard class="lma-panel">
        <template #header>
          <div class="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 class="text-base font-semibold text-highlighted">Usage &amp; Stats (Opt-in)</h2>
              <p class="text-xs text-muted">
                Disabled by default. When enabled, LMA records compact daily rollups (model runtime, tokens, generation speed, and tool call counts/failures) inside your selected datastore. Message text is never stored in stats.
              </p>
            </div>
            <div class="flex items-center gap-3">
              <USwitch v-model="retention.stats_opt_in" label="Enable usage stats" />
              <UButton size="xs" color="primary" :loading="savingRetention" label="Apply" @click="saveRetention" />
            </div>
          </div>
        </template>

        <div class="space-y-4">
          <div class="rounded-lg border border-muted bg-muted/30 p-3.5 flex flex-wrap items-center justify-between gap-3">
            <div class="space-y-0.5">
              <p class="text-sm font-medium text-highlighted">Show 7-day usage card on Overview</p>
              <p class="text-xs text-muted">
                Displays a compact workspace-scoped token chart, model time, and tool summary on the Overview dashboard when stats are enabled.
              </p>
            </div>
            <USwitch
              v-model="retention.stats_overview_widget"
              :disabled="!retention.stats_opt_in"
              aria-label="Show 7-day usage card on Overview"
            />
          </div>

          <div class="flex flex-wrap items-center justify-between gap-3 pt-1">
            <UButton
              to="/stats"
              size="sm"
              color="primary"
              variant="soft"
              icon="i-lucide-bar-chart-3"
              label="Open Usage & Stats dashboard"
            />
            <div class="flex items-center gap-2">
              <UButton
                size="sm"
                color="primary"
                :loading="savingRetention"
                label="Save stats preferences"
                @click="saveRetention"
              />
              <UButton
                size="sm"
                color="error"
                variant="outline"
                icon="i-lucide-trash-2"
                label="Clear all stats"
                :loading="clearingUsageStats"
                @click="clearAllUsageStats"
              />
            </div>
          </div>
        </div>
      </UCard>
    </section>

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
              :disabled="loadingPurgePreview || (purgePreview !== null && purgePreviewTotal === 0)"
              label="Purge now"
              @click="runBulkPurge"
            />
          </div>

          <div class="rounded-lg border border-muted bg-default/70 px-3 py-2 text-xs text-muted flex items-center justify-between gap-2">
            <span v-if="loadingPurgePreview">Estimating records to delete…</span>
            <span v-else-if="purgePreview">
              <template v-if="purgePreviewTotal === 0">
                Estimated impact: <strong class="text-highlighted">0 records</strong> older than {{ purgeOlderThanDays }} day{{ purgeOlderThanDays === 1 ? '' : 's' }}.
              </template>
              <template v-else>
                Will delete
                <strong class="text-highlighted">{{ purgePreview.deleted_conversations }} chat{{ purgePreview.deleted_conversations === 1 ? '' : 's' }}</strong>
                and
                <strong class="text-highlighted">{{ purgePreview.deleted_memories }} memor{{ purgePreview.deleted_memories === 1 ? 'y' : 'ies' }}</strong>
                <span v-if="purgeCutoffLabel"> (before {{ purgeCutoffLabel }})</span>.
              </template>
            </span>
            <span v-else>Preview unavailable while storage is offline.</span>
          </div>
        </div>
      </UCard>
    </section>

    <!-- 5. Sharing & Apps -->
    <section v-else-if="activeTab === 'sharing'" class="grid gap-6 lg:grid-cols-2">
      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-base font-semibold text-highlighted">Share a Connector (Owner)</h2>
        </template>

        <form class="space-y-3 text-xs" @submit.prevent="createShare">
          <UFormField label="Connector">
            <select
              v-model="shareConnectorId"
              aria-label="Connector to share"
              class="w-full rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
            >
              <option value="" disabled>Select your connector…</option>
              <option v-for="c in connectors.filter(x => !x.shared)" :key="c.id" :value="c.id">
                {{ c.device_name || c.id }}
              </option>
            </select>
          </UFormField>

          <UFormField
            label="Recipient username"
            hint="Type @username to search opted-in users, or enter any exact username."
          >
            <UserAutocompleteInput
              v-model="shareRecipient"
              placeholder="@username or exact username"
              size="sm"
              aria-label="Share recipient username"
            />
          </UFormField>

          <UFormField label="Allowed models" hint="Select from downloaded models on this connector. Empty list grants no models.">
            <ModelChipSelect
              v-model="shareModels"
              :available-models="shareAvailableModels"
              :loading="loadingShareModels"
              placeholder="Search downloaded models…"
            />
          </UFormField>

          <div class="grid gap-2 sm:grid-cols-3">
            <UFormField label="Timezone (IANA)">
              <UInput v-model="shareTimezone" size="xs" placeholder="UTC" />
            </UFormField>
            <UFormField label="Daily min">
              <UInput v-model.number="shareDailyMinutes" type="number" min="0" size="xs" />
            </UFormField>
            <UFormField label="Concurrency">
              <UInput v-model.number="shareMaxConcurrency" type="number" min="1" size="xs" />
            </UFormField>
          </div>

          <div class="flex items-center justify-between gap-2">
            <USwitch v-model="shareAllowAppUse" label="Allow external app delegation" size="xs" />
            <UButton type="submit" color="primary" size="sm" :loading="creatingShare" label="Send invite" />
          </div>
        </form>

        <div class="mt-5 pt-4 border-t border-muted space-y-2 text-xs">
          <div class="flex items-center justify-between gap-2">
            <p class="font-semibold text-highlighted">Outgoing Shares ({{ outgoingShares.length }})</p>
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-lucide-refresh-cw"
              :loading="refreshingShares"
              label="Refresh usage"
              @click="loadShares"
            />
          </div>
          <p v-if="outgoingShares.length === 0" class="text-muted">No outgoing shares yet.</p>
          <ul v-else class="space-y-2">
            <li
              v-for="s in outgoingShares"
              :key="s.id"
              class="rounded border border-muted bg-default p-2.5 flex items-center justify-between gap-2"
            >
              <div class="min-w-0 space-y-1">
                <div class="flex flex-wrap items-center gap-1.5">
                  <p class="font-medium text-highlighted truncate">
                    {{ s.connector_name || s.connector_id }} → @{{ s.recipient_username || 'recipient' }}
                  </p>
                  <UBadge
                    v-if="(s.active_requests || 0) > 0"
                    color="primary"
                    variant="soft"
                    size="xs"
                    class="animate-pulse"
                  >
                    In use ({{ s.active_requests }} active)
                  </UBadge>
                  <UBadge
                    v-else-if="s.status === 'active'"
                    color="neutral"
                    variant="subtle"
                    size="xs"
                  >
                    Idle
                  </UBadge>
                </div>
                <p class="text-muted">
                  {{ s.status }} · used today: {{ formatUsedMinutes(s.daily_used_seconds) }} / {{ s.daily_runtime_minutes ? `${s.daily_runtime_minutes}m` : '∞' }} ({{ s.timezone }})
                </p>
                <p class="text-muted">
                  models: {{ s.model_allowlist.join(', ') || 'none' }}
                </p>
              </div>
              <UButton
                v-if="s.status !== 'revoked'"
                size="xs"
                color="error"
                variant="soft"
                label="Revoke"
                @click="revokeShare(s.id)"
              />
            </li>
          </ul>
        </div>
      </UCard>

      <div class="space-y-6">
        <UCard class="lma-panel">
          <template #header>
            <div class="flex items-center justify-between gap-2">
              <h2 class="text-base font-semibold text-highlighted">Profile Discoverability</h2>
              <UBadge :color="discoverable ? 'success' : 'neutral'" variant="soft" size="xs">
                {{ discoverable ? 'Discoverable' : 'Private' }}
              </UBadge>
            </div>
          </template>

          <div class="flex items-center justify-between gap-3 text-xs">
            <div class="space-y-0.5">
              <p class="font-medium text-highlighted">Allow others to find me by @{{ user?.username }}</p>
              <p class="text-muted">
                Off by default. When enabled, other signed-in users on this server can search for your @username when sharing a device.
              </p>
            </div>
            <USwitch
              :model-value="discoverable"
              :disabled="savingDiscoverable"
              aria-label="Allow others to find me by username"
              @update:model-value="toggleDiscoverable"
            />
          </div>
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-base font-semibold text-highlighted">Incoming Shared Connectors</h2>
          </template>

          <p v-if="incomingShares.length === 0" class="text-xs text-muted">
            No incoming connector shares yet.
          </p>
          <ul v-else class="space-y-2 text-xs">
            <li
              v-for="s in incomingShares"
              :key="s.id"
              class="rounded border border-muted bg-default p-3 space-y-2"
            >
              <div class="flex items-center justify-between gap-2">
                <div>
                  <p class="font-medium text-highlighted">
                    {{ s.connector_name || s.connector_id }} (from {{ s.owner_username || 'owner' }})
                  </p>
                  <p class="text-muted">
                    Models: {{ s.model_allowlist.join(', ') || 'none' }} · Budget: {{ s.daily_runtime_minutes || 'Unlimited' }} min/day ({{ s.timezone }})
                  </p>
                </div>
                <UBadge :color="s.status === 'active' ? 'success' : s.status === 'pending' ? 'warning' : 'neutral'" variant="soft" size="xs">
                  {{ s.status }}
                </UBadge>
              </div>
              <div v-if="s.status === 'pending'" class="flex items-center gap-2">
                <UButton size="xs" color="primary" label="Accept" @click="respondShare(s.id, 'accept')" />
                <UButton size="xs" color="neutral" variant="outline" label="Decline" @click="respondShare(s.id, 'decline')" />
              </div>
              <div v-else-if="s.status === 'active'" class="flex justify-end">
                <UButton size="xs" color="error" variant="ghost" label="Leave share" @click="revokeShare(s.id)" />
              </div>
            </li>
          </ul>
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-base font-semibold text-highlighted">Share Selected Chats &amp; Memories</h2>
          </template>

          <form class="space-y-2.5 text-xs mb-4" @submit.prevent="createItemShare">
            <div class="grid gap-2 sm:grid-cols-2">
              <UserAutocompleteInput
                v-model="itemShareRecipient"
                size="xs"
                placeholder="@username or exact username"
                aria-label="Item share recipient"
              />
              <select
                v-model="itemShareKind"
                aria-label="Item type to share"
                class="rounded-md border border-default bg-default px-2 py-1 text-xs text-default"
              >
                <option value="conversation">Selected conversation(s)</option>
                <option value="memory">Selected memory item(s)</option>
              </select>
            </div>
            <UInput v-model="itemShareIDsText" size="xs" placeholder="Exact item IDs (comma-separated)" class="w-full" aria-label="Exact item IDs" />
            <div class="flex items-center justify-between gap-2">
              <USwitch v-if="itemShareKind === 'memory'" v-model="itemShareRecall" label="Allow recall in recipient chats" size="xs" />
              <span v-else class="text-muted">Live read-only view (no reshare, no app access)</span>
              <UButton type="submit" color="primary" size="xs" label="Send invite" />
            </div>
          </form>

          <div class="space-y-2 text-xs border-t border-muted pt-3">
            <p class="font-semibold text-highlighted">Outgoing ({{ outgoingItemShares.length }}) &amp; Incoming ({{ incomingItemShares.length }})</p>
            <ul v-if="incomingItemShares.length > 0" class="space-y-1.5">
              <li
                v-for="is in incomingItemShares"
                :key="is.id"
                class="rounded border border-muted bg-default p-2 flex items-center justify-between gap-2"
              >
                <div class="min-w-0">
                  <p class="font-medium text-highlighted truncate">
                    {{ is.item_kind }} from {{ is.owner_username || 'owner' }} ({{ is.item_ids.length }} item{{ is.item_ids.length === 1 ? '' : 's' }})
                  </p>
                  <p class="text-muted">
                    {{ is.status }} · {{ is.storage_mode || 'hosted' }} ({{ is.storage_online ? 'online' : 'offline' }})
                  </p>
                </div>
                <div v-if="is.status === 'pending'" class="flex gap-1">
                  <UButton size="xs" color="primary" label="Accept" @click="respondItemShare(is.id, 'accept')" />
                  <UButton size="xs" color="neutral" variant="outline" label="Decline" @click="respondItemShare(is.id, 'decline')" />
                </div>
                <UButton v-else-if="is.status === 'active'" size="xs" color="error" variant="ghost" label="Leave" @click="revokeItemShare(is.id)" />
              </li>
            </ul>
            <ul v-if="outgoingItemShares.length > 0" class="space-y-1.5">
              <li
                v-for="os in outgoingItemShares"
                :key="os.id"
                class="rounded border border-muted bg-default p-2 flex items-center justify-between gap-2"
              >
                <span class="truncate text-default">
                  {{ os.item_kind }} → {{ os.recipient_username || 'recipient' }} ({{ os.status }})
                </span>
                <UButton v-if="os.status !== 'revoked'" size="xs" color="error" variant="soft" label="Revoke" @click="revokeItemShare(os.id)" />
              </li>
            </ul>
          </div>
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-base font-semibold text-highlighted">Connected Apps &amp; OAuth Consent</h2>
          </template>

          <form class="space-y-2.5 text-xs mb-4" @submit.prevent="registerApp">
            <p class="font-medium text-highlighted">Register an external app</p>
            <div class="grid gap-2 sm:grid-cols-2">
              <UInput v-model="newAppName" size="xs" placeholder="App name (e.g. jpn-learning)" aria-label="App name" />
              <UInput v-model="newAppPublisher" size="xs" placeholder="Publisher" aria-label="App publisher" />
            </div>
            <div class="flex gap-2">
              <UInput v-model="newAppRedirect" size="xs" placeholder="https://app.example.com/oauth/callback" class="flex-1" aria-label="Exact redirect URI" />
              <UButton type="submit" color="primary" size="xs" :loading="registeringApp" label="Register" />
            </div>
          </form>

          <div class="pt-3 border-t border-muted space-y-2 text-xs">
            <p class="font-semibold text-highlighted">Connected App Grants ({{ appGrants.length }})</p>
            <p v-if="appGrants.length === 0" class="text-muted">
              No external apps connected to your account yet. Global custom instructions are never shared with apps unless explicitly toggled below.
            </p>
            <ul v-else class="space-y-2">
              <li
                v-for="g in appGrants"
                :key="g.id"
                class="rounded border border-muted bg-default p-2.5 space-y-1.5"
              >
                <div class="flex items-center justify-between gap-2">
                  <div>
                    <p class="font-medium text-highlighted">{{ g.app_name || g.app_id }} <span class="text-muted font-normal">by {{ g.app_publisher }}</span></p>
                    <p class="text-muted">
                      Models: {{ g.model_allowlist.join(', ') || 'none' }} · Budget: {{ g.daily_runtime_minutes || '∞' }} min/day
                      <span v-if="g.last_used_at"> · Last used {{ g.last_used_at }}</span>
                    </p>
                  </div>
                  <UBadge :color="g.status === 'active' ? 'success' : 'neutral'" variant="soft" size="xs">
                    {{ g.status }}
                  </UBadge>
                </div>
                <div v-if="g.status === 'active'" class="flex items-center justify-between gap-2">
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="outline"
                    :label="g.allow_instructions ? 'Custom instructions: Shared' : 'Custom instructions: Private'"
                    @click="toggleAppInstructions(g)"
                  />
                  <UButton size="xs" color="error" variant="soft" label="Revoke" @click="revokeAppGrant(g.id)" />
                </div>
              </li>
            </ul>
          </div>
        </UCard>
      </div>
    </section>

    <!-- 6. Admin & Registration Invites -->
    <!-- Integrations & OAuth -->
    <section v-else-if="activeTab === 'integrations'" class="space-y-6">
      <!-- Admin-configured OAuth providers ready for 1-click sign-in -->
      <UCard v-if="publicOAuthProviders.length > 0" class="lma-panel">
        <template #header>
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 class="text-base font-semibold text-highlighted">Available OAuth Providers</h2>
              <p class="text-xs text-muted">
                Sign in with your own account for plugins and MCP servers that require these providers.
              </p>
            </div>
            <UButton
              v-if="user?.is_admin"
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-settings-2"
              label="Configure in Admin"
              @click="openSettingsTab('invites')"
            />
          </div>
        </template>

        <div class="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
          <div
            v-for="prov in publicOAuthProviders"
            :key="prov.id"
            class="rounded-lg border border-muted bg-default p-3 flex items-center justify-between gap-2"
          >
            <div class="min-w-0">
              <p class="text-sm font-medium text-highlighted truncate">{{ prov.name }}</p>
              <p class="text-[11px] text-muted">
                <span v-if="prov.configured && prov.enabled" class="text-success">Ready for sign-in</span>
                <span v-else>Requires admin setup</span>
              </p>
            </div>
            <UButton
              v-if="prov.configured && prov.enabled"
              size="xs"
              color="primary"
              variant="soft"
              icon="i-lucide-log-in"
              label="Sign in"
              @click="quickConnectProvider(prov)"
            />
            <UBadge v-else color="neutral" variant="subtle" size="xs">Not set up</UBadge>
          </div>
        </div>
      </UCard>

      <UCard class="lma-panel">
        <template #header>
          <div>
            <h2 class="text-base font-semibold text-highlighted">Plugin credentials</h2>
            <p class="text-xs text-muted">API keys, bearer tokens and basic auth for plugins and MCP servers. Secret values are write only.</p>
          </div>
        </template>
        <UAlert v-if="staticCredentialOffline" color="warning" variant="soft" title="Local credential storage is offline" description="Start your lma data connector to manage or use saved credentials." class="mb-4" />
        <div v-if="staticCredentials.length" class="grid gap-3 sm:grid-cols-2 mb-5">
          <div v-for="cred in staticCredentials" :key="`${cred.key}:${cred.project_id || ''}:${cred.connector_id || ''}`" class="rounded-lg border border-muted p-3 space-y-2">
            <div class="flex items-start justify-between gap-2">
              <div>
                <p class="text-sm font-medium text-highlighted">{{ cred.account_label || cred.key }}</p>
                <p class="text-xs text-muted">{{ cred.key }} · {{ cred.kind }}</p>
              </div>
              <UBadge color="success" variant="soft" size="xs">Configured</UBadge>
            </div>
            <p v-if="cred.project_id || cred.connector_id" class="text-xs text-muted">{{ cred.project_id ? `Project ${cred.project_id}` : 'All projects' }} · {{ cred.connector_id ? `Connector ${cred.connector_id}` : 'All connectors' }}</p>
            <p v-if="cred.allowed_origin" class="text-xs text-muted break-all">Allowed origin: {{ cred.allowed_origin }}</p>
            <p v-if="cred.trusted_connectors?.length" class="text-xs text-muted">Shared connectors: {{ cred.trusted_connectors.join(', ') }}</p>
            <div class="flex gap-2">
              <UButton size="xs" variant="soft" color="neutral" label="Edit" @click="editStaticCredential(cred)" />
              <UButton size="xs" variant="ghost" color="error" label="Revoke" @click="deleteStaticCredential(cred)" />
            </div>
          </div>
        </div>
        <p v-else-if="!staticCredentialOffline" class="text-xs text-muted mb-4">No plugin credentials saved.</p>
        <form v-if="staticCredentialFields.length && !staticCredentialOffline" class="space-y-3" @submit.prevent="saveStaticCredential">
          <h3 class="text-sm font-medium text-highlighted">{{ staticCredentialVersion ? 'Update credential' : 'Add credential' }}</h3>
          <CredentialFields v-model="staticCredentialForm" :fields="staticCredentialFields" />
          <p class="text-xs text-muted">For HTTP integrations, set the exact scheme and host in Allowed origin. Project and connector overrides take precedence over the user default.</p>
          <div class="flex gap-2">
            <UButton type="submit" color="primary" :loading="staticCredentialSaving" :label="staticCredentialVersion ? 'Update credential' : 'Save credential'" />
            <UButton v-if="staticCredentialVersion" type="button" variant="ghost" color="neutral" label="Cancel edit" @click="staticCredentialForm = { kind: 'api_key' }; staticCredentialVersion = 0" />
          </div>
        </form>
      </UCard>

      <div class="grid gap-6 lg:grid-cols-2">
      <UCard class="lma-panel">
        <template #header>
          <div class="flex items-center justify-between gap-2">
            <div>
              <h2 class="text-base font-semibold text-highlighted">Connected OAuth2 Integrations</h2>
              <p class="text-xs text-muted">
                Per-user OAuth2 tokens for plugins and MCP servers. Stored encrypted in
                <strong>{{ oauthStorageMode === 'local' ? 'local lma data' : 'hosted storage' }}</strong>.
              </p>
            </div>
            <UButton
              icon="i-lucide-refresh-cw"
              size="xs"
              variant="ghost"
              color="neutral"
              :loading="oauthLoading"
              @click="loadOAuthIntegrations"
            />
          </div>
        </template>

        <div class="space-y-4">
          <UAlert
            v-if="oauthOffline"
            color="warning"
            variant="soft"
            icon="i-lucide-hard-drive-download"
            title="Local lma data connector is offline"
            :description="oauthOfflineNotice || 'Start `lma data connect` to view or use your locally stored OAuth2 credentials.'"
          />

          <div v-if="!oauthOffline && oauthCredentials.length === 0" class="text-sm text-muted py-4">
            No OAuth2 integrations connected yet. Connect a remote MCP server or plugin on the right, or run
            <code class="px-1.5 py-0.5 rounded bg-muted text-xs">lma plugin auth login &lt;id&gt;</code>
            for offline local storage.
          </div>

          <div
            v-for="cred in oauthCredentials"
            :key="cred.integration_key"
            class="rounded-lg border border-muted p-3.5 space-y-3"
          >
            <div class="flex items-start justify-between gap-2">
              <div class="space-y-1">
                <div class="flex items-center gap-2">
                  <span class="font-medium text-sm text-highlighted">{{ cred.account_label || cred.integration_key }}</span>
                  <UBadge color="success" variant="soft" size="xs">Connected</UBadge>
                  <UBadge v-if="cred.has_refresh_token" color="neutral" variant="subtle" size="xs">Auto-refresh</UBadge>
                </div>
                <p class="text-xs text-muted">
                  Provider: {{ cred.provider }} · Key: {{ cred.integration_key }}
                  <span v-if="cred.expires_at"> · Expires {{ new Date(cred.expires_at).toLocaleString() }}</span>
                </p>
                <div v-if="cred.scopes?.length" class="flex flex-wrap gap-1 pt-0.5">
                  <UBadge v-for="sc in cred.scopes" :key="sc" color="neutral" variant="outline" size="xs">
                    {{ sc }}
                  </UBadge>
                </div>
              </div>
              <UButton
                size="xs"
                color="error"
                variant="soft"
                icon="i-lucide-unlink"
                label="Disconnect"
                @click="disconnectOAuthIntegration(cred.integration_key)"
              />
            </div>

            <div class="pt-2 border-t border-muted space-y-2">
              <p class="text-xs font-medium text-default">
                Trusted shared connectors (required before forwarding your token to another user's connector):
              </p>
              <div v-if="cred.trusted_connectors?.length" class="flex flex-wrap gap-1.5">
                <span
                  v-for="cid in cred.trusted_connectors"
                  :key="cid"
                  class="inline-flex items-center gap-1 rounded-md bg-muted px-2 py-0.5 text-xs"
                >
                  <code>{{ cid }}</code>
                  <button
                    type="button"
                    class="text-muted hover:text-error"
                    title="Revoke connector trust"
                    @click="setOAuthConnectorTrust(cred.integration_key, cid, false)"
                  >
                    ×
                  </button>
                </span>
              </div>
              <p v-else class="text-xs text-muted">
                Only your own connectors are trusted.
              </p>
              <div class="flex items-center gap-2">
                <UInput
                  v-model="trustConnectorInput[cred.integration_key]"
                  size="xs"
                  placeholder="Shared connector ID to trust"
                  class="flex-1"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  label="Trust connector"
                  @click="setOAuthConnectorTrust(cred.integration_key, trustConnectorInput[cred.integration_key] || '', true)"
                />
              </div>
            </div>
          </div>
        </div>
      </UCard>

      <UCard class="lma-panel">
        <template #header>
          <div>
            <h2 class="text-base font-semibold text-highlighted">Connect a Plugin or MCP Server (OAuth 2.1 + PKCE)</h2>
            <p class="text-xs text-muted">
              Provide a remote MCP Resource URL for automatic RFC 9728 / 8414 discovery, or enter explicit OAuth2 endpoints.
            </p>
          </div>
        </template>

        <form class="space-y-3" @submit.prevent="startOAuthIntegration">
          <UFormField label="Credential key" hint="Unique key for this account. Use the same key in a plugin's auth.credential_key; existing integrations can keep their current key." required>
            <UInput v-model="newOAuthKey" placeholder="e.g. github-work" />
          </UFormField>
          <div class="grid gap-3 sm:grid-cols-2">
            <UFormField label="Provider ID" hint="Optional. Defaults to the credential key; use the same provider for multiple accounts.">
              <UInput v-model="newOAuthProvider" placeholder="e.g. github" />
            </UFormField>
            <UFormField label="Account label" hint="Optional display name; never contains a token.">
              <UInput v-model="newOAuthAccountLabel" maxlength="80" placeholder="e.g. Work account" />
            </UFormField>
          </div>
          <UFormField label="MCP Resource URL (for auto-discovery)">
            <UInput v-model="newOAuthResourceURL" placeholder="https://mcp.linear.app/mcp" />
          </UFormField>
          <div class="grid gap-3 sm:grid-cols-2">
            <UFormField label="Authorization URL (optional)">
              <UInput v-model="newOAuthAuthURL" placeholder="https://.../oauth/authorize" />
            </UFormField>
            <UFormField label="Token URL (optional)">
              <UInput v-model="newOAuthTokenURL" placeholder="https://.../oauth/token" />
            </UFormField>
          </div>
          <div class="grid gap-3 sm:grid-cols-2">
            <UFormField label="Client ID">
              <UInput v-model="newOAuthClientID" placeholder="OAuth2 client_id" />
            </UFormField>
            <UFormField label="Scopes (space or comma separated)">
              <UInput v-model="newOAuthScopes" placeholder="read write" />
            </UFormField>
          </div>
          <div class="flex items-center justify-between pt-2">
            <NuxtLink to="/doc/plugin-oauth" class="text-xs text-primary hover:underline">
              Read Plugin &amp; MCP OAuth2 guide →
            </NuxtLink>
            <UButton
              type="submit"
              color="primary"
              icon="i-lucide-external-link"
              label="Authorize via OAuth2"
              :loading="oauthStarting"
            />
          </div>
        </form>
      </UCard>
      </div>
    </section>

    <section v-else-if="activeTab === 'reliability'" class="grid gap-6 lg:grid-cols-12">
      <UCard class="lma-panel lg:col-span-7">
        <template #header>
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 class="text-base font-semibold text-highlighted">Reliability &amp; Verification</h2>
              <p class="text-xs text-muted">
                Configure deterministic checks, optional semantic verification, and delivery behavior. Defaults to <code class="font-mono">off</code> for compatibility.
              </p>
            </div>
            <div class="flex items-center gap-1 rounded-lg border border-default p-0.5 text-xs">
              <button
                type="button"
                class="rounded px-2.5 py-1 transition cursor-pointer"
                :class="relScopeKind === 'user' ? 'bg-primary text-inverted font-medium' : 'text-muted hover:text-highlighted'"
                @click="relScopeKind = 'user'"
              >
                Personal default
              </button>
              <button
                v-if="activeProjectId"
                type="button"
                class="rounded px-2.5 py-1 transition cursor-pointer"
                :class="relScopeKind === 'project' ? 'bg-primary text-inverted font-medium' : 'text-muted hover:text-highlighted'"
                @click="relScopeKind = 'project'"
              >
                Current project
              </button>
            </div>
          </div>
        </template>

        <div v-if="!relSupported" class="text-xs text-muted py-4">
          This server does not expose reliability preference controls yet.
        </div>

        <form v-else class="space-y-4" @submit.prevent="saveReliabilitySettings">
          <div class="space-y-1.5">
            <label class="text-xs font-medium text-highlighted">Verification mode</label>
            <div class="grid grid-cols-2 sm:grid-cols-4 gap-2">
              <button
                v-for="m in (['off', 'fast', 'balanced', 'strict'] as ReliabilityMode[])"
                :key="m"
                type="button"
                class="rounded-lg border px-3 py-2 text-left text-xs transition cursor-pointer"
                :class="relMode === m ? 'border-primary bg-primary/10 text-primary font-medium' : 'border-default text-muted hover:text-highlighted'"
                @click="relMode = m"
              >
                <div class="capitalize">{{ m }}</div>
                <div class="text-[10px] opacity-80">
                  {{ m === 'off' ? 'No extra checks' : m === 'fast' ? '0 extra LLM calls' : m === 'balanced' ? 'Adaptive repair' : 'Independent critic' }}
                </div>
              </button>
            </div>
          </div>

          <div class="grid gap-4 sm:grid-cols-2">
            <div class="space-y-1">
              <label class="text-xs font-medium text-highlighted" for="rel-retrieval">Active evidence retrieval</label>
              <select id="rel-retrieval" v-model="relRetrieval" class="w-full rounded-lg border border-default bg-default px-2.5 py-1.5 text-xs text-default">
                <option value="disabled">Disabled</option>
                <option value="selective">Selective (material gaps)</option>
                <option value="required">Required for material open factual claims</option>
              </select>
              <p class="text-[11px] text-muted">Requires web tools or server-approved MCP read tools set to Auto in chat. Ask and Off never permit unattended retrieval.</p>
            </div>
            <div class="space-y-1">
              <label class="text-xs font-medium text-highlighted" for="rel-verifier-strategy">Verifier selection</label>
              <select
                id="rel-verifier-strategy"
                v-model="relVerifierStrategy"
                class="w-full rounded-lg border border-default bg-default px-2.5 py-1.5 text-xs text-default"
              >
                <option value="auto">Auto (prefer independent when available)</option>
                <option value="same">Same model (self-check fallback)</option>
                <option value="independent">Independent model family required</option>
                <option value="exact">Exact authorized model</option>
              </select>
            </div>

            <div class="space-y-1">
              <label class="text-xs font-medium text-highlighted" for="rel-delivery">Delivery mode</label>
              <select
                id="rel-delivery"
                v-model="relDelivery"
                class="w-full rounded-lg border border-default bg-default px-2.5 py-1.5 text-xs text-default"
              >
                <option value="">Inherit mode default</option>
                <option value="live">Live (post-hoc report)</option>
                <option value="provisional">Provisional (stream draft, replace atomically)</option>
                <option value="verified_only">Verified only (buffer until policy accepts)</option>
              </select>
            </div>
          </div>

          <div v-if="relVerifierStrategy === 'exact'" class="space-y-1">
            <label class="text-xs font-medium text-highlighted" for="rel-exact-model">Exact verifier model</label>
            <UInput
              id="rel-exact-model"
              v-model="relVerifierModel"
              size="sm"
              placeholder="e.g. qwen2.5:14b (must be permitted on your connectors)"
            />
          </div>

          <div class="space-y-1">
            <label class="text-xs font-medium text-highlighted" for="rel-verifier-context">Verifier context window (tokens)</label>
            <UInput id="rel-verifier-context" v-model.number="relVerifierContextTokens" type="number" min="0" max="1048576" size="sm" placeholder="Automatic (16,384)" />
            <p class="text-[11px] text-muted">Capped by the selected verifier model's supported context. Leave blank for automatic.</p>
          </div>

          <div class="space-y-2 rounded-lg border border-default/70 bg-elevated/40 p-3 text-xs">
            <label class="flex items-start gap-2 cursor-pointer">
              <input v-model="relAllowRepair" type="checkbox" class="mt-0.5">
              <span>
                <span class="font-medium text-highlighted block">Allow bounded repair attempts</span>
                <span class="text-[11px] text-muted">Repairs fix reported findings without replaying side-effecting tools.</span>
              </span>
            </label>

            <label class="flex items-start gap-2 cursor-pointer pt-1 border-t border-default/50">
              <input v-model="relAllowCrossDevice" type="checkbox" class="mt-0.5">
              <span>
                <span class="font-medium text-highlighted block">Allow cross-device verification transfer (opt-in)</span>
                <span class="text-[11px] text-muted">When enabled and permitted by server policy, prompt/evidence context may be sent to another authorized connector you can access for independent verification.</span>
              </span>
            </label>
          </div>

          <details class="rounded-lg border border-default/60 p-3 text-xs">
            <summary class="cursor-pointer font-medium text-highlighted">Advanced budgets (optional overrides)</summary>
            <div class="mt-3 grid gap-3 sm:grid-cols-2">
              <div class="space-y-1">
                <label class="text-[11px] text-muted" for="rel-max-calls">Max model calls</label>
                <UInput id="rel-max-calls" v-model.number="relMaxModelCalls" type="number" min="0" size="xs" placeholder="Default" />
              </div>
              <div class="space-y-1">
                <label class="text-[11px] text-muted" for="rel-max-repairs">Max repairs</label>
                <UInput id="rel-max-repairs" v-model.number="relMaxRepairs" type="number" min="0" size="xs" placeholder="Default" />
              </div>
              <div class="space-y-1">
                <label class="text-[11px] text-muted" for="rel-max-tokens">Max tokens</label>
                <UInput id="rel-max-tokens" v-model.number="relMaxTokens" type="number" min="0" size="xs" placeholder="Default" />
              </div>
              <div class="space-y-1">
                <label class="text-[11px] text-muted" for="rel-max-retrieval-calls">Max retrieval tool calls</label>
                <UInput id="rel-max-retrieval-calls" v-model.number="relMaxRetrievalToolCalls" type="number" min="0" size="xs" placeholder="Default (12 balanced / 24 strict)" />
              </div>
            </div>
          </details>

          <div class="flex justify-end">
            <UButton type="submit" color="primary" size="sm" icon="i-lucide-save" label="Save reliability preferences" :loading="relSaving" />
          </div>
        </form>
      </UCard>

      <UCard class="lma-panel lg:col-span-5">
        <template #header>
          <h3 class="text-base font-semibold text-highlighted">Effective Policy &amp; Server Caps</h3>
        </template>
        <div v-if="relPrefs" class="space-y-3 text-xs">
          <div class="grid grid-cols-2 gap-2">
            <div class="rounded border border-default/60 p-2">
              <div class="text-[10px] uppercase text-muted">Effective mode</div>
              <div class="font-medium text-highlighted capitalize">{{ relPrefs.effective.mode }}</div>
            </div>
            <div class="rounded border border-default/60 p-2">
              <div class="text-[10px] uppercase text-muted">Effective delivery</div>
              <div class="font-medium text-highlighted">{{ relPrefs.effective_delivery }}</div>
            </div>
            <div class="rounded border border-default/60 p-2">
              <div class="text-[10px] uppercase text-muted">Model verification</div>
              <div class="font-medium text-highlighted">{{ relPrefs.effective.allow_model_verification ? 'Enabled' : 'Disabled' }}</div>
            </div>
            <div class="rounded border border-default/60 p-2">
              <div class="text-[10px] uppercase text-muted">Cross-device transfer</div>
              <div class="font-medium text-highlighted">{{ relPrefs.effective.allow_cross_device_transfer ? 'Allowed' : 'Disabled' }}</div>
            </div>
          </div>

          <div class="rounded border border-default/60 p-2.5 space-y-1">
            <div class="font-medium text-highlighted">Effective budgets</div>
            <div class="text-muted">
              Calls: {{ relPrefs.effective.budget.max_model_calls }} ·
              Repairs: {{ relPrefs.effective.budget.max_repairs }} ·
              Tokens: {{ relPrefs.effective.budget.max_tokens }}
            </div>
          </div>

          <div v-if="relPrefs.server_caps" class="rounded border border-warning/40 bg-warning/5 p-2.5 space-y-1">
            <div class="font-medium text-warning">Server ceilings active</div>
            <div v-if="relPrefs.server_caps.max_mode" class="text-muted">Max mode: {{ relPrefs.server_caps.max_mode }}</div>
            <div v-if="relPrefs.server_caps.allow_cross_device_transfer === false" class="text-muted">Cross-device transfer disabled by server</div>
          </div>

          <p class="text-[11px] text-muted">
            Inheritance order: Defaults → Personal → Project → Conversation → Per-turn override, clamped by server ceilings.
          </p>
        </div>
      </UCard>
    </section>

    <section v-else-if="activeTab === 'invites' && user?.is_admin" class="grid gap-6 lg:grid-cols-12">
      <UCard class="lma-panel lg:col-span-5">
        <template #header>
          <div class="flex items-center justify-between gap-2">
            <div>
              <h2 class="text-base font-semibold text-highlighted">Create Registration Invite</h2>
              <p class="text-xs text-muted">
                Server registration mode: <code class="font-mono text-default">{{ adminRegMode }}</code>
              </p>
            </div>
            <UBadge color="primary" variant="soft" size="xs">Admin</UBadge>
          </div>
        </template>

        <form class="space-y-3" @submit.prevent="createAdminInvite">
          <UFormField label="Restrict to username (optional)" hint="Leave blank so any username can redeem this invite.">
            <UInput v-model="inviteAllowedUsername" placeholder="e.g. alice" class="w-full" />
          </UFormField>

          <UFormField label="Note (optional)">
            <UInput v-model="inviteNote" placeholder="e.g. Home laptop or friend's account" class="w-full" />
          </UFormField>

          <div class="grid grid-cols-2 gap-3">
            <UFormField label="Max uses">
              <UInput v-model.number="inviteMaxUses" type="number" min="1" max="1000" class="w-full" />
            </UFormField>
            <UFormField label="Expires in (hours)">
              <UInput v-model.number="inviteExpiresHours" type="number" min="1" max="8760" class="w-full" />
            </UFormField>
          </div>

          <UButton
            type="submit"
            color="primary"
            block
            icon="i-lucide-ticket-plus"
            :loading="creatingInvite"
            label="Generate invite"
          />
        </form>

        <div v-if="latestCreatedInvite" class="mt-4 pt-4 border-t border-muted space-y-2 text-xs">
          <UAlert
            color="success"
            variant="soft"
            icon="i-lucide-check-circle"
            title="Invite ready (shown once)"
            description="Share the registration link or raw invite code with the recipient."
          />
          <div class="space-y-1.5">
            <div class="flex items-center gap-1.5">
              <UInput :model-value="latestCreatedInvite.invite_url" readonly size="xs" class="flex-1 font-mono" />
              <UButton size="xs" color="primary" variant="soft" label="Copy link" @click="copyInviteText(latestCreatedInvite.invite_url, 'Invite link')" />
            </div>
            <div class="flex items-center gap-1.5">
              <UInput :model-value="latestCreatedInvite.code" readonly size="xs" class="flex-1 font-mono" />
              <UButton size="xs" color="neutral" variant="outline" label="Copy code" @click="copyInviteText(latestCreatedInvite.code, 'Invite code')" />
            </div>
          </div>
        </div>
      </UCard>

      <UCard class="lma-panel lg:col-span-7">
        <template #header>
          <div class="flex items-center justify-between gap-2">
            <h2 class="text-base font-semibold text-highlighted">Issued Invites ({{ adminInvites.length }})</h2>
            <UButton size="xs" color="neutral" variant="ghost" icon="i-lucide-refresh-cw" :loading="loadingInvites" label="Refresh" @click="loadAdminInvites" />
          </div>
        </template>

        <p v-if="adminInvites.length === 0" class="text-xs text-muted">
          No invites issued yet. Create one to invite another user to this server.
        </p>

        <ul v-else class="space-y-2 text-xs">
          <li
            v-for="inv in adminInvites"
            :key="inv.id"
            class="rounded-lg border border-muted bg-default p-3 flex flex-wrap items-center justify-between gap-2"
          >
            <div class="min-w-0 space-y-0.5">
              <div class="flex items-center gap-2">
                <code class="font-mono text-highlighted">{{ inv.code_prefix }}…</code>
                <UBadge :color="inv.active ? 'success' : 'neutral'" variant="soft" size="xs">
                  {{ inv.revoked_at ? 'Revoked' : inv.active ? 'Active' : 'Used / Expired' }}
                </UBadge>
                <UBadge v-if="inv.allowed_username" color="info" variant="subtle" size="xs">
                  @{{ inv.allowed_username }}
                </UBadge>
              </div>
              <p class="text-muted">
                Uses: {{ inv.used_count }} / {{ inv.max_uses }}
                <span v-if="inv.expires_at"> · Expires {{ new Date(inv.expires_at).toLocaleString() }}</span>
                <span v-if="inv.note"> · {{ inv.note }}</span>
              </p>
            </div>

            <UButton
              v-if="inv.active"
              size="xs"
              color="error"
              variant="soft"
              label="Revoke"
              @click="revokeAdminInvite(inv.id)"
            />
          </li>
        </ul>
      </UCard>

      <!-- Admin OAuth Providers Registry (for multi-user plugins & MCP servers) -->
      <UCard class="lma-panel lg:col-span-12">
        <template #header>
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 class="text-base font-semibold text-highlighted">OAuth Providers (Multi-User Plugins &amp; MCP)</h2>
              <p class="text-xs text-muted">
                Configure OAuth2 Client IDs &amp; Secrets once so any user on this LMA instance can sign into Google/Gmail, GitHub, Microsoft, Linear, Notion, Slack, or Apple plugins. Secrets are encrypted at rest with AES-256-GCM.
              </p>
            </div>
            <div v-if="oauthCallbackURL" class="flex items-center gap-1.5 text-xs">
              <span class="text-muted">Callback URL:</span>
              <code class="px-2 py-0.5 rounded bg-muted font-mono text-[11px]">{{ oauthCallbackURL }}</code>
            </div>
          </div>
        </template>

        <div class="grid gap-6 lg:grid-cols-12">
          <div class="lg:col-span-5 space-y-3">
            <p class="text-xs font-semibold uppercase tracking-wider text-muted">Provider Templates</p>
            <div class="flex flex-wrap gap-1.5">
              <UButton
                v-for="tpl in adminOAuthTemplates"
                :key="tpl.id"
                size="xs"
                :color="admProvID === tpl.id ? 'primary' : 'neutral'"
                :variant="admProvID === tpl.id ? 'soft' : 'outline'"
                :label="tpl.name"
                @click="applyAdminOAuthTemplate(tpl)"
              />
            </div>

            <div class="pt-2 space-y-2">
              <p class="text-xs font-semibold uppercase tracking-wider text-muted">
                Configured Providers ({{ adminOAuthProviders.length }})
              </p>
              <p v-if="adminOAuthProviders.length === 0" class="text-xs text-muted">
                No OAuth providers configured yet. Pick a template above and paste your Client ID &amp; Secret.
              </p>
              <div
                v-for="p in adminOAuthProviders"
                :key="p.id"
                class="rounded-lg border border-muted bg-default p-2.5 flex items-center justify-between gap-2 text-xs"
              >
                <div class="min-w-0">
                  <div class="flex items-center gap-1.5">
                    <span class="font-medium text-highlighted">{{ p.name }}</span>
                    <code class="text-[11px] text-muted">{{ p.id }}</code>
                    <UBadge :color="p.enabled ? 'success' : 'neutral'" variant="soft" size="xs">
                      {{ p.enabled ? 'Enabled' : 'Disabled' }}
                    </UBadge>
                  </div>
                  <p class="text-muted truncate">
                    Client ID: {{ p.client_id }} · Secret: {{ p.has_client_secret ? 'Saved (encrypted)' : 'None (PKCE public)' }}
                  </p>
                </div>
                <div class="flex items-center gap-1 shrink-0">
                  <UButton size="xs" color="neutral" variant="ghost" label="Edit" @click="editExistingAdminOAuthProvider(p)" />
                  <UButton size="xs" color="error" variant="soft" label="Remove" @click="deleteAdminOAuthProvider(p.id)" />
                </div>
              </div>
            </div>
          </div>

          <form class="lg:col-span-7 space-y-3" @submit.prevent="saveAdminOAuthProvider">
            <UAlert
              v-if="admProvHint"
              color="info"
              variant="soft"
              icon="i-lucide-info"
              :description="admProvHint"
            />
            <div class="grid gap-3 sm:grid-cols-2">
              <UFormField label="Provider ID (referenced by plugins)" required>
                <UInput v-model="admProvID" placeholder="google, github, linear, apple..." />
              </UFormField>
              <UFormField label="Display Name" required>
                <UInput v-model="admProvName" placeholder="Google (Gmail / Calendar)" />
              </UFormField>
            </div>
            <div class="grid gap-3 sm:grid-cols-2">
              <UFormField label="Authorization URL" required>
                <UInput v-model="admProvAuthURL" placeholder="https://accounts.google.com/o/oauth2/v2/auth" />
              </UFormField>
              <UFormField label="Token URL" required>
                <UInput v-model="admProvTokenURL" placeholder="https://oauth2.googleapis.com/token" />
              </UFormField>
            </div>
            <div class="grid gap-3 sm:grid-cols-2">
              <UFormField label="Client ID" required>
                <UInput v-model="admProvClientID" placeholder="OAuth2 Client ID" />
              </UFormField>
              <UFormField label="Client Secret (leave blank to keep existing)">
                <UInput v-model="admProvClientSecret" type="password" placeholder="Encrypted at rest with AES-256-GCM" />
              </UFormField>
            </div>
            <UFormField label="Default Scopes (space or comma separated)">
              <UInput v-model="admProvScopes" placeholder="https://www.googleapis.com/auth/gmail.readonly" />
            </UFormField>
            <div class="flex justify-end pt-1">
              <UButton
                type="submit"
                color="primary"
                icon="i-lucide-save"
                label="Save OAuth Provider"
                :loading="adminOAuthSaving"
              />
            </div>
          </form>
        </div>
      </UCard>
    </section>
  </div>
</template>
