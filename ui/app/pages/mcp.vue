<script setup lang="ts">
import type { MCPAuditRecord, MCPGrantRecord, MCPServerRecord, MCPToolRecord } from '~/types/api'

const api = useApi()
const toast = useToast()

const servers = ref<MCPServerRecord[]>([])
const grants = ref<MCPGrantRecord[]>([])
const audit = ref<MCPAuditRecord[]>([])
const loading = ref(false)
const expandedSchemas = ref<Record<string, boolean>>({})
const previewAppKey = ref('')
const previewFormat = ref<'a2ui' | 'app'>('a2ui')
const previewArguments = ref('{}')
const previewParsedArguments = ref<Record<string, unknown>>({})
const previewResult = ref<{ content?: unknown[]; structuredContent?: Record<string, unknown>; isError?: boolean; _meta?: Record<string, unknown> } | undefined>()
const previewRunning = ref(false)
const previewError = ref('')

// Sidebar, search, filter & collapsible sections
const sidebarOpen = ref(true)
const serverSearch = ref('')
const toolSearch = ref('')
const policyFilter = ref<'all' | 'allow' | 'ask' | 'deny'>('all')
const selectedServerKey = ref('') // '' means All servers
const collapsedServers = ref<Record<string, boolean>>({})
const builtinToolsOpen = ref(false)
const grantsOpen = ref(false)
const auditOpen = ref(false)

const grantConnectorId = ref('')
const grantServerId = ref('')
const grantToolName = ref('')
const grantScope = ref('')

function resolveServerId(srv: MCPServerRecord): string {
  return srv.server_id || srv.id || srv.name
}

function serverKey(srv: MCPServerRecord): string {
  return `${srv.connector_id}:${resolveServerId(srv)}`
}

function resolveServerStatus(srv: MCPServerRecord): string {
  if (srv.status) return srv.status
  if (typeof srv.healthy === 'boolean') return srv.healthy ? 'online' : 'offline'
  return 'registered'
}

function resolveToolPolicyMode(tool: MCPToolRecord): 'allow' | 'ask' | 'deny' {
  if (tool.allowed === false) return 'deny'
  if (tool.require_confirmation) return 'ask'
  if (tool.policy?.mode) return tool.policy.mode
  return 'allow'
}

function approvalNote(tool: MCPToolRecord): string {
  if (tool.destructive_hint) return 'This tool is marked destructive by its server, so calls require approval.'
  if (tool.require_confirmation) return 'This tool requires confirmation at its MCP server or connector; Allow here cannot turn that off.'
  if (!tool.read_only_hint) return 'Work runs require approval because this tool is not marked read only by its MCP server.'
  return ''
}

function schemaProperties(tool: MCPToolRecord): Array<{ name: string; type: string; description?: string; required: boolean }> {
  const schema = tool.input_schema as {
    properties?: Record<string, { type?: string; description?: string }>
    required?: string[]
  } | undefined
  if (!schema || !schema.properties) return []
  const reqSet = new Set(schema.required ?? [])
  return Object.entries(schema.properties).map(([name, prop]) => ({
    name,
    type: prop?.type || 'any',
    description: prop?.description,
    required: reqSet.has(name),
  }))
}

function toggleSchema(key: string) {
  expandedSchemas.value = {
    ...expandedSchemas.value,
    [key]: !expandedSchemas.value[key],
  }
}

async function runPreview(srv: MCPServerRecord, tool: MCPToolRecord) {
  previewError.value = ''
  let args: Record<string, unknown>
  try {
    const parsed: unknown = JSON.parse(previewArguments.value)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('Arguments must be a JSON object')
    args = parsed as Record<string, unknown>
  } catch (cause) {
    previewError.value = cause instanceof Error ? cause.message : String(cause)
    return
  }
  previewRunning.value = true
  previewParsedArguments.value = args
  try {
    const path = `/v1/mcp/servers/${encodeURIComponent(resolveServerId(srv))}/tools/${encodeURIComponent(tool.name)}/call`
    const response = await api.request<{ result: typeof previewResult.value }>(path, {
      method: 'POST', body: { connector_id: srv.connector_id, arguments: args }, retry: false,
    })
    previewResult.value = response.result
  } catch (cause) {
    previewError.value = extractApiError(cause).message
  } finally {
    previewRunning.value = false
  }
}

