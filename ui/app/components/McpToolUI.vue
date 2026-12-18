<script setup lang="ts">
import type { ToolCallRecord } from '~/types/api'

const props = defineProps<{ call: ToolCallRecord; conversationId: string; projectId: string }>()
const api = useApi()
const loading = ref(true)
const error = ref('')
const result = ref<{ content?: unknown[]; structuredContent?: Record<string, unknown>; isError?: boolean; _meta?: Record<string, unknown> }>()
let generation = 0

async function load() {
  const current = ++generation
  loading.value = true
  error.value = ''
  result.value = undefined
  if (!props.call.artifact_id || !props.conversationId) return
  try {
    const artifact = await api.request<{ connector_id?: string; server_id?: string; tool_name?: string; content: string }>(
      `/v1/chat/conversations/${encodeURIComponent(props.conversationId)}/tool-outputs/${encodeURIComponent(props.call.artifact_id)}`,
      { query: { project_id: props.projectId, view: 'full' }, retry: false },
    )
    if (current !== generation) return
    if (artifact.connector_id !== props.call.connector_id || artifact.server_id !== props.call.server_id || artifact.tool_name !== props.call.tool_name) throw new Error('Tool result identity changed')
    const parsed: unknown = JSON.parse(artifact.content)
    if (!parsed || typeof parsed !== 'object' || !('result' in parsed)) throw new Error('Tool result unavailable')
    const output = parsed.result
    if (!output || typeof output !== 'object') throw new Error('Tool result unavailable')
    result.value = output as { content?: unknown[]; structuredContent?: Record<string, unknown>; isError?: boolean; _meta?: Record<string, unknown> }
    loading.value = false
  } catch (cause) {
    if (current === generation) {
      loading.value = false
      error.value = cause instanceof Error ? cause.message : String(cause)
    }
  }
}

onMounted(() => { void load() })
watch(() => [props.call.artifact_id, props.conversationId, props.projectId], () => { void load() })
onBeforeUnmount(() => { generation++ })
</script>

<template>
  <section class="space-y-2" :aria-label="`${call.server_id}/${call.tool_name} interface`">
    <p v-if="loading" class="text-xs text-muted">Loading tool interface…</p>
    <p v-if="error" role="alert" class="text-xs text-error">{{ error }}</p>
    <McpA2UIView
      v-if="result && call.ui_format === 'a2ui' && call.connector_id"
      :connector-id="call.connector_id"
      :server-id="call.server_id"
      :tool-name="call.tool_name"
      :project-id="projectId"
      :result="result"
    />
    <McpAppView
      v-else-if="result && call.ui_format === 'app' && call.connector_id"
      :connector-id="call.connector_id"
      :server-id="call.server_id"
      :tool-name="call.tool_name"
      :project-id="projectId"
      :result="result"
    />
  </section>
</template>
