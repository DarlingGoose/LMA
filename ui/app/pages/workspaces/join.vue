<script setup lang="ts">
definePageMeta({
  layout: 'auth',
})

interface WorkspaceInvitePreview {
  workspace_id?: string
  workspace_name: string
  role: string
  already_member?: boolean
  active: boolean
  expires_at?: string
}

const route = useRoute()
const api = useApi()
const toast = useToast()
const { user, registrationPolicy, fetchRegistrationPolicy } = useAuth()
const { refreshAll } = useWorkspaceContext()

const code = computed(() =>
  typeof route.query.code === 'string' ? route.query.code.trim() : '',
)

const { data: ssrPreview } = await useAsyncData<WorkspaceInvitePreview | null>(
  () => `ws-invite-preview-${code.value}`,
  async () => {
    if (!code.value) return null
    try {
      return await api.request<WorkspaceInvitePreview>('/v1/workspaces/join/preview', {
        query: { code: code.value },
      })
    } catch {
      return null
    }
  },
  { watch: [code] },
)

const preview = ref<WorkspaceInvitePreview | null>(ssrPreview.value ?? null)
const loadingPreview = ref(false)
const joining = ref(false)
const errorMessage = ref('')

watch(ssrPreview, (val) => {
  if (val && !preview.value) {
    preview.value = val
  }
})

usePageSeo({
  title: () => preview.value?.workspace_name
    ? `You've been invited to join "${preview.value.workspace_name}" — Local Model Anywhere`
    : "You've been invited to join a workspace — Local Model Anywhere",
  description: () => preview.value?.workspace_name
    ? `You have been invited to join the "${preview.value.workspace_name}" shared workspace${preview.value.role ? ` as a ${preview.value.role}` : ''} on Local Model Anywhere.`
    : 'Open this invite link to join a shared workspace on Local Model Anywhere.',
  path: '/workspaces/join',
  type: 'website',
})

const loginRedirectQuery = computed(() => ({
  redirect: route.fullPath,
}))

async function loadPreview() {
  if (!user.value || !code.value) return
  loadingPreview.value = true
  errorMessage.value = ''
  try {
    preview.value = await api.request<WorkspaceInvitePreview>('/v1/workspaces/join/preview', {
      query: { code: code.value },
    })
  } catch (e) {
    preview.value = null
    errorMessage.value = e instanceof Error ? e.message : 'This workspace invite link is invalid or has expired.'
  } finally {
    loadingPreview.value = false
  }
}

async function joinWorkspace() {
  if (!code.value) return
  joining.value = true
  errorMessage.value = ''
  try {
    const res = await api.request<{ workspace: { name: string }; already_member: boolean }>('/v1/workspaces/join', {
      method: 'POST',
      body: { code: code.value },
    })
    await refreshAll()
    toast.add({
      title: res.already_member
        ? `Already a member of ${res.workspace.name}`
        : `Joined ${res.workspace.name}`,
      color: 'success',
    })
    await navigateTo('/workspaces')
  } catch (e) {
    errorMessage.value = e instanceof Error ? e.message : 'Could not join workspace.'
  } finally {
    joining.value = false
  }
}

onMounted(async () => {
  if (user.value) {
    await loadPreview()
  } else {
    await fetchRegistrationPolicy()
  }
})
</script>

<template>
  <div class="w-full max-w-md space-y-5">
    <div class="text-center space-y-2">
      <div class="flex justify-center">
        <BrandMark size="lg" />
      </div>
      <h1 class="text-2xl font-semibold tracking-tight text-highlighted">
        {{ preview?.workspace_name ? `You've been invited to join ${preview.workspace_name}` : 'Workspace Invitation' }}
      </h1>
      <p class="text-sm text-muted">
        {{ preview?.workspace_name
          ? `Join this shared workspace${preview.role ? ` as a ${preview.role}` : ''} on Local Model Anywhere.`
          : 'Join a shared workspace on Local Model Anywhere.' }}
      </p>
    </div>

    <UCard class="lma-panel space-y-4">
      <UAlert
        v-if="!code"
        color="warning"
        variant="soft"
        icon="i-lucide-alert-triangle"
        title="Missing invite code"
        description="This link doesn't include a workspace invite code. Ask the workspace owner to send a fresh link."
      />

      <!-- Signed-out visitor -->
      <div v-else-if="!user" class="space-y-4">
        <p class="text-sm text-default leading-relaxed">
          Sign in to preview this workspace invitation and confirm joining.
        </p>

        <div class="flex flex-col gap-2">
          <UButton
            :to="{ path: '/login', query: loginRedirectQuery }"
            color="primary"
            block
            icon="i-lucide-log-in"
            label="Sign in to join"
          />
          <UButton
            v-if="registrationPolicy.registration_enabled"
            :to="{ path: '/login', query: { mode: 'register', ...loginRedirectQuery } }"
            color="neutral"
            variant="outline"
            block
            icon="i-lucide-user-plus"
            label="Create an account"
          />
        </div>
      </div>

      <!-- Signed-in user -->
      <div v-else class="space-y-4">
        <p v-if="loadingPreview" class="text-sm text-muted text-center py-4">
          Checking workspace invite…
        </p>

        <UAlert
          v-else-if="errorMessage"
          color="error"
          variant="soft"
          icon="i-lucide-alert-circle"
          :title="errorMessage"
        />

        <template v-else-if="preview">
          <div class="rounded-lg border border-muted bg-default p-4 space-y-1.5">
            <div class="flex items-center justify-between gap-2">
              <p class="text-base font-semibold text-highlighted">
                {{ preview.workspace_name }}
              </p>
              <UBadge color="primary" variant="soft" size="xs">
                {{ preview.role }}
              </UBadge>
            </div>
            <p v-if="preview.expires_at" class="text-xs text-muted">
              Expires {{ new Date(preview.expires_at).toLocaleString() }}
            </p>
          </div>

          <UAlert
            v-if="preview.already_member"
            color="success"
            variant="soft"
            icon="i-lucide-check-circle"
            title="You're already a member of this workspace."
          />

          <UAlert
            v-else-if="!preview.active"
            color="warning"
            variant="soft"
            icon="i-lucide-clock"
            title="Invite link unavailable"
            description="This link has expired, been revoked, or reached its maximum uses."
          />

          <div class="flex items-center justify-between gap-2 pt-1">
            <UButton
              to="/workspaces"
              color="neutral"
              variant="ghost"
              label="Back to Workspaces"
            />
            <UButton
              v-if="preview.already_member"
              to="/workspaces"
              color="primary"
              label="Open Workspaces"
            />
            <UButton
              v-else-if="preview.active"
              color="primary"
              :loading="joining"
              icon="i-lucide-users"
              label="Join workspace"
              @click="joinWorkspace"
            />
          </div>
        </template>
      </div>
    </UCard>
  </div>
</template>
