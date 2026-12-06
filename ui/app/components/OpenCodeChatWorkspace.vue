<script setup lang="ts">
import type { ConnectorSummary } from '~/types/api'

interface ProposedEdit {
  id: string
  rel_path: string
  old_content: string
  new_content: string
  status: string
}
interface CommandApproval {
  id: string
  command: string
  args: string[]
  work_dir: string
  network_mode: string
  timeout_seconds: number
  status: string
  output?: string
}
interface OpenCodeSession {
  id: string
  repo_label: string
  status: string
  edits: Record<string, ProposedEdit>
  commands: Record<string, CommandApproval>
}

interface ActiveSessionRef {
  connector_id: string
  session_id: string
  repo_label: string
}

const props = withDefaults(defineProps<{
  connectors: ConnectorSummary[]
  refreshKey?: number
  placement?: 'inline' | 'side'
  minimized?: boolean
  activeSession?: ActiveSessionRef | null
}>(), {
  refreshKey: 0,
  placement: 'inline',
  minimized: false,
  activeSession: null,
})

const emit = defineEmits<{
  select: [session: ActiveSessionRef | null]
  send: [prompt: string]
  'update:minimized': [value: boolean]
  'update:placement': [value: 'inline' | 'side']
  close: []
}>()

const api = useApi()
const toast = useToast()
const selectedConnectorId = ref(props.activeSession?.connector_id || '')
const selectedRepoLabel = ref(props.activeSession?.repo_label || '')
const availableRepos = ref<string[]>([])
const sessions = ref<OpenCodeSession[]>([])
const session = ref<OpenCodeSession | null>(null)
const starting = ref(false)
const loading = ref(false)
const closing = ref(false)
const commandInput = ref('')
const requestingCommand = ref(false)
const userDisconnected = ref(false)

const codingConnectors = computed(() => props.connectors.filter(c =>
  c.connected && c.healthy && !c.shared && (c.capabilities?.opencode?.enabled || c.capabilities?.services?.includes('opencode')),
))

const pendingEditsCount = computed(() =>
  Object.values(session.value?.edits || {}).filter(e => e.status === 'proposed').length,
)
const pendingCommandsCount = computed(() =>
  Object.values(session.value?.commands || {}).filter(c => c.status === 'pending').length,
)

watch(codingConnectors, list => {
  if (props.activeSession?.connector_id && list.some(c => c.id === props.activeSession?.connector_id)) {
    selectedConnectorId.value = props.activeSession.connector_id
    return
  }
  if (!list.some(c => c.id === selectedConnectorId.value)) {
    selectedConnectorId.value = list[0]?.id || ''
  }
}, { immediate: true })

watch(() => session.value?.id, () => {
  emit('select', session.value && selectedConnectorId.value
    ? { connector_id: selectedConnectorId.value, session_id: session.value.id, repo_label: session.value.repo_label }
    : null)
})

async function loadSessions() {
  const connectorId = selectedConnectorId.value
  if (!connectorId) {
    sessions.value = []
    session.value = null
    availableRepos.value = []
    return
  }
  loading.value = true
  try {
    const result = await api.request<{ repos?: string[]; sessions?: OpenCodeSession[] }>(
      `/v1/connectors/${encodeURIComponent(connectorId)}/opencode/sessions`,
    )
    if (selectedConnectorId.value !== connectorId) return
    availableRepos.value = result.repos ?? []
    sessions.value = result.sessions ?? []
    selectedRepoLabel.value = availableRepos.value.includes(selectedRepoLabel.value)
      ? selectedRepoLabel.value : availableRepos.value[0] ?? ''

    if (userDisconnected.value) {
      session.value = null
      return
    }
    const preferredId = session.value?.id || (props.activeSession?.connector_id === connectorId ? props.activeSession.session_id : '')
    session.value = (preferredId ? sessions.value.find(s => s.id === preferredId) : undefined) ?? sessions.value[0] ?? null
  } catch (error) {
    toast.add({ title: 'Could not load coding sessions', description: String(error), color: 'error' })
    session.value = null
  } finally {
    loading.value = false
  }
}

