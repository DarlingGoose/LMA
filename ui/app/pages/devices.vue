<script setup lang="ts">
import { classifyConnectorState, connectorStateLabel } from '~/utils/connectors'
import type { ConnectorSummary, DeviceRecord, ModelPullPreflight, OllamaModelInfo, RemoteUpdateResponse } from '~/types/api'

const api = useApi()
const toast = useToast()
const { connectors, refresh: refreshConnectors, loading } = useConnectors()
const { latestCLIVersion, cliInstallCmd, isOutdatedClientVersion } = useAppVersionCheck()

async function copyInstallCmd() {
  try {
    await navigator.clipboard.writeText(cliInstallCmd.value)
    toast.add({
      title: 'Copied upgrade command',
      description: cliInstallCmd.value,
      color: 'success',
    })
  } catch {
    toast.add({
      title: 'Upgrade command',
      description: cliInstallCmd.value,
      color: 'info',
    })
  }
}
const {
  preferredConnectorId,
  defaultModels,
  refreshPreferences,
  setPreferredConnector,
  setDefaultModel,
} = useModelPreferences()

const devices = ref<DeviceRecord[]>([])
const editingExpiryId = ref('')
const savingExpiryId = ref('')
const confirmNeverId = ref('')
const expiryDraft = ref('')
const selectedConnectorId = ref('')
const models = ref<OllamaModelInfo[]>([])
const modelsLoading = ref(false)
const pullModelName = ref('')
const preflight = ref<ModelPullPreflight | null>(null)
const pulling = ref(false)
const updatingConnectorId = ref('')
const savingContextModel = ref('')
const pausingConnectorId = ref('')
const savingSingleModelConnectorId = ref('')
const unloadingConnectorId = ref('')
const benchmarkingModel = ref('')
const modelSpeeds = reactive<Record<string, number>>({})

// Model list filter & sort controls
type ModelSortKey = 'name' | 'size' | 'weights' | 'quantization' | 'context' | 'recommended_context' | 'loaded'
const modelSearch = ref('')
const modelQuantFilter = ref('all')
const modelMinContextFilter = ref(0)
const modelMaxSizeGBFilter = ref(0)
const modelSortBy = ref<ModelSortKey>('name')
const modelSortDir = ref<'asc' | 'desc'>('asc')

watch(modelSortBy, (next) => {
  modelSortDir.value = next === 'name' ? 'asc' : 'desc'
})

function parseWeightsBillions(raw?: string): number {
  const s = (raw || '').trim().toUpperCase()
  if (!s) return 0
  // Support MoE formats like "8x7B" or "16x17B"
  const moe = s.match(/^(\d+(?:\.\d+)?)\s*X\s*(\d+(?:\.\d+)?)\s*([BMK])?/)
  if (moe) {
    const mult = Number.parseFloat(moe[1]!) || 0
    const val = Number.parseFloat(moe[2]!) || 0
    const unit = moe[3] || 'B'
    const base = unit === 'M' ? val / 1000 : unit === 'K' ? val / 1_000_000 : val
    return mult * base
  }
  const m = s.match(/(\d+(?:\.\d+)?)\s*([TBMK])/)
  if (!m) return Number.parseFloat(s) || 0
  const val = Number.parseFloat(m[1]!) || 0
  switch (m[2]) {
    case 'T': return val * 1000
    case 'B': return val
    case 'M': return val / 1000
    case 'K': return val / 1_000_000
    default: return val
  }
}

function quantizationRank(raw?: string): number {
  const s = (raw || '').trim().toUpperCase()
  if (!s) return 0
  if (s.includes('F32') || s.includes('FP32')) return 320
  if (s.includes('BF16') || s.includes('F16') || s.includes('FP16')) return 160
  const m = s.match(/(I?Q|FP|MXFP)(\d+)/)
  if (!m) return 1
  const bits = Number.parseInt(m[2]!, 10) || 0
  let score = bits * 10
  if (m[1] === 'IQ') score -= 2
  if (s.endsWith('_L')) score += 3
  else if (s.endsWith('_M')) score += 2
  else if (s.endsWith('_S')) score += 1
  else if (s.endsWith('_XS')) score -= 1
  return score
}

function effectiveModelContext(m: OllamaModelInfo): number {
  return m.max_context_length || m.configured_context_length || m.recommended_context_length || m.context_length || 0
}

const availableQuantizations = computed(() => {
  const set = new Set<string>()
  for (const m of models.value) {
    const q = (m.quantization || '').trim()
    if (q) set.add(q)
  }
  return Array.from(set).sort((a, b) => quantizationRank(b) - quantizationRank(a) || a.localeCompare(b))
})

const hasActiveModelFilters = computed(() =>
  Boolean(modelSearch.value.trim())
  || modelQuantFilter.value !== 'all'
  || modelMinContextFilter.value > 0
  || modelMaxSizeGBFilter.value > 0,
)

function resetModelFilters() {
  modelSearch.value = ''
  modelQuantFilter.value = 'all'
  modelMinContextFilter.value = 0
  modelMaxSizeGBFilter.value = 0
}

