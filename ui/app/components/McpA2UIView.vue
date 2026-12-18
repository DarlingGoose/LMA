<script setup lang="ts">
type UIResult = { content?: unknown[]; structuredContent?: Record<string, unknown>; isError?: boolean; _meta?: Record<string, unknown> }
const props = defineProps<{ connectorId: string; serverId: string; toolName: string; projectId?: string; result?: UIResult }>()
const api = useApi()
const mountPoint = ref<HTMLElement | null>(null)
const loading = ref(true)
const error = ref('')
let generation = 0
let disposeProcessor: (() => void) | undefined

function parseMessages(text: string): unknown[] {
  const parsed: unknown = JSON.parse(text)
  const messages = Array.isArray(parsed) ? parsed : (parsed && typeof parsed === 'object' && 'messages' in parsed ? (parsed as { messages: unknown }).messages : [parsed])
  if (!Array.isArray(messages) || messages.length > 256) throw new Error('Invalid A2UI message list')
  return messages
}

function resultMessages(result: UIResult | undefined): unknown[] {
  if (!result || result.isError) return []
  const out: unknown[] = []
  const meta = result._meta?.['org.a2ui/ui']
  if (meta && typeof meta === 'object' && 'messages' in meta && Array.isArray(meta.messages)) out.push(...meta.messages)
  for (const content of result.content || []) {
    if (!content || typeof content !== 'object' || !('resource' in content)) continue
    const resource = content.resource
    if (!resource || typeof resource !== 'object' || !('mimeType' in resource) || resource.mimeType !== 'application/a2ui+json' || !('text' in resource) || typeof resource.text !== 'string') continue
    out.push(...parseMessages(resource.text))
  }
  const structured = result.structuredContent
  if (structured && ('updateDataModel' in structured || 'updateComponents' in structured || 'createSurface' in structured)) out.push(structured)
  if (out.length > 256) throw new Error('A2UI result has too many messages')
  return out
}

function surfaceId(message: unknown): string {
  if (!message || typeof message !== 'object') return ''
  const payload = 'createSurface' in message ? message.createSurface : 'updateComponents' in message ? message.updateComponents : undefined
  return payload && typeof payload === 'object' && 'surfaceId' in payload && typeof payload.surfaceId === 'string' ? payload.surfaceId : ''
}

async function load() {
  const current = ++generation
  loading.value = true
  error.value = ''
  disposeProcessor?.()
  disposeProcessor = undefined
  if (mountPoint.value) mountPoint.value.replaceChildren()
  try {
    const path = `/v1/mcp/servers/${encodeURIComponent(props.serverId)}/tools/${encodeURIComponent(props.toolName)}/ui`
    const resource = await api.request<{ text: string; mime_type: string }>(path, {
      method: 'POST', body: { connector_id: props.connectorId, project_id: props.projectId || '', format: 'a2ui' }, retry: false,
    })
    if (current !== generation) return
    if (resource.mime_type !== 'application/a2ui+json') throw new Error('Invalid A2UI resource')
    const [{ MessageProcessor }, { basicCatalog }] = await Promise.all([
      import('@a2ui/web_core'), import('@a2ui/web_core/catalogs/basic/v1'), import('@a2ui/lit'),
    ])
    if (current !== generation || !mountPoint.value) return
    const processor = new MessageProcessor([basicCatalog], async action => {
      try {
        const actionPath = `/v1/mcp/servers/${encodeURIComponent(props.serverId)}/tools/a2ui_action/call`
        const response = await api.request<{ result?: UIResult }>(actionPath, {
          method: 'POST',
          body: { connector_id: props.connectorId, project_id: props.projectId || '', arguments: action },
          retry: false,
        })
        if (current !== generation) return
        const updates = resultMessages(response.result)
        if (updates.length) processor.processMessages(updates as Parameters<typeof processor.processMessages>[0])
      } catch (cause) {
        if (current === generation) error.value = extractApiError(cause).message
      }
    })
    processor.onSurfaceCreated(surface => {
      if (current !== generation || !mountPoint.value) return
      const element = document.createElement('a2ui-surface') as HTMLElement & { surface?: typeof surface }
      element.surface = surface
      mountPoint.value.append(element)
    })
    const layout = parseMessages(resource.text)
    processor.processMessages(layout as Parameters<typeof processor.processMessages>[0])
    const updates = resultMessages(props.result)
    if (updates.length) processor.processMessages(updates as Parameters<typeof processor.processMessages>[0])
    if (props.result?.structuredContent && !props.result.isError) {
      const ids = [...new Set(layout.map(surfaceId).filter(Boolean))]
      const meta = props.result._meta?.['org.a2ui/ui']
      const explicit = meta && typeof meta === 'object' && 'structuredContentSurfaceId' in meta && typeof meta.structuredContentSurfaceId === 'string' ? meta.structuredContentSurfaceId : ''
      const target = explicit || (ids.length === 1 ? ids[0] : '')
      const hasDataUpdate = updates.some(item => item && typeof item === 'object' && 'updateDataModel' in item && typeof item.updateDataModel === 'object' && item.updateDataModel !== null && 'surfaceId' in item.updateDataModel && item.updateDataModel.surfaceId === target)
      const initialData = layout.some(item => item && typeof item === 'object' && 'createSurface' in item && typeof item.createSurface === 'object' && item.createSurface !== null && 'surfaceId' in item.createSurface && item.createSurface.surfaceId === target && 'dataModel' in item.createSurface)
      if (target && !hasDataUpdate && !initialData) processor.processMessages({ version: '1.0', updateDataModel: { surfaceId: target, path: '/', value: props.result.structuredContent } } as Parameters<typeof processor.processMessages>[0])
    }
    disposeProcessor = () => processor.dispose()
    loading.value = false
  } catch (cause) {
    if (current === generation) {
      loading.value = false
      error.value = cause instanceof Error ? cause.message : String(cause)
    }
  }
}

onMounted(() => { void load() })
watch(() => [props.connectorId, props.serverId, props.toolName, props.projectId], () => { void load() })
watch(() => props.result, () => { void load() })
onBeforeUnmount(() => { generation++; disposeProcessor?.() })
</script>

<template>
  <div class="min-h-40 rounded-xl border border-default bg-default p-3">
    <p v-if="loading" class="text-xs text-muted">Loading A2UI surface…</p>
    <p v-if="error" role="alert" class="text-xs text-error">{{ error }}</p>
    <div ref="mountPoint" />
  </div>
</template>
