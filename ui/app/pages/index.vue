<script setup lang="ts">
import type {
  ActivityEventItem,
  AttachmentRef,
  ChatMessage,
  ChatSearchHit,
  CompactionCheckpoint,
  ConnectorFileEntry,
  ConversationDetail,
  ConversationSummary,
  DividedRoleSpec,
  DividedSubtaskResult,
  MCPServerRecord,
  OllamaModelInfo,
  PendingFollowUp,
  ProjectPresenceMember,
  RoutePreviewResponse,
  UserInstructions,
} from '~/types/api'

const api = useApi()
const toast = useToast()
const { connectors, activeRoute, refresh: refreshConnectors } = useConnectors()
const { activeProjectId, isLocalOffline, refreshAll: refreshWorkspaces } = useWorkspaceContext()

// Sidebar & mobile drawer
const mobileHistoryOpen = ref(false)
const mobileControlsOpen = ref(false)
const conversations = ref<ConversationSummary[]>([])
const activeConversationId = ref<string>('')
const messages = ref<ChatMessage[]>([])
const checkpoints = ref<CompactionCheckpoint[]>([])
const loadingConversations = ref(false)

// Search with highlighted snippets
const searchQuery = ref('')
const searchHits = ref<ChatSearchHit[]>([])
const searching = ref(false)

// Connector, model & MCP tool selection
const selectedConnectorId = ref('auto')
const availableModels = ref<OllamaModelInfo[]>([])
const selectedModel = ref('')
const mcpServers = ref<MCPServerRecord[]>([])
const selectedToolKeys = ref<string[]>([])
const routePreview = ref<RoutePreviewResponse | null>(null)

// Optional Divided Work mode state
const dividedModalOpen = ref(false)
const dividedMode = ref<'sequential' | 'parallel'>('sequential')
const dividedPrompt = ref('')
const dividedRoles = ref<DividedRoleSpec[]>([
  { name: 'Planner', prompt: 'Outline a clear step-by-step plan.', connector_id: 'auto', model: '' },
  { name: 'Reviewer', prompt: 'Critique the plan and improve edge cases.', connector_id: 'auto', model: '' },
])
const dividedSubtasks = ref<DividedSubtaskResult[]>([])
const dividedRunning = ref(false)

// Global & per-chat custom instructions
const globalInstructions = ref<UserInstructions | null>(null)
const chatInstructionOverride = ref('')
const chatInstructionsDisabled = ref(false)

// Streaming & activity state
const streaming = ref(false)
const activeTurnId = ref('')
const abortController = ref<AbortController | null>(null)
const activityEvents = ref<ActivityEventItem[]>([])
const unsavedSession = ref(false)
const savingUnsaved = ref(false)

// Shared project live presence & live-watch (opt-in, shared projects only)
const { user } = useAuth()
const isSharedProject = ref(false)
const presenceMembers = ref<ProjectPresenceMember[]>([])
const hideMyPresence = ref(false)
let presenceTimer: ReturnType<typeof setInterval> | null = null

async function syncPresence() {
  if (!activeProjectId.value) return
  try {
    await api.request(`/v1/projects/${encodeURIComponent(activeProjectId.value)}/presence`, {
      method: 'PUT',
      body: {
        conversation_id: activeConversationId.value || '',
        activity: streaming.value ? 'prompting' : 'viewing',
        hidden: hideMyPresence.value,
      },
    })
    const res = await api.request<{ shared: boolean; members?: ProjectPresenceMember[] }>(
      `/v1/projects/${encodeURIComponent(activeProjectId.value)}/presence`,
    )
    isSharedProject.value = Boolean(res.shared)
    presenceMembers.value = res.members ?? []
  } catch {
    isSharedProject.value = false
    presenceMembers.value = []
  }
}

async function watchSharedConversation(conversationId: string) {
  if (!conversationId) return
  await openConversation(conversationId)
  // Reattach to live SSE stream if another member has an active turn in this shared conversation.
  try {
    const resp = await fetch(
      api.resolveUrl(`/v1/chat/conversations/${encodeURIComponent(conversationId)}/active?stream=1`),
      { credentials: 'include' },
    )
    if (!resp.ok || !resp.body) return
    const reader = resp.body.getReader()
    const decoder = new TextDecoder()
    let buf = ''
    let liveMsg: ChatMessage | null = null
    while (true) {
      const { value, done } = await reader.read()
      if (done) break
      buf += decoder.decode(value, { stream: true })
      const lines = buf.split(/\r?\n/)
      buf = lines.pop() ?? ''
      let curEv = ''
      for (const line of lines) {
        if (line.startsWith('event:')) curEv = line.slice(6).trim()
        else if (line.startsWith('data:')) {
          try {
            const payload = JSON.parse(line.slice(5).trim())
            if (curEv === 'text_delta') {
              if (!liveMsg) {
                liveMsg = { id: `watch-${Date.now()}`, role: 'assistant', content: '' }
                messages.value.push(liveMsg)
              }
              liveMsg.content += String(payload.delta ?? '')
            } else if (curEv === 'final') {
              await openConversation(conversationId)
            }
          } catch {
            // ignore
          }
        }
      }
    }
  } catch {
    // Ignore stream close
  }
}

// Pending follow-ups & draft attachments
const pendingFollowUps = ref<PendingFollowUp[]>([])
const queuePaused = ref(false)
const draftAttachments = ref<AttachmentRef[]>([])

// Manual compaction preview modal
const compactModalOpen = ref(false)
const compactLoading = ref(false)
const compactApplying = ref(false)
const compactPreview = ref<{
  covered_until_message_id: string
  proposed_summary: string
  retained_turns?: number
  tokens_before?: number
  tokens_after?: number
} | null>(null)

const onlineConnectors = computed(() => connectors.value.filter(c => c.connected && c.healthy))

const allAvailableTools = computed(() => {
  const list: Array<{ key: string; serverId: string; toolName: string; connectorId: string; label: string }> = []
  for (const srv of mcpServers.value) {
    for (const t of srv.tools ?? []) {
      list.push({
        key: `${srv.connector_id}::${srv.server_id}::${t.name}`,
        serverId: srv.server_id,
        toolName: t.name,
        connectorId: srv.connector_id,
        label: `${srv.name || srv.server_id} / ${t.name}`,
      })
    }
  }
  return list
})

