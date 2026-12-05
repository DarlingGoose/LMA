<script setup lang="ts">
interface PendingDeviceShare {
  id: string
  owner_username?: string
  connector_name?: string
  connector_id: string
  status: string
}

interface PendingItemShare {
  id: string
  owner_username?: string
  item_kind: string
  item_ids: string[]
  status: string
}

const api = useApi()
const toast = useToast()
const { user } = useAuth()
const { pendingInvitations, refreshAll: refreshWorkspaces, respondToWorkspaceInvitation } = useWorkspaceContext()
const {
  pendingApprovals,
  browserEnabled,
  permission: notifPermission,
  init: initNotifications,
  setBrowserEnabled,
} = useNotifications()

const pendingDeviceShares = ref<PendingDeviceShare[]>([])
const pendingItemShares = ref<PendingItemShare[]>([])
const loading = ref(false)
const actingId = ref('')

const totalPending = computed(
  () => pendingApprovals.value.length + pendingInvitations.value.length + pendingDeviceShares.value.length + pendingItemShares.value.length,
)

async function refreshNotifications() {
  if (!user.value) return
  loading.value = true
  try {
    const [sharesRes, itemSharesRes] = await Promise.allSettled([
      api.request<{ incoming?: PendingDeviceShare[] }>('/v1/shares'),
      api.request<{ incoming?: PendingItemShare[] }>('/v1/item-shares'),
      refreshWorkspaces(),
    ])
    if (sharesRes.status === 'fulfilled') {
      pendingDeviceShares.value = (sharesRes.value.incoming ?? []).filter(s => s.status === 'pending')
    }
    if (itemSharesRes.status === 'fulfilled') {
      pendingItemShares.value = (itemSharesRes.value.incoming ?? []).filter(s => s.status === 'pending')
    }
  } finally {
    loading.value = false
  }
}

async function handleWorkspaceInvite(workspaceId: string, invitationId: string, decision: 'accept' | 'decline') {
  actingId.value = invitationId
  try {
    await respondToWorkspaceInvitation(workspaceId, invitationId, decision)
    toast.add({
      title: decision === 'accept' ? 'Joined shared workspace' : 'Invitation declined',
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: 'Action failed', description: String(e), color: 'error' })
  } finally {
    actingId.value = ''
  }
}

async function handleDeviceShare(id: string, decision: 'accept' | 'decline') {
  actingId.value = id
  try {
    await api.request(`/v1/shares/${encodeURIComponent(id)}/respond`, {
      method: 'POST',
      body: { decision },
    })
    toast.add({
      title: decision === 'accept' ? 'Shared device accepted' : 'Device share declined',
      color: 'success',
    })
    await refreshNotifications()
  } catch (e) {
    toast.add({ title: 'Action failed', description: String(e), color: 'error' })
  } finally {
    actingId.value = ''
  }
}

async function handleItemShare(id: string, decision: 'accept' | 'decline') {
  actingId.value = id
  try {
    await api.request(`/v1/item-shares/${encodeURIComponent(id)}/respond`, {
      method: 'POST',
      body: { decision },
    })
    toast.add({
      title: decision === 'accept' ? 'Shared item accepted' : 'Item share declined',
      color: 'success',
    })
    await refreshNotifications()
  } catch (e) {
    toast.add({ title: 'Action failed', description: String(e), color: 'error' })
  } finally {
    actingId.value = ''
  }
}

onMounted(() => {
  initNotifications()
  if (user.value) {
    refreshNotifications()
  }
})
</script>

