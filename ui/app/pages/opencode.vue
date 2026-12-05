<script setup lang="ts">
interface ProposedEdit {
  id: string
  rel_path: string
  old_content: string
  new_content: string
  status: 'proposed' | 'applied' | 'discarded'
}

interface CommandApproval {
  id: string
  command: string
  args: string[]
  work_dir: string
  network_mode: string
  timeout_seconds: number
  status: 'pending' | 'approved' | 'rejected' | 'executed'
  output?: string
}

interface OpenCodeSession {
  id: string
  repo_label: string
  status: string
  edits: Record<string, ProposedEdit>
  commands: Record<string, CommandApproval>
}

const api = useApi()
const toast = useToast()
const { connectors, refresh: refreshConnectors } = useConnectors()

const selectedConnectorId = ref('')
const selectedRepoLabel = ref('')
const availableRepos = ref<string[]>([])
const activeSessions = ref<OpenCodeSession[]>([])
const session = ref<OpenCodeSession | null>(null)
const starting = ref(false)
const loadingSessions = ref(false)

// Command request form (for testing / manual run requests)
const cmdInput = ref('go test ./...')
const requestingCmd = ref(false)

const onlineConnectors = computed(() =>
  connectors.value.filter(
    c => c.connected && !c.shared && (c.capabilities?.opencode?.enabled || c.capabilities?.services?.includes('opencode')),
  ),
)

const selectedConnector = computed(() =>
  onlineConnectors.value.find(c => c.id === selectedConnectorId.value) ?? null,
)

async function loadConnectorSessions() {
  if (!selectedConnectorId.value) {
    availableRepos.value = []
    activeSessions.value = []
    session.value = null
    return
  }
  loadingSessions.value = true
  try {
    const res = await api.request<{ repos?: string[]; sessions?: OpenCodeSession[] }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions`,
    )
    availableRepos.value = res.repos ?? selectedConnector.value?.capabilities?.opencode?.repos ?? []
    activeSessions.value = res.sessions ?? []
    if (!selectedRepoLabel.value || !availableRepos.value.includes(selectedRepoLabel.value)) {
      selectedRepoLabel.value = availableRepos.value[0] ?? ''
    }
    if (session.value) {
      const updated = activeSessions.value.find(s => s.id === session.value?.id)
      session.value = updated ?? activeSessions.value[0] ?? null
    } else if (activeSessions.value.length > 0) {
      session.value = activeSessions.value[0] ?? null
    }
  } catch {
    availableRepos.value = selectedConnector.value?.capabilities?.opencode?.repos ?? []
    if (!selectedRepoLabel.value && availableRepos.value.length > 0) {
      selectedRepoLabel.value = availableRepos.value[0] ?? ''
    }
  } finally {
    loadingSessions.value = false
  }
}

watch(selectedConnectorId, () => {
  session.value = null
  selectedRepoLabel.value = ''
  void loadConnectorSessions()
})

watch(onlineConnectors, (list) => {
  if (!selectedConnectorId.value && list.length > 0) {
    selectedConnectorId.value = list[0]!.id
  }
}, { immediate: true })

async function startSession() {
  if (!selectedConnectorId.value) return
  starting.value = true
  try {
    const res = await api.request<{ session: OpenCodeSession; repos?: string[] }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions`,
      {
        method: 'POST',
        body: selectedRepoLabel.value ? { repo_label: selectedRepoLabel.value } : {},
      },
    )
    session.value = res.session
    if (res.repos && res.repos.length > 0) {
      availableRepos.value = res.repos
    }
    if (!activeSessions.value.some(s => s.id === res.session.id)) {
      activeSessions.value = [res.session, ...activeSessions.value]
    }
    toast.add({ title: `Started OpenCode session on ${res.session.repo_label}`, color: 'success' })
  } catch (e) {
    toast.add({ title: 'Could not start session', description: String(e), color: 'error' })
  } finally {
    starting.value = false
  }
}