const effectiveInstructionsPreview = computed(() => {
  if (chatInstructionsDisabled.value) return 'Disabled for this chat'
  const parts: string[] = []
  if (globalInstructions.value?.enabled) {
    if (globalInstructions.value.background) parts.push(globalInstructions.value.background)
    if (globalInstructions.value.tone) parts.push(globalInstructions.value.tone)
    if (globalInstructions.value.guidance) parts.push(globalInstructions.value.guidance)
  }
  if (chatInstructionOverride.value.trim()) {
    parts.push(`Chat override: ${chatInstructionOverride.value.trim()}`)
  }
  const combined = parts.join(' · ')
  return combined.length > 140 ? `${combined.slice(0, 140)}…` : combined
})

function highlightSnippetParts(snippet: string, query: string): Array<{ text: string; match: boolean }> {
  const q = query.trim()
  if (!q) return [{ text: snippet, match: false }]
  const escaped = q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const regex = new RegExp(`(${escaped})`, 'gi')
  return snippet.split(regex).filter(Boolean).map(part => ({
    text: part,
    match: part.toLowerCase() === q.toLowerCase(),
  }))
}

async function loadConversations() {
  loadingConversations.value = true
  try {
    const res = await api.request<{ conversations?: ConversationSummary[] } | ConversationSummary[]>(
      '/v1/chat/conversations',
      { query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined },
    )
    conversations.value = Array.isArray(res) ? res : (res.conversations ?? [])
  } catch {
    conversations.value = []
  } finally {
    loadingConversations.value = false
  }
}

async function openConversation(conversationId: string) {
  activeConversationId.value = conversationId
  mobileHistoryOpen.value = false
  unsavedSession.value = false
  activityEvents.value = []
  try {
    const detail = await api.request<ConversationDetail>(
      `/v1/chat/conversations/${encodeURIComponent(conversationId)}`,
      { query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined },
    )
    messages.value = detail.messages ?? []
    checkpoints.value = detail.checkpoints ?? []
    chatInstructionOverride.value = detail.conversation?.instruction_override ?? ''
    chatInstructionsDisabled.value = Boolean(detail.conversation?.instructions_disabled)
    if (detail.conversation?.connector_id) {
      selectedConnectorId.value = detail.conversation.connector_id
    }
    if (detail.conversation?.model) {
      selectedModel.value = detail.conversation.model
    }
  } catch (e) {
    toast.add({
      title: 'Could not open conversation',
      description: e instanceof Error ? e.message : 'Storage may be offline.',
      color: 'warning',
    })
  }
}

function startNewChat() {
  activeConversationId.value = ''
  messages.value = []
  checkpoints.value = []
  activityEvents.value = []
  chatInstructionOverride.value = ''
  chatInstructionsDisabled.value = false
  unsavedSession.value = isLocalOffline.value
  mobileHistoryOpen.value = false
}

