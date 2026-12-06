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

const props = defineProps<{ connectors: ConnectorSummary[]; refreshKey?: number }>()
const emit = defineEmits<{
  select: [session: { connector_id: string; session_id: string; repo_label: string } | null]
  send: [prompt: string]
}>()
const api = useApi()
const toast = useToast()
const selectedConnectorId = ref('')
const selectedRepoLabel = ref('')
const availableRepos = ref<string[]>([])
const sessions = ref<OpenCodeSession[]>([])
const session = ref<OpenCodeSession | null>(null)
const starting = ref(false)
const loading = ref(false)
const commandInput = ref('')
const requestingCommand = ref(false)

const codingConnectors = computed(() => props.connectors.filter(c =>
  c.connected && c.healthy && !c.shared && (c.capabilities?.opencode?.enabled || c.capabilities?.services?.includes('opencode')),
))

watch(codingConnectors, list => {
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
    session.value = sessions.value.find(s => s.id === session.value?.id) ?? sessions.value[0] ?? null
  } catch (error) {
    toast.add({ title: 'Could not load coding sessions', description: String(error), color: 'error' })
    session.value = null
  } finally {
    loading.value = false
  }
}

watch(selectedConnectorId, () => {
  session.value = null
  void loadSessions()
}, { immediate: true })
watch(() => props.refreshKey, () => { if (session.value) void refreshSession() })

async function startSession() {
  if (!selectedConnectorId.value) return
  starting.value = true
  try {
    const result = await api.request<{ session: OpenCodeSession }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions`,
      { method: 'POST', body: selectedRepoLabel.value ? { repo_label: selectedRepoLabel.value } : {} },
    )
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
  <div class="rounded-xl border border-muted bg-elevated/80 p-3 space-y-3 text-xs max-h-[45vh] overflow-y-auto" aria-label="Coding workspace">
    <div class="flex flex-wrap items-center gap-2">
      <span class="font-semibold text-highlighted">Coding workspace</span>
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
    <div v-if="sessions.length" class="flex flex-wrap gap-1.5">
      <UButton v-for="item in sessions" :key="item.id" size="xs" :color="session?.id === item.id ? 'primary' : 'neutral'" :variant="session?.id === item.id ? 'soft' : 'outline'" :label="`${item.repo_label} (${item.id.slice(0, 6)})`" @click="session = item" />
    </div>
    <p v-if="session" class="text-muted">Chat messages use the selected repository. Proposed edits and commands wait for your approval here.</p>
    <div v-if="session" class="grid gap-3 lg:grid-cols-2">
      <div class="space-y-2">
        <h3 class="font-semibold text-highlighted">Proposed edits</h3>
        <p v-if="!Object.keys(session.edits || {}).length" class="text-muted">No proposed edits.</p>
        <div v-for="edit in Object.values(session.edits || {})" :key="edit.id" class="rounded-lg border border-muted bg-default p-2 space-y-2">
          <div class="flex justify-between gap-2"><code class="break-all">{{ edit.rel_path }}</code><UBadge size="xs" :color="edit.status === 'applied' ? 'success' : 'warning'" variant="soft">{{ edit.status }}</UBadge></div>
          <div class="grid gap-2 sm:grid-cols-2">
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
</template>