watch(selectedConnectorId, () => {
  if (props.activeSession?.connector_id !== selectedConnectorId.value) {
    session.value = null
  }
  void loadSessions()
}, { immediate: true })
watch(() => props.refreshKey, () => { if (session.value) void refreshSession() })

function selectSession(item: OpenCodeSession) {
  userDisconnected.value = false
  session.value = item
}

function disconnectSession() {
  userDisconnected.value = true
  session.value = null
  emit('select', null)
  toast.add({ title: 'Disconnected coding session from chat', color: 'neutral' })
}

async function endSession() {
  if (!session.value || !selectedConnectorId.value || closing.value) return
  const targetId = session.value.id
  const targetRepo = session.value.repo_label
  closing.value = true
  try {
    await api.request(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions/${encodeURIComponent(targetId)}`,
      { method: 'DELETE' },
    )
    sessions.value = sessions.value.filter(s => s.id !== targetId)
    userDisconnected.value = true
    session.value = null
    emit('select', null)
    toast.add({ title: `Ended coding session (${targetRepo})`, color: 'neutral' })
  } catch (error) {
    toast.add({ title: 'Could not end coding session', description: String(error), color: 'error' })
  } finally {
    closing.value = false
  }
}

async function startSession() {
  if (!selectedConnectorId.value) return
  starting.value = true
  try {
    const result = await api.request<{ session: OpenCodeSession }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions`,
      { method: 'POST', body: selectedRepoLabel.value ? { repo_label: selectedRepoLabel.value } : {} },
    )
    userDisconnected.value = false
    session.value = result.session
    sessions.value = [result.session, ...sessions.value.filter(s => s.id !== result.session.id)]
  } catch (error) {
    toast.add({ title: 'Could not start coding session', description: String(error), color: 'error' })
  } finally {
    starting.value = false
  }
}

async function refreshSession() {
  const connectorId = selectedConnectorId.value
  const sessionId = session.value?.id
  if (!connectorId || !sessionId) return
  try {
    const result = await api.request<{ session: OpenCodeSession }>(
      `/v1/connectors/${encodeURIComponent(connectorId)}/opencode/sessions/${encodeURIComponent(sessionId)}`,
    )
    if (selectedConnectorId.value === connectorId && session.value?.id === sessionId) {
      session.value = result.session
    }
  } catch (error) {
    toast.add({ title: 'Could not refresh coding session', description: String(error), color: 'error' })
  }
}

async function applyEdit(editId: string) {
  if (!session.value || !selectedConnectorId.value) return
  try {
    const result = await api.request<{ session: OpenCodeSession }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions/${encodeURIComponent(session.value.id)}/edits/${encodeURIComponent(editId)}/apply`,
      { method: 'POST' },
    )
    session.value = result.session
    toast.add({ title: 'Diff applied', color: 'success' })
  } catch (error) {
    toast.add({ title: 'Could not apply diff', description: String(error), color: 'error' })
  }
}

async function requestCommand() {
  const parts = commandInput.value.trim().split(/\s+/)
  if (!session.value || !selectedConnectorId.value || !parts[0]) return
  requestingCommand.value = true
  try {
    await api.request(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions/${encodeURIComponent(session.value.id)}/commands`,
      { method: 'POST', body: { command: parts[0], args: parts.slice(1) } },
    )
    commandInput.value = ''
    await refreshSession()
  } catch (error) {
    toast.add({ title: 'Command request failed', description: String(error), color: 'error' })
  } finally {
    requestingCommand.value = false
  }
}