async function deleteConversation(conversationId: string) {
  try {
    await api.request(`/v1/chat/conversations/${encodeURIComponent(conversationId)}`, {
      method: 'DELETE',
      query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined,
    })
    if (activeConversationId.value === conversationId) {
      startNewChat()
    }
    await loadConversations()
    toast.add({ title: 'Conversation deleted', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Delete failed', description: String(e), color: 'error' })
  }
}

async function runSearch() {
  const q = searchQuery.value.trim()
  if (!q) {
    searchHits.value = []
    return
  }
  searching.value = true
  try {
    const res = await api.request<{ hits?: ChatSearchHit[] }>('/v1/chat/search', {
      query: { q, project_id: activeProjectId.value || undefined },
    })
    searchHits.value = res.hits ?? []
  } catch {
    searchHits.value = []
  } finally {
    searching.value = false
  }
}

async function refreshRoutePreview() {
  if (!selectedModel.value) {
    routePreview.value = null
    return
  }
  try {
    routePreview.value = await api.request<RoutePreviewResponse>('/v1/routing/preview', {
      method: 'POST',
      body: {
        connector_id: selectedConnectorId.value || 'auto',
        model: selectedModel.value,
      },
    })
  } catch {
    routePreview.value = null
  }
}

function applyLoadedSuggestion() {
  const sug = routePreview.value?.decision?.loaded_suggestion
  if (!sug) return
  selectedConnectorId.value = sug.connector_id
  selectedModel.value = sug.model
}

async function runDividedWork() {
  if (!dividedPrompt.value.trim()) return
  const roles = dividedRoles.value
    .filter(r => r.name.trim() && (r.model.trim() || selectedModel.value))
    .map(r => ({
      ...r,
      model: r.model.trim() || selectedModel.value,
      connector_id: r.connector_id || 'auto',
    }))
  if (roles.length === 0) {
    toast.add({ title: 'Assign at least one model to a role', color: 'warning' })
    return
  }

  const turnId = `div-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`
  activeTurnId.value = turnId
  dividedRunning.value = true
  dividedSubtasks.value = roles.map(r => ({
    role: r.name,
    connector_id: r.connector_id,
    model: r.model,
    status: 'running',
  }))

  const ctrl = new AbortController()
  abortController.value = ctrl

  try {
    await api.streamSSE(
      '/v1/chat/divided',
      {
        turn_id: turnId,
        mode: dividedMode.value,
        prompt: dividedPrompt.value.trim(),
        roles,
      },
      (ev) => {
        let payload: Record<string, any> = {}
        try {
          payload = JSON.parse(ev.data)
        } catch {
          return
        }
        if (ev.event === 'subtask_finished' || ev.event === 'subtask_failed' || ev.event === 'subtask_cancelled') {
          const idx = Number(payload.index ?? -1)
          const sub = dividedSubtasks.value[idx]
          if (sub) {
            sub.status = ev.event === 'subtask_finished' ? 'completed' : ev.event === 'subtask_cancelled' ? 'cancelled' : 'failed'
            sub.connector_id = payload.connector_id || sub.connector_id
            sub.device_name = payload.device_name
            sub.output = payload.output
            sub.error = payload.error
            sub.duration_ms = payload.duration_ms
          }
        } else if (ev.event === 'final') {
          if (Array.isArray(payload.subtasks)) {
            dividedSubtasks.value = payload.subtasks
          }
          messages.value.push(
            {
              id: `div-u-${turnId}`,
              role: 'user',
              content: `[Divided ${dividedMode.value}] ${dividedPrompt.value.trim()}`,
              created_at: new Date().toISOString(),
            },
            {
              id: `div-a-${turnId}`,
              role: 'assistant',
              content: String(payload.final_answer || ''),
              actual_route: {
                connector_id: String(payload.final_connector_id || ''),
                model: String(payload.final_model || ''),
                mode: `divided:${dividedMode.value}`,
              },
              created_at: new Date().toISOString(),
            },
          )
        }
      },
      ctrl.signal,
    )
  } catch (e) {
    if ((e as Error)?.name !== 'AbortError') {
      toast.add({ title: 'Divided task failed', description: String(e), color: 'error' })
    }
  } finally {
    dividedRunning.value = false
    abortController.value = null
    activeTurnId.value = ''
  }
}

async function loadModelsForConnector(connectorId: string) {
  if (!connectorId || connectorId === 'auto') {
    const seen = new Map<string, OllamaModelInfo>()
    for (const c of onlineConnectors.value) {
      for (const m of c.capabilities?.ollama?.models ?? []) {
        const info: OllamaModelInfo = typeof m === 'string' ? { name: m } : m
        if (info.name && !seen.has(info.name)) {
          seen.set(info.name, info)
        }
      }
    }
    availableModels.value = Array.from(seen.values())
    if (!selectedModel.value && availableModels.value.length > 0) {
      selectedModel.value = availableModels.value[0]?.name ?? ''
    }
    await refreshRoutePreview()
    return
  }
  try {
    const res = await api.request<{ items?: OllamaModelInfo[]; models?: OllamaModelInfo[] } | OllamaModelInfo[]>(
      `/v1/connectors/${encodeURIComponent(connectorId)}/models`,
    )
    availableModels.value = Array.isArray(res) ? res : (res.items ?? res.models ?? [])
    if (!selectedModel.value && availableModels.value.length > 0) {
      selectedModel.value = availableModels.value[0]?.name ?? ''
    }
  } catch {
    availableModels.value = []
  }
  await refreshRoutePreview()
}

async function loadMetadata() {
  const [mcpRes, instRes] = await Promise.allSettled([
    api.request<{ items?: MCPServerRecord[]; servers?: MCPServerRecord[] } | MCPServerRecord[]>('/v1/mcp/servers'),
    api.request<UserInstructions>('/v1/chat/instructions'),
  ])
  if (mcpRes.status === 'fulfilled') {
    mcpServers.value = Array.isArray(mcpRes.value) ? mcpRes.value : (mcpRes.value.items ?? mcpRes.value.servers ?? [])
  }
  if (instRes.status === 'fulfilled') {
    globalInstructions.value = instRes.value
  }
}

function pushActivity(kind: ActivityEventItem['kind'], label: string, detail?: string, status?: ActivityEventItem['status']) {
  activityEvents.value.push({
    id: `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    kind,
    label,
    detail,
    status,
    timestamp: new Date().toISOString(),
  })
}

async function sendMessage(content: string) {
  if (!selectedConnectorId.value || !selectedModel.value) {
    toast.add({
      title: 'Select a connector and model first',
      description: 'Connect an online Ollama machine on the Devices page or pick one in the header.',
      color: 'warning',
    })
    return
  }

  const turnId = `turn-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
  activeTurnId.value = turnId
  streaming.value = true
  activityEvents.value = []

  const attachmentsToSend = [...draftAttachments.value]
  draftAttachments.value = []

  const userMsg: ChatMessage = {
    id: `local-u-${turnId}`,
    turn_id: turnId,
    role: 'user',
    content,
    attachments: attachmentsToSend,
    created_at: new Date().toISOString(),
  }
  const assistantMsg: ChatMessage = {
    id: `local-a-${turnId}`,
    turn_id: turnId,
    role: 'assistant',
    content: '',
    tool_calls: [],
    created_at: new Date().toISOString(),
  }
  messages.value.push(userMsg, assistantMsg)

  const allowedTools = selectedToolKeys.value
    .map(k => allAvailableTools.value.find(t => t.key === k))
    .filter((t): t is NonNullable<typeof t> => Boolean(t))
    .map(t => ({
      server_id: t.serverId,
      tool_name: t.toolName,
      connector_id: t.connectorId,
    }))

  const ctrl = new AbortController()
  abortController.value = ctrl

  const endpoint = activeConversationId.value && !unsavedSession.value
    ? `/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/messages`
    : '/v1/chat/stream'

  const body: Record<string, unknown> = {
    project_id: activeProjectId.value || undefined,
    conversation_id: activeConversationId.value || undefined,
    turn_id: turnId,
    connector_id: selectedConnectorId.value,
    model: selectedModel.value,
    content,
    attachments: attachmentsToSend,
    allowed_tools: allowedTools,
    instruction_override: chatInstructionOverride.value.trim() || undefined,
    instructions_disabled: chatInstructionsDisabled.value,
  }

  if (isLocalOffline.value || unsavedSession.value) {
    body.ephemeral_messages = messages.value
      .slice(0, -2)
      .map(m => ({ role: m.role, content: m.content }))
  }

  try {
    await api.streamSSE(
      endpoint,
      body,
      (ev) => {
        let payload: Record<string, any> = {}
        try {
          payload = JSON.parse(ev.data)
        } catch {
          payload = { text: ev.data }
        }

        if (ev.event === 'connection_selected') {
          const conn = connectors.value.find(c => c.id === payload.connector_id)
          activeRoute.value = {
            connectorId: payload.connector_id || selectedConnectorId.value,
            connectorName: conn?.device_name || payload.connector_id || selectedConnectorId.value,
            model: payload.model || selectedModel.value,
          }
          if (payload.unsaved) {
            unsavedSession.value = true
          }
          pushActivity('connection', 'Connected to model', `${activeRoute.value.connectorName} · ${activeRoute.value.model}`, 'completed')
        } else if (ev.event === 'status') {
          pushActivity('status', String(payload.state || 'working').replace(/_/g, ' '), payload.detail, 'running')
        } else if (ev.event === 'text_delta') {
          assistantMsg.content += String(payload.delta ?? payload.content ?? '')
        } else if (ev.event === 'tool_started') {
          assistantMsg.tool_calls?.push({
            server_id: payload.server_id || '',
            tool_name: payload.tool_name || '',
            connector_id: payload.connector_id,
            status: 'started',
          })
          pushActivity('tool', `Calling tool ${payload.server_id}/${payload.tool_name}`, undefined, 'running')
        } else if (ev.event === 'tool_finished' || ev.event === 'tool_failed') {
          const failed = ev.event === 'tool_failed'
          const existing = assistantMsg.tool_calls?.find(
            tc => tc.server_id === payload.server_id && tc.tool_name === payload.tool_name && tc.status === 'started',
          )
          if (existing) {
            existing.status = failed ? 'failed' : 'finished'
            existing.summary = payload.error || payload.summary
          }
          pushActivity(
            'tool',
            failed ? `Tool failed: ${payload.tool_name}` : `Tool finished: ${payload.tool_name}`,
            payload.error,
            failed ? 'failed' : 'completed',
          )
        } else if (ev.event === 'compaction') {
          const cpStatus = payload.status === 'failed'
            ? 'failed'
            : payload.status === 'running'
              ? 'running'
              : 'completed'
          pushActivity('compaction', `Context compaction ${cpStatus}`, payload.error, cpStatus)
          if (payload.checkpoint) {
            checkpoints.value.push(payload.checkpoint)
          } else if (cpStatus === 'failed') {
            checkpoints.value.push({
              id: `cp-err-${Date.now()}`,
              conversation_id: activeConversationId.value,
              revision: checkpoints.value.length + 1,
              trigger: 'auto',
              status: 'failed',
              covered_until_message_id: '',
              summary: '',
              error: payload.error || 'Automatic compaction failed',
              created_at: new Date().toISOString(),
            })
          }
        } else if (ev.event === 'cancelled') {
          assistantMsg.interrupted = true
          pushActivity('cancelled', 'Generation stopped by user', undefined, 'completed')
        } else if (ev.event === 'error') {
          pushActivity('error', 'Error', payload.error || payload.message || 'Streaming error', 'failed')
        } else if (ev.event === 'final') {
          if (payload.conversation_id && !payload.unsaved) {
            activeConversationId.value = payload.conversation_id
          }
          if (payload.unsaved) {
            unsavedSession.value = true
          }
          if (payload.metrics || payload.tokens_per_second !== undefined) {
            assistantMsg.metrics = payload.metrics ?? {
              tokens_per_second: payload.tokens_per_second,
              eval_count: payload.eval_count,
              prompt_eval_count: payload.prompt_eval_count,
              rolling_avg_tps: payload.rolling_avg_tps,
              rolling_sample_count: payload.rolling_sample_count,
            }
          }
          if (payload.actual_route) {
            assistantMsg.actual_route = payload.actual_route
          }
          pushActivity('status', 'Completed', undefined, 'completed')
        }
      },
      ctrl.signal,
    )

    if (!unsavedSession.value) {
      await loadConversations()
    }
    // Sequential FIFO dispatch: send exactly one next queued follow-up after a successful reply.
    if (!assistantMsg.interrupted && !queuePaused.value && pendingFollowUps.value.length > 0) {
      const next = pendingFollowUps.value.shift()
      if (next) {
        if (next.attachments?.length) {
          draftAttachments.value = [...next.attachments]
        }
        nextTick(() => sendMessage(next.content))
      }
    } else if (assistantMsg.interrupted && pendingFollowUps.value.length > 0) {
      queuePaused.value = true
    }
  } catch (e) {
    if (pendingFollowUps.value.length > 0) {
      queuePaused.value = true
    }
    if ((e as Error)?.name !== 'AbortError') {
      pushActivity('error', 'Stream failed', e instanceof Error ? e.message : String(e), 'failed')
      toast.add({
        title: 'Chat stream error',
        description: e instanceof Error ? e.message : String(e),
        color: 'error',
      })
    }
  } finally {
    streaming.value = false
    abortController.value = null
    activeTurnId.value = ''
  }
}

async function stopGeneration() {
  const turn = activeTurnId.value
  abortController.value?.abort()
  if (turn) {
    try {
      await api.request(`/v1/chat/turns/${encodeURIComponent(turn)}/cancel`, { method: 'POST' })
    } catch {
      // Upstream already aborted.
    }
  }
}

// Pending follow-up queue handlers (editable while streaming; FIFO sequential dispatch)
async function queueFollowUp(content: string) {
  const localItem: PendingFollowUp = {
    id: `fu-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
    content,
    attachments: [...draftAttachments.value],
    connector_id: selectedConnectorId.value,
    model: selectedModel.value,
    status: queuePaused.value ? 'paused' : 'waiting',
    createdAt: new Date().toISOString(),
  }
  draftAttachments.value = []
  if (activeConversationId.value && !unsavedSession.value && !isLocalOffline.value) {
    try {
      const saved = await api.request<PendingFollowUp>(
        `/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue`,
        {
          method: 'POST',
          body: {
            project_id: activeProjectId.value || undefined,
            content,
            attachments: localItem.attachments,
            connector_id: selectedConnectorId.value,
            model: selectedModel.value,
          },
        },
      )
      pendingFollowUps.value.push({ ...localItem, id: saved.id, turn_id: saved.turn_id })
      return
    } catch {
      // Fall back to session queue if offline.
    }
  }
  pendingFollowUps.value.push(localItem)
}

async function pauseFollowUpQueue() {
  queuePaused.value = true
  if (activeConversationId.value && !unsavedSession.value) {
    await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue/pause`, { method: 'POST' }).catch(() => {})
  }
}

async function resumeFollowUpQueue() {
  queuePaused.value = false
  if (activeConversationId.value && !unsavedSession.value) {
    await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue/resume`, { method: 'POST' }).catch(() => {})
  }
  if (!streaming.value && pendingFollowUps.value.length > 0) {
    const next = pendingFollowUps.value.shift()
    if (next) sendMessage(next.content)
  }
}

async function clearFollowUpQueue() {
  pendingFollowUps.value = []
  queuePaused.value = false
  if (activeConversationId.value && !unsavedSession.value) {
    await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue`, { method: 'DELETE' }).catch(() => {})
  }
}

function updateFollowUp(id: string, content: string) {
  const item = pendingFollowUps.value.find(i => i.id === id)
  if (item) item.content = content
}

function removeFollowUp(id: string) {
  pendingFollowUps.value = pendingFollowUps.value.filter(i => i.id !== id)
}

function moveFollowUp(index: number, direction: -1 | 1) {
  const target = index + direction
  if (target < 0 || target >= pendingFollowUps.value.length) return
  const copy = [...pendingFollowUps.value]
  const [moved] = copy.splice(index, 1)
  if (moved) {
    copy.splice(target, 0, moved)
    pendingFollowUps.value = copy
  }
}

// Manual compaction preview & apply
async function openCompactPreview() {
  if (!activeConversationId.value) {
    toast.add({ title: 'Save or start a persisted conversation before compacting', color: 'warning' })
    return
  }
  compactModalOpen.value = true
  compactLoading.value = true
  compactPreview.value = null
  try {
    compactPreview.value = await api.request(
      `/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/compact/preview`,
      {
        method: 'POST',
        body: { project_id: activeProjectId.value || undefined, keep_recent: 4 },
      },
    )
  } catch (e) {
    toast.add({ title: 'Compaction preview failed', description: String(e), color: 'error' })
    compactModalOpen.value = false
  } finally {
    compactLoading.value = false
  }
}

async function applyCompact() {
  if (!activeConversationId.value || !compactPreview.value) return
  compactApplying.value = true
  try {
    const res = await api.request<{ checkpoint?: CompactionCheckpoint }>(
      `/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/compact/apply`,
      {
        method: 'POST',
        body: {
          project_id: activeProjectId.value || undefined,
          covered_until_message_id: compactPreview.value.covered_until_message_id,
          summary: compactPreview.value.proposed_summary,
          model: selectedModel.value,
          connector_id: selectedConnectorId.value,
        },
      },
    )
    if (res.checkpoint) {
      checkpoints.value.push(res.checkpoint)
    } else {
      await openConversation(activeConversationId.value)
    }
    compactModalOpen.value = false
    toast.add({ title: 'Compaction checkpoint saved', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Compaction apply failed', description: String(e), color: 'error' })
  } finally {
    compactApplying.value = false
  }
}

// Save recovered unsaved browser session after local data store reconnects
async function saveRecoveredUnsavedSession() {
  savingUnsaved.value = true
  try {
    const created = await api.request<ConversationSummary>('/v1/chat/conversations', {
      method: 'POST',
      body: {
        project_id: activeProjectId.value || undefined,
        title: messages.value[0]?.content.slice(0, 48) || 'Recovered session',
        model: selectedModel.value,
        connector_id: selectedConnectorId.value,
      },
    })
    activeConversationId.value = created.id
    unsavedSession.value = false
    await loadConversations()
    toast.add({ title: 'Session saved to local data store', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Could not save session', description: String(e), color: 'error' })
  } finally {
    savingUnsaved.value = false
  }
}

watch(selectedConnectorId, (id) => {
  loadModelsForConnector(id)
})

watch(selectedModel, () => {
  refreshRoutePreview()
})

watch(activeProjectId, () => {
  startNewChat()
  loadConversations()
  syncPresence()
})

watch([activeConversationId, streaming, hideMyPresence], () => {
  syncPresence()
})

onBeforeUnmount(() => {
  if (presenceTimer) clearInterval(presenceTimer)
})

onMounted(async () => {
  await Promise.allSettled([refreshConnectors(), refreshWorkspaces(), loadMetadata()])
  await loadConversations()
  await syncPresence()
  if (import.meta.client) {
    presenceTimer = setInterval(() => { syncPresence() }, 15000)
  }

  if (!selectedConnectorId.value && onlineConnectors.value.length > 0) {
    selectedConnectorId.value = onlineConnectors.value[0]?.id ?? ''
  }

  // Pick up file attached from /files browser if present.
  const pendingAttach = useState<ConnectorFileEntry | null>('lma-pending-file-attach', () => null)
  if (pendingAttach.value) {
    draftAttachments.value.push({
      file_id: pendingAttach.value.id,
      connector_id: pendingAttach.value.connector_id,
      name: pendingAttach.value.name,
      content_type: pendingAttach.value.content_type || 'application/octet-stream',
      size_bytes: pendingAttach.value.size_bytes,
      path: pendingAttach.value.path,
      auth_state: 'permitted',
    })
    pendingAttach.value = null
  }
})
</script>

<template>
  <div class="flex-1 flex min-h-0 max-w-[1600px] w-full mx-auto">
    <!-- Left Sidebar (Desktop) -->
    <aside class="hidden lg:flex w-72 shrink-0 flex-col border-r border-muted bg-elevated/60 p-3 gap-3">
      <WorkspaceProjectSwitcher />

      <UButton
        color="primary"
        block
        icon="i-lucide-plus"
        label="New chat"
        @click="startNewChat"
      />

      <!-- Chat search -->
      <form class="flex gap-1.5" @submit.prevent="runSearch">
        <UInput
          v-model="searchQuery"
          size="xs"
          icon="i-lucide-search"
          placeholder="Search chats…"
          class="flex-1"
          aria-label="Search chat messages"
        />
        <UButton
          v-if="searchQuery"
          type="button"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          aria-label="Clear search"
          @click="searchQuery = ''; searchHits = []"
        />
      </form>

      <!-- Search results with highlighted snippets -->
      <div v-if="searchHits.length > 0" class="space-y-1.5 overflow-y-auto max-h-56 border-b border-muted pb-2">
        <p class="text-[11px] font-semibold uppercase tracking-wide text-muted px-1">
          Search hits ({{ searchHits.length }})
        </p>
        <button
          v-for="hit in searchHits"
          :key="`${hit.conversation_id}-${hit.message_id}`"
          type="button"
          class="w-full text-left rounded-md p-2 text-xs hover:bg-muted transition-colors"
          @click="openConversation(hit.conversation_id)"
        >
          <p class="font-medium text-highlighted truncate">{{ hit.conversation_title || 'Conversation' }}</p>
          <p class="text-muted line-clamp-2 mt-0.5">
            <template v-for="(seg, idx) in highlightSnippetParts(hit.snippet, searchQuery)" :key="idx">
              <mark v-if="seg.match" class="rounded bg-primary/20 text-highlighted px-0.5">{{ seg.text }}</mark>
              <span v-else>{{ seg.text }}</span>
            </template>
          </p>
        </button>
      </div>

      <!-- Conversation list -->
      <div class="flex-1 overflow-y-auto space-y-1" aria-label="Chat history">
        <p v-if="loadingConversations" class="text-xs text-muted px-2 py-3">Loading conversations…</p>
        <p v-else-if="conversations.length === 0" class="text-xs text-muted px-2 py-3">
          No saved chats in this project yet.
        </p>
        <div
          v-for="conv in conversations"
          :key="conv.id"
          class="group flex items-center justify-between gap-1 rounded-md px-2 py-1.5 text-xs transition-colors"
          :class="activeConversationId === conv.id ? 'bg-accented font-medium text-highlighted' : 'hover:bg-muted text-default'"
        >
          <button
            type="button"
            class="flex-1 text-left truncate focus-visible:outline-2 focus-visible:outline-primary rounded"
            @click="openConversation(conv.id)"
          >
            {{ conv.title || 'Untitled chat' }}
          </button>
          <UButton
            size="xs"
            color="error"
            variant="ghost"
            icon="i-lucide-trash-2"
            class="opacity-0 group-hover:opacity-100 focus:opacity-100"
            aria-label="Delete conversation"
            @click="deleteConversation(conv.id)"
          />
        </div>
      </div>
    </aside>

    <!-- Mobile Chat History Slideover -->
    <USlideover v-model:open="mobileHistoryOpen" side="left" title="Project & Chat History">
      <template #body>
        <div class="space-y-3">
          <WorkspaceProjectSwitcher />
          <UButton color="primary" block icon="i-lucide-plus" label="New chat" @click="startNewChat" />
          <div class="space-y-1">
            <button
              v-for="conv in conversations"
              :key="conv.id"
              type="button"
              class="w-full text-left rounded-md px-2.5 py-2 text-xs hover:bg-muted"
              :class="{ 'bg-accented font-medium': activeConversationId === conv.id }"
              @click="openConversation(conv.id)"
            >
              {{ conv.title || 'Untitled chat' }}
            </button>
          </div>
        </div>
      </template>
    </USlideover>

    <!-- Main Chat Area -->
    <section class="flex-1 flex flex-col min-w-0 min-h-0">
      <!-- Chat Toolbar: compact 1-row toggle on mobile; full controls on sm+ or when expanded -->
      <div class="border-b border-muted bg-elevated/40 px-3 sm:px-5 py-2 sm:py-2.5 space-y-2">
        <!-- Mobile compact header row -->
        <div class="flex sm:hidden items-center justify-between gap-2">
          <div class="flex items-center gap-2 min-w-0">
            <UButton
              icon="i-lucide-panel-left"
              color="neutral"
              variant="outline"
              size="xs"
              aria-label="Open chat history"
              @click="mobileHistoryOpen = true"
            />
            <button
              type="button"
              class="min-w-0 text-left flex items-center gap-1.5 text-xs truncate"
              @click="mobileControlsOpen = !mobileControlsOpen"
            >
              <span class="font-mono font-medium text-highlighted truncate">
                {{ selectedModel || 'Select model' }}
              </span>
              <UBadge v-if="selectedToolKeys.length > 0" color="primary" variant="soft" size="xs">
                {{ selectedToolKeys.length }} tools
              </UBadge>
              <UBadge v-if="unsavedSession || isLocalOffline" color="warning" variant="soft" size="xs">
                Unsaved
              </UBadge>
            </button>
          </div>
          <UButton
            size="xs"
            :color="mobileControlsOpen ? 'primary' : 'neutral'"
            :variant="mobileControlsOpen ? 'soft' : 'outline'"
            icon="i-lucide-sliders-horizontal"
            :trailing-icon="mobileControlsOpen ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
            label="Model &amp; tools"
            @click="mobileControlsOpen = !mobileControlsOpen"
          />
        </div>

        <!-- Full controls: always visible on sm+, collapsible on mobile -->
        <div
          class="flex-wrap items-center justify-between gap-2"
          :class="mobileControlsOpen ? 'flex' : 'hidden sm:flex'"
        >
          <div class="flex flex-wrap items-center gap-2 min-w-0">
            <UButton
              class="hidden sm:inline-flex lg:hidden"
              icon="i-lucide-panel-left"
              color="neutral"
              variant="outline"
              size="xs"
              aria-label="Open chat history"
              @click="mobileHistoryOpen = true"
            />

            <select
              v-model="selectedConnectorId"
              aria-label="Select Ollama connector"
              class="rounded-md border border-default bg-elevated px-2.5 py-1 text-xs text-default max-w-48"
            >
              <option value="auto">Auto (best permitted)</option>
              <option v-for="c in connectors" :key="c.id" :value="c.id">
                {{ c.device_name || c.id }} {{ c.connected ? '' : '(Offline)' }}
              </option>
            </select>

            <select
              v-model="selectedModel"
              aria-label="Select model"
              class="rounded-md border border-default bg-elevated px-2.5 py-1 text-xs font-mono text-default max-w-48"
            >
              <option value="" disabled>Select model…</option>
              <option v-for="m in availableModels" :key="m.name" :value="m.name">
                {{ m.name }}
              </option>
            </select>

            <!-- MCP tool allowlist -->
            <UPopover :content="{ align: 'start', sideOffset: 6 }">
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-wrench"
                :label="`Tools (${selectedToolKeys.length})`"
              />
              <template #content>
                <div class="w-72 p-3 space-y-2">
                  <p class="text-xs font-semibold text-highlighted">Allowed MCP tools for this chat</p>
                  <p v-if="allAvailableTools.length === 0" class="text-xs text-muted">
                    No MCP tools available. Configure servers in <NuxtLink to="/mcp" class="text-primary underline">MCP</NuxtLink>.
                  </p>
                  <div v-else class="space-y-1.5 max-h-56 overflow-y-auto">
                    <label
                      v-for="tool in allAvailableTools"
                      :key="tool.key"
                      class="flex items-center gap-2 text-xs text-default cursor-pointer"
                    >
                      <input
                        v-model="selectedToolKeys"
                        type="checkbox"
                        :value="tool.key"
                        class="rounded border-default"
                      >
                      <span class="truncate">{{ tool.label }}</span>
                    </label>
                  </div>
                </div>
              </template>
            </UPopover>

            <!-- Per-chat Custom Instructions override/disable -->
            <UPopover :content="{ align: 'start', sideOffset: 6 }">
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-sliders-horizontal"
                label="Instructions"
              />
              <template #content>
                <div class="w-80 p-3.5 space-y-3">
                  <div class="flex items-center justify-between">
                    <p class="text-xs font-semibold text-highlighted">Per-chat instructions</p>
                    <USwitch v-model="chatInstructionsDisabled" label="Disable" size="xs" />
                  </div>
                  <UTextarea
                    v-model="chatInstructionOverride"
                    :disabled="chatInstructionsDisabled"
                    :rows="3"
                    size="xs"
                    placeholder="Optional instruction override for this conversation…"
                    class="w-full"
                  />
                  <NuxtLink to="/settings?tab=instructions" class="block text-xs text-primary hover:underline">
                    Edit global custom instructions →
                  </NuxtLink>
                </div>
              </template>
            </UPopover>
          </div>

          <div class="flex flex-wrap items-center gap-2">
            <UBadge v-if="unsavedSession || isLocalOffline" color="warning" variant="soft" size="xs" class="hidden sm:inline-flex">
              Unsaved session
            </UBadge>
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-git-branch"
              label="Divided work"
              @click="dividedModalOpen = true"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-layers"
              label="Compact now"
              :disabled="!activeConversationId || unsavedSession"
              @click="openCompactPreview"
            />
          </div>
        </div>
      </div>

      <!-- Effective route preview & optional faster loaded-model suggestion -->
      <div
        v-if="routePreview"
        class="border-b border-muted bg-muted/25 px-3 sm:px-5 py-1.5 flex-wrap items-center justify-between gap-2 text-xs"
        :class="mobileControlsOpen || routePreview.decision.loaded_suggestion ? 'flex' : 'hidden sm:flex'"
      >
        <span class="text-muted">
          <span class="font-medium text-default">Effective route:</span>
          {{ routePreview.decision.reason }}
        </span>
        <UButton
          v-if="routePreview.decision.loaded_suggestion"
          size="xs"
          color="primary"
          variant="soft"
          icon="i-lucide-zap"
          :label="`Switch to loaded ${routePreview.decision.loaded_suggestion.model} (${routePreview.decision.loaded_suggestion.device_name})`"
          @click="applyLoadedSuggestion"
        />
      </div>

      <!-- Shared project live presence bar (shared projects only) -->
      <div
        v-if="isSharedProject"
        class="border-b border-muted bg-elevated/30 px-3 sm:px-5 py-1.5 flex flex-wrap items-center justify-between gap-2 text-xs"
      >
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium text-highlighted flex items-center gap-1.5">
            <span class="size-2 rounded-full bg-success" aria-hidden="true" />
            Active in shared project:
          </span>
          <span v-if="presenceMembers.length === 0" class="text-muted">Only you right now</span>
          <div
            v-for="m in presenceMembers"
            :key="m.user_id"
            class="inline-flex items-center gap-1.5 rounded-full border border-muted bg-default px-2 py-0.5"
          >
            <UserAvatar :username="m.username" :avatar-url="m.avatar_url" size="xs" />
            <span class="font-medium text-default">{{ m.username }}</span>
            <span class="text-muted">
              {{ m.activity === 'prompting' ? 'asking model…' : 'viewing' }}
            </span>
            <UButton
              v-if="m.user_id !== user?.id && m.conversation_id"
              size="xs"
              color="primary"
              variant="link"
              :label="m.activity === 'prompting' ? 'Watch live' : 'Open'"
              @click="watchSharedConversation(m.conversation_id)"
            />
          </div>
        </div>

        <USwitch v-model="hideMyPresence" label="Appear offline" size="xs" />
      </div>

      <!-- Storage / offline / shared contributor notices -->
      <div class="px-3 sm:px-5 pt-3">
        <StorageModeBanner
          :has-unsaved-session="unsavedSession && messages.length > 0"
          :saving-unsaved="savingUnsaved"
          @save-unsaved="saveRecoveredUnsavedSession"
          @discard-unsaved="unsavedSession = false"
        />
      </div>

      <!-- Messages & Compaction timeline -->
      <div class="flex-1 overflow-y-auto px-3 sm:px-5 py-4 space-y-4">
        <div
          v-if="messages.length === 0"
          class="max-w-xl mx-auto my-10 text-center space-y-3 lma-panel p-6"
        >
          <div class="flex justify-center">
            <BrandMark size="lg" />
          </div>
          <h1 class="text-lg font-semibold text-highlighted">Start a local model chat</h1>
          <p class="text-xs text-muted">
            Select an online Ollama connector and model above. Messages stream directly from your local machine, with optional MCP tools and private local storage.
          </p>
          <div v-if="onlineConnectors.length === 0" class="pt-2">
            <UButton to="/devices" color="primary" size="sm" label="Connect a machine" />
          </div>
        </div>

        <!-- Render messages -->
        <article
          v-for="msg in messages"
          :key="msg.id"
          class="max-w-3xl mx-auto rounded-xl border p-4 space-y-2.5"
          :class="msg.role === 'user'
            ? 'border-primary/30 bg-accented/25'
            : 'border-muted bg-elevated'"
        >
          <div class="flex items-center justify-between gap-2 text-xs">
            <span class="font-semibold text-highlighted capitalize flex items-center gap-1.5">
              <UIcon
                :name="msg.role === 'user' ? 'i-lucide-user' : 'i-lucide-bot'"
                class="size-3.5 text-primary"
              />
              {{ msg.role }}
            </span>

            <div class="flex items-center gap-2 text-muted">
              <UBadge v-if="msg.actual_route?.model" color="neutral" variant="subtle" size="xs">
                {{ msg.actual_route.model }}{{ msg.actual_route.device_name ? ` · ${msg.actual_route.device_name}` : '' }}
              </UBadge>
              <UBadge v-if="msg.interrupted" color="warning" variant="soft" size="xs">
                Stopped
              </UBadge>
              <span v-if="msg.metrics?.tokens_per_second" title="Completed-turn generation speed">
                {{ msg.metrics.tokens_per_second.toFixed(1) }} tok/s
              </span>
              <span v-if="msg.metrics?.eval_count">
                · {{ msg.metrics.eval_count }} tokens
              </span>
            </div>
          </div>

          <MarkdownRenderer
            :content="msg.content || (streaming && msg.role === 'assistant' ? '…' : '')"
            :streaming="streaming && msg.id === messages[messages.length - 1]?.id"
          />

          <!-- Attached file cards -->
          <div v-if="msg.attachments && msg.attachments.length > 0" class="space-y-2 pt-1">
            <AttachmentCard
              v-for="att in msg.attachments"
              :key="att.file_id"
              :attachment="att"
            />
          </div>

          <!-- Tool calls summary -->
          <div v-if="msg.tool_calls && msg.tool_calls.length > 0" class="flex flex-wrap gap-1.5 pt-1">
            <UBadge
              v-for="(tc, idx) in msg.tool_calls"
              :key="idx"
              :color="tc.status === 'failed' ? 'error' : tc.status === 'finished' ? 'success' : 'primary'"
              variant="soft"
              size="xs"
            >
              {{ tc.server_id }}/{{ tc.tool_name }} ({{ tc.status }})
            </UBadge>
          </div>
        </article>

        <!-- Compaction checkpoints visible in timeline -->
        <div v-if="checkpoints.length > 0" class="max-w-3xl mx-auto space-y-2">
          <CompactionEventCard
            v-for="cp in checkpoints"
            :key="cp.id"
            :checkpoint="cp"
          />
        </div>

        <!-- Live activity timeline -->
        <div class="max-w-3xl mx-auto">
          <ActivityTimeline :events="activityEvents" :streaming="streaming" />
        </div>
      </div>

      <!-- Composer -->
      <div class="border-t border-muted bg-default px-3 sm:px-5 py-3">
        <div class="max-w-3xl mx-auto">
          <ChatComposer
            :streaming="streaming"
            :pending-follow-ups="pendingFollowUps"
            :queue-paused="queuePaused"
            :draft-attachments="draftAttachments"
            :effective-instructions-preview="effectiveInstructionsPreview"
            @send="sendMessage"
            @queue-follow-up="queueFollowUp"
            @update-follow-up="updateFollowUp"
            @remove-follow-up="removeFollowUp"
            @move-follow-up="moveFollowUp"
            @pause-queue="pauseFollowUpQueue"
            @resume-queue="resumeFollowUpQueue"
            @clear-queue="clearFollowUpQueue"
            @stop="stopGeneration"
            @remove-attachment="(fid) => draftAttachments = draftAttachments.filter(a => a.file_id !== fid)"
            @open-attach="navigateTo('/files')"
          />
        </div>
      </div>
    </section>

    <!-- Optional Divided Work Mode Modal -->
    <UModal v-model:open="dividedModalOpen" title="Divided Work Mode (Multi-Model)">
      <template #body>
        <div class="space-y-4 text-xs">
          <p class="text-muted">
            Split a task across explicit roles (e.g. Planner &amp; Reviewer) with per-role model/connector assignment, provenance tracking, and unified cancellation.
          </p>

          <div class="flex items-center gap-2">
            <span class="font-medium text-default">Execution mode:</span>
            <UButton
              size="xs"
              :color="dividedMode === 'sequential' ? 'primary' : 'neutral'"
              :variant="dividedMode === 'sequential' ? 'soft' : 'outline'"
              label="Sequential"
              @click="dividedMode = 'sequential'"
            />
            <UButton
              size="xs"
              :color="dividedMode === 'parallel' ? 'primary' : 'neutral'"
              :variant="dividedMode === 'parallel' ? 'soft' : 'outline'"
              label="Parallel"
              @click="dividedMode = 'parallel'"
            />
          </div>

          <UFormField label="Task prompt">
            <UTextarea
              v-model="dividedPrompt"
              :rows="2"
              placeholder="Describe the task to divide across models…"
              class="w-full"
            />
          </UFormField>

          <div class="space-y-2">
            <div
              v-for="(role, idx) in dividedRoles"
              :key="idx"
              class="rounded-lg border border-muted bg-muted/30 p-2.5 grid gap-2 sm:grid-cols-3"
            >
              <UInput v-model="role.name" size="xs" placeholder="Role name" aria-label="Role name" />
              <UInput v-model="role.model" size="xs" placeholder="Model (or current)" aria-label="Role model" />
              <select
                v-model="role.connector_id"
                aria-label="Role connector"
                class="rounded-md border border-default bg-default px-2 py-1 text-xs text-default"
              >
                <option value="auto">Auto connector</option>
                <option v-for="c in connectors" :key="c.id" :value="c.id">
                  {{ c.device_name || c.id }}
                </option>
              </select>
              <UInput
                v-model="role.prompt"
                size="xs"
                placeholder="Role instructions"
                class="sm:col-span-3"
                aria-label="Role instructions"
              />
            </div>
          </div>

          <!-- Subtask provenance trail -->
          <div v-if="dividedSubtasks.length > 0" class="space-y-1.5 border-t border-muted pt-3">
            <p class="font-semibold text-highlighted">Subtask provenance</p>
            <div
              v-for="(sub, idx) in dividedSubtasks"
              :key="idx"
              class="rounded border border-muted bg-default p-2 flex items-center justify-between gap-2"
            >
              <div>
                <p class="font-medium text-highlighted">{{ sub.role }} · <span class="font-mono">{{ sub.model }}</span></p>
                <p class="text-muted">{{ sub.device_name || sub.connector_id || 'auto' }}</p>
              </div>
              <UBadge
                :color="sub.status === 'completed' ? 'success' : sub.status === 'failed' ? 'error' : sub.status === 'cancelled' ? 'warning' : 'primary'"
                variant="soft"
                size="xs"
              >
                {{ sub.status }}
              </UBadge>
            </div>
          </div>

          <div class="flex justify-end gap-2 pt-2">
            <UButton
              v-if="dividedRunning"
              color="error"
              variant="soft"
              size="sm"
              label="Cancel all subtasks"
              @click="stopGeneration"
            />
            <UButton
              color="primary"
              size="sm"
              :loading="dividedRunning"
              label="Run divided task"
              @click="runDividedWork"
            />
          </div>
        </div>
      </template>
    </UModal>

    <!-- Manual Compaction Preview Modal -->
    <UModal v-model:open="compactModalOpen" title="Compact Conversation Context">
      <template #body>
        <div v-if="compactLoading" class="py-6 text-center text-xs text-muted">
          Generating checkpoint preview…
        </div>
        <div v-else-if="compactPreview" class="space-y-3 text-xs">
          <p class="text-muted">
            Review the proposed summary checkpoint below. Applying it reduces prompt tokens for future turns while keeping your full original transcript intact.
          </p>
          <div class="rounded-lg border border-muted bg-muted/40 p-3 max-h-64 overflow-y-auto">
            <MarkdownRenderer :content="compactPreview.proposed_summary" />
          </div>
          <div class="flex justify-end gap-2 pt-2">
            <UButton color="neutral" variant="ghost" label="Cancel" @click="compactModalOpen = false" />
            <UButton color="primary" :loading="compactApplying" label="Apply checkpoint" @click="applyCompact" />
          </div>
        </div>
      </template>
    </UModal>
  </div>
</template>