const filteredAndSortedModels = computed(() => {
  const q = modelSearch.value.trim().toLowerCase()
  const quant = modelQuantFilter.value
  const minCtx = modelMinContextFilter.value
  const maxBytes = modelMaxSizeGBFilter.value > 0 ? modelMaxSizeGBFilter.value * (1024 ** 3) : 0

  const filtered = models.value.filter((m) => {
    if (q) {
      const hay = `${m.name} ${m.family || ''} ${m.parameter_size || ''} ${m.quantization || ''}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    if (quant !== 'all' && (m.quantization || '').trim() !== quant) {
      return false
    }
    if (minCtx > 0 && effectiveModelContext(m) < minCtx) {
      return false
    }
    if (maxBytes > 0 && (m.size || 0) > maxBytes) {
      return false
    }
    return true
  })

  const dir = modelSortDir.value === 'asc' ? 1 : -1
  const key = modelSortBy.value
  return [...filtered].sort((a, b) => {
    let cmp = 0
    switch (key) {
      case 'size':
        cmp = (a.size || 0) - (b.size || 0)
        break
      case 'weights':
        cmp = parseWeightsBillions(a.parameter_size) - parseWeightsBillions(b.parameter_size)
        break
      case 'quantization':
        cmp = quantizationRank(a.quantization) - quantizationRank(b.quantization)
        if (cmp === 0) cmp = (a.quantization || '').localeCompare(b.quantization || '')
        break
      case 'context':
        cmp = effectiveModelContext(a) - effectiveModelContext(b)
        break
      case 'recommended_context':
        cmp = (a.recommended_context_length || 0) - (b.recommended_context_length || 0)
        break
      case 'loaded':
        cmp = Number(Boolean(a.loaded || a.running)) - Number(Boolean(b.loaded || b.running))
        break
      default:
        cmp = a.name.localeCompare(b.name)
    }
    if (cmp !== 0) return cmp * dir
    return a.name.localeCompare(b.name)
  })
})

const selectedConnector = computed(() =>
  connectors.value.find(c => c.id === selectedConnectorId.value) ?? null,
)

function contextOptionsForModel(m: OllamaModelInfo): Array<{ value: number; label: string }> {
  const rec = m.recommended_context_length || 0
  const max = m.max_context_length || 0
  const opts: Array<{ value: number; label: string }> = [
    {
      value: 0,
      label: rec > 0 ? `Recommended (${formatContextLength(rec)})` : 'Recommended (auto)',
    },
  ]
  const presets = [4096, 8192, 16384, 32768, 65536, 131072, 262144]
  const seen = new Set<number>([0])
  for (const tokens of presets) {
    if (max > 0 && tokens > max) continue
    if (!seen.has(tokens)) {
      seen.add(tokens)
      const tag = rec === tokens ? ' · rec' : max === tokens ? ' · max' : ''
      opts.push({ value: tokens, label: `${formatContextLength(tokens)}${tag}` })
    }
  }
  if (max > 0 && !seen.has(max)) {
    seen.add(max)
    opts.push({ value: max, label: `Max (${formatContextLength(max)})` })
  }
  if (m.configured_context_length && !seen.has(m.configured_context_length)) {
    opts.push({
      value: m.configured_context_length,
      label: formatContextLength(m.configured_context_length),
    })
  }
  return opts
}

async function saveModelContext(m: OllamaModelInfo, maxTokens: number, mode?: 'auto' | 'fixed') {
  if (!selectedConnectorId.value) return
  savingContextModel.value = m.name
  const effectiveMode = maxTokens <= 0 ? 'recommended' : (mode || (m.configured_context_mode === 'fixed' ? 'fixed' : 'auto'))
  try {
    const res = await api.request<{ configured_context_mode?: string; configured_context_length?: number }>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/models/context`,
      {
        method: 'PUT',
        body: {
          model: m.name,
          mode: effectiveMode,
          max_tokens: maxTokens,
        },
      },
    )
    m.configured_context_mode = res.configured_context_mode || ''
    m.configured_context_length = res.configured_context_length || 0
    toast.add({
      title: maxTokens <= 0
        ? `${m.name}: using device-recommended context`
        : `${m.name}: ${effectiveMode === 'fixed' ? 'fixed' : 'auto up to'} ${formatContextLength(maxTokens)}`,
      color: 'success',
    })
  } catch (e) {
    toast.add({
      title: 'Failed to update context size',
      description: e instanceof Error ? e.message : String(e),
      color: 'error',
    })
  } finally {
    savingContextModel.value = ''
  }
}

function canRemoteUpdate(c: ConnectorSummary): boolean {
  return Boolean(c.connected && !c.shared && c.capabilities?.remote_update?.enabled)
}

// Remote Device Config Editor (opt-in per device via allow_remote_config_edit)
type RemoteConfigKind = 'web' | 'files' | 'opencode'
interface RemoteConfigValidation {
  ok: boolean
  kind: string
  errors?: string[]
  summary?: string
}

const configModalOpen = ref(false)
const configModalConnector = ref<ConnectorSummary | null>(null)
const activeConfigKind = ref<RemoteConfigKind>('web')
const configYAML = ref('')
const loadingConfigYAML = ref(false)
const validatingConfigYAML = ref(false)
const savingConfigYAML = ref(false)
const configValidation = ref<RemoteConfigValidation | null>(null)

watch(configYAML, () => {
  if (configValidation.value) {
    configValidation.value = null
  }
})

function openRemoteConfigModal(c: ConnectorSummary) {
  configModalConnector.value = c
  activeConfigKind.value = 'web'
  configYAML.value = ''
  configValidation.value = null
  configModalOpen.value = true
  if (c.capabilities?.plugins?.allow_remote_config_edit) {
    void loadRemoteConfigFile('web')
  }
}

async function loadRemoteConfigFile(kind: RemoteConfigKind) {
  const c = configModalConnector.value
  if (!c) return
  activeConfigKind.value = kind
  configValidation.value = null
  if (!c.capabilities?.plugins?.allow_remote_config_edit) {
    configYAML.value = ''
    return
  }
  loadingConfigYAML.value = true
  try {
    const res = await api.request<{ yaml_manifest?: string }>(
      `/v1/connectors/${encodeURIComponent(c.id)}/plugins/manage`,
      {
        method: 'POST',
        body: { action: 'get_config', config_kind: kind },
      },
    )
    configYAML.value = res.yaml_manifest ?? ''
  } catch (e) {
    toast.add({ title: `Could not load ${kind}.yaml`, description: String(e), color: 'error' })
    configYAML.value = ''
  } finally {
    loadingConfigYAML.value = false
  }
}

async function validateRemoteConfigYAML() {
  const c = configModalConnector.value
  if (!c || !configYAML.value.trim()) return
  validatingConfigYAML.value = true
  try {
    configValidation.value = await api.request<RemoteConfigValidation>(
      `/v1/connectors/${encodeURIComponent(c.id)}/configs/validate`,
      {
        method: 'POST',
        body: {
          kind: activeConfigKind.value,
          yaml_manifest: configYAML.value,
        },
      },
    )
  } catch (e) {
    configValidation.value = { ok: false, kind: activeConfigKind.value, errors: [String(e)] }
  } finally {
    validatingConfigYAML.value = false
  }
}

async function saveRemoteConfigYAML() {
  const c = configModalConnector.value
  if (!c) return
  if (!configValidation.value?.ok) {
    await validateRemoteConfigYAML()
    if (!configValidation.value?.ok) return
  }
  savingConfigYAML.value = true
  try {
    await api.request(
      `/v1/connectors/${encodeURIComponent(c.id)}/plugins/manage`,
      {
        method: 'POST',
        body: {
          action: 'save_config',
          config_kind: activeConfigKind.value,
          yaml_manifest: configYAML.value,
        },
      },
    )
    await refreshConnectors()
    toast.add({
      title: `Saved & hot-reloaded ${activeConfigKind.value}.yaml`,
      description: `Updated on ${c.device_name || c.id.slice(0, 8)}`,
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: `Save ${activeConfigKind.value}.yaml failed`, description: String(e), color: 'error' })
  } finally {
    savingConfigYAML.value = false
  }
}

async function remoteUpdateConnector(c: ConnectorSummary) {
  if (!canRemoteUpdate(c) || updatingConnectorId.value) return
  const target = latestCLIVersion.value.trim() || 'latest'
  if (import.meta.client && !window.confirm(`Update "${c.device_name || c.id}" to ${target} and restart its lma process?`)) {
    return
  }
  updatingConnectorId.value = c.id
  try {
    const res = await api.request<RemoteUpdateResponse>(
      `/v1/connectors/${encodeURIComponent(c.id)}/update`,
      {
        method: 'POST',
        body: {
          target_version: latestCLIVersion.value.trim() || undefined,
          restart: true,
        },
      },
    )
    toast.add({
      title: res.restarting ? `Updated to ${res.target_version || target} — restarting…` : `Updated to ${res.target_version || target}`,
      description: res.message || 'The connector is restarting with the new binary and will reconnect automatically.',
      color: 'success',
    })
    // Refresh after the connector has had a moment to exec-restart and reconnect.
    setTimeout(() => { void refreshConnectors() }, 3000)
    setTimeout(() => { void refreshConnectors() }, 8000)
  } catch (e) {
    toast.add({
      title: 'Remote update failed',
      description: e instanceof Error ? e.message : String(e),
      color: 'error',
    })
  } finally {
    updatingConnectorId.value = ''
  }
}

async function loadDevices() {
  try {
    const res = await api.request<{ items?: DeviceRecord[]; devices?: DeviceRecord[] } | DeviceRecord[]>('/v1/devices')
    devices.value = Array.isArray(res) ? res : (res.items ?? res.devices ?? [])
  } catch {
    devices.value = []
  }
}

async function loadModels(connectorId: string) {
  selectedConnectorId.value = connectorId
  modelsLoading.value = true
  preflight.value = null
  try {
    const res = await api.request<{ items?: OllamaModelInfo[]; models?: OllamaModelInfo[] } | OllamaModelInfo[]>(
      `/v1/connectors/${encodeURIComponent(connectorId)}/models`,
    )
    models.value = Array.isArray(res) ? res : (res.items ?? res.models ?? [])
    try {
      const sp = await api.request<{ speeds?: Record<string, number> }>(
        `/v1/connectors/${encodeURIComponent(connectorId)}/speeds`,
      )
      for (const k of Object.keys(modelSpeeds)) delete modelSpeeds[k]
      if (sp?.speeds) {
        for (const [k, v] of Object.entries(sp.speeds)) {
          if (typeof v === 'number' && v > 0) modelSpeeds[k] = v
        }
      }
    } catch {
      // Speed lookup is optional
    }
  } catch (e) {
    models.value = []
    toast.add({
      title: 'Could not load models',
      description: e instanceof Error ? e.message : 'Connector may be offline.',
      color: 'warning',
    })
  } finally {
    modelsLoading.value = false
  }
}

async function setPreferred(connectorId: string) {
  try {
    await setPreferredConnector(connectorId)
    toast.add({ title: 'Preferred connector updated', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Failed to set preferred connector', description: String(e), color: 'error' })
  }
}

async function chooseDefaultModel(modelName: string) {
  if (!selectedConnectorId.value) return
  try {
    await setDefaultModel(selectedConnectorId.value, modelName)
    toast.add({ title: `Default model set to ${modelName}`, color: 'success' })
  } catch (e) {
    toast.add({ title: 'Failed to set default model', description: String(e), color: 'error' })
  }
}

async function toggleInferencePause(c: ConnectorSummary) {
  const nextPaused = !c.inference_paused
  pausingConnectorId.value = c.id
  try {
    const res = await api.request<{ inference_paused: boolean; unloaded_models?: string[] }>(
      `/v1/connectors/${encodeURIComponent(c.id)}/inference-pause`,
      {
        method: 'POST',
        body: {
          paused: nextPaused,
          unload_models: nextPaused && c.capabilities?.ollama?.provider !== 'strata',
        },
      },
    )
    await refreshConnectors()
    const unloadedCount = res.unloaded_models?.length ?? 0
    toast.add({
      title: nextPaused ? `${c.device_name} paused (Gaming / DND)` : `${c.device_name} resumed for inference`,
      description: nextPaused
        ? (unloadedCount > 0
            ? `Skipped by auto-routing and unloaded ${unloadedCount} model${unloadedCount === 1 ? '' : 's'} from VRAM.`
            : 'Skipped by auto-routing until resumed.')
        : 'Available for auto-routing again.',
      color: nextPaused ? 'warning' : 'success',
    })
  } catch (e) {
    toast.add({ title: 'Failed to update inference pause state', description: String(e), color: 'error' })
  } finally {
    pausingConnectorId.value = ''
  }
}

async function toggleSingleModel(c: ConnectorSummary) {
  const enabled = !c.single_model_per_device
  savingSingleModelConnectorId.value = c.id
  try {
    const res = await api.request<{ unloaded_models?: string[] }>(`/v1/connectors/${encodeURIComponent(c.id)}/single-model`, {
      method: 'POST',
      body: { enabled },
    })
    await refreshConnectors()
    toast.add({
      title: enabled ? `One loaded model on ${c.device_name}` : `Multiple loaded models allowed on ${c.device_name}`,
      description: enabled
        ? ((res.unloaded_models?.length ?? 0) > 0
            ? `${res.unloaded_models!.length} extra loaded model(s) unloaded. Future requests also enforce this setting.`
            : 'Other loaded models will be unloaded before future requests.')
        : undefined,
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: 'Failed to update model loading', description: String(e), color: 'error' })
  } finally {
    savingSingleModelConnectorId.value = ''
  }
}

async function unloadConnectorModels(c: ConnectorSummary) {
  unloadingConnectorId.value = c.id
  try {
    const res = await api.request<{ unloaded_models?: string[] }>(
      `/v1/connectors/${encodeURIComponent(c.id)}/unload-models`,
      {
        method: 'POST',
        body: {},
      },
    )
    await refreshConnectors()
    const n = res.unloaded_models?.length ?? 0
    toast.add({
      title: n > 0 ? `Unloaded ${n} model${n === 1 ? '' : 's'} on ${c.device_name}` : `No loaded models on ${c.device_name}`,
      description: n > 0 ? 'VRAM released.' : undefined,
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: 'Failed to unload models', description: String(e), color: 'error' })
  } finally {
    unloadingConnectorId.value = ''
  }
}

async function benchmarkModel(modelName: string) {
  if (!selectedConnectorId.value) return
  benchmarkingModel.value = modelName
  try {
    const res = await api.request<{
      tokens_per_second: number
      ttft_ms: number
      eval_count: number
      total_ms: number
    }>(`/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/benchmark`, {
      method: 'POST',
      body: { model: modelName },
    })
    if (res.tokens_per_second > 0) {
      modelSpeeds[modelName] = res.tokens_per_second
    }
    toast.add({
      title: `${modelName}: ${res.tokens_per_second.toFixed(1)} tok/s`,
      description: `TTFT ${res.ttft_ms}ms · ${res.eval_count} tokens in ${res.total_ms}ms (saved for auto-routing)`,
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: `Benchmark failed for ${modelName}`, description: String(e), color: 'error' })
  } finally {
    benchmarkingModel.value = ''
  }
}

async function runPreflight() {
  if (!selectedConnectorId.value || !pullModelName.value.trim()) return
  try {
    preflight.value = await api.request<ModelPullPreflight>(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/models/pull/preflight`,
      {
        method: 'POST',
        body: { name: pullModelName.value.trim() },
      },
    )
  } catch (e) {
    toast.add({ title: 'Preflight failed', description: String(e), color: 'error' })
  }
}

async function confirmPull() {
  if (!selectedConnectorId.value || !preflight.value) return
  const modelName = (preflight.value.name || pullModelName.value).trim()
  if (!modelName) return
  pulling.value = true
  try {
    await api.request(`/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/models/pull`, {
      method: 'POST',
      body: {
        name: modelName,
        preflight_token: preflight.value.preflight_token || '',
        confirmed: true,
        acknowledge_memory_warning: Boolean(preflight.value.requires_memory_ack),
      },
    })
    toast.add({ title: `Pulled ${modelName}`, color: 'success' })
    pullModelName.value = ''
    preflight.value = null
    await loadModels(selectedConnectorId.value)
  } catch (e) {
    toast.add({ title: 'Model pull failed', description: String(e), color: 'error' })
  } finally {
    pulling.value = false
  }
}

async function deleteModel(modelName: string) {
  if (!selectedConnectorId.value) return
  if (import.meta.client && !window.confirm(`Delete model "${modelName}" from this Ollama connector?`)) {
    return
  }
  try {
    await api.request(
      `/v1/connectors/${encodeURIComponent(selectedConnectorId.value)}/models/${encodeURIComponent(modelName)}`,
      { method: 'DELETE', query: { confirm: 'true' } },
    )
    toast.add({ title: `Removed ${modelName}`, color: 'success' })
    await loadModels(selectedConnectorId.value)
  } catch (e) {
    toast.add({ title: 'Delete failed', description: String(e), color: 'error' })
  }
}

async function revokeDevice(id: string) {
  try {
    await api.request('/v1/devices', { method: 'DELETE', query: { id } })
    toast.add({ title: 'Device revoked', color: 'success' })
    await Promise.all([loadDevices(), refreshConnectors()])
  } catch (e) {
    toast.add({ title: 'Revoke failed', description: String(e), color: 'error' })
  }
}

function expiryLabel(device: DeviceRecord): string {
  if (device.expiry_policy === 'never') return 'Never expires (not recommended)'
  if (!device.expires_at) return 'Expiry unavailable'
  const date = new Date(device.expires_at)
  if (Number.isNaN(date.getTime())) return 'Expiry unavailable'
  const label = date.toLocaleString()
  if (date.getTime() <= Date.now()) return `Expired ${label}`
  if (date.getTime() - Date.now() < 14 * 24 * 60 * 60 * 1000) return `Expires soon: ${label}`
  return `Expires ${label}`
}

function beginEditExpiry(device: DeviceRecord) {
  editingExpiryId.value = device.id
  confirmNeverId.value = ''
  const date = device.expires_at ? new Date(device.expires_at) : new Date(Date.now() + 90 * 24 * 60 * 60 * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  expiryDraft.value = `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

async function saveExpiry(id: string, never = false) {
  const date = never ? null : new Date(expiryDraft.value)
  if (!never && (!date || Number.isNaN(date.getTime()) || date.getTime() <= Date.now() + 5 * 60 * 1000)) {
    toast.add({ title: 'Choose a future date', description: 'Expiry must be more than five minutes away.', color: 'error' })
    return
  }
  savingExpiryId.value = id
  try {
    await api.request('/v1/devices', { method: 'PATCH', body: { id, expires_at: never ? 0 : date!.toISOString() } })
    toast.add({ title: never ? 'Device set to never expire' : 'Device expiry updated', color: 'success' })
    editingExpiryId.value = ''
    confirmNeverId.value = ''
    await loadDevices()
  } catch (e) {
    toast.add({ title: 'Expiry update failed', description: String(e), color: 'error' })
  } finally {
    savingExpiryId.value = ''
  }
}

async function removeDevice(id: string) {
  try {
    await api.request('/v1/devices', { method: 'DELETE', query: { id, purge: 'true' } })
    if (selectedConnectorId.value === id) {
      selectedConnectorId.value = ''
      models.value = []
    }
    toast.add({ title: 'Device removed', color: 'success' })
    await Promise.all([loadDevices(), refreshConnectors()])
  } catch (e) {
    toast.add({ title: 'Remove failed', description: String(e), color: 'error' })
  }
}

function formatCapabilityBadge(cap: string): { label: string; color: 'primary' | 'info' | 'success' | 'warning' | 'neutral' } {
  switch (cap.toLowerCase()) {
    case 'vision':
    case 'vision_input':
      return { label: 'Vision', color: 'info' }
    case 'tools':
      return { label: 'Tools', color: 'primary' }
    case 'thinking':
      return { label: 'Thinking', color: 'warning' }
    case 'embedding':
      return { label: 'Embeddings', color: 'neutral' }
    case 'completion':
      return { label: 'Text', color: 'neutral' }
    default:
      return { label: cap, color: 'neutral' }
  }
}

function formatContextLength(tokens?: number): string {
  if (!tokens || tokens <= 0) return ''
  if (tokens >= 1024) {
    const k = tokens / 1024
    return Number.isInteger(k) ? `${k}k ctx` : `${Math.round(k)}k ctx`
  }
  return `${tokens} ctx`
}

onMounted(async () => {
  await Promise.allSettled([refreshConnectors(), loadDevices(), refreshPreferences()])
  const firstOnline = connectors.value.find(c => c.id === preferredConnectorId.value && c.connected && c.healthy)
    ?? connectors.value.find(c => c.connected && c.healthy)
  if (firstOnline) {
    await loadModels(firstOnline.id)
  }
})
</script>

<template>
  <div class="max-w-6xl w-full mx-auto p-4 sm:p-6 space-y-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-highlighted">Devices &amp; Models</h1>
        <p class="text-sm text-muted">
          Connect local Ollama or Strata servers, inspect live capacity, and manage supported models.
        </p>
      </div>
      <UButton
        icon="i-lucide-refresh-cw"
        color="neutral"
        variant="outline"
        label="Refresh"
        :loading="loading"
        @click="refreshConnectors(); loadDevices()"
      />
    </div>

    <!-- Onboarding / Connect instructions -->
    <UCard class="lma-panel">
      <template #header>
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-terminal" class="size-4 text-primary" />
          <h2 class="text-sm font-semibold text-highlighted">Connect a local machine</h2>
        </div>
      </template>

      <div class="grid gap-3 md:grid-cols-3 text-xs">
        <div class="rounded-lg border border-muted bg-muted/40 p-3 space-y-1.5">
          <p class="font-semibold text-highlighted">1. Authenticate CLI</p>
          <pre class="font-mono text-[11px] overflow-x-auto text-default">lma auth login</pre>
          <p class="text-muted">Approves this machine in your browser with a device-scoped token.</p>
        </div>
        <div class="rounded-lg border border-muted bg-muted/40 p-3 space-y-1.5">
          <p class="font-semibold text-highlighted">2. Connect all configured services</p>
          <pre class="font-mono text-[11px] overflow-x-auto text-default">lma connect</pre>
          <p class="text-muted">Auto-connects Ollama plus any configured files, data, and MCP services over one tunnel.</p>
        </div>
        <div class="rounded-lg border border-muted bg-muted/40 p-3 space-y-1.5">
          <p class="font-semibold text-highlighted">3. Optional local data store</p>
          <pre class="font-mono text-[11px] overflow-x-auto text-default">lma data setup &amp;&amp; lma connect --data</pre>
          <p class="text-muted">Keep chats and memories encrypted on your own machine.</p>
        </div>
      </div>
      <p class="mt-3 text-xs text-muted">
        Capacity limits concurrent requests, not Linux processes. Start with 1 on a laptop, 2 on a desktop, or 4 on a workstation after checking memory and latency. Set it with <code class="font-mono">lma connect --capacity 1</code>, or use <code class="font-mono">lma service install --capacity 1</code> to start at login.
      </p>
    </UCard>

    <div class="grid gap-6 lg:grid-cols-2">
      <!-- Active connectors -->
      <UCard class="lma-panel">
        <template #header>
          <h2 class="text-sm font-semibold text-highlighted">Authorized Connectors</h2>
        </template>

        <div v-if="connectors.length === 0" class="py-8 text-center text-sm text-muted">
          No connectors registered yet. Run <code class="font-mono">lma connect</code> on your machine.
        </div>

        <ul v-else class="space-y-3 max-h-[28rem] overflow-y-auto pr-1">
          <li
            v-for="c in connectors"
            :key="c.id"
            class="rounded-lg border p-3 text-sm space-y-2 transition-colors"
            :class="selectedConnectorId === c.id ? 'border-primary bg-accented/30' : 'border-muted bg-default'"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="min-w-0">
                <div class="flex items-center gap-2 min-w-0">
                  <p class="font-medium text-highlighted truncate">
                    {{ c.device_name || c.id }}
                  </p>
                  <code
                    class="text-[11px] font-mono text-muted bg-muted/60 px-1.5 py-0.5 rounded shrink-0"
                    :title="c.id"
                  >
                    {{ c.id.slice(0, 8) }}
                  </code>
                </div>
                <p class="text-xs text-muted">
                  Active {{ c.active_count }}/{{ c.capacity || 1 }}
                  <span v-if="c.client_version"> · CLI {{ c.client_version }}</span>
                  <span v-if="c.capabilities?.ollama?.provider === 'strata'"> · Strata</span>
                  <span v-if="c.capabilities?.files?.enabled"> · Files</span>
                  <span v-if="c.capabilities?.data?.enabled"> · Local data</span>
                  <span v-if="c.capabilities?.mcp?.servers?.length"> · {{ c.capabilities.mcp.servers.length }} MCP</span>
                </p>
                <div
                  v-if="isOutdatedClientVersion(c.client_version)"
                  class="mt-1.5 flex flex-wrap items-center gap-2 rounded-md border border-warning/40 bg-warning/10 px-2 py-1 text-[11px]"
                >
                  <span class="font-medium text-warning">
                    New CLI {{ latestCLIVersion }} available
                  </span>
                  <UButton
                    v-if="canRemoteUpdate(c)"
                    size="xs"
                    color="warning"
                    variant="solid"
                    icon="i-lucide-download"
                    :loading="updatingConnectorId === c.id"
                    :disabled="Boolean(updatingConnectorId)"
                    label="Update & Restart"
                    @click="remoteUpdateConnector(c)"
                  />
                  <template v-else>
                    <code class="font-mono text-default truncate">{{ cliInstallCmd }}</code>
                    <UButton
                      size="xs"
                      color="warning"
                      variant="soft"
                      icon="i-lucide-copy"
                      label="Copy"
                      @click="copyInstallCmd"
                    />
                  </template>
                </div>
              </div>
              <div class="flex flex-wrap items-center gap-1.5">
                <UBadge
                  v-if="c.inference_paused"
                  color="warning"
                  variant="soft"
                  size="xs"
                  title="Paused for inference (Gaming / DND mode) — skipped by auto-routing"
                >
                  Gaming / Paused
                </UBadge>
                <UBadge v-if="c.single_model_per_device && c.capabilities?.ollama?.provider !== 'strata'" color="primary" variant="soft" size="xs" title="Other Ollama models are unloaded before inference">
                  One loaded model
                </UBadge>
                <UBadge
                  v-if="c.capabilities?.hardware?.external_gpu_busy"
                  color="warning"
                  variant="subtle"
                  size="xs"
                  :title="c.capabilities.hardware.external_gpu_busy_reason || 'External GPU workload detected'"
                >
                  GPU Busy ({{ c.capabilities.hardware.external_gpu_busy_reason || 'external app' }})
                </UBadge>
                <UBadge
                  :color="c.connected && c.healthy ? 'success' : 'neutral'"
                  variant="soft"
                  size="xs"
                >
                  {{ connectorStateLabel(classifyConnectorState(c)) }}
                </UBadge>
              </div>
            </div>

            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex flex-wrap items-center gap-2">
                <UButton
                  size="xs"
                  color="primary"
                  variant="soft"
                  label="Inspect models"
                  :disabled="!c.connected"
                  @click="loadModels(c.id)"
                />
                <UButton
                  size="xs"
                  :color="preferredConnectorId === c.id ? 'primary' : 'neutral'"
                  :variant="preferredConnectorId === c.id ? 'solid' : 'outline'"
                  :icon="preferredConnectorId === c.id ? 'i-lucide-star' : undefined"
                  :label="preferredConnectorId === c.id ? 'Preferred' : 'Set preferred'"
                  @click="setPreferred(c.id)"
                />
                <UButton
                  v-if="!c.shared"
                  size="xs"
                  :color="c.inference_paused ? 'warning' : 'neutral'"
                  :variant="c.inference_paused ? 'solid' : 'outline'"
                  :icon="c.inference_paused ? 'i-lucide-play' : 'i-lucide-gamepad-2'"
                  :loading="pausingConnectorId === c.id"
                  :label="c.inference_paused ? 'Resume inference' : 'Gaming / Pause'"
                  :title="c.inference_paused ? 'Resume auto-routing to this device' : c.capabilities?.ollama?.provider === 'strata' ? 'Pause inference routing to this device' : 'Pause inference routing to this device and unload Ollama models from VRAM'"
                  @click="toggleInferencePause(c)"
                />
                <UButton
                  v-if="!c.shared && c.capabilities?.ollama && c.capabilities.ollama.provider !== 'strata'"
                  size="xs"
                  :color="c.single_model_per_device ? 'primary' : 'neutral'"
                  :variant="c.single_model_per_device ? 'solid' : 'outline'"
                  :loading="savingSingleModelConnectorId === c.id"
                  :label="c.single_model_per_device ? 'One model: On' : 'One model: Off'"
                  title="Keep at most one Ollama model loaded for LMA inference on this device"
                  @click="toggleSingleModel(c)"
                />
                <UButton
                  v-if="c.connected && !c.shared && c.capabilities?.ollama?.provider !== 'strata' && (c.capabilities?.ollama?.running_models?.length ?? 0) > 0"
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-cpu"
                  :loading="unloadingConnectorId === c.id"
                  label="Unload VRAM"
                  title="Send keep_alive=0 to Ollama for all currently loaded models on this device"
                  @click="unloadConnectorModels(c)"
                />
                <UButton
                  v-if="c.connected && !c.shared"
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-file-sliders"
                  label="Configs"
                  @click="openRemoteConfigModal(c)"
                />
                <UButton
                  v-if="canRemoteUpdate(c) && !isOutdatedClientVersion(c.client_version)"
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-arrow-up-circle"
                  :loading="updatingConnectorId === c.id"
                  :disabled="Boolean(updatingConnectorId)"
                  label="Update CLI"
                  @click="remoteUpdateConnector(c)"
                />
              </div>
              <UButton
                size="xs"
                color="error"
                variant="ghost"
                icon="i-lucide-trash-2"
                label="Remove"
                @click="removeDevice(c.id)"
              />
            </div>
          </li>
        </ul>
      </UCard>

      <!-- Models on selected connector -->
      <UCard class="lma-panel">
        <template #header>
          <div class="flex items-center justify-between gap-2">
            <h2 class="text-sm font-semibold text-highlighted">Models on Connector</h2>
            <span v-if="selectedConnectorId" class="text-xs font-mono text-muted">
              {{ selectedConnectorId.slice(0, 8) }}
            </span>
          </div>
        </template>

        <div v-if="!selectedConnectorId" class="py-8 text-center text-sm text-muted">
          Select an online connector to inspect its models.
        </div>

        <div v-else class="space-y-4">
          <p v-if="selectedConnector?.capabilities?.ollama?.provider === 'strata'" class="text-xs text-muted">
            Strata manages model installation and loading locally. Use <code class="font-mono">strata launch</code> to change the active model.
          </p>
          <form v-else class="flex gap-2" @submit.prevent="runPreflight">
            <UInput
              v-model="pullModelName"
              placeholder="Pull model (e.g. llama3.2:latest)"
              class="flex-1"
              aria-label="Model name to pull"
            />
            <UButton type="submit" color="neutral" variant="outline" label="Preflight" />
          </form>

          <UAlert
            v-if="preflight && selectedConnector?.capabilities?.ollama?.provider !== 'strata'"
            :color="preflight.disk_fit === 'insufficient' ? 'error' : preflight.requires_memory_ack || preflight.disk_fit === 'tight' ? 'warning' : 'info'"
            variant="soft"
            :title="preflight.disk_fit === 'insufficient' ? `Cannot pull ${preflight.name}` : `Ready to pull ${preflight.name}`"
            :description="preflight.assessment_reason || (preflight.estimated_download_bytes === 0 ? 'Model is already installed.' : preflight.estimated_download_bytes ? `Estimated download: ${(preflight.estimated_download_bytes / (1024 ** 3)).toFixed(2)} GB` : 'Disk and memory checks complete.')"
          >
            <template v-if="preflight.disk_fit !== 'insufficient'" #actions>
              <UButton
                size="xs"
                color="primary"
                :loading="pulling"
                :label="preflight.requires_memory_ack ? 'Pull anyway' : 'Confirm pull'"
                @click="confirmPull"
              />
            </template>
          </UAlert>

          <div v-if="modelsLoading" class="text-xs text-muted py-4">Loading models…</div>
          <div v-else-if="models.length === 0" class="text-xs text-muted py-4">
            No models reported on this connector.
          </div>
          <template v-else>
            <!-- Filter & Sort toolbar -->
            <div class="rounded-lg border border-muted/70 bg-muted/20 p-2 space-y-2 text-xs">
              <div class="flex flex-wrap items-center gap-2">
                <UInput
                  v-model="modelSearch"
                  size="xs"
                  icon="i-lucide-search"
                  placeholder="Filter models…"
                  class="flex-1 min-w-36"
                  aria-label="Filter models"
                />
                <div class="flex items-center gap-1">
                  <select
                    v-model="modelSortBy"
                    aria-label="Sort models by"
                    class="rounded border border-default bg-default px-2 py-1 text-[11px] text-default"
                  >
                    <option value="name">Sort: Name</option>
                    <option value="size">Sort: Disk size</option>
                    <option value="weights">Sort: Weights (params)</option>
                    <option value="quantization">Sort: Quantization</option>
                    <option value="context">Sort: Max context</option>
                    <option value="recommended_context">Sort: Recommended ctx</option>
                    <option value="loaded">Sort: Loaded</option>
                  </select>
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="outline"
                    :icon="modelSortDir === 'asc' ? 'i-lucide-arrow-up-narrow-wide' : 'i-lucide-arrow-down-wide-short'"
                    :title="modelSortDir === 'asc' ? 'Ascending (click to reverse)' : 'Descending (click to reverse)'"
                    @click="modelSortDir = modelSortDir === 'asc' ? 'desc' : 'asc'"
                  />
                </div>
              </div>
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-1.5">
                  <select
                    v-if="availableQuantizations.length > 0"
                    v-model="modelQuantFilter"
                    aria-label="Filter by quantization"
                    class="rounded border border-default bg-default px-2 py-0.5 text-[11px] text-default"
                  >
                    <option value="all">Quant: All</option>
                    <option v-for="q in availableQuantizations" :key="q" :value="q">{{ q }}</option>
                  </select>
                  <select
                    v-model.number="modelMaxSizeGBFilter"
                    aria-label="Filter by max disk size"
                    class="rounded border border-default bg-default px-2 py-0.5 text-[11px] text-default"
                  >
                    <option :value="0">Size: Any</option>
                    <option :value="4">≤ 4 GB</option>
                    <option :value="8">≤ 8 GB</option>
                    <option :value="16">≤ 16 GB</option>
                    <option :value="32">≤ 32 GB</option>
                    <option :value="64">≤ 64 GB</option>
                  </select>
                  <select
                    v-model.number="modelMinContextFilter"
                    aria-label="Filter by minimum context"
                    class="rounded border border-default bg-default px-2 py-0.5 text-[11px] text-default"
                  >
                    <option :value="0">Context: Any</option>
                    <option :value="8192">≥ 8k ctx</option>
                    <option :value="16384">≥ 16k ctx</option>
                    <option :value="32768">≥ 32k ctx</option>
                    <option :value="65536">≥ 64k ctx</option>
                    <option :value="131072">≥ 128k ctx</option>
                  </select>
                </div>
                <div class="flex items-center gap-2 text-[11px] text-muted">
                  <span>{{ filteredAndSortedModels.length }}/{{ models.length }}</span>
                  <UButton
                    v-if="hasActiveModelFilters"
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    label="Reset"
                    @click="resetModelFilters"
                  />
                </div>
              </div>
            </div>

            <div v-if="filteredAndSortedModels.length === 0" class="text-xs text-muted py-4 text-center">
              No models match the active filters.
            </div>
            <ul v-else class="space-y-2 max-h-[24rem] overflow-y-auto pr-1">
              <li
                v-for="m in filteredAndSortedModels"
                :key="m.name"
                class="flex items-center justify-between gap-2 rounded-lg border border-muted bg-default px-3 py-2 text-xs"
              >
              <div class="min-w-0 space-y-1">
                <div class="flex flex-wrap items-center gap-1.5">
                  <p class="font-mono font-medium text-highlighted truncate">{{ m.name }}</p>
                  <UBadge v-if="m.loaded || m.running" color="success" variant="soft" size="xs">
                    Loaded
                  </UBadge>
                </div>
                <p class="text-muted">
                  {{ m.size ? `${(m.size / (1024 ** 3)).toFixed(2)} GB` : 'Size unknown' }}
                  <span v-if="m.parameter_size"> · {{ m.parameter_size }}</span>
                  <span v-if="m.quantization"> · {{ m.quantization }}</span>
                  <span v-if="m.context_length"> · {{ formatContextLength(m.context_length) }} allocated</span>
                  <span v-if="m.recommended_context_length"> · {{ formatContextLength(m.recommended_context_length) }} recommended</span>
                  <span v-if="m.max_context_length"> · up to {{ formatContextLength(m.max_context_length) }} max</span>
                </p>
                <div
                  v-if="selectedConnector && !selectedConnector.shared && selectedConnector.capabilities?.ollama?.provider !== 'strata'"
                  class="flex flex-wrap items-center gap-1.5 pt-1"
                >
                  <span class="text-[11px] text-muted">Context:</span>
                  <select
                    :value="m.configured_context_length || 0"
                    :disabled="savingContextModel === m.name"
                    aria-label="Model context size"
                    class="rounded border border-default bg-default px-1.5 py-0.5 text-[11px] text-default"
                    @change="saveModelContext(m, Number(($event.target as HTMLSelectElement).value))"
                  >
                    <option
                      v-for="opt in contextOptionsForModel(m)"
                      :key="opt.value"
                      :value="opt.value"
                    >
                      {{ opt.label }}
                    </option>
                  </select>
                  <UButton
                    v-if="(m.configured_context_length || 0) > 0"
                    size="xs"
                    color="neutral"
                    variant="outline"
                    :loading="savingContextModel === m.name"
                    :label="m.configured_context_mode === 'fixed' ? 'Fixed' : 'Auto cap'"
                    :title="m.configured_context_mode === 'fixed' ? 'Always allocate this exact context window (click to switch to Auto cap)' : 'Grow automatically up to this cap as needed (click to switch to Fixed)'"
                    @click="saveModelContext(m, m.configured_context_length || 0, m.configured_context_mode === 'fixed' ? 'auto' : 'fixed')"
                  />
                </div>
                <div v-if="m.capabilities && m.capabilities.length > 0" class="flex flex-wrap items-center gap-1 pt-0.5">
                  <UBadge
                    v-for="cap in m.capabilities"
                    :key="cap"
                    :color="formatCapabilityBadge(cap).color"
                    variant="subtle"
                    size="xs"
                  >
                    {{ formatCapabilityBadge(cap).label }}
                  </UBadge>
                </div>
              </div>
              <div class="flex items-center gap-1.5 shrink-0">
                <UBadge
                  v-if="modelSpeeds[m.name]"
                  size="xs"
                  color="success"
                  variant="subtle"
                  title="Measured generation speed used by auto-routing"
                >
                  {{ modelSpeeds[m.name]?.toFixed(1) }} tok/s
                </UBadge>
                <UButton
                  v-if="selectedConnector?.capabilities?.ollama?.provider !== 'strata'"
                  size="xs"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-gauge"
                  :loading="benchmarkingModel === m.name"
                  :disabled="Boolean(benchmarkingModel)"
                  label="Benchmark"
                  title="Run a quick ~48-token speed test and save TPS for auto-routing"
                  @click="benchmarkModel(m.name)"
                />
                <UButton
                  size="xs"
                  :color="defaultModels[selectedConnectorId] === m.name ? 'primary' : 'neutral'"
                  :variant="defaultModels[selectedConnectorId] === m.name ? 'soft' : 'outline'"
                  :icon="defaultModels[selectedConnectorId] === m.name ? 'i-lucide-star' : undefined"
                  :label="defaultModels[selectedConnectorId] === m.name ? 'Default' : 'Set default'"
                  @click="chooseDefaultModel(m.name)"
                />
                <UButton
                  v-if="selectedConnector?.capabilities?.ollama?.provider !== 'strata'"
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-trash-2"
                  aria-label="Delete model"
                  @click="deleteModel(m.name)"
                />
              </div>
            </li>
          </ul>
          </template>
        </div>
      </UCard>
    </div>

    <!-- Remote Device Config Editor Modal (opt-in per device) -->
    <UModal
      v-model:open="configModalOpen"
      :title="`Remote Configs — ${configModalConnector?.device_name || configModalConnector?.id?.slice(0, 8) || ''}`"
      :ui="{ content: 'max-w-2xl' }"
    >
      <template #body>
        <div v-if="configModalConnector" class="space-y-3 text-xs">
          <UAlert
            v-if="!configModalConnector.capabilities?.plugins?.allow_remote_config_edit"
            color="warning"
            variant="soft"
            icon="i-lucide-lock"
            title="Remote config editing is opt-in per device"
            description="To allow editing web.yaml, files.yaml, and opencode.yaml from the browser on this machine, add 'allow_remote_config_edit: true' to ~/.config/lma/config.yaml or start with 'lma connect --allow-remote-config-edit'."
          />

          <template v-else>
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex items-center gap-1.5">
                <UButton
                  v-for="k in (['web', 'files', 'opencode'] as const)"
                  :key="k"
                  size="xs"
                  :color="activeConfigKind === k ? 'primary' : 'neutral'"
                  :variant="activeConfigKind === k ? 'soft' : 'outline'"
                  :label="`${k}.yaml`"
                  @click="loadRemoteConfigFile(k)"
                />
              </div>
              <span class="text-[11px] text-muted">
                Validated on server &amp; device before atomic save + hot-reload
              </span>
            </div>

            <div v-if="loadingConfigYAML" class="py-8 text-center text-muted">
              Loading {{ activeConfigKind }}.yaml from device…
            </div>

            <template v-else>
              <UTextarea
                v-model="configYAML"
                :rows="14"
                class="w-full font-mono text-[11px]"
                :placeholder="`No ${activeConfigKind}.yaml exists on this device yet. Paste valid YAML to create it.`"
                :aria-label="`${activeConfigKind}.yaml editor`"
              />

              <div
                v-if="configValidation"
                class="rounded-lg border p-2.5 text-[11px] space-y-1"
                :class="configValidation.ok ? 'border-success/50 bg-success/10 text-success' : 'border-error/50 bg-error/10 text-error'"
              >
                <p class="font-semibold flex items-center gap-1.5">
                  <UIcon :name="configValidation.ok ? 'i-lucide-check-circle-2' : 'i-lucide-x-circle'" class="size-3.5 shrink-0" />
                  {{ configValidation.ok ? (configValidation.summary || 'Valid YAML — ready to save') : 'Validation failed' }}
                </p>
                <ul v-if="configValidation.errors?.length" class="list-disc pl-5 space-y-0.5 text-default">
                  <li v-for="(errMsg, idx) in configValidation.errors" :key="idx">{{ errMsg }}</li>
                </ul>
              </div>

              <div class="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-muted">
                <UButton
                  type="button"
                  size="xs"
                  :color="configValidation?.ok ? 'success' : 'neutral'"
                  variant="outline"
                  icon="i-lucide-shield-check"
                  :loading="validatingConfigYAML"
                  :label="configValidation?.ok ? 'Validated' : 'Validate YAML'"
                  @click="validateRemoteConfigYAML"
                />
                <div class="flex items-center gap-2">
                  <UButton type="button" size="xs" color="neutral" variant="ghost" label="Close" @click="configModalOpen = false" />
                  <UButton
                    type="button"
                    size="xs"
                    color="primary"
                    icon="i-lucide-save"
                    :loading="savingConfigYAML"
                    :disabled="!configValidation?.ok"
                    :label="`Save ${activeConfigKind}.yaml & Hot-Reload`"
                    @click="saveRemoteConfigYAML"
                  />
                </div>
              </div>
            </template>
          </template>
        </div>
      </template>
    </UModal>

    <!-- Registered CLI Devices -->
    <UCard class="lma-panel">
      <template #header>
        <h2 class="text-sm font-semibold text-highlighted">Authenticated CLI Devices</h2>
      </template>

      <div v-if="devices.length === 0" class="text-xs text-muted py-4">
        No CLI devices authorized yet.
      </div>
      <div v-else class="divide-y divide-muted">
        <div
          v-for="d in devices"
          :key="d.id"
          class="py-2.5 flex items-center justify-between gap-3 text-xs"
        >
          <div class="min-w-0 space-y-0.5">
            <div class="flex items-center gap-2">
              <code class="font-mono text-highlighted" :title="d.id">{{ d.id.slice(0, 8) }}</code>
              <span v-if="d.device_name" class="font-medium text-highlighted truncate">{{ d.device_name }}</span>
              <UBadge v-if="d.revoked_at" color="neutral" variant="subtle" size="xs">Revoked</UBadge>
              <UBadge v-else-if="d.expires_at && new Date(d.expires_at).getTime() <= Date.now()" color="error" variant="soft" size="xs">Expired</UBadge>
              <UBadge v-else color="success" variant="soft" size="xs">Active</UBadge>
            </div>
            <p class="text-muted">
              Authorized {{ new Date(d.created_at).toLocaleString() }}
              <span class="hidden sm:inline font-mono"> · {{ d.id }}</span>
            </p>
            <p :class="d.expiry_policy === 'never' || (d.expires_at && new Date(d.expires_at).getTime() - Date.now() < 14 * 24 * 60 * 60 * 1000) ? 'text-warning' : 'text-muted'">
              {{ expiryLabel(d) }}
            </p>
            <div v-if="editingExpiryId === d.id" class="space-y-2 pt-2">
              <label class="block text-muted" :for="`device-expiry-${d.id}`">New expiry date and time (up to 10 years ahead)</label>
              <input :id="`device-expiry-${d.id}`" v-model="expiryDraft" type="datetime-local" class="w-full rounded-md border border-default bg-default px-2 py-1.5 text-sm text-default" />
              <p class="text-muted">No expiry leaves this device credential valid until you revoke it. This is not recommended, especially on shared or unattended machines.</p>
              <div class="flex flex-wrap gap-2">
                <UButton size="xs" :loading="savingExpiryId === d.id" @click="saveExpiry(d.id)">Save date</UButton>
                <UButton v-if="confirmNeverId !== d.id" size="xs" color="warning" variant="outline" @click="confirmNeverId = d.id">Set no expiry (0)</UButton>
                <UButton v-else size="xs" color="warning" :loading="savingExpiryId === d.id" @click="saveExpiry(d.id, true)">Confirm no expiry</UButton>
                <UButton size="xs" color="neutral" variant="ghost" @click="editingExpiryId = ''; confirmNeverId = ''">Cancel</UButton>
              </div>
            </div>
          </div>
          <div class="flex items-center gap-1.5 shrink-0">
            <UButton v-if="!d.revoked_at && (!d.expires_at || new Date(d.expires_at).getTime() > Date.now())" size="xs" color="neutral" variant="soft" label="Edit expiry" @click="beginEditExpiry(d)" />
            <UButton
              v-if="!d.revoked_at"
              size="xs"
              color="warning"
              variant="soft"
              label="Revoke"
              @click="revokeDevice(d.id)"
            />
            <UButton
              size="xs"
              color="error"
              variant="soft"
              icon="i-lucide-trash-2"
              label="Remove"
              @click="removeDevice(d.id)"
            />
          </div>
        </div>
      </div>
    </UCard>
  </div>
</template>
