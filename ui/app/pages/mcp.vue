<script setup lang="ts">
import type { MCPAuditRecord, MCPGrantRecord, MCPServerRecord, MCPToolRecord } from '~/types/api'

const api = useApi()
const toast = useToast()

const servers = ref<MCPServerRecord[]>([])
const grants = ref<MCPGrantRecord[]>([])
const audit = ref<MCPAuditRecord[]>([])
const loading = ref(false)
const expandedSchemas = ref<Record<string, boolean>>({})

const grantConnectorId = ref('')
const grantServerId = ref('')
const grantToolName = ref('')
const grantScope = ref('')

function resolveServerId(srv: MCPServerRecord): string {
  return srv.server_id || srv.id || srv.name
}

function resolveServerStatus(srv: MCPServerRecord): string {
  if (srv.status) return srv.status
  if (typeof srv.healthy === 'boolean') return srv.healthy ? 'online' : 'offline'
  return 'registered'
}

function resolveToolPolicyMode(tool: MCPToolRecord): 'allow' | 'ask' | 'deny' {
  if (tool.policy?.mode) return tool.policy.mode
  if (tool.allowed === false) return 'deny'
  if (tool.require_confirmation) return 'ask'
  return 'allow'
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

function prefillGrant(srv: MCPServerRecord, tool: MCPToolRecord) {
  grantConnectorId.value = srv.connector_id
  grantServerId.value = resolveServerId(srv)
  grantToolName.value = tool.name
  toast.add({
    title: `Selected ${resolveServerId(srv)}/${tool.name}`,
    description: 'Enter a grantee scope (e.g. user:uuid) and click Grant access.',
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
    toast.add({ title: `Policy for ${toolName} set to ${mode}`, color: 'success' })
    await loadAll()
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
  <div class="max-w-6xl w-full mx-auto p-4 sm:p-6 space-y-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-highlighted">MCP Servers, Tools &amp; Grants</h1>
        <p class="text-sm text-muted">
          Inspect connected MCP servers, view supported tools &amp; parameter schemas, configure approval policies, and manage shared tool grants.
        </p>
      </div>
      <div class="flex items-center gap-2">
        <UButton
          to="/settings?tab=integrations"
          icon="i-lucide-key-round"
          color="neutral"
          variant="ghost"
          label="OAuth2 Logins"
        />
        <UButton
          to="/doc/custom-mcp-sdk"
          icon="i-lucide-plug"
          color="neutral"
          variant="ghost"
          label="Build a Go plugin"
        />
        <UButton
          icon="i-lucide-refresh-cw"
          color="neutral"
          variant="outline"
          label="Refresh"
          :loading="loading"
          @click="loadAll"
        />
      </div>
    </div>

    <div class="grid gap-6 lg:grid-cols-2">
      <!-- Servers & tools -->
      <UCard class="lma-panel">
        <template #header>
          <div class="flex items-center justify-between gap-2">
            <h2 class="text-sm font-semibold text-highlighted">Connected MCP Servers ({{ servers.length }})</h2>
            <span class="text-xs text-muted">
              {{ servers.reduce((acc, s) => acc + (s.tools?.length ?? 0), 0) }} tools discovered
            </span>
          </div>
        </template>

        <div v-if="servers.length === 0" class="py-8 text-center text-sm text-muted space-y-2">
          <p>
            No MCP servers registered yet. Add servers to <code class="font-mono">~/.config/lma/mcp.yaml</code> and run <code class="font-mono">lma connect</code>.
          </p>
          <NuxtLink to="/doc/custom-mcp-sdk" class="inline-block text-xs text-primary hover:underline">
            Read the Go MCP Plugin SDK guide →
          </NuxtLink>
        </div>

        <div v-else class="space-y-4">
          <div
            v-for="srv in servers"
            :key="`${srv.connector_id}:${resolveServerId(srv)}`"
            class="rounded-xl border border-muted bg-default p-3.5 space-y-3"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="min-w-0">
                <div class="flex items-center gap-2">
                  <p class="text-sm font-semibold text-highlighted truncate">{{ srv.name || resolveServerId(srv) }}</p>
                  <UBadge color="neutral" variant="subtle" size="xs">
                    {{ srv.tools?.length ?? 0 }} tool{{ (srv.tools?.length ?? 0) === 1 ? '' : 's' }}
                  </UBadge>
                  <UBadge v-if="srv.auth?.type === 'oauth2'" color="info" variant="soft" size="xs">
                    OAuth2 ({{ srv.auth.credential_scope || 'owner' }})
                  </UBadge>
                </div>
                <p class="text-xs text-muted font-mono">
                  {{ resolveServerId(srv) }} · {{ srv.transport }} · connector {{ srv.connector_id.slice(0, 8) }}
                </p>
              </div>
              <div class="flex items-center gap-1.5">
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

            <div v-if="!srv.tools || srv.tools.length === 0" class="text-xs text-muted py-1">
              No tools advertised by this server yet.
            </div>

            <div v-else class="space-y-2">
              <div
                v-for="tool in srv.tools"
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
                    </div>
                    <p class="text-muted leading-relaxed">
                      {{ tool.description || 'No description provided.' }}
                    </p>
                  </div>

                  <div class="flex items-center gap-1 shrink-0" role="group" :aria-label="`Policy for ${tool.name}`">
                    <UButton
                      v-for="mode in (['allow', 'ask', 'deny'] as const)"
                      :key="mode"
                      size="xs"
                      :color="resolveToolPolicyMode(tool) === mode ? 'primary' : 'neutral'"
                      :variant="resolveToolPolicyMode(tool) === mode ? 'soft' : 'ghost'"
                      :label="mode"
                      @click="setToolPolicy(srv, tool.name, mode)"
                    />
                  </div>
                </div>

                <!-- Parameter summary + quick Grant button -->
                <div class="flex flex-wrap items-center justify-between gap-2 pt-1 border-t border-muted/60">
                  <button
                    type="button"
                    class="text-[11px] text-primary hover:underline inline-flex items-center gap-1"
                    @click="toggleSchema(`${srv.connector_id}:${resolveServerId(srv)}:${tool.name}`)"
                  >
                    <UIcon
                      :name="expandedSchemas[`${srv.connector_id}:${resolveServerId(srv)}:${tool.name}`] ? 'i-lucide-chevron-down' : 'i-lucide-chevron-right'"
                      class="size-3"
                    />
                    <span>
                      Parameters ({{ schemaProperties(tool).length }})
                    </span>
                  </button>

                  <UButton
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    icon="i-lucide-share-2"
                    label="Use in Grant"
                    @click="prefillGrant(srv, tool)"
                  />
                </div>

                <!-- Expanded parameter schema -->
                <div
                  v-if="expandedSchemas[`${srv.connector_id}:${resolveServerId(srv)}:${tool.name}`]"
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
          </div>
        </div>
      </UCard>

      <!-- Grants, Built-in Tools & Audit -->
      <div class="space-y-6">
        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-sm font-semibold text-highlighted">Tool Grants</h2>
          </template>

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
          <ul v-else class="space-y-2">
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
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <div class="flex items-center justify-between gap-2">
              <h2 class="text-sm font-semibold text-highlighted">Built-in LMA Tools</h2>
              <NuxtLink to="/" class="text-xs text-primary hover:underline">
                Configure in Chat →
              </NuxtLink>
            </div>
          </template>

          <ul class="space-y-2 text-xs">
            <li
              v-for="bt in builtinToolsReference"
              :key="bt.name"
              class="rounded-lg border border-muted bg-default p-2.5 flex items-center justify-between gap-2"
            >
              <div class="min-w-0">
                <code class="font-mono font-medium text-highlighted">{{ bt.name }}</code>
                <p class="text-muted">{{ bt.desc }}</p>
              </div>
              <UBadge color="neutral" variant="subtle" size="xs">{{ bt.badge }}</UBadge>
            </li>
          </ul>
        </UCard>

        <UCard class="lma-panel">
          <template #header>
            <h2 class="text-sm font-semibold text-highlighted">Recent Tool Audit ({{ audit.length }})</h2>
          </template>

          <div v-if="audit.length === 0" class="text-xs text-muted py-3">
            No MCP tool calls audited yet.
          </div>
          <ul v-else class="space-y-1.5 max-h-60 overflow-y-auto text-xs">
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
        </UCard>
      </div>
    </div>
  </div>
</template>