function toggleServerCollapsed(key: string) {
  collapsedServers.value = {
    ...collapsedServers.value,
    [key]: !collapsedServers.value[key],
  }
}

function setAllServersCollapsed(collapsed: boolean) {
  const next: Record<string, boolean> = {}
  for (const s of servers.value) {
    next[serverKey(s)] = collapsed
  }
  collapsedServers.value = next
}

const totalToolCount = computed(() =>
  servers.value.reduce((acc, s) => acc + (s.tools?.length ?? 0), 0),
)

const filteredSidebarServers = computed(() => {
  const q = serverSearch.value.trim().toLowerCase()
  if (!q) return servers.value
  return servers.value.filter((srv) => {
    const sid = resolveServerId(srv).toLowerCase()
    const name = (srv.name || '').toLowerCase()
    const conn = (srv.connector_id || '').toLowerCase()
    if (sid.includes(q) || name.includes(q) || conn.includes(q)) return true
    return (srv.tools ?? []).some(t =>
      t.name.toLowerCase().includes(q) || (t.description || '').toLowerCase().includes(q),
    )
  })
})

function filteredToolsForServer(srv: MCPServerRecord): MCPToolRecord[] {
  const list = srv.tools ?? []
  const q = toolSearch.value.trim().toLowerCase()
  const pf = policyFilter.value
  return list.filter((t) => {
    if (pf !== 'all' && resolveToolPolicyMode(t) !== pf) return false
    if (!q) return true
    return (
      t.name.toLowerCase().includes(q)
      || (t.description || '').toLowerCase().includes(q)
      || resolveServerId(srv).toLowerCase().includes(q)
      || (srv.name || '').toLowerCase().includes(q)
    )
  })
}

const visibleServers = computed(() => {
  const base = selectedServerKey.value
    ? servers.value.filter(s => serverKey(s) === selectedServerKey.value)
    : filteredSidebarServers.value

  const hasToolFilter = Boolean(toolSearch.value.trim()) || policyFilter.value !== 'all'
  if (!hasToolFilter) return base
  return base.filter(s => filteredToolsForServer(s).length > 0)
})

function prefillGrant(srv: MCPServerRecord, tool: MCPToolRecord) {
  grantConnectorId.value = srv.connector_id
  grantServerId.value = resolveServerId(srv)
  grantToolName.value = tool.name
  grantsOpen.value = true
  toast.add({
    title: `Selected ${resolveServerId(srv)}/${tool.name}`,
    description: 'Enter a grantee scope (e.g. user:uuid) in Tool Grants below and click Grant access.',
    color: 'info',
  })
}

async function startServerOAuth(srv: MCPServerRecord) {
  try {
    const res = await api.request<{ authorize_url: string }>('/v1/integrations/oauth/start', {
      method: 'POST',
      body: {
        connector_id: srv.connector_id,
        server_id: resolveServerId(srv),
        provider: srv.auth?.provider || resolveServerId(srv),
        trust_connector: Boolean(srv.shared),
      },
    })
    if (res.authorize_url) {
      window.location.href = res.authorize_url
    }
  } catch (e) {
    toast.add({
      title: 'OAuth2 login failed to start',
      description: e instanceof Error ? e.message : String(e),
      color: 'error',
    })
  }
}

const builtinToolsReference = [
  { name: 'web_search', desc: 'Search the live web (default: Ask before running)', badge: 'Built-in' },
  { name: 'web_fetch', desc: 'Fetch and read a public web page URL (default: Ask)', badge: 'Built-in' },
  { name: 'docs_search', desc: 'Search LMA built-in guides and repo docs (default: Auto)', badge: 'Built-in' },
  { name: 'current_time', desc: 'Get current UTC date & time (default: Auto)', badge: 'Built-in' },
  { name: 'lma_files', desc: 'List, read, and write sandboxed local files when connected', badge: 'Connector' },
  { name: 'lma_sandbox__run_go', desc: 'Run Go code in an ephemeral Docker/K8s container (requires execute_mode: docker in files.yaml)', badge: 'Sandbox · Ask' },
  { name: 'lma_sandbox__run_python', desc: 'Run Python (uv) code in an ephemeral Docker/K8s container (requires execute_mode: docker in files.yaml)', badge: 'Sandbox · Ask' },
]