<template>
  <UPopover v-if="user" :content="{ align: 'end', sideOffset: 8 }">
    <UButton
      color="neutral"
      variant="ghost"
      size="sm"
      icon="i-lucide-bell"
      :aria-label="totalPending > 0 ? `Notifications (${totalPending} pending)` : 'Notifications'"
      class="relative"
    >
      <template v-if="totalPending > 0" #trailing>
        <UBadge color="primary" variant="solid" size="xs">
          {{ totalPending }}
        </UBadge>
      </template>
    </UButton>

    <template #content>
      <div class="w-80 max-w-[92vw] p-3.5 space-y-3 text-xs">
        <div class="flex items-center justify-between gap-2">
          <div>
            <p class="text-sm font-semibold text-highlighted">Notifications</p>
            <p class="text-muted">Workspace &amp; sharing invitations</p>
          </div>
          <UButton
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-refresh-cw"
            :loading="loading"
            aria-label="Refresh notifications"
            @click="refreshNotifications"
          />
        </div>

        <p v-if="totalPending === 0" class="py-4 text-center text-muted">
          No pending approvals or invitations right now.
        </p>

        <div v-else class="space-y-3 max-h-80 overflow-y-auto">
          <!-- Pending tool approvals -->
          <div v-if="pendingApprovals.length > 0" class="space-y-2">
            <p class="font-semibold uppercase tracking-wider text-[11px] text-warning">
              Tool Approvals Needed ({{ pendingApprovals.length }})
            </p>
            <div
              v-for="ap in pendingApprovals"
              :key="ap.call_id"
              class="rounded-lg border border-warning/40 bg-warning/10 p-2.5 space-y-2"
            >
              <div>
                <p class="font-medium text-highlighted">
                  {{ ap.server_id ? `${ap.server_id}/${ap.tool_name}` : ap.tool_name }}
                </p>
                <p class="text-muted">
                  {{ ap.conversation_title || 'Active chat' }} is waiting for permission
                </p>
              </div>
              <UButton
                size="xs"
                color="warning"
                variant="solid"
                icon="i-lucide-message-square"
                label="Open chat to approve"
                @click="navigateTo({ path: '/', query: ap.conversation_id ? { conversation: ap.conversation_id } : {} })"
              />
            </div>
          </div>

          <!-- Workspace invitations -->
          <div v-if="pendingInvitations.length > 0" class="space-y-2">
            <p class="font-semibold uppercase tracking-wider text-[11px] text-muted">
              Shared Workspaces ({{ pendingInvitations.length }})
            </p>
            <div
              v-for="inv in pendingInvitations"
              :key="inv.id"
              class="rounded-lg border border-muted bg-default p-2.5 space-y-2"
            >
              <div>
                <p class="font-medium text-highlighted">
                  Join workspace: {{ inv.workspace_name || inv.workspace_id }}
                </p>
                <p class="text-muted">
                  Role: {{ inv.role }}
                  <span v-if="inv.inviter_username"> · from @{{ inv.inviter_username }}</span>
                </p>
              </div>
              <div class="flex items-center gap-1.5">
                <UButton
                  size="xs"
                  color="primary"
                  :loading="actingId === inv.id"
                  label="Join"
                  @click="handleWorkspaceInvite(inv.workspace_id, inv.id, 'accept')"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  :disabled="actingId === inv.id"
                  label="Decline"
                  @click="handleWorkspaceInvite(inv.workspace_id, inv.id, 'decline')"
                />
              </div>
            </div>
          </div>

          <!-- Incoming device shares -->
          <div v-if="pendingDeviceShares.length > 0" class="space-y-2">
            <p class="font-semibold uppercase tracking-wider text-[11px] text-muted">
              Shared Devices ({{ pendingDeviceShares.length }})
            </p>
            <div
              v-for="s in pendingDeviceShares"
              :key="s.id"
              class="rounded-lg border border-muted bg-default p-2.5 space-y-2"
            >
              <div>
                <p class="font-medium text-highlighted">
                  {{ s.connector_name || s.connector_id }}
                </p>
                <p class="text-muted">
                  Shared by {{ s.owner_username ? `@${s.owner_username}` : 'owner' }}
                </p>
              </div>
              <div class="flex items-center gap-1.5">
                <UButton
                  size="xs"
                  color="primary"
                  :loading="actingId === s.id"
                  label="Accept"
                  @click="handleDeviceShare(s.id, 'accept')"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  :disabled="actingId === s.id"
                  label="Decline"
                  @click="handleDeviceShare(s.id, 'decline')"
                />
              </div>
            </div>
          </div>

          <!-- Incoming chat / memory item shares -->
          <div v-if="pendingItemShares.length > 0" class="space-y-2">
            <p class="font-semibold uppercase tracking-wider text-[11px] text-muted">
              Shared Chats &amp; Memories ({{ pendingItemShares.length }})
            </p>
            <div
              v-for="is in pendingItemShares"
              :key="is.id"
              class="rounded-lg border border-muted bg-default p-2.5 space-y-2"
            >
              <div>
                <p class="font-medium text-highlighted">
                  {{ is.item_kind }} ({{ is.item_ids.length }} item{{ is.item_ids.length === 1 ? '' : 's' }})
                </p>
                <p class="text-muted">
                  From {{ is.owner_username ? `@${is.owner_username}` : 'owner' }}
                </p>
              </div>
              <div class="flex items-center gap-1.5">
                <UButton
                  size="xs"
                  color="primary"
                  :loading="actingId === is.id"
                  label="Accept"
                  @click="handleItemShare(is.id, 'accept')"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  :disabled="actingId === is.id"
                  label="Decline"
                  @click="handleItemShare(is.id, 'decline')"
                />
              </div>
            </div>
          </div>
        </div>

        <div class="pt-2 border-t border-muted flex items-center justify-between gap-2">
          <div class="min-w-0">
            <p class="font-medium text-default">Browser notifications</p>
            <p class="text-[11px] text-muted">
              {{ notifPermission === 'denied' ? 'Blocked in browser settings' : browserEnabled ? 'Alerts active when tab is hidden' : 'Get alerted when away from chat' }}
            </p>
          </div>
          <UButton
            size="xs"
            :color="browserEnabled ? 'success' : 'neutral'"
            :variant="browserEnabled ? 'soft' : 'outline'"
            :disabled="notifPermission === 'unsupported' || notifPermission === 'denied'"
            :label="browserEnabled ? 'On' : 'Enable'"
            @click="setBrowserEnabled(!browserEnabled)"
          />
        </div>

        <div class="pt-2 border-t border-muted flex items-center justify-between">
          <NuxtLink to="/workspaces" class="text-primary hover:underline">
            Workspaces
          </NuxtLink>
          <NuxtLink to="/settings?tab=sharing" class="text-primary hover:underline">
            Sharing &amp; Apps
          </NuxtLink>
        </div>
      </div>
    </template>
  </UPopover>
</template>