async function refreshSession() {
  if (!selectedConnectorId.value || !session.value) return
  try {
    const res = await api.request<{ session: OpenCodeSession }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions/${encodeURIComponent(session.value.id)}`,
    )
    session.value = res.session
  } catch {
    // Keep existing snapshot.
  }
}

async function applyEdit(editId: string) {
  if (!selectedConnectorId.value || !session.value) return
  try {
    const res = await api.request<{ session: OpenCodeSession }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions/${encodeURIComponent(session.value.id)}/edits/${encodeURIComponent(editId)}/apply`,
      { method: 'POST' },
    )
    session.value = res.session
    toast.add({ title: 'Diff applied to repository', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Apply failed', description: String(e), color: 'error' })
  }
}

async function requestCommand() {
  if (!selectedConnectorId.value || !session.value || !cmdInput.value.trim()) return
  const parts = cmdInput.value.trim().split(/\s+/)
  requestingCmd.value = true
  try {
    await api.request(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions/${encodeURIComponent(session.value.id)}/commands`,
      {
        method: 'POST',
        body: { command: parts[0], args: parts.slice(1) },
      },
    )
    await refreshSession()
  } catch (e) {
    toast.add({ title: 'Command request denied', description: String(e), color: 'error' })
  } finally {
    requestingCmd.value = false
  }
}

async function respondCommand(cmdId: string, allowOnce: boolean) {
  if (!selectedConnectorId.value || !session.value) return
  try {
    await api.request(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/opencode/sessions/${encodeURIComponent(session.value.id)}/commands/${encodeURIComponent(cmdId)}/respond`,
      {
        method: 'POST',
        body: { allow_once: allowOnce },
      },
    )
    toast.add({ title: allowOnce ? 'Executed once in sandbox' : 'Command rejected', color: allowOnce ? 'success' : 'neutral' })
    await refreshSession()
  } catch (e) {
    toast.add({ title: 'Execution error', description: String(e), color: 'error' })
  }
}

onMounted(async () => {
  await refreshConnectors()
  if (onlineConnectors.value.length > 0) {
    selectedConnectorId.value = onlineConnectors.value[0]?.id ?? ''
  }
})
</script>

<template>
  <div class="max-w-6xl w-full mx-auto p-4 sm:p-6 space-y-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-highlighted">OpenCode Remote Workspace</h1>
        <p class="text-sm text-muted">
          Review diffs and approve single-use sandboxed Docker commands on your local Git repository. Owner-only (`coding.workspace`).
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <select
          v-model="selectedConnectorId"
          aria-label="Select OpenCode client"
          class="rounded-md border border-default bg-elevated px-2.5 py-1.5 text-xs text-default"
        >
          <option value="" disabled>Select client…</option>
          <option v-for="c in onlineConnectors" :key="c.id" :value="c.id">
            {{ c.device_name || c.id }}
            <template v-if="c.capabilities?.opencode?.repos?.length">
              ({{ c.capabilities.opencode.repos.length }} areas)
            </template>
          </option>
        </select>

        <select
          v-if="availableRepos.length > 0"
          v-model="selectedRepoLabel"
          aria-label="Select repository or area"
          class="rounded-md border border-default bg-elevated px-2.5 py-1.5 text-xs text-default"
        >
          <option v-for="repo in availableRepos" :key="repo" :value="repo">
            Area: {{ repo }}
          </option>
        </select>

        <UButton
          color="primary"
          size="sm"
          icon="i-lucide-terminal"
          :loading="starting"
          :disabled="!selectedConnectorId"
          label="New session"
          @click="startSession"
        />
      </div>
    </div>

    <!-- Active sessions switcher across areas on the selected client -->
    <div v-if="activeSessions.length > 0" class="flex flex-wrap items-center gap-2 text-xs">
      <span class="text-muted font-medium">Active sessions:</span>
      <UButton
        v-for="s in activeSessions"
        :key="s.id"
        size="xs"
        :color="session?.id === s.id ? 'primary' : 'neutral'"
        :variant="session?.id === s.id ? 'soft' : 'outline'"
        icon="i-lucide-folder-git-2"
        :label="`${s.repo_label} (${s.id.slice(0, 6)})`"
        @click="session = s; refreshSession()"
      />
    </div>

    <UCard class="lma-panel">
      <template #header>
        <h2 class="text-sm font-semibold text-highlighted">Connect one or more OpenCode clients &amp; areas</h2>
      </template>
      <div class="grid gap-3 md:grid-cols-3 text-xs">
        <div class="rounded-lg border border-muted bg-muted/40 p-3 space-y-1">
          <p class="font-semibold text-highlighted">1. Configure primary repository</p>
          <pre class="font-mono text-[11px] overflow-x-auto text-default">lma opencode setup --repo /abs/path/to/repo --execute docker</pre>
        </div>
        <div class="rounded-lg border border-muted bg-muted/40 p-3 space-y-1">
          <p class="font-semibold text-highlighted">2. Add extra areas / repos</p>
          <pre class="font-mono text-[11px] overflow-x-auto text-default">lma opencode add ui=/abs/path/to/ui</pre>
        </div>
        <div class="rounded-lg border border-muted bg-muted/40 p-3 space-y-1">
          <p class="font-semibold text-highlighted">3. Connect (or run multiple clients)</p>
          <pre class="font-mono text-[11px] overflow-x-auto text-default">lma opencode connect --device-name desktop-api</pre>
        </div>
      </div>
    </UCard>

    <div v-if="session" class="grid gap-6 lg:grid-cols-2">
      <!-- Proposed Diffs -->
      <UCard class="lma-panel">
        <template #header>
          <div class="flex items-center justify-between">
            <h2 class="text-sm font-semibold text-highlighted">Proposed Diffs ({{ session.repo_label }})</h2>
            <UButton size="xs" color="neutral" variant="ghost" icon="i-lucide-refresh-cw" @click="refreshSession" />
          </div>
        </template>

        <p v-if="Object.keys(session.edits || {}).length === 0" class="text-xs text-muted py-4">
          No proposed file edits yet.
        </p>
        <div v-else class="space-y-3 text-xs">
          <div
            v-for="ed in Object.values(session.edits)"
            :key="ed.id"
            class="rounded-lg border border-muted bg-default p-3 space-y-2"
          >
            <div class="flex items-center justify-between gap-2">
              <span class="font-mono font-medium text-highlighted">{{ ed.rel_path }}</span>
              <UBadge :color="ed.status === 'applied' ? 'success' : 'warning'" variant="soft" size="xs">
                {{ ed.status }}
              </UBadge>
            </div>
            <pre class="max-h-48 overflow-auto rounded bg-muted p-2 font-mono text-[11px]">{{ ed.new_content }}</pre>
            <div v-if="ed.status === 'proposed'" class="flex justify-end">
              <UButton size="xs" color="primary" label="Apply diff" @click="applyEdit(ed.id)" />
            </div>
          </div>
        </div>
      </UCard>

      <!-- Single-use Command Approvals -->
      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-sm font-semibold text-highlighted">Sandboxed Command Approvals</h2>
        </template>

        <form class="flex gap-2 mb-4" @submit.prevent="requestCommand">
          <UInput v-model="cmdInput" size="xs" placeholder="Command to request (e.g. go test ./...)" class="flex-1" />
          <UButton type="submit" size="xs" color="neutral" variant="outline" :loading="requestingCmd" label="Request run" />
        </form>

        <p v-if="Object.keys(session.commands || {}).length === 0" class="text-xs text-muted py-4">
          No pending or completed commands yet. Every shell run requires explicit single-use Allow once / Reject approval.
        </p>
        <div v-else class="space-y-3 text-xs">
          <div
            v-for="cmd in Object.values(session.commands)"
            :key="cmd.id"
            class="rounded-lg border border-muted bg-default p-3 space-y-2"
          >
            <div class="flex items-center justify-between gap-2">
              <span class="font-mono font-medium text-highlighted">{{ cmd.command }} {{ (cmd.args || []).join(' ') }}</span>
              <UBadge
                :color="cmd.status === 'executed' ? 'success' : cmd.status === 'rejected' ? 'error' : 'warning'"
                variant="soft"
                size="xs"
              >
                {{ cmd.status }}
              </UBadge>
            </div>
            <p class="text-muted">
              Workdir: <code class="font-mono">{{ cmd.work_dir }}</code> · Network: {{ cmd.network_mode }} · Timeout: {{ cmd.timeout_seconds }}s
            </p>
            <div v-if="cmd.status === 'pending'" class="flex items-center gap-2">
              <UButton size="xs" color="primary" label="Allow once" @click="respondCommand(cmd.id, true)" />
              <UButton size="xs" color="error" variant="soft" label="Reject" @click="respondCommand(cmd.id, false)" />
            </div>
            <pre v-if="cmd.output" class="max-h-40 overflow-auto rounded bg-muted p-2 font-mono text-[11px]">{{ cmd.output }}</pre>
          </div>
        </div>
      </UCard>
    </div>
  </div>
</template>
