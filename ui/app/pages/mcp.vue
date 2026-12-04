<script setup lang="ts">
import type { MCPAuditRecord, MCPGrantRecord, MCPServerRecord } from '~/types/api'

const api = useApi()
const toast = useToast()

const servers = ref<MCPServerRecord[]>([])
const grants = ref<MCPGrantRecord[]>([])
const audit = ref<MCPAuditRecord[]>([])
const loading = ref(false)

const grantConnectorId = ref('')
const grantServerId = ref('')
const grantToolName = ref('')
const grantScope = ref('')

async function loadAll() {
  loading.value = true
  try {
    const [srvRes, grantRes, auditRes] = await Promise.allSettled([
      api.request<{ items?: MCPServerRecord[]; servers?: MCPServerRecord[] } | MCPServerRecord[]>('/v1/mcp/servers'),
      api.request<{ items?: MCPGrantRecord[]; grants?: MCPGrantRecord[] } | MCPGrantRecord[]>('/v1/mcp/grants'),
      api.request<{ items?: MCPAuditRecord[]; events?: MCPAuditRecord[] } | MCPAuditRecord[]>('/v1/mcp/audit'),
    ])
    if (srvRes.status === 'fulfilled') {
      servers.value = Array.isArray(srvRes.value) ? srvRes.value : (srvRes.value.items ?? srvRes.value.servers ?? [])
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
  try {
    await api.request(
      `/v1/mcp/servers/${encodeURIComponent(server.server_id)}/tools/${encodeURIComponent(toolName)}/policy`,
      {
        method: 'PUT',
        body: { connector_id: server.connector_id, mode },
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
          Inspect connected MCP servers, configure per-tool approval policies, and manage shared tool grants.
        </p>
      </div>
      <UButton
        icon="i-lucide-refresh-cw"
        color="neutral"
        variant="outline"
        label="Refresh"
        :loading="loading"
        @click="loadAll"
      />
    </div>

    <div class="grid gap-6 lg:grid-cols-2">
      <!-- Servers & tools -->
      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-sm font-semibold text-highlighted">Connected MCP Servers</h2>
        </template>

        <div v-if="servers.length === 0" class="py-8 text-center text-sm text-muted">
          No MCP servers registered yet. Run <code class="font-mono">lma mcp add</code> and <code class="font-mono">lma connect</code>.
        </div>

        <div v-else class="space-y-4">
          <div
            v-for="srv in servers"
            :key="`${srv.connector_id}:${srv.server_id}`"
            class="rounded-lg border border-muted bg-default p-3 space-y-2.5"
          >
            <div class="flex items-center justify-between gap-2">
              <div>
                <p class="text-sm font-medium text-highlighted">{{ srv.name || srv.server_id }}</p>
                <p class="text-xs text-muted">{{ srv.transport }} · connector {{ srv.connector_id.slice(0, 8) }}</p>
              </div>
              <UBadge :color="srv.status === 'online' ? 'success' : 'neutral'" variant="soft" size="xs">
                {{ srv.status || 'registered' }}
              </UBadge>
            </div>

            <div v-if="srv.tools && srv.tools.length > 0" class="space-y-1.5">
              <div
                v-for="tool in srv.tools"
                :key="tool.name"
                class="rounded border border-muted bg-muted/30 p-2 text-xs flex flex-wrap items-center justify-between gap-2"
              >
                <div class="min-w-0 flex-1">
                  <p class="font-mono font-medium text-highlighted">{{ tool.name }}</p>
                  <p class="text-muted truncate">{{ tool.description || 'No description' }}</p>
                </div>
                <div class="flex items-center gap-1" role="group" :aria-label="`Policy for ${tool.name}`">
                  <UButton
                    v-for="mode in (['allow', 'ask', 'deny'] as const)"
                    :key="mode"
                    size="xs"
                    :color="tool.policy?.mode === mode ? 'primary' : 'neutral'"
                    :variant="tool.policy?.mode === mode ? 'soft' : 'ghost'"
                    :label="mode"
                    @click="setToolPolicy(srv, tool.name, mode)"
                  />
                </div>
              </div>
            </div>
          </div>
        </div>
      </UCard>

      <!-- Grants & Audit -->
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
            No active tool grants.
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
            <h2 class="text-sm font-semibold text-highlighted">Recent Tool Audit</h2>
          </template>

          <div v-if="audit.length === 0" class="text-xs text-muted py-3">
            No tool audit events recorded yet.
          </div>
          <ul v-else class="space-y-2 max-h-64 overflow-y-auto">
            <li
              v-for="ev in audit"
              :key="ev.id"
              class="flex items-center justify-between gap-2 text-xs border-b border-muted pb-1.5 last:border-b-0"
            >
              <div class="min-w-0">
                <p class="font-medium text-highlighted truncate">{{ ev.operation }} · {{ ev.target_id }}</p>
                <p class="text-muted">{{ ev.created_at }}</p>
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
