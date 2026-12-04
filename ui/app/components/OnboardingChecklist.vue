<script setup lang="ts">
const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  dismiss: []
}>()

const toast = useToast()
const { connectors } = useConnectors()

const onlineCount = computed(() => connectors.value.filter(c => c.connected && c.healthy).length)
const isConnected = computed(() => onlineCount.value > 0)

const serverOrigin = computed(() => {
  if (import.meta.client && window.location?.origin) {
    return window.location.origin
  }
  return 'https://lma.darlinggoose.com'
})

const loginCmd = computed(() => `lma auth login --server ${serverOrigin.value}`)
const connectCmd = 'lma connect --ollama'

async function copyCmd(cmd: string) {
  try {
    await navigator.clipboard.writeText(cmd)
    toast.add({ title: 'Copied command', description: cmd, color: 'success' })
  } catch {
    toast.add({ title: 'Copy failed', color: 'warning' })
  }
}

function finish() {
  emit('dismiss')
  emit('update:open', false)
}
</script>

<template>
  <UModal
    :open="props.open"
    title="Welcome to Local Model Anywhere"
    description="Get connected in two required steps, then explore optional local capabilities anytime."
    :ui="{ content: 'max-w-2xl' }"
    @update:open="(v) => emit('update:open', v)"
  >
    <template #body>
      <div class="space-y-5 text-xs">
        <!-- Required steps -->
        <section class="space-y-2.5">
          <div class="flex items-center justify-between gap-2">
            <h2 class="text-sm font-semibold text-highlighted flex items-center gap-1.5">
              <UIcon name="i-lucide-rocket" class="size-4 text-primary" />
              Required to start chatting
            </h2>
            <UBadge :color="isConnected ? 'success' : 'warning'" variant="soft" size="xs">
              {{ isConnected ? `${onlineCount} connector online` : 'Waiting for connector' }}
            </UBadge>
          </div>

          <div class="space-y-2">
            <div class="rounded-lg border border-muted bg-muted/35 p-3 space-y-1.5">
              <div class="flex items-center justify-between gap-2">
                <p class="font-medium text-highlighted">1. Authenticate the local CLI</p>
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-copy"
                  label="Copy"
                  @click="copyCmd(loginCmd)"
                />
              </div>
              <pre class="rounded bg-default border border-muted px-2.5 py-1.5 font-mono text-[11px] overflow-x-auto text-default">{{ loginCmd }}</pre>
              <p class="text-muted">
                Approves this device in your browser with a private token. On a headless GPU server or Kubernetes pod, add <code class="font-mono">--device</code>.
              </p>
            </div>

            <div class="rounded-lg border border-muted bg-muted/35 p-3 space-y-1.5">
              <div class="flex items-center justify-between gap-2">
                <p class="font-medium text-highlighted">2. Connect your local Ollama instance</p>
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-copy"
                  label="Copy"
                  @click="copyCmd(connectCmd)"
                />
              </div>
              <pre class="rounded bg-default border border-muted px-2.5 py-1.5 font-mono text-[11px] overflow-x-auto text-default">{{ connectCmd }}</pre>
              <p class="text-muted">
                Opens an outbound TLS tunnel — no inbound firewall ports required. Your models appear automatically once connected.
              </p>
            </div>
          </div>
        </section>

        <!-- Optional capabilities -->
        <section class="space-y-2.5 pt-2 border-t border-muted">
          <h2 class="text-sm font-semibold text-highlighted flex items-center gap-1.5">
            <UIcon name="i-lucide-sparkles" class="size-4 text-primary" />
            Optional capabilities (configure anytime)
          </h2>

          <div class="grid gap-2.5 sm:grid-cols-2">
            <div class="rounded-lg border border-muted bg-default p-3 space-y-1">
              <p class="font-medium text-highlighted flex items-center gap-1.5">
                <UIcon name="i-lucide-hard-drive" class="size-3.5 text-primary" />
                Private local data store
              </p>
              <p class="text-muted">
                Keep chats &amp; memories encrypted on your own device (<code class="font-mono">lma data setup --encrypt</code>) instead of hosted storage.
              </p>
            </div>

            <div class="rounded-lg border border-muted bg-default p-3 space-y-1">
              <p class="font-medium text-highlighted flex items-center gap-1.5">
                <UIcon name="i-lucide-folder-lock" class="size-3.5 text-primary" />
                Sandboxed files &amp; MCP tools
              </p>
              <p class="text-muted">
                Expose one approved folder (<code class="font-mono">lma files setup</code>) or local MCP servers with per-tool approval rules.
              </p>
            </div>

            <div class="rounded-lg border border-muted bg-default p-3 space-y-1">
              <p class="font-medium text-highlighted flex items-center gap-1.5">
                <UIcon name="i-lucide-sliders-horizontal" class="size-3.5 text-primary" />
                Custom instructions &amp; memory
              </p>
              <p class="text-muted">
                Set global background/tone, opt-in long-term memory, and separate chat/memory retention periods in Settings.
              </p>
            </div>

            <div class="rounded-lg border border-muted bg-default p-3 space-y-1">
              <p class="font-medium text-highlighted flex items-center gap-1.5">
                <UIcon name="i-lucide-palette" class="size-3.5 text-primary" />
                Themes, sharing &amp; apps
              </p>
              <p class="text-muted">
                Switch among 16 themes, invite teammates to specific models/chats, or link external OAuth apps like <code class="font-mono">jpn-learning</code>.
              </p>
            </div>
          </div>
        </section>

        <!-- Actions -->
        <div class="flex flex-wrap items-center justify-between gap-2 pt-3 border-t border-muted">
          <div class="flex items-center gap-2">
            <UButton
              to="/devices"
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-laptop"
              label="Devices"
              @click="finish"
            />
            <UButton
              to="/settings"
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-settings"
              label="Settings"
              @click="finish"
            />
          </div>

          <UButton
            color="primary"
            size="sm"
            :label="isConnected ? 'Start chatting' : 'Dismiss for now'"
            @click="finish"
          />
        </div>
      </div>
    </template>
  </UModal>
</template>
