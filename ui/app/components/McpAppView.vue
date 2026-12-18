<script setup lang="ts">
import { AppBridge, PostMessageTransport } from '@modelcontextprotocol/ext-apps/app-bridge'

const props = defineProps<{
  connectorId: string
  serverId: string
  toolName: string
  projectId?: string
  arguments?: Record<string, unknown>
  result?: { content?: unknown[]; structuredContent?: Record<string, unknown>; isError?: boolean }
}>()

const api = useApi()
const frame = ref<HTMLIFrameElement | null>(null)
const error = ref('')
const loading = ref(true)
let bridge: AppBridge | undefined
let generation = 0

// The proxy and the untrusted app have separate opaque origins. Only the proxy
// can relay JSON-RPC messages to this component's source-checked bridge.
const proxyHTML = `<!doctype html><html><head><meta charset="utf-8"></head><body style="margin:0"><script>
let inner;
window.addEventListener('message', event => {
  if (event.source === window.parent) {
    const message = event.data;
    if (message?.jsonrpc === '2.0' && message.method === 'ui/notifications/sandbox-resource-ready') {
      if (inner) inner.remove();
      inner = document.createElement('iframe');
      inner.setAttribute('sandbox', 'allow-scripts');
      inner.style.cssText = 'width:100%;height:100%;min-height:240px;border:0';
      const csp = "default-src 'none'; img-src https: data: blob:; media-src https: blob:; style-src 'unsafe-inline'; script-src 'unsafe-inline' blob:; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'";
      inner.srcdoc = '<!doctype html><meta http-equiv="Content-Security-Policy" content="' + csp + '">' + (message.params?.html || '');
      document.body.append(inner);
      return;
    }
    if (inner?.contentWindow && message?.jsonrpc === '2.0') inner.contentWindow.postMessage(message, '*');
  } else if (inner && event.source === inner.contentWindow && event.data?.jsonrpc === '2.0') {
    window.parent.postMessage(event.data, '*');
  }
});
window.parent.postMessage({jsonrpc:'2.0',method:'ui/notifications/sandbox-proxy-ready',params:{}}, '*');
<\/script></body></html>`

async function start() {
  const current = ++generation
  error.value = ''
  loading.value = true
  await bridge?.close().catch(() => {})
  bridge = undefined
  const iframe = frame.value
  if (!iframe?.contentWindow) return
  try {
    const path = `/v1/mcp/servers/${encodeURIComponent(props.serverId)}/tools/${encodeURIComponent(props.toolName)}`
    const resource = await api.request<{ text: string; mime_type: string }>(`${path}/ui`, {
      method: 'POST',
      body: { connector_id: props.connectorId, project_id: props.projectId || '', format: 'app' },
      retry: false,
    })
    if (current !== generation) return
    if (resource.mime_type !== 'text/html;profile=mcp-app' || !resource.text) throw new Error('Invalid MCP App resource')
    const next = new AppBridge(null, { name: 'LMA', version: '1.0.0' }, { serverTools: {}, openLinks: {} })
    next.oncalltool = async params => {
      if (!params.name || !/^[a-zA-Z0-9_.-]+$/.test(params.name)) throw new Error('Invalid tool name')
      const response = await api.request<{ result?: { content?: unknown[]; structuredContent?: Record<string, unknown>; isError?: boolean } }>(
        `/v1/mcp/servers/${encodeURIComponent(props.serverId)}/tools/${encodeURIComponent(params.name)}/call`,
        { method: 'POST', body: { connector_id: props.connectorId, project_id: props.projectId || '', arguments: params.arguments || {} }, retry: false },
      )
      return (response.result || response) as Awaited<ReturnType<NonNullable<typeof next.oncalltool>>>
    }
    next.onopenlink = async ({ url }) => {
      const parsed = new URL(url)
      if (!['https:', 'http:'].includes(parsed.protocol)) return { isError: true }
      window.open(parsed.href, '_blank', 'noopener,noreferrer')
      return {}
    }
    next.onsandboxready = () => {
      if (current !== generation) return
      void next.sendSandboxResourceReady({ html: resource.text, sandbox: 'allow-scripts' })
    }
    next.oninitialized = () => {
      if (current !== generation) return
      loading.value = false
      void (async () => {
        await next.sendToolInput({ arguments: props.arguments || {} })
        if (props.result) await next.sendToolResult(props.result as Parameters<typeof next.sendToolResult>[0])
      })().catch(cause => { error.value = cause instanceof Error ? cause.message : String(cause) })
    }
    bridge = next
    await next.connect(new PostMessageTransport(iframe.contentWindow, iframe.contentWindow))
    iframe.srcdoc = proxyHTML
  } catch (cause) {
    if (current === generation) {
      loading.value = false
      error.value = cause instanceof Error ? cause.message : String(cause)
    }
  }
}

onMounted(() => { void start() })
watch(() => [props.connectorId, props.serverId, props.toolName, props.projectId], () => { void start() })
onBeforeUnmount(() => {
  generation++
  void bridge?.teardownResource({}, { timeout: 300 }).catch(() => {}).finally(() => { void bridge?.close() })
})
</script>

<template>
  <div class="relative min-h-60 overflow-hidden rounded-xl border border-default bg-default">
    <p v-if="loading" class="absolute left-3 top-3 z-10 rounded bg-default px-2 py-1 text-xs text-muted">Loading app…</p>
    <p v-if="error" role="alert" class="p-4 text-sm text-error">{{ error }}</p>
    <iframe ref="frame" title="MCP App" sandbox="allow-scripts" class="block min-h-80 w-full border-0" />
  </div>
</template>