async function loadAll() {
  loading.value = true
  try {
    const [srvRes, grantRes, auditRes] = await Promise.allSettled([
      api.request<{ items?: MCPServerRecord[]; servers?: MCPServerRecord[] } | MCPServerRecord[]>('/v1/mcp/servers'),
      api.request<{ items?: MCPGrantRecord[]; grants?: MCPGrantRecord[] } | MCPGrantRecord[]>('/v1/mcp/grants'),
      api.request<{ items?: MCPAuditRecord[]; events?: MCPAuditRecord[] } | MCPAuditRecord[]>('/v1/mcp/audit'),
    ])
    if (srvRes.status === 'fulfilled') {
      const raw = Array.isArray(srvRes.value) ? srvRes.value : (srvRes.value.items ?? srvRes.value.servers ?? [])
      servers.value = raw.map(s => ({
        ...s,
        server_id: resolveServerId(s),
      }))
      if (selectedServerKey.value && !servers.value.some(s => serverKey(s) === selectedServerKey.value)) {
        selectedServerKey.value = ''
      }
    }
    if (grantRes.status === 'fulfilled') {
      grants.value = Array.isArray(grantRes.value) ? grantRes.value : (grantRes.value.items ?? grantRes.value.grants ?? [])
    }
    if (auditRes.status === 'fulfilled') {
      audit.value = Array.isArray(auditRes.value) ? auditRes.value : (auditRes.value.items ?? auditRes.value.events ?? [])
    }
  } finally {
    loading.value = false
  }
}

async function setToolPolicy(server: MCPServerRecord, toolName: string, mode: 'allow' | 'ask' | 'deny') {
  const sid = resolveServerId(server)
  try {
    await api.request(
      `/v1/mcp/servers/${encodeURIComponent(sid)}/tools/${encodeURIComponent(toolName)}/policy`,
      {
        method: 'PUT',
        body: {
          connector_id: server.connector_id,
          mode,
          allowed: mode !== 'deny',
          require_confirmation: mode === 'ask',
        },
      },
    )
    await loadAll()
    const updated = servers.value.find(s => serverKey(s) === serverKey(server))?.tools?.find(t => t.name === toolName)
    const effectiveMode = updated ? resolveToolPolicyMode(updated) : mode
    toast.add({ title: effectiveMode === mode ? `Policy for ${toolName} set to ${mode}` : `${toolName} still requires approval`, description: updated ? approvalNote(updated) : undefined, color: effectiveMode === mode ? 'success' : 'warning' })
  } catch (e) {
    toast.add({ title: 'Failed to update policy', description: String(e), color: 'error' })
  }
}

async function createGrant() {
  if (!grantServerId.value || !grantToolName.value || !grantScope.value) return
  try {
    await api.request('/v1/mcp/grants', {
      method: 'POST',
      body: {
        connector_id: grantConnectorId.value,
        server_id: grantServerId.value,
        tool_name: grantToolName.value,
        grantee_scope: grantScope.value.trim(),
      },
    })
    toast.add({ title: 'Tool grant created', color: 'success' })
    grantScope.value = ''
    await loadAll()
  } catch (e) {
    toast.add({ title: 'Grant failed', description: String(e), color: 'error' })
  }
}

async function revokeGrant(grantId: string) {
  try {
    await api.request(`/v1/mcp/grants/${encodeURIComponent(grantId)}`, { method: 'DELETE' })
    toast.add({ title: 'Grant revoked', color: 'success' })
    await loadAll()
  } catch (e) {
    toast.add({ title: 'Revoke failed', description: String(e), color: 'error' })
  }
}

onMounted(loadAll)
</script>

