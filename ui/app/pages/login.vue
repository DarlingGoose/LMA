<script setup lang="ts">
definePageMeta({
  layout: 'auth',
})

const route = useRoute()
const { login, register, verifyTotp } = useAuth()
const { activeTheme, themes, setTheme } = useTheme()

const mode = ref<'login' | 'register' | 'totp'>('login')
const username = ref('')
const password = ref('')
const totpCode = ref('')
const challengeToken = ref('')
const submitting = ref(false)
const errorMessage = ref('')

const redirectTarget = computed(() => {
  const q = route.query.redirect
  return typeof q === 'string' && q.startsWith('/') ? q : '/'
})

async function handleSubmit() {
  errorMessage.value = ''
  submitting.value = true
  try {
    if (mode.value === 'totp') {
      await verifyTotp(totpCode.value.trim(), challengeToken.value)
      await navigateTo(redirectTarget.value)
      return
    }
    if (mode.value === 'register') {
      await register(username.value.trim(), password.value)
      await navigateTo(redirectTarget.value)
      return
    }
    const result = await login(username.value.trim(), password.value)
    if (result.totpRequired) {
      challengeToken.value = result.challengeToken || ''
      mode.value = 'totp'
      return
    }
    await navigateTo(redirectTarget.value)
  } catch (e) {
    errorMessage.value = e instanceof Error ? e.message : 'Authentication failed. Check your credentials.'
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="w-full max-w-md space-y-5">
    <div class="text-center space-y-2">
      <div class="flex justify-center">
        <BrandMark size="lg" />
      </div>
      <h1 class="text-2xl font-semibold tracking-tight text-highlighted">
        Local Model Anywhere
      </h1>
      <p class="text-sm text-muted">
        Sign in to reach your local Ollama models, MCP tools, and private data stores.
      </p>
    </div>

    <UCard class="lma-panel">
      <form class="space-y-4" @submit.prevent="handleSubmit">
        <UAlert
          v-if="errorMessage"
          color="error"
          variant="soft"
          icon="i-lucide-alert-circle"
          :title="errorMessage"
        />

        <template v-if="mode === 'totp'">
          <UFormField label="Authenticator code" name="totp" required>
            <UInput
              v-model="totpCode"
              inputmode="numeric"
              autocomplete="one-time-code"
              placeholder="6-digit code"
              class="w-full"
              autofocus
            />
          </UFormField>

          <div class="flex items-center justify-between gap-2">
            <UButton
              type="button"
              color="neutral"
              variant="ghost"
              label="Back"
              @click="mode = 'login'"
            />
            <UButton
              type="submit"
              color="primary"
              :loading="submitting"
              label="Verify & sign in"
            />
          </div>
        </template>

        <template v-else>
          <UFormField label="Username" name="username" required>
            <UInput
              v-model="username"
              autocomplete="username"
              placeholder="Enter username"
              class="w-full"
              autofocus
            />
          </UFormField>

          <UFormField label="Password" name="password" required>
            <UInput
              v-model="password"
              type="password"
              :autocomplete="mode === 'register' ? 'new-password' : 'current-password'"
              placeholder="Enter password"
              class="w-full"
            />
          </UFormField>

          <UButton
            type="submit"
            color="primary"
            block
            :loading="submitting"
            :label="mode === 'register' ? 'Create account' : 'Sign in'"
          />

          <div class="text-center text-xs text-muted pt-1">
            <button
              type="button"
              class="text-primary hover:underline focus-visible:outline-2 focus-visible:outline-primary rounded"
              @click="mode = mode === 'login' ? 'register' : 'login'; errorMessage = ''"
            >
              {{ mode === 'login' ? 'Need an account? Register' : 'Already have an account? Sign in' }}
            </button>
          </div>
        </template>
      </form>
    </UCard>

    <!-- Quick theme selector so users can test themes even on the sign-in screen -->
    <div class="flex items-center justify-center gap-2 text-xs text-muted">
      <label for="login-theme-select">Theme:</label>
      <select
        id="login-theme-select"
        :value="activeTheme"
        class="rounded-md border border-muted bg-elevated px-2 py-1 text-xs text-default focus-visible:outline-2 focus-visible:outline-primary"
        @change="setTheme(($event.target as HTMLSelectElement).value as any)"
      >
        <option v-for="t in themes" :key="t.id" :value="t.id">
          {{ t.name }} ({{ t.dark ? 'Dark' : 'Light' }})
        </option>
      </select>
    </div>
  </div>
</template>