async function respondCommand(commandId: string, allowOnce: boolean) {
  if (!session.value || !selectedConnectorId.value) return
  try {
    await api.request(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions/${encodeURIComponent(session.value.id)}/commands/${encodeURIComponent(commandId)}/respond`,
      { method: 'POST', body: { allow_once: allowOnce } },
    )
    await refreshSession()
  } catch (error) {
    toast.add({ title: 'Command approval failed', description: String(error), color: 'error' })
  }
}

function sendCommandOutput(command: CommandApproval) {
  const fullCommand = `${command.command} ${(command.args || []).join(' ')}`.trim()
  emit('send', `I ran ${fullCommand} in the sandbox. Here is the output:\n\n${(command.output || '(no output)').slice(0, 6000)}\n\nPlease analyze the result and propose any needed fixes.`)
}
</script>

<template>
  <div
    :class="placement === 'side'
      ? 'h-full flex flex-col min-h-0 bg-elevated/60 text-xs'
      : 'rounded-xl border border-muted bg-elevated/80 text-xs overflow-hidden'"
    aria-label="Coding workspace"
  >
    <!-- Header bar (always visible, acts as compact bar when minimized) -->
    <div
      class="flex flex-wrap items-center justify-between gap-2 px-3 py-2"
      :class="placement === 'side' ? 'border-b border-muted bg-elevated shrink-0' : (minimized ? '' : 'border-b border-muted/70')"
    >
      <div class="flex items-center gap-2 min-w-0">
        <UIcon name="i-lucide-code-2" class="size-4 text-primary shrink-0" />
        <span class="font-semibold text-highlighted shrink-0">Coding workspace</span>
        <UBadge v-if="session" color="primary" variant="soft" size="xs" class="truncate max-w-44">
          {{ session.repo_label }} ({{ session.id.slice(0, 6) }})
        </UBadge>
        <UBadge v-else color="neutral" variant="subtle" size="xs">
          Disconnected
        </UBadge>
        <UBadge v-if="pendingEditsCount > 0" color="warning" variant="soft" size="xs">
          {{ pendingEditsCount }} {{ pendingEditsCount === 1 ? 'edit' : 'edits' }}
        </UBadge>
        <UBadge v-if="pendingCommandsCount > 0" color="warning" variant="soft" size="xs">
          {{ pendingCommandsCount }} {{ pendingCommandsCount === 1 ? 'cmd' : 'cmds' }}
        </UBadge>
      </div>

      <div class="flex items-center gap-1 shrink-0">
        <UButton
          v-if="session"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-unplug"
          :label="placement === 'inline' && !minimized ? 'Disconnect' : undefined"
          title="Disconnect this session from chat (keeps session active)"
          @click="disconnectSession"
        />
        <UButton
          v-if="session && !minimized"
          size="xs"
          color="error"
          variant="ghost"
          icon="i-lucide-power-off"
          :loading="closing"
          :label="placement === 'inline' ? 'End session' : undefined"
          title="End and close this coding session on the connector"
          @click="endSession"
        />
        <UButton
          v-if="placement === 'inline'"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-panel-right"
          title="Move coding workspace to side panel"
          @click="emit('update:placement', 'side')"
        />
        <UButton
          v-else
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-panel-bottom"
          title="Move coding workspace back into chat"
          @click="emit('update:placement', 'inline')"
        />
        <UButton
          v-if="placement === 'inline'"
          size="xs"
          color="neutral"
          variant="ghost"
          :icon="minimized ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
          :title="minimized ? 'Expand coding workspace' : 'Minimize coding workspace'"
          @click="emit('update:minimized', !minimized)"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          title="Close coding workspace"
          @click="emit('close')"
        />
      </div>
    </div>

    <!-- Body (hidden when minimized in inline mode) -->
    <div
      v-show="!minimized || placement === 'side'"
      class="p-3 space-y-3 overflow-y-auto"
      :class="placement === 'side' ? 'flex-1 min-h-0' : 'max-h-[40vh]'"
    >
      <div class="flex flex-wrap items-center gap-2">
        <select v-model="selectedConnectorId" aria-label="Coding device" class="rounded-md border border-default bg-default px-2 py-1 text-default">
          <option value="" disabled>Select device…</option>
          <option v-for="connector in codingConnectors" :key="connector.id" :value="connector.id">{{ connector.device_name || connector.id }}</option>
        </select>
        <select v-if="availableRepos.length" v-model="selectedRepoLabel" aria-label="Repository" class="rounded-md border border-default bg-default px-2 py-1 text-default">
          <option v-for="repo in availableRepos" :key="repo" :value="repo">{{ repo }}</option>
        </select>
        <UButton size="xs" icon="i-lucide-plus" label="New session" :loading="starting" :disabled="!selectedConnectorId" @click="startSession" />
        <UButton v-if="session" size="xs" color="neutral" variant="ghost" icon="i-lucide-refresh-cw" label="Refresh" :loading="loading" @click="refreshSession" />
      </div>

      <p v-if="codingConnectors.length === 0" class="text-muted">Connect a coding device with <code>lma opencode connect</code> to use repository tools in this chat.</p>

      <div v-if="sessions.length" class="flex flex-wrap items-center gap-1.5">
        <UButton
          v-for="item in sessions"
          :key="item.id"
          size="xs"
          :color="session?.id === item.id ? 'primary' : 'neutral'"
          :variant="session?.id === item.id ? 'soft' : 'outline'"
          :label="`${item.repo_label} (${item.id.slice(0, 6)})`"
          @click="selectSession(item)"
        />
      </div>

      <p v-if="session" class="text-muted">Chat messages use the selected repository. Proposed edits and commands wait for your approval here.</p>
      <p v-else-if="sessions.length > 0" class="text-muted">Session disconnected. Select a session above or start a new one to reconnect.</p>

      <div
        v-if="session"
        class="grid gap-3"
        :class="placement === 'side' ? 'grid-cols-1' : 'lg:grid-cols-2'"
      >
        <div class="space-y-2">
          <h3 class="font-semibold text-highlighted">Proposed edits</h3>
          <p v-if="!Object.keys(session.edits || {}).length" class="text-muted">No proposed edits.</p>
          <div v-for="edit in Object.values(session.edits || {})" :key="edit.id" class="rounded-lg border border-muted bg-default p-2 space-y-2">
            <div class="flex justify-between gap-2"><code class="break-all">{{ edit.rel_path }}</code><UBadge size="xs" :color="edit.status === 'applied' ? 'success' : 'warning'" variant="soft">{{ edit.status }}</UBadge></div>
            <div class="grid gap-2" :class="placement === 'side' ? 'grid-cols-1' : 'sm:grid-cols-2'">
              <div><span class="text-muted">Current</span><pre class="max-h-36 overflow-auto bg-muted/60 p-2 rounded text-[11px]">{{ edit.old_content || '(new file)' }}</pre></div>
              <div><span class="text-muted">Proposed</span><pre class="max-h-36 overflow-auto bg-muted/60 p-2 rounded text-[11px]">{{ edit.new_content }}</pre></div>
            </div>
            <UButton v-if="edit.status === 'proposed'" size="xs" label="Apply diff" @click="applyEdit(edit.id)" />
          </div>
        </div>
        <div class="space-y-2">
          <h3 class="font-semibold text-highlighted">Command approvals</h3>
          <form class="flex gap-2" @submit.prevent="requestCommand"><UInput v-model="commandInput" size="xs" placeholder="go test ./..." class="flex-1" /><UButton type="submit" size="xs" label="Request run" :loading="requestingCommand" /></form>
          <p v-if="!Object.keys(session.commands || {}).length" class="text-muted">No command requests.</p>
          <div v-for="command in Object.values(session.commands || {})" :key="command.id" class="rounded-lg border border-muted bg-default p-2 space-y-2">
            <div class="flex justify-between gap-2"><code class="break-all">{{ command.command }} {{ (command.args || []).join(' ') }}</code><UBadge size="xs" :color="command.status === 'executed' ? 'success' : command.status === 'rejected' ? 'error' : 'warning'" variant="soft">{{ command.status }}</UBadge></div>
            <p class="text-muted">{{ command.work_dir }} · {{ command.network_mode }} · {{ command.timeout_seconds }}s</p>
            <div v-if="command.status === 'pending'" class="flex gap-2"><UButton size="xs" label="Allow once" @click="respondCommand(command.id, true)" /><UButton size="xs" color="error" variant="soft" label="Reject" @click="respondCommand(command.id, false)" /></div>
            <pre v-if="command.output" class="max-h-32 overflow-auto bg-muted/60 p-2 rounded text-[11px]">{{ command.output }}</pre>
            <UButton v-if="command.status === 'executed'" size="xs" color="neutral" variant="outline" label="Send output to chat" @click="sendCommandOutput(command)" />
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