<template>
  <div class="max-w-[1440px] w-full mx-auto p-4 sm:p-6 space-y-5">
    <!-- Page Header -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-highlighted">MCP Servers, Tools &amp; Grants</h1>
        <p class="text-sm text-muted">
          Search connected MCP servers and plugins, inspect parameter schemas, configure approval policies, and manage shared tool grants.
        </p>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          :icon="sidebarOpen ? 'i-lucide-panel-left-close' : 'i-lucide-panel-left-open'"
          :label="sidebarOpen ? 'Hide sidebar' : 'Show sidebar'"
          @click="sidebarOpen = !sidebarOpen"
        />
        <UButton
          to="/plugins"
          size="xs"
          icon="i-lucide-blocks"
          color="neutral"
          variant="ghost"
          label="Plugin Store"
        />
        <UButton
          to="/settings?tab=integrations"
          size="xs"
          icon="i-lucide-key-round"
          color="neutral"
          variant="ghost"
          label="OAuth2 Logins"
        />
        <UButton
          to="/doc/custom-mcp-sdk"
          size="xs"
          icon="i-lucide-plug"
          color="neutral"
          variant="ghost"
          label="Build a Go plugin"
        />
        <UButton
          size="xs"
          icon="i-lucide-refresh-cw"
          color="neutral"
          variant="outline"
          label="Refresh"
          :loading="loading"
          @click="loadAll"
        />
      </div>
    </div>

    <!-- Main Split Layout: Collapsible Sidebar + Tools Workspace -->
    <div class="flex flex-col lg:flex-row gap-5 items-start">
      <!-- Collapsible Left Sidebar -->
      <aside
        v-if="sidebarOpen"
        class="w-full lg:w-72 shrink-0 space-y-4"
        aria-label="MCP servers sidebar"
      >
        <UCard class="lma-panel">
          <template #header>
            <div class="flex items-center justify-between gap-2">
              <h2 class="text-xs font-semibold uppercase tracking-wide text-highlighted">
                Servers ({{ servers.length }})
              </h2>
              <span class="text-[11px] text-muted">{{ totalToolCount }} tools</span>
            </div>
          </template>

          <div class="space-y-3">
            <UInput
              v-model="serverSearch"
              size="xs"
              icon="i-lucide-search"
              placeholder="Filter servers or tools…"
              aria-label="Filter connected MCP servers"
            />

            <div class="max-h-[26rem] overflow-y-auto pr-1 space-y-1">
              <button
                type="button"
                class="w-full text-left rounded-lg px-2.5 py-2 text-xs flex items-center justify-between gap-2 transition-colors"
                :class="selectedServerKey === ''
                  ? 'bg-accented/70 text-highlighted font-semibold border border-primary/40'
                  : 'hover:bg-muted/60 text-default border border-transparent'"
                @click="selectedServerKey = ''"
              >
                <span class="truncate">All servers</span>
                <UBadge color="neutral" variant="subtle" size="xs">{{ totalToolCount }}</UBadge>
              </button>

              <p v-if="filteredSidebarServers.length === 0" class="text-xs text-muted px-2 py-3 text-center">
                No matching servers.
              </p>

              <button
                v-for="srv in filteredSidebarServers"
                :key="serverKey(srv)"
                type="button"
                class="w-full text-left rounded-lg px-2.5 py-2 text-xs flex items-center justify-between gap-2 transition-colors"
                :class="selectedServerKey === serverKey(srv)
                  ? 'bg-accented/70 text-highlighted font-semibold border border-primary/40'
                  : 'hover:bg-muted/60 text-default border border-transparent'"
                @click="selectedServerKey = serverKey(srv)"
              >
                <span class="flex items-center gap-2 min-w-0">
                  <span
                    class="size-2 rounded-full shrink-0"
                    :class="resolveServerStatus(srv) === 'online' ? 'bg-success' : 'bg-muted-foreground/50'"
                  />
                  <span class="truncate">{{ srv.name || resolveServerId(srv) }}</span>
                </span>
                <UBadge color="neutral" variant="subtle" size="xs" class="shrink-0">
                  {{ srv.tools?.length ?? 0 }}
                </UBadge>
              </button>
            </div>
          </div>
        </UCard>

        <!-- Collapsible Built-in Tools reference in sidebar -->
        <UCard class="lma-panel">
          <template #header>
            <button
              type="button"
              class="w-full flex items-center justify-between gap-2 text-left"
              @click="builtinToolsOpen = !builtinToolsOpen"
            >
              <span class="text-xs font-semibold uppercase tracking-wide text-highlighted">
                Built-in Tools ({{ builtinToolsReference.length }})
              </span>
              <UIcon
                :name="builtinToolsOpen ? 'i-lucide-chevron-down' : 'i-lucide-chevron-right'"
                class="size-4 text-muted"
              />
            </button>
          </template>

          <div v-if="builtinToolsOpen" class="space-y-2 text-xs">
            <div
              v-for="bt in builtinToolsReference"
              :key="bt.name"
              class="rounded-lg border border-muted bg-default p-2 space-y-0.5"
            >
              <div class="flex items-center justify-between gap-1">
                <code class="font-mono font-medium text-highlighted">{{ bt.name }}</code>
                <UBadge color="neutral" variant="subtle" size="xs">{{ bt.badge }}</UBadge>
              </div>
              <p class="text-[11px] text-muted">{{ bt.desc }}</p>
            </div>
            <NuxtLink to="/" class="block text-[11px] text-primary hover:underline pt-1">
              Configure in Chat →
            </NuxtLink>
          </div>
          <p v-else class="text-[11px] text-muted">
            Click to view built-in web, docs, time, and file tools.
          </p>
        </UCard>
      </aside>

      <!-- Main Right Workspace -->
      <div class="flex-1 min-w-0 space-y-5 w-full">
        <!-- Connected MCP Servers & Tools -->
        <UCard class="lma-panel">
          <template #header>
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex items-center gap-2">
                <h2 class="text-sm font-semibold text-highlighted">
                  Connected MCP Servers ({{ visibleServers.length }})
                </h2>
                <UButton
                  v-if="selectedServerKey"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-x"
                  label="Show all"
                  @click="selectedServerKey = ''"
                />
              </div>

              <div class="flex flex-wrap items-center gap-1.5">
                <UInput
                  v-model="toolSearch"
                  size="xs"
                  icon="i-lucide-search"
                  placeholder="Search tools…"
                  class="w-44 sm:w-56"
                  aria-label="Search MCP tools"
                />
                <select
                  v-model="policyFilter"
                  aria-label="Filter tools by policy"
                  class="rounded-md border border-default bg-default px-2 py-1 text-xs text-default"
                >
                  <option value="all">All policies</option>
                  <option value="allow">Allow</option>
                  <option value="ask">Ask</option>
                  <option value="deny">Deny</option>
                </select>
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  label="Collapse all"
                  @click="setAllServersCollapsed(true)"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  label="Expand all"
                  @click="setAllServersCollapsed(false)"
                />
              </div>
            </div>
          </template>

          <div v-if="servers.length === 0" class="py-8 text-center text-sm text-muted space-y-2">
            <p>
              No MCP servers registered yet. Install plugins from the <NuxtLink to="/plugins" class="text-primary underline">Plugin Store</NuxtLink> or add servers to <code class="font-mono">~/.config/lma/mcp.yaml</code> and run <code class="font-mono">lma connect</code>.
            </p>
            <NuxtLink to="/doc/plugins" class="inline-block text-xs text-primary hover:underline">
              Read the Plugins &amp; MCP guide →
            </NuxtLink>
          </div>

          <div v-else-if="visibleServers.length === 0" class="py-8 text-center text-xs text-muted">
            No MCP tools matched your search or policy filter.
          </div>

          <div v-else class="space-y-3 max-h-[40rem] overflow-y-auto pr-1">
            <div
              v-for="srv in visibleServers"
              :key="serverKey(srv)"
              class="rounded-xl border border-muted bg-default p-3.5 space-y-3"
            >
              <!-- Collapsible server header -->
              <div class="flex items-center justify-between gap-2">
                <button
                  type="button"
                  class="flex items-center gap-2 min-w-0 text-left flex-1"
                  @click="toggleServerCollapsed(serverKey(srv))"
                >
                  <UIcon
                    :name="collapsedServers[serverKey(srv)] ? 'i-lucide-chevron-right' : 'i-lucide-chevron-down'"
                    class="size-4 text-muted shrink-0"
                  />
                  <div class="min-w-0">
                    <div class="flex flex-wrap items-center gap-2">
                      <p class="text-sm font-semibold text-highlighted truncate">{{ srv.name || resolveServerId(srv) }}</p>
                      <UBadge color="neutral" variant="subtle" size="xs">
                        {{ filteredToolsForServer(srv).length }}/{{ srv.tools?.length ?? 0 }} tools
                      </UBadge>
                      <UBadge v-if="srv.auth?.type === 'oauth2'" color="info" variant="soft" size="xs">
                        OAuth2 ({{ srv.auth.credential_scope || 'owner' }})
                      </UBadge>
                    </div>
                    <p class="text-xs text-muted font-mono truncate">
                      {{ resolveServerId(srv) }} · {{ srv.transport }} · connector {{ srv.connector_id.slice(0, 8) }}
                    </p>
                  </div>
                </button>
                <div class="flex items-center gap-1.5 shrink-0">
                  <UButton
                    v-if="srv.auth?.type === 'oauth2'"
                    size="xs"
                    color="primary"
                    variant="soft"
                    icon="i-lucide-key-round"
                    label="Sign in"
                    @click="startServerOAuth(srv)"
                  />
                  <UBadge
                    :color="resolveServerStatus(srv) === 'online' ? 'success' : 'neutral'"
                    variant="soft"
                    size="xs"
                  >
                    {{ resolveServerStatus(srv) }}
                  </UBadge>
                </div>
              </div>

              <!-- Tools list (collapsible) -->
              <template v-if="!collapsedServers[serverKey(srv)]">
                <div v-if="filteredToolsForServer(srv).length === 0" class="text-xs text-muted py-1 pl-6">
                  No matching tools on this server.
                </div>

                <div v-else class="space-y-2 pl-0 sm:pl-5">
                  <div
                    v-for="tool in filteredToolsForServer(srv)"
                    :key="tool.name"
                    class="rounded-lg border border-muted bg-muted/30 p-2.5 text-xs space-y-2"
                  >
                    <div class="flex flex-wrap items-start justify-between gap-2">
                      <div class="min-w-0 flex-1 space-y-0.5">
                        <div class="flex flex-wrap items-center gap-1.5">
                          <code class="font-mono font-semibold text-highlighted">{{ tool.name }}</code>
                          <UBadge v-if="tool.read_only_hint" color="success" variant="subtle" size="xs">
                            Read-only
                          </UBadge>
                          <UBadge v-if="tool.destructive_hint" color="error" variant="subtle" size="xs">
                            Destructive
                          </UBadge>
                          <UBadge v-if="tool.app_only" color="info" variant="subtle" size="xs">App UI</UBadge>
                        </div>
                        <p class="text-muted leading-relaxed">
                          {{ tool.description || 'No description provided.' }}
                        </p>
                        <p v-if="approvalNote(tool)" class="text-warning leading-relaxed">{{ approvalNote(tool) }}</p>
                      </div>

                      <div class="flex items-center gap-1 shrink-0" role="group" :aria-label="`Policy for ${tool.name}`">
                        <UButton
                          v-for="mode in (['allow', 'ask', 'deny'] as const)"
                          :key="mode"
                          size="xs"
                          :color="resolveToolPolicyMode(tool) === mode ? 'primary' : 'neutral'"
                          :variant="resolveToolPolicyMode(tool) === mode ? 'soft' : 'ghost'"
                          :label="mode"
                          :disabled="mode === 'allow' && Boolean(tool.require_confirmation)"
                          @click="setToolPolicy(srv, tool.name, mode)"
                        />
                      </div>
                    </div>

                    <!-- Parameter summary + quick Grant button -->
                    <div class="flex flex-wrap items-center justify-between gap-2 pt-1 border-t border-muted/60">
                      <button
                        type="button"
                        class="text-[11px] text-primary hover:underline inline-flex items-center gap-1"
                        @click="toggleSchema(`${serverKey(srv)}:${tool.name}`)"
                      >
                        <UIcon
                          :name="expandedSchemas[`${serverKey(srv)}:${tool.name}`] ? 'i-lucide-chevron-down' : 'i-lucide-chevron-right'"
                          class="size-3"
                        />
                        <span>Parameters ({{ schemaProperties(tool).length }})</span>
                      </button>

                      <UButton
                        v-if="tool.ui?.app_resource_uri || tool.ui?.a2ui_resource_uri"
                        size="xs"
                        color="primary"
                        variant="soft"
                        icon="i-lucide-app-window"
                        :label="previewAppKey === `${serverKey(srv)}:${tool.name}` ? 'Close UI' : 'Preview UI'"
                        @click="previewAppKey = previewAppKey === `${serverKey(srv)}:${tool.name}` ? '' : `${serverKey(srv)}:${tool.name}`; previewFormat = tool.ui?.a2ui_resource_uri ? 'a2ui' : 'app'; previewResult = undefined; previewArguments = '{}'"
                      />
                      <UButton
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        icon="i-lucide-share-2"
                        label="Use in Grant"
                        @click="prefillGrant(srv, tool)"
                      />
                    </div>

                    <div v-if="previewAppKey === `${serverKey(srv)}:${tool.name}` && tool.ui" class="space-y-2">
                      <div class="flex items-start gap-2">
                        <UTextarea v-model="previewArguments" aria-label="Tool arguments as JSON" :rows="2" class="min-w-0 flex-1 font-mono text-xs" />
                        <UButton size="xs" color="primary" :loading="previewRunning" label="Run tool" @click="runPreview(srv, tool)" />
                      </div>
                      <p v-if="previewError" role="alert" class="text-xs text-error">{{ previewError }}</p>
                      <div v-if="tool.ui.app_resource_uri && tool.ui.a2ui_resource_uri" class="flex gap-2 text-xs">
                        <UButton size="xs" :variant="previewFormat === 'a2ui' ? 'soft' : 'ghost'" label="A2UI" @click="previewFormat = 'a2ui'" />
                        <UButton size="xs" :variant="previewFormat === 'app' ? 'soft' : 'ghost'" label="MCP App" @click="previewFormat = 'app'" />
                      </div>
                      <McpA2UIView
                        v-if="previewFormat === 'a2ui' && tool.ui.a2ui_resource_uri"
                        :connector-id="srv.connector_id"
                        :server-id="resolveServerId(srv)"
                        :tool-name="tool.name"
                        :result="previewResult"
                      />
                      <McpAppView
                        v-else-if="tool.ui.app_resource_uri"
                      :connector-id="srv.connector_id"
                      :server-id="resolveServerId(srv)"
                      :tool-name="tool.name"
                      :arguments="previewParsedArguments"
                      :result="previewResult"
                      />
                    </div>

                    <!-- Expanded parameter schema -->
                    <div
                      v-if="expandedSchemas[`${serverKey(srv)}:${tool.name}`]"
                      class="rounded-md bg-default border border-muted p-2 space-y-1 text-[11px]"
                    >
                      <p v-if="schemaProperties(tool).length === 0" class="text-muted">
                        Takes no arguments.
                      </p>
                      <div
                        v-for="param in schemaProperties(tool)"
                        :key="param.name"
                        class="flex flex-wrap items-baseline gap-1.5"
                      >
                        <code class="font-mono text-highlighted font-medium">{{ param.name }}</code>
                        <span class="text-muted">({{ param.type }}{{ param.required ? ', required' : '' }})</span>
                        <span v-if="param.description" class="text-muted">— {{ param.description }}</span>
                      </div>
                    </div>
                  </div>
                </div>
              </template>
            </div>
          </div>
        </UCard>

        <!-- Collapsible Tool Grants & Recent Tool Audit -->
        <div class="grid gap-5 md:grid-cols-2">
          <UCard class="lma-panel">
            <template #header>
              <button
                type="button"
                class="w-full flex items-center justify-between gap-2 text-left"
                @click="grantsOpen = !grantsOpen"
              >
                <h2 class="text-sm font-semibold text-highlighted">Tool Grants ({{ grants.length }})</h2>
                <UIcon
                  :name="grantsOpen ? 'i-lucide-chevron-down' : 'i-lucide-chevron-right'"
                  class="size-4 text-muted"
                />
              </button>
            </template>

            <div v-if="grantsOpen">
              <form class="grid gap-2 sm:grid-cols-2 mb-4" @submit.prevent="createGrant">
                <UInput v-model="grantConnectorId" placeholder="Connector ID" size="sm" aria-label="Connector ID" />
                <UInput v-model="grantServerId" placeholder="Server ID" size="sm" aria-label="Server ID" />
                <UInput v-model="grantToolName" placeholder="Tool name" size="sm" aria-label="Tool name" />
                <UInput v-model="grantScope" placeholder="Scope (e.g. user:uuid)" size="sm" aria-label="Grantee scope" />
                <div class="sm:col-span-2 flex justify-end">
                  <UButton type="submit" color="primary" size="xs" label="Grant access" />
                </div>
              </form>

              <div v-if="grants.length === 0" class="text-xs text-muted py-3">
                No active tool grants. Click <strong>Use in Grant</strong> on any tool to share it.
              </div>
              <ul v-else class="space-y-2 max-h-60 overflow-y-auto pr-1">
                <li
                  v-for="g in grants"
                  :key="g.id"
                  class="flex items-center justify-between gap-2 rounded border border-muted bg-default p-2.5 text-xs"
                >
                  <div class="min-w-0">
                    <p class="font-mono text-highlighted truncate">{{ g.server_id }}/{{ g.tool_name }}</p>
                    <p class="text-muted">Scope: {{ g.grantee_scope }}</p>
                  </div>
                  <UButton
                    size="xs"
                    color="error"
                    variant="soft"
                    label="Revoke"
                    @click="revokeGrant(g.id)"
                  />
                </li>
              </ul>
            </div>
            <p v-else class="text-xs text-muted">
              Expand to manage per-tool sharing grants ({{ grants.length }} active).
            </p>
          </UCard>

          <UCard class="lma-panel">
            <template #header>
              <button
                type="button"
                class="w-full flex items-center justify-between gap-2 text-left"
                @click="auditOpen = !auditOpen"
              >
                <h2 class="text-sm font-semibold text-highlighted">Recent Tool Audit ({{ audit.length }})</h2>
                <UIcon
                  :name="auditOpen ? 'i-lucide-chevron-down' : 'i-lucide-chevron-right'"
                  class="size-4 text-muted"
                />
              </button>
            </template>

            <div v-if="auditOpen">
              <div v-if="audit.length === 0" class="text-xs text-muted py-3">
                No MCP tool calls audited yet.
              </div>
              <ul v-else class="space-y-1.5 max-h-60 overflow-y-auto pr-1 text-xs">
                <li
                  v-for="ev in audit"
                  :key="ev.id"
                  class="rounded border border-muted bg-default px-2.5 py-2 flex items-center justify-between gap-2"
                >
                  <div class="min-w-0">
                    <p class="font-mono text-highlighted truncate">
                      {{ ev.server_id && ev.tool_name ? `${ev.server_id}/${ev.tool_name}` : `${ev.operation} · ${ev.target_id}` }}
                    </p>
                    <p class="text-muted">{{ ev.actor_id }} · {{ new Date(ev.created_at).toLocaleString() }}</p>
                  </div>
                  <UBadge
                    :color="ev.decision === 'allow' ? 'success' : 'error'"
                    variant="soft"
                    size="xs"
                  >
                    {{ ev.decision }}
                  </UBadge>
                </li>
              </ul>
            </div>
            <p v-else class="text-xs text-muted">
              Expand to inspect recent MCP tool call decisions ({{ audit.length }} recorded).
            </p>
          </UCard>
        </div>
      </div>
    </div>
  </div>
</template>
