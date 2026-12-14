<script setup lang="ts">
interface StorePluginItem {
  id: string
  slug: string
  plugin_id?: string
  name: string
  description: string
  summary?: string
  preview_url?: string
  widgets?: StoreWidgetPreview[]
  kind: 'mcp' | 'command' | 'http' | 'skill' | 'component'
  tags: string[]
  yaml_manifest?: string
  widget_packages?: Record<string, string>
  manifest_sha256: string
  author_user_id: string
  author_username: string
  trust_tier: 'official' | 'verified' | 'community'
  install_count: number
  created_at: string
  updated_at: string
}

interface StoreWidgetPreview {
  id: string
  name: string
  description: string
  revision: number
  capabilities: string[]
  definition: import('~/types/widgets').WidgetDefinition
  sample?: Record<string, unknown>
}

interface StoreBrowseEntry extends StorePluginItem {
  entry_type: 'plugin' | 'widget'
  parent_slug?: string
  widget?: StoreWidgetPreview
}

interface UserSkillItem {
  id: string
  slug: string
  name: string
  description: string
  instructions: string
  source: 'store' | 'custom' | 'connector'
  connector_id?: string
  enabled: boolean
  updated_at: string
}

interface TagCountItem {
  tag: string
  count: number
}

const api = useApi()
const toast = useToast()
const { user } = useAuth()
const { connectors, refresh: refreshConnectors } = useConnectors()
const { activeProjectId } = useWorkspaceContext()
const { pin: pinOverviewWidget } = useWidgetDashboard()
const { items: widgetDashboards, list: listWidgetDashboards, pin: pinNamedWidget } = useNamedWidgetDashboards()
const widgetDestination = ref('overview')
watch(activeProjectId, id => { widgetDestination.value = 'overview'; void listWidgetDashboards(id).catch(() => {}) }, { immediate: true })

const ownedOnlineConnectors = computed(() =>
  connectors.value.filter(c => !c.shared && c.connected && c.healthy),
)
const remoteCapableConnectors = computed(() =>
  ownedOnlineConnectors.value.filter(c => c.capabilities?.plugins?.allow_remote_install),
)
const targetConnectorId = ref('')
const managingRemote = ref(false)
interface ComponentInstallReview {
  key: string
  lock: { root: string; sha256: string; entries: Array<{ kind: string; id: string; version: string; origin: string; trust: string; permissions?: string[]; requires?: string[]; required_by?: string[] }> }
  changed: string[]
  new_permissions?: string[]
}
const componentInstallReview = ref<ComponentInstallReview | null>(null)

watch(
  remoteCapableConnectors,
  (list) => {
    if (!targetConnectorId.value && list.length > 0) {
      targetConnectorId.value = list[0]?.id ?? ''
    } else if (targetConnectorId.value && !list.some(c => c.id === targetConnectorId.value)) {
      targetConnectorId.value = list[0]?.id ?? ''
    }
  },
  { immediate: true },
)

const selectedTargetConnector = computed(() =>
  remoteCapableConnectors.value.find(c => c.id === targetConnectorId.value) ?? null,
)

function getInstalledOnTarget(slug: string) {
  const list = selectedTargetConnector.value?.capabilities?.plugins?.installed ?? []
  return list.find(i => i.id.toLowerCase() === slug.toLowerCase()) ?? null
}

function getCardInstallState(p: StorePluginItem): { status: 'installed' | 'disabled' | 'none'; label: string } {
  if (p.kind === 'skill') {
    const sk = mySkills.value.find(s => s.slug.toLowerCase() === p.slug.toLowerCase())
    if (!sk) return { status: 'none', label: '' }
    return sk.enabled
      ? { status: 'installed', label: 'Installed' }
      : { status: 'disabled', label: 'Disabled' }
  }
  const onTarget = getInstalledOnTarget(p.plugin_id || p.slug)
  if (onTarget) {
    return onTarget.enabled
      ? { status: 'installed', label: 'Installed' }
      : { status: 'disabled', label: 'Disabled' }
  }
  for (const c of ownedOnlineConnectors.value) {
    const hit = (c.capabilities?.plugins?.installed ?? []).find(i => i.id.toLowerCase() === (p.plugin_id || p.slug).toLowerCase())
    if (hit) {
      return hit.enabled
        ? { status: 'installed', label: 'Installed' }
        : { status: 'disabled', label: 'Disabled' }
    }
  }
  return { status: 'none', label: '' }
}

async function manageOnConnector(action: 'install' | 'enable' | 'disable' | 'uninstall', slug: string) {
  if (!targetConnectorId.value) return
  managingRemote.value = true
  try {
    const reviewKey = `${targetConnectorId.value}:${slug}:${inspectedPlugin.value?.manifest_sha256 || ''}`
    if (action === 'install' && componentInstallReview.value?.key !== reviewKey) {
      const preview = await api.request<{ component_preview?: Omit<ComponentInstallReview, 'key'> | null }>(
        `/v1/connectors/${encodeURIComponent(targetConnectorId.value)}/plugins/manage`,
        { method: 'POST', body: { action: 'preview_install', slug, plugin_id: slug } },
      )
      if (preview.component_preview) {
        componentInstallReview.value = { ...preview.component_preview, key: reviewKey }
        return
      }
    }
    const res = await api.request<{ ok: boolean; install_count?: number }>(
      `/v1/connectors/${encodeURIComponent(targetConnectorId.value)}/plugins/manage`,
      {
        method: 'POST',
        body: {
          action,
          slug,
          plugin_id: action === 'install' ? slug : (inspectedPlugin.value?.plugin_id || slug),
          approved_lock_sha256: action === 'install' && componentInstallReview.value?.key === reviewKey ? componentInstallReview.value.lock.sha256 : undefined,
        },
      },
    )
    if (action === 'install' && typeof res.install_count === 'number' && inspectedPlugin.value?.slug === slug) {
      componentInstallReview.value = null
      inspectedPlugin.value = { ...inspectedPlugin.value, install_count: res.install_count }
      const idx = plugins.value.findIndex(x => x.slug === slug)
      if (idx >= 0 && plugins.value[idx]) {
        plugins.value[idx]!.install_count = res.install_count
      }
    }
    await refreshConnectors()
    const past = action === 'install' ? 'installed & started' : action === 'uninstall' ? 'uninstalled' : `${action}d`
    toast.add({
      title: `Plugin ${past}`,
      description: `${slug} on ${selectedTargetConnector.value?.device_name || 'connector'}`,
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: `Plugin ${action} failed`, description: String(e), color: 'error' })
  } finally {
    managingRemote.value = false
  }
}

const loading = ref(false)
const plugins = ref<StoreBrowseEntry[]>([])
const browseView = ref<'all' | 'plugins' | 'widgets'>('all')
const browseOffset = ref(0)
const hasMore = ref(false)
const availableTags = ref<TagCountItem[]>([])
const searchQuery = ref('')
const selectedTag = ref('')
const selectedKind = ref('')
const selectedTrust = ref('')
const sortBy = ref<'popular' | 'new'>('popular')

// Remote plugin YAML editor (enabled by default on connectors unless --allow-remote-plugin-edit=false)
interface RemoteValidationResult {
  ok: boolean
  kind: string
  errors?: string[]
  summary?: string
}

const editPluginOpen = ref(false)
const editPluginId = ref('')
const editPluginConnectorId = ref('')
const editPluginConnectorName = ref('')
const editPluginYAML = ref('')
const loadingPluginYAML = ref(false)
const validatingPluginYAML = ref(false)
const savingPluginYAML = ref(false)
const editPluginValidation = ref<RemoteValidationResult | null>(null)

watch(editPluginYAML, () => {
  if (editPluginValidation.value) {
    editPluginValidation.value = null
  }
})

function findEditableConnectorForPlugin(slug: string) {
  const target = selectedTargetConnector.value
  if (target && target.capabilities?.plugins?.allow_remote_edit !== false) {
    const hit = (target.capabilities?.plugins?.installed ?? []).find(i => i.id.toLowerCase() === slug.toLowerCase())
    if (hit) return target
  }
  for (const c of ownedOnlineConnectors.value) {
    if (c.capabilities?.plugins?.allow_remote_edit === false) continue
    const hit = (c.capabilities?.plugins?.installed ?? []).find(i => i.id.toLowerCase() === slug.toLowerCase())
    if (hit) return c
  }
  return null
}

async function openEditPluginYAML(slug: string) {
  const conn = findEditableConnectorForPlugin(slug)
  if (!conn) {
    toast.add({ title: 'No online editable connector found for this plugin', color: 'warning' })
    return
  }
  editPluginId.value = slug
  editPluginConnectorId.value = conn.id
  editPluginConnectorName.value = conn.device_name || conn.id.slice(0, 8)
  editPluginYAML.value = ''
  editPluginValidation.value = null
  editPluginOpen.value = true
  loadingPluginYAML.value = true
  try {
    const res = await api.request<{ yaml_manifest?: string }>(
      `/v1/connectors/${encodeURIComponent(conn.id)}/plugins/manage`,
      {
        method: 'POST',
        body: { action: 'get_plugin', plugin_id: slug },
      },
    )
    editPluginYAML.value = res.yaml_manifest ?? ''
  } catch (e) {
    toast.add({ title: 'Could not load plugin YAML', description: String(e), color: 'error' })
    editPluginOpen.value = false
  } finally {
    loadingPluginYAML.value = false
  }
}

async function validateEditPluginYAML() {
  if (!editPluginConnectorId.value || !editPluginYAML.value.trim()) return
  validatingPluginYAML.value = true
  try {
    editPluginValidation.value = await api.request<RemoteValidationResult>(
      `/v1/connectors/${encodeURIComponent(editPluginConnectorId.value)}/configs/validate`,
      {
        method: 'POST',
        body: {
          kind: 'plugin',
          id: editPluginId.value,
          yaml_manifest: editPluginYAML.value,
        },
      },
    )
  } catch (e) {
    editPluginValidation.value = { ok: false, kind: 'plugin', errors: [String(e)] }
  } finally {
    validatingPluginYAML.value = false
  }
}

async function saveEditPluginYAML() {
  if (!editPluginConnectorId.value || !editPluginId.value) return
  if (!editPluginValidation.value?.ok) {
    await validateEditPluginYAML()
    if (!editPluginValidation.value?.ok) return
  }
  savingPluginYAML.value = true
  try {
    await api.request(
      `/v1/connectors/${encodeURIComponent(editPluginConnectorId.value)}/plugins/manage`,
      {
        method: 'POST',
        body: {
          action: 'save_plugin',
          plugin_id: editPluginId.value,
          yaml_manifest: editPluginYAML.value,
        },
      },
    )
    await refreshConnectors()
    toast.add({
      title: `Saved & hot-reloaded ${editPluginId.value}.yaml`,
      description: `Updated on ${editPluginConnectorName.value}`,
      color: 'success',
    })
    editPluginOpen.value = false
  } catch (e) {
    toast.add({ title: 'Save failed', description: String(e), color: 'error' })
  } finally {
    savingPluginYAML.value = false
  }
}

// Inspect & install review modal
const inspectOpen = ref(false)
const inspectLoading = ref(false)
const inspectedPlugin = ref<StorePluginItem | null>(null)
const componentInspection = ref<ComponentInstallReview['lock'] | null>(null)
watch([targetConnectorId, inspectedPlugin], async ([connectorId, plugin]) => {
  componentInspection.value = null
  if (!connectorId || !plugin || !getInstalledOnTarget(plugin.plugin_id || plugin.slug)) return
  try {
    const reply = await api.request<{ component_lock?: ComponentInstallReview['lock'] }>(`/v1/connectors/${encodeURIComponent(connectorId)}/plugins/manage`, { method: 'POST', body: { action: 'inspect_components', plugin_id: plugin.plugin_id || plugin.slug } })
    if (targetConnectorId.value === connectorId && inspectedPlugin.value?.slug === plugin.slug) componentInspection.value = reply.component_lock ?? null
  } catch { /* Legacy installs have no component lock. */ }
})
const inspectedWidgetId = ref('')
const selectedWidget = computed(() => inspectedPlugin.value?.widgets?.find(widget => widget.id === inspectedWidgetId.value) ?? null)
const previewContext = computed(() => ({ sources: selectedWidget.value?.sample ?? {}, params: {}, state: {} }))

function installedWidgetOnTarget(widget: StoreWidgetPreview | null) {
  if (!widget || !inspectedPlugin.value) return null
  const pluginId = (inspectedPlugin.value.plugin_id || inspectedPlugin.value.slug).toLowerCase()
  const candidates = [...ownedOnlineConnectors.value].sort((a, b) => Number(b.id === targetConnectorId.value) - Number(a.id === targetConnectorId.value))
  for (const connector of candidates) {
    const parent = (connector.capabilities?.plugins?.installed ?? []).find(item => item.id.toLowerCase() === pluginId && item.enabled)
    if (!parent) continue
    const found = (connector.capabilities?.plugins?.widgets ?? []).find(item => item.plugin_id === parent.id && item.definition.id === widget.id && item.definition.revision === widget.revision)
    if (found) return { connectorId: connector.id, definition: found.definition }
  }
  return null
}

async function addSelectedWidgetToDashboard() {
  const widget = selectedWidget.value
  const installed = installedWidgetOnTarget(widget)
  if (!widget || !installed || !activeProjectId.value || !inspectedPlugin.value) return
  try {
    const block = { instance_id: crypto.randomUUID(), connector_id: installed.connectorId, plugin_id: inspectedPlugin.value.plugin_id || inspectedPlugin.value.slug, widget_id: widget.id, revision: widget.revision, mode: 'live' as const, label: widget.name }
    if (widgetDestination.value === 'overview') await pinOverviewWidget(block, activeProjectId.value)
    else await pinNamedWidget(block, activeProjectId.value, widgetDestination.value)
    toast.add({ title: 'Widget added to dashboard', color: 'success' })
  } catch (error) { toast.add({ title: 'Could not add widget', description: extractApiError(error).message, color: 'error' }) }
}
const reviewedConfirmed = ref(false)

interface VerifyCheck {
  name: string
  passed: boolean
  message: string
}

interface VerifyReport {
  ok: boolean
  kind?: string
  manifest_sha256?: string
  checks: VerifyCheck[]
}

// Publish modal
const publishOpen = ref(false)
const publishing = ref(false)
const verifying = ref(false)
const requireVerifyBeforePublish = ref(true)
const verifyReport = ref<VerifyReport | null>(null)
const pubSlug = ref('')
const pubName = ref('')
const pubDescription = ref('')
const pubSummary = ref('')
const pubPreviewImage = ref('')
const pubWidgetPreviews = ref('{}')
const pubWidgetPackageKey = ref('')
const pubWidgetPackageData = ref('')
const pubTagsText = ref('')
const pubYAML = ref(`version: 1
id: my-tool
name: My Custom Tool
description: Read-only local helper
kind: command
enabled: true
tools:
  - name: hello
    description: Print a greeting
    command: echo
    args: ["Hello", "{{name}}"]
    timeout_seconds: 10
    read_only: true
    parameters:
      name:
        type: string
        default: "world"
`)

watch([pubSlug, pubDescription, pubSummary, pubPreviewImage, pubWidgetPreviews, pubWidgetPackageKey, pubWidgetPackageData, pubYAML], () => {
  if (verifyReport.value) {
    verifyReport.value = null
  }
})

async function onPreviewImageSelected(event: Event) {
  const file = (event.target as HTMLInputElement).files?.[0]
  if (!file) { pubPreviewImage.value = ''; return }
  if (file.size > 256 * 1024) { toast.add({ title: 'Preview image exceeds 256 KiB', color: 'warning' }); return }
  pubPreviewImage.value = await new Promise<string>((resolve, reject) => { const reader = new FileReader(); reader.onload = () => resolve(String(reader.result ?? '')); reader.onerror = () => reject(reader.error); reader.readAsDataURL(file) })
}

async function onWidgetPackageSelected(event: Event) {
  const file = (event.target as HTMLInputElement).files?.[0]
  if (!file) { pubWidgetPackageData.value = ''; return }
  if (file.size > 256 * 1024) { toast.add({ title: 'Widget package exceeds 256 KiB', color: 'warning' }); return }
  pubWidgetPackageData.value = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result ?? '').split(',')[1] || '')
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(file)
  })
}

function widgetPackageUpload(): Record<string, string> {
  if (!pubWidgetPackageData.value) return {}
  const key = pubWidgetPackageKey.value.trim()
  if (!/^[A-Za-z0-9_-]+\/[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+\.html$/.test(key)) throw new Error('Enter package ID/version/entry.html matching the manifest view')
  return { [key]: pubWidgetPackageData.value }
}

function parsedWidgetPreviews(): Record<string, Record<string, unknown>> {
  const value: unknown = JSON.parse(pubWidgetPreviews.value || '{}')
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('Widget samples must be a JSON object keyed by widget ID')
  return value as Record<string, Record<string, unknown>>
}

function applyPublishTemplate(kind: 'command' | 'mcp' | 'skill') {
  verifyReport.value = null
  if (kind === 'skill') {
    pubSlug.value = pubSlug.value || 'my-custom-skill'
    pubName.value = pubName.value || 'My Custom Skill'
    pubDescription.value = pubDescription.value || 'Reusable instruction skill for chat workflows'
    pubTagsText.value = pubTagsText.value || 'skill, workflow'
    pubYAML.value = `version: 1
id: ${pubSlug.value || 'my-custom-skill'}
name: ${pubName.value || 'My Custom Skill'}
description: ${pubDescription.value || 'Reusable instruction skill for chat workflows'}
kind: skill
enabled: true
instructions: |
  # ${pubName.value || 'My Custom Skill'}
  Follow these steps carefully when the user asks for help:
  1. Clarify the goal and constraints.
  2. Provide concise, actionable output.
`
  } else if (kind === 'mcp') {
    pubSlug.value = pubSlug.value || 'my-mcp-server'
    pubName.value = pubName.value || 'My MCP Server'
    pubDescription.value = pubDescription.value || 'Local stdio MCP server integration'
    pubTagsText.value = pubTagsText.value || 'mcp, dev'
    pubYAML.value = `version: 1
id: ${pubSlug.value || 'my-mcp-server'}
name: ${pubName.value || 'My MCP Server'}
description: ${pubDescription.value || 'Local stdio MCP server integration'}
kind: mcp
transport: stdio
command: npx
args: ["-y", "@modelcontextprotocol/server-everything"]
enabled: true
`
  } else {
    pubSlug.value = pubSlug.value || 'my-tool'
    pubName.value = pubName.value || 'My Custom Tool'
    pubDescription.value = pubDescription.value || 'Read-only local helper'
    pubTagsText.value = pubTagsText.value || 'command, readonly'
    pubYAML.value = `version: 1
id: ${pubSlug.value || 'my-tool'}
name: ${pubName.value || 'My Custom Tool'}
description: ${pubDescription.value || 'Read-only local helper'}
kind: command
enabled: true
tools:
  - name: hello
    description: Print a greeting
    command: echo
    args: ["Hello", "{{name}}"]
    timeout_seconds: 10
    read_only: true
    parameters:
      name:
        type: string
        default: "world"
`
  }
}

async function verifyPublishManifest() {
  if (!pubYAML.value.trim()) {
    toast.add({ title: 'YAML manifest is required', color: 'warning' })
    return
  }
  verifying.value = true
  try {
    verifyReport.value = await api.request<VerifyReport>('/v1/plugins/store/verify', {
      method: 'POST',
      body: {
        slug: pubSlug.value.trim(),
        description: pubDescription.value.trim(),
        summary: pubSummary.value.trim(),
        preview_image: pubPreviewImage.value,
        widget_previews: parsedWidgetPreviews(),
        widget_packages: widgetPackageUpload(),
        yaml_manifest: pubYAML.value,
      },
    })
    if (verifyReport.value.ok) {
      toast.add({ title: 'Verification passed', description: 'Ready to publish to the Plugin Store.', color: 'success' })
    } else {
      toast.add({ title: 'Verification found issues', description: 'Fix the failed checks below before publishing.', color: 'warning' })
    }
  } catch (e) {
    toast.add({ title: 'Verification failed', description: String(e), color: 'error' })
  } finally {
    verifying.value = false
  }
}

async function loadStore(more = false) {
  loading.value = true
  try {
    const offset = more ? browseOffset.value : 0
    const res = await api.request<{ entries?: StoreBrowseEntry[]; has_more?: boolean; tags?: TagCountItem[] }>('/v1/plugins/store', {
      query: {
        q: searchQuery.value.trim() || undefined,
        tag: selectedTag.value || undefined,
        kind: selectedKind.value || undefined,
        trust: selectedTrust.value || undefined,
        sort: sortBy.value,
        view: browseView.value,
        offset,
        limit: 24,
      },
    })
    plugins.value = more ? [...plugins.value, ...(res.entries ?? [])] : (res.entries ?? [])
    browseOffset.value = offset + (res.entries?.length ?? 0)
    hasMore.value = !!res.has_more
    availableTags.value = res.tags ?? []
  } catch (e) {
    toast.add({ title: 'Could not load Plugin Store', description: String(e), color: 'error' })
  } finally {
    loading.value = false
  }
}

async function openInspect(slug: string, widgetId = '') {
  inspectOpen.value = true
  inspectLoading.value = true
  reviewedConfirmed.value = false
  inspectedPlugin.value = null
  inspectedWidgetId.value = widgetId
  try {
    inspectedPlugin.value = await api.request<StorePluginItem>(`/v1/plugins/store/${encodeURIComponent(slug)}`)
    if (!inspectedWidgetId.value && inspectedPlugin.value.widgets?.length) inspectedWidgetId.value = inspectedPlugin.value.widgets[0]!.id
  } catch (e) {
    toast.add({ title: 'Could not load plugin manifest', description: String(e), color: 'error' })
    inspectOpen.value = false
  } finally {
    inspectLoading.value = false
  }
}

function trustBadgeColor(tier: string): 'success' | 'info' | 'warning' {
  if (tier === 'official') return 'success'
  if (tier === 'verified') return 'info'
  return 'warning'
}

function trustLabel(tier: string): string {
  if (tier === 'official') return 'Official'
  if (tier === 'verified') return 'Verified'
  return 'Community'
}

async function copyInstallCmd(slug: string) {
  const cmd = `lma plugin install store:${slug}`
  try {
    await navigator.clipboard.writeText(cmd)
    toast.add({ title: 'Copied CLI install command', description: cmd, color: 'success' })
  } catch {
    toast.add({ title: 'Copy failed', color: 'warning' })
  }
}

async function downloadPluginYAML() {
  const p = inspectedPlugin.value
  if (!p?.yaml_manifest) return
  try {
    const updated = await api.request<StorePluginItem>(`/v1/plugins/store/${encodeURIComponent(p.slug)}/install`, {
      method: 'POST',
    })
    inspectedPlugin.value = { ...p, install_count: updated.install_count }
    const idx = plugins.value.findIndex(x => x.slug === p.slug)
    if (idx >= 0 && plugins.value[idx]) {
      plugins.value[idx]!.install_count = updated.install_count
    }
  } catch {
    // Best-effort install count tracking.
  }
  const blob = new Blob([p.yaml_manifest], { type: 'text/yaml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${p.slug}.yaml`
  a.click()
  URL.revokeObjectURL(url)
  toast.add({
    title: `Downloaded ${p.slug}.yaml`,
    description: 'Save it to ~/.config/lma/plugins/ and run `lma connect`.',
    color: 'success',
  })
}

async function publishPlugin() {
  if (!pubSlug.value.trim() || !pubYAML.value.trim()) {
    toast.add({ title: 'Slug and YAML manifest are required', color: 'warning' })
    return
  }
  if (requireVerifyBeforePublish.value && !verifyReport.value?.ok) {
    await verifyPublishManifest()
    if (!verifyReport.value?.ok) {
      return
    }
  }
  publishing.value = true
  try {
    const tags = pubTagsText.value
      .split(',')
      .map(t => t.trim())
      .filter(Boolean)
    await api.request('/v1/plugins/store', {
      method: 'POST',
      body: {
        slug: pubSlug.value.trim(),
        name: pubName.value.trim(),
        description: pubDescription.value.trim(),
        summary: pubSummary.value.trim(),
        preview_image: pubPreviewImage.value,
        widget_previews: parsedWidgetPreviews(),
        widget_packages: widgetPackageUpload(),
        tags,
        yaml_manifest: pubYAML.value,
        verified_sha256: verifyReport.value?.manifest_sha256 || undefined,
      },
    })
    toast.add({ title: 'Published to Plugin Store', color: 'success' })
    publishOpen.value = false
    verifyReport.value = null
    pubSlug.value = ''
    pubName.value = ''
    pubDescription.value = ''
    pubSummary.value = ''
    pubPreviewImage.value = ''
    pubWidgetPreviews.value = '{}'
    pubWidgetPackageKey.value = ''
    pubWidgetPackageData.value = ''
    pubTagsText.value = ''
    await loadStore()
  } catch (e) {
    toast.add({ title: 'Publish failed', description: String(e), color: 'error' })
  } finally {
    publishing.value = false
  }
}

async function deletePlugin(slug: string) {
  try {
    await api.request(`/v1/plugins/store/${encodeURIComponent(slug)}`, { method: 'DELETE' })
    toast.add({ title: 'Plugin removed from store', color: 'success' })
    inspectOpen.value = false
    await loadStore()
  } catch (e) {
    toast.add({ title: 'Delete failed', description: String(e), color: 'error' })
  }
}

const BUILTIN_TEST_PROMPTS: Record<string, string[]> = {
  'sysinfo': [
    'Check my machine uptime, CPU load, memory, and disk usage.',
    'Report which filesystems are running low on disk space.',
  ],
  'gpu-monitor': [
    'Check my NVIDIA GPU utilization, VRAM usage, and temperature right now.',
    'Show a compact summary of all GPUs and their free VRAM.',
  ],
  'amd-gpu-monitor': [
    'Check my AMD GPU utilization, VRAM usage, and temperature.',
    'List running compute processes on my AMD GPU.',
  ],
  'kubectl-readonly': [
    'Check the health of my Kubernetes nodes and list pods in the default namespace.',
    'Show recent Kubernetes events in the default namespace and flag any warnings.',
  ],
  'docker-readonly': [
    'List all running Docker containers and their CPU/memory usage.',
    'Show any unhealthy or restarting Docker containers.',
  ],
  'network-diag': [
    'List listening TCP/UDP ports and check DNS resolution for github.com.',
  ],
  'git-readonly': [
    'Summarize the current git status and last 10 commits in my repo.',
  ],
  'context7': [
    'Use Context7 to look up the latest Nuxt 4 documentation for useFetch.',
  ],
  'sequential-thinking': [
    'Use sequential thinking to design a zero-downtime database migration plan.',
  ],
  'fetch-mcp': [
    'Fetch https://example.com and summarize the page contents.',
  ],
  'playwright': [
    'Open https://example.com in Playwright and verify the page title and links.',
  ],
  'github': [
    'List my open GitHub pull requests and summarize any failing checks.',
  ],
  'postgres-readonly': [
    'List the tables in my PostgreSQL database and show their row counts.',
  ],
  'sqlite-mcp': [
    'List the tables and schema in my configured SQLite database.',
  ],
}

function getManifestDependencies(p: StorePluginItem): Array<{ name: string; hint?: string }> {
  const manifest = p.yaml_manifest || ''
  const lines = manifest.split(/\r?\n/)
  const seen = new Set<string>()
  const out: Array<{ name: string; hint?: string }> = []
  const add = (name: string, hint?: string) => {
    const clean = name.trim().replace(/^["']|["']$/g, '')
    if (!clean || seen.has(clean)) return
    seen.add(clean)
    out.push({ name: clean, hint })
  }

  let inDeps = false
  let currentName = ''
  let currentHint = ''
  const flushDep = () => {
    if (currentName) add(currentName, currentHint || undefined)
    currentName = ''
    currentHint = ''
  }

  for (const line of lines) {
    const trimmed = line.trim()
    if (/^dependencies:\s*$/.test(trimmed)) {
      inDeps = true
      continue
    }
    if (inDeps) {
      if (line.length > 0 && !/^\s/.test(line)) {
        flushDep()
        inDeps = false
      } else {
        const nameMatch = trimmed.match(/^-?\s*name:\s*(.+)$/)
        if (nameMatch?.[1]) {
          flushDep()
          currentName = nameMatch[1].trim().replace(/^["']|["']$/g, '')
          continue
        }
        const hintMatch = trimmed.match(/^install_hint:\s*(.+)$/)
        if (hintMatch?.[1]) {
          currentHint = hintMatch[1].trim().replace(/^["']|["']$/g, '')
          continue
        }
      }
    }
    const cmdMatch = trimmed.match(/^command:\s*(.+)$/)
    if (cmdMatch?.[1]) {
      add(cmdMatch[1])
    }
  }
  flushDep()
  return out
}

function getTestPrompts(plugin: StorePluginItem): string[] {
  const fromYaml: string[] = []
  if (plugin.yaml_manifest) {
    const lines = plugin.yaml_manifest.split('\n')
    let inSection = false
    for (const line of lines) {
      if (/^example_prompts:\s*$/.test(line.trim())) {
        inSection = true
        continue
      }
      if (inSection) {
        const m = line.match(/^\s+-\s+(.+)$/)
        if (m && m[1]) {
          const cleaned = m[1].trim().replace(/^["']|["']$/g, '')
          if (cleaned) fromYaml.push(cleaned)
        } else if (line.trim() !== '' && !line.startsWith(' ')) {
          inSection = false
        }
      }
    }
  }
  if (fromYaml.length > 0) return fromYaml
  const preset = BUILTIN_TEST_PROMPTS[plugin.slug.toLowerCase()]
  if (preset && preset.length > 0) return preset
  return [`Use the ${plugin.name} plugin tools to run a quick read-only status check.`]
}

function tryPromptInChat(slug: string, prompt: string) {
  inspectOpen.value = false
  const query: Record<string, string> = {
    prompt,
    plugin: slug,
  }
  if (targetConnectorId.value) {
    query.connector = targetConnectorId.value
  }
  navigateTo({ path: '/', query })
}

watch([browseView, sortBy, selectedTag, selectedKind, selectedTrust], () => {
  loadStore()
})

const mySkills = ref<UserSkillItem[]>([])
const loadingSkills = ref(false)
const importSkillOpen = ref(false)
const importSkillMD = ref('')
const importingSkill = ref(false)
const enablingStoreSkill = ref(false)

async function loadMySkills() {
  loadingSkills.value = true
  try {
    const res = await api.request<{ skills?: UserSkillItem[] }>('/v1/skills')
    mySkills.value = res.skills ?? []
  } catch {
    mySkills.value = []
  } finally {
    loadingSkills.value = false
  }
}

async function handleImportSkillFile(e: Event) {
  const input = e.target as HTMLInputElement | null
  const file = input?.files?.[0]
  if (!file) return
  importSkillMD.value = await file.text()
}

async function importSkill() {
  if (!importSkillMD.value.trim()) {
    toast.add({ title: 'Paste or upload a SKILL.md file first', color: 'warning' })
    return
  }
  importingSkill.value = true
  try {
    const saved = await api.request<UserSkillItem>('/v1/skills', {
      method: 'POST',
      body: { skill_md: importSkillMD.value },
    })
    toast.add({ title: `Skill "${saved.name}" imported`, description: `Available in chat as /${saved.slug} and via load_skill`, color: 'success' })
    importSkillMD.value = ''
    importSkillOpen.value = false
    await loadMySkills()
  } catch (e) {
    toast.add({ title: 'Failed to import SKILL.md', description: String(e), color: 'error' })
  } finally {
    importingSkill.value = false
  }
}

async function toggleUserSkill(sk: UserSkillItem) {
  try {
    await api.request(`/v1/skills/${encodeURIComponent(sk.slug)}`, {
      method: 'PUT',
      body: { enabled: !sk.enabled },
    })
    sk.enabled = !sk.enabled
  } catch (e) {
    toast.add({ title: 'Failed to update skill', description: String(e), color: 'error' })
  }
}

async function deleteUserSkill(sk: UserSkillItem) {
  try {
    await api.request(`/v1/skills/${encodeURIComponent(sk.slug)}`, { method: 'DELETE' })
    mySkills.value = mySkills.value.filter(s => s.id !== sk.id)
    toast.add({ title: `Removed skill "${sk.name}"`, color: 'neutral' })
  } catch (e) {
    toast.add({ title: 'Failed to remove skill', description: String(e), color: 'error' })
  }
}

async function installStoreSkill(slug: string) {
  enablingStoreSkill.value = true
  try {
    const res = await api.request<StorePluginItem>(`/v1/plugins/store/${encodeURIComponent(slug)}/install`, {
      method: 'POST',
    })
    if (inspectedPlugin.value?.slug === slug) {
      inspectedPlugin.value = { ...inspectedPlugin.value, install_count: res.install_count }
    }
    await loadMySkills()
    toast.add({
      title: `Skill "${res.name}" enabled`,
      description: `Use /${res.slug} in chat or let the model call load_skill automatically.`,
      color: 'success',
    })
  } catch (e) {
    toast.add({ title: 'Failed to enable skill', description: String(e), color: 'error' })
  } finally {
    enablingStoreSkill.value = false
  }
}

onMounted(() => {
  loadStore()
  loadMySkills()
  refreshConnectors()
})
</script>

<template>
  <div class="max-w-6xl w-full mx-auto p-4 sm:p-6 space-y-6">
    <!-- Header -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-xl font-semibold text-highlighted">Plugin Store</h1>
        <p class="text-sm text-muted">
          Discover, review, and share pre-configured MCP server packs and safe local command plugins for <code class="font-mono text-xs">~/.config/lma/plugins/</code>.
        </p>
      </div>
      <div class="flex items-center gap-2">
        <UButton
          to="/widgets"
          icon="i-lucide-panels-top-left"
          color="neutral"
          variant="outline"
          label="View installed"
        />
        <UButton
          icon="i-lucide-file-text"
          color="neutral"
          variant="outline"
          label="Import SKILL.md"
          @click="importSkillOpen = true"
        />
        <UButton
          icon="i-lucide-upload"
          color="primary"
          label="Publish plugin"
          @click="publishOpen = true"
        />
        <UButton
          icon="i-lucide-refresh-cw"
          color="neutral"
          variant="outline"
          label="Refresh"
          :loading="loading"
          @click="loadStore()"
        />
      </div>
    </div>

    <!-- Trust & Safety banner -->
    <UAlert
      color="info"
      variant="soft"
      icon="i-lucide-shield-alert"
      title="Always review a plugin manifest before installing"
      description="Plugins run locally on your connector machine. Inspect every command, argument, URL, and environment variable first — especially for Community plugins. Official and Verified badges indicate reviewed sources."
    />

    <!-- My Skills (server-side & local connector-synced SKILL.md) -->
    <div v-if="mySkills.length > 0" class="lma-panel p-4 space-y-3">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 class="text-sm font-semibold text-highlighted flex items-center gap-1.5">
            <UIcon name="i-lucide-sparkles" class="size-4 text-primary" />
            My Skills ({{ mySkills.length }})
          </h2>
          <p class="text-xs text-muted">
            Enabled skills appear in Chat's <code class="font-mono">/</code> menu and load on demand via <code class="font-mono">load_skill</code>. Local <code class="font-mono">~/.config/lma/skills/*/SKILL.md</code> files sync automatically on <code class="font-mono">lma connect</code>.
          </p>
        </div>
      </div>
      <div class="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
        <div
          v-for="sk in mySkills"
          :key="sk.id"
          class="rounded-lg border border-muted bg-default p-3 flex flex-col justify-between gap-2 text-xs"
        >
          <div class="space-y-1">
            <div class="flex items-center justify-between gap-2">
              <span class="font-semibold text-highlighted truncate">{{ sk.name }}</span>
              <UBadge
                :color="sk.source === 'connector' ? 'info' : sk.source === 'store' ? 'primary' : 'neutral'"
                variant="soft"
                size="xs"
                class="capitalize shrink-0"
              >
                {{ sk.source === 'connector' ? 'Local' : sk.source }}
              </UBadge>
            </div>
            <p class="text-[11px] font-mono text-muted">/{{ sk.slug }}</p>
            <p class="text-default line-clamp-2">{{ sk.description }}</p>
          </div>
          <div class="flex items-center justify-between gap-2 pt-1 border-t border-muted/60">
            <UButton
              size="xs"
              :color="sk.enabled ? 'success' : 'neutral'"
              :variant="sk.enabled ? 'soft' : 'outline'"
              :label="sk.enabled ? 'Enabled' : 'Disabled'"
              @click="toggleUserSkill(sk)"
            />
            <UButton
              v-if="sk.source !== 'connector'"
              size="xs"
              color="error"
              variant="ghost"
              icon="i-lucide-trash-2"
              aria-label="Remove skill"
              @click="deleteUserSkill(sk)"
            />
          </div>
        </div>
      </div>
    </div>

    <!-- Search, Sort & Filters -->
    <div class="lma-panel p-4 space-y-3">
      <div class="flex flex-wrap items-center gap-2">
        <form class="flex flex-1 min-w-56 gap-2" @submit.prevent="loadStore()">
          <UInput
            v-model="searchQuery"
            icon="i-lucide-search"
            placeholder="Search plugins and widgets…"
            class="flex-1"
            aria-label="Search plugins and widgets"
          />
          <UButton type="submit" color="neutral" variant="outline" label="Search" />
        </form>

        <div class="flex items-center gap-1 rounded-lg border border-muted bg-default p-0.5" aria-label="Browse entries">
          <UButton v-for="option in (['all', 'plugins', 'widgets'] as const)" :key="option" size="xs" :color="browseView === option ? 'primary' : 'neutral'" :variant="browseView === option ? 'soft' : 'ghost'" :aria-pressed="browseView === option" @click="browseView = option">{{ option === 'all' ? 'All' : option === 'plugins' ? 'Plugins' : 'Widgets' }}</UButton>
        </div>

        <div class="flex items-center gap-1 rounded-lg border border-muted bg-default p-0.5">
          <UButton
            size="xs"
            :color="sortBy === 'popular' ? 'primary' : 'neutral'"
            :variant="sortBy === 'popular' ? 'soft' : 'ghost'"
            icon="i-lucide-flame"
            label="Popular"
            @click="sortBy = 'popular'"
          />
          <UButton
            size="xs"
            :color="sortBy === 'new' ? 'primary' : 'neutral'"
            :variant="sortBy === 'new' ? 'soft' : 'ghost'"
            icon="i-lucide-sparkles"
            label="Newest"
            @click="sortBy = 'new'"
          />
        </div>

        <select
          v-if="ownedOnlineConnectors.length > 0"
          v-model="targetConnectorId"
          aria-label="Target node for plugin status and installs"
          class="rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
        >
          <option
            v-for="c in ownedOnlineConnectors"
            :key="c.id"
            :value="c.id"
            :disabled="!c.capabilities?.plugins?.allow_remote_install"
          >
            Node: {{ c.device_name || c.id.slice(0, 8) }}{{ c.capabilities?.plugins?.allow_remote_install ? '' : ' (CLI-only)' }}
          </option>
        </select>

        <select
          v-model="selectedKind"
          aria-label="Filter by plugin kind"
          class="rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
        >
          <option value="">All kinds</option>
          <option value="mcp">MCP servers</option>
          <option value="command">Command tools</option>
          <option value="skill">Skills</option>
        </select>

        <select
          v-model="selectedTrust"
          aria-label="Filter by trust level"
          class="rounded-md border border-default bg-default px-2.5 py-1.5 text-xs text-default"
        >
          <option value="">All trust levels</option>
          <option value="official">Official</option>
          <option value="verified">Verified</option>
          <option value="community">Community</option>
        </select>
      </div>

      <!-- Tag chips -->
      <div v-if="availableTags.length > 0" class="flex flex-wrap items-center gap-1.5">
        <span class="text-xs text-muted mr-1">Tags:</span>
        <UButton
          size="xs"
          :color="!selectedTag ? 'primary' : 'neutral'"
          :variant="!selectedTag ? 'soft' : 'ghost'"
          label="All"
          @click="selectedTag = ''"
        />
        <UButton
          v-for="t in availableTags"
          :key="t.tag"
          size="xs"
          :color="selectedTag === t.tag ? 'primary' : 'neutral'"
          :variant="selectedTag === t.tag ? 'soft' : 'outline'"
          :label="`#${t.tag} (${t.count})`"
          @click="selectedTag = selectedTag === t.tag ? '' : t.tag"
        />
      </div>
    </div>

    <!-- Plugin Grid -->
    <div v-if="loading && plugins.length === 0" class="py-12 text-center text-sm text-muted">
      Loading Plugin Store…
    </div>

    <div v-else-if="plugins.length === 0" class="lma-panel p-8 text-center space-y-2">
      <p class="text-sm font-medium text-highlighted">No store entries matched your filters</p>
      <p class="text-xs text-muted">Try clearing the search query or tag filter, or publish your own plugin.</p>
    </div>

    <div v-else class="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
      <UCard
        v-for="p in plugins"
        :key="p.id"
        class="lma-panel flex flex-col justify-between cursor-pointer hover:border-primary/50 transition-all"
        :class="getCardInstallState(p).status === 'installed' ? 'ring-1 ring-success/50 border-success/50 bg-success/[0.03]' : ''"
        @click="openInspect(p.slug, p.widget?.id)"
      >
        <div class="space-y-3">
          <div class="h-32 overflow-hidden rounded-lg border border-muted bg-elevated flex items-center justify-center">
            <img v-if="p.preview_url" :src="api.resolveUrl(p.preview_url)" :alt="`${p.name} preview`" loading="lazy" class="h-full w-full object-cover" referrerpolicy="no-referrer">
            <div v-else class="flex flex-col items-center gap-1 text-muted"><UIcon :name="p.entry_type === 'widget' ? 'i-lucide-panels-top-left' : 'i-lucide-package'" class="size-8" /><span class="text-[11px]">{{ p.entry_type === 'widget' ? 'Widget layout preview' : 'Plugin preview' }}</span></div>
          </div>
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <h2 class="text-sm font-semibold text-highlighted truncate">{{ p.name }}</h2>
              <p class="text-[11px] text-muted truncate">
                {{ p.entry_type === 'widget' ? `Widget in ${p.parent_slug}` : `by @${p.author_username} · ${p.slug}` }}
              </p>
            </div>
            <div class="flex items-center gap-1.5 shrink-0">
              <UBadge
                v-if="getCardInstallState(p).status === 'installed'"
                color="success"
                variant="solid"
                size="xs"
                icon="i-lucide-pin"
                class="font-semibold shadow-xs"
              >
                {{ getCardInstallState(p).label }}
              </UBadge>
              <UBadge
                v-else-if="getCardInstallState(p).status === 'disabled'"
                color="warning"
                variant="soft"
                size="xs"
                icon="i-lucide-pause-circle"
                class="font-medium"
              >
                Disabled
              </UBadge>
              <UBadge :color="trustBadgeColor(p.trust_tier)" variant="soft" size="xs">
                {{ trustLabel(p.trust_tier) }}
              </UBadge>
            </div>
          </div>

          <p class="text-xs text-default line-clamp-3">
            {{ p.summary || p.description }}
          </p>

          <div class="flex flex-wrap gap-1">
            <UBadge v-if="p.entry_type === 'widget'" color="primary" variant="soft" size="xs">Widget</UBadge>
            <UBadge color="neutral" variant="subtle" size="xs">
              {{ p.kind === 'mcp' ? 'MCP' : p.kind === 'skill' ? 'Skill' : p.kind === 'component' ? 'Component' : p.kind === 'http' ? 'HTTP' : 'Command' }}
            </UBadge>
            <UBadge
              v-if="p.tags.includes('dangerous')"
              color="error"
              variant="soft"
              size="xs"
            >
              Dangerous · Local Host
            </UBadge>
            <UBadge
              v-else-if="p.tags.includes('sandbox')"
              color="info"
              variant="soft"
              size="xs"
            >
              Docker Sandbox
            </UBadge>
            <UBadge
              v-for="tag in p.tags.filter(t => t !== p.kind && t !== 'dangerous' && t !== 'sandbox')"
              :key="tag"
              color="neutral"
              variant="outline"
              size="xs"
            >
              #{{ tag }}
            </UBadge>
            <UBadge v-for="capability in (p.widget?.capabilities ?? [])" :key="capability" color="info" variant="outline" size="xs">{{ capability }}</UBadge>
          </div>
        </div>

        <template #footer>
          <div class="flex items-center justify-between text-xs text-muted">
            <span class="inline-flex items-center gap-1">
              <UIcon name="i-lucide-download" class="size-3.5" />
              {{ p.install_count }} {{ p.install_count === 1 ? 'install' : 'installs' }}
            </span>
            <span
              v-if="getCardInstallState(p).status === 'installed'"
              class="text-success font-medium inline-flex items-center gap-1"
            >
              <UIcon name="i-lucide-check-circle-2" class="size-3.5" />
              Installed · Manage
            </span>
            <span v-else class="text-primary font-medium inline-flex items-center gap-1">
              Review &amp; install
              <UIcon name="i-lucide-arrow-right" class="size-3.5" />
            </span>
          </div>
        </template>
      </UCard>
    </div>
    <div v-if="hasMore" class="flex justify-center"><UButton color="neutral" variant="outline" label="Load more" :loading="loading" @click="loadStore(true)" /></div>

    <!-- Review & Install Modal -->
    <UModal v-model:open="inspectOpen" title="Review Plugin Before Installing" :ui="{ content: 'max-w-2xl' }">
      <template #body>
        <div v-if="inspectLoading" class="py-8 text-center text-xs text-muted">
          Loading plugin manifest…
        </div>
        <div v-else-if="inspectedPlugin" class="space-y-4 text-xs">
          <div class="flex flex-wrap items-start justify-between gap-2">
            <div>
              <h3 class="text-base font-semibold text-highlighted">{{ inspectedPlugin.name }}</h3>
              <p class="text-muted">
                by <span class="font-medium text-default">@{{ inspectedPlugin.author_username }}</span>
                · {{ inspectedPlugin.install_count }} {{ inspectedPlugin.install_count === 1 ? 'install' : 'installs' }}
                · SHA-256 <code class="font-mono">{{ inspectedPlugin.manifest_sha256.slice(0, 12) }}</code>
              </p>
            </div>
            <UBadge :color="trustBadgeColor(inspectedPlugin.trust_tier)" variant="soft" size="sm">
              {{ trustLabel(inspectedPlugin.trust_tier) }}
            </UBadge>
          </div>

          <p class="text-default">{{ inspectedPlugin.description }}</p>

          <div v-if="inspectedPlugin.preview_url || inspectedPlugin.widgets?.length" class="space-y-3 rounded-lg border border-muted bg-default p-3">
            <img v-if="inspectedPlugin.preview_url" :src="api.resolveUrl(inspectedPlugin.preview_url)" :alt="`${inspectedPlugin.name} preview`" class="max-h-72 w-full rounded-md object-contain" referrerpolicy="no-referrer">
            <div v-if="inspectedPlugin.widgets?.length" class="space-y-2">
              <p class="font-semibold text-highlighted">Included widgets</p>
              <div class="flex flex-wrap gap-1"><UButton v-for="widget in inspectedPlugin.widgets" :key="widget.id" size="xs" :color="inspectedWidgetId === widget.id ? 'primary' : 'neutral'" :variant="inspectedWidgetId === widget.id ? 'soft' : 'outline'" @click="inspectedWidgetId = widget.id">{{ widget.name }}</UButton></div>
              <template v-if="selectedWidget">
                <p class="text-muted">{{ selectedWidget.description || 'Declarative widget' }} · Revision {{ selectedWidget.revision }}</p>
                <p v-if="selectedWidget.definition.component_dependencies?.length" class="text-xs">Component dependencies: {{ selectedWidget.definition.component_dependencies.map(dependency => `${dependency.id} ${dependency.version}`).join(', ') }}</p>
                <div class="flex flex-wrap gap-1"><UBadge v-for="capability in selectedWidget.capabilities" :key="capability" color="info" variant="soft" size="xs">{{ capability }}</UBadge></div>
                <div v-if="selectedWidget.definition.view" class="rounded-lg border border-warning bg-warning/5 p-3 text-xs">
                  <p class="font-semibold">Optional custom widget code</p>
                  <p>Package {{ selectedWidget.definition.view.package_id }} · {{ selectedWidget.definition.view.version }} · {{ selectedWidget.definition.view.entry }}</p>
                  <p>SHA-256 {{ selectedWidget.definition.view.digest }}</p>
                  <p>SDK capabilities: {{ selectedWidget.definition.view.capabilities?.join(', ') || 'parameters only' }}</p>
                  <p class="mt-1">The connector must have the matching package file. This store entry installs the manifest; the standard widget appears if the package is missing or disabled.</p>
                </div>
                <div class="rounded-lg border border-muted bg-elevated p-3 space-y-2">
                  <p class="text-[11px] font-semibold uppercase tracking-wide text-muted">Sample preview · publisher supplied data · controls disabled</p>
                  <WidgetsWidgetNode :node="selectedWidget.definition.root" :context="previewContext" :busy="true" />
                </div>
                <div v-if="installedWidgetOnTarget(selectedWidget) && activeProjectId" class="flex flex-wrap items-center gap-2"><label class="text-xs">Add to <select v-model="widgetDestination" class="rounded border border-default bg-default p-1"><option value="overview">Overview</option><option v-for="target in widgetDashboards" :key="target.id" :value="target.id">{{ target.name }}</option></select></label><UButton size="xs" color="primary" icon="i-lucide-pin" label="Add widget" @click="addSelectedWidgetToDashboard" /></div>
                <p v-else-if="installedWidgetOnTarget(selectedWidget)" class="text-[11px] text-muted">Choose a project to add this widget to Overview.</p>
                <p v-else-if="getInstalledOnTarget(inspectedPlugin.plugin_id || inspectedPlugin.slug)?.enabled" class="text-[11px] text-muted">This widget is not advertised by the selected connector. Check its permissions and live tool catalog.</p>
                <p v-else class="text-[11px] text-muted">Install this package on a connector to add its widgets to Overview.</p>
              </template>
            </div>
          </div>

          <UAlert
            v-if="inspectedPlugin.trust_tier === 'community'"
            color="warning"
            variant="soft"
            icon="i-lucide-triangle-alert"
            title="Community plugin — read the manifest carefully"
            description="This plugin was published by a community member. Verify every command, argument, URL, and environment variable below before installing it on your machine."
          />
          <UAlert
            v-else
            color="success"
            variant="soft"
            icon="i-lucide-shield-check"
            :title="`${trustLabel(inspectedPlugin.trust_tier)} source`"
            description="This plugin is from a trusted source, but you should still review its YAML manifest to understand what it runs locally."
          />

          <!-- Required system binaries checked on target machine before install -->
          <div
            v-if="getManifestDependencies(inspectedPlugin).length > 0"
            class="rounded-lg border border-muted bg-default p-3 space-y-1.5"
          >
            <p class="font-semibold text-highlighted flex items-center gap-1.5">
              <UIcon name="i-lucide-package-check" class="size-3.5 text-primary" />
              Required System Dependencies
            </p>
            <p class="text-[11px] text-muted">
              Verified on your machine before installation — installation is blocked if any required command is missing.
            </p>
            <div class="flex flex-wrap gap-1.5 pt-1">
              <UBadge
                v-for="dep in getManifestDependencies(inspectedPlugin)"
                :key="dep.name"
                color="neutral"
                variant="soft"
                size="xs"
                :title="dep.hint ? `Install: ${dep.hint}` : undefined"
              >
                <code class="font-mono">{{ dep.name }}</code>
              </UBadge>
            </div>
          </div>

          <div class="space-y-1.5">
            <p class="font-semibold text-highlighted">Full YAML Manifest</p>
            <pre class="rounded-lg border border-muted bg-default p-3 font-mono text-[11px] overflow-x-auto max-h-72 overflow-y-auto text-default">{{ inspectedPlugin.yaml_manifest }}</pre>
          </div>

          <!-- Test Prompts: click after installing to open a new chat pre-filled with the prompt & plugin tools enabled -->
          <div class="rounded-lg border border-primary/30 bg-primary/5 p-3 space-y-2">
            <div class="flex items-center justify-between gap-2">
              <p class="font-semibold text-highlighted flex items-center gap-1.5">
                <UIcon name="i-lucide-sparkles" class="size-3.5 text-primary" />
                Test Prompts — Try in Chat
              </p>
              <span class="text-[11px] text-muted">
                Opens a new chat with this plugin enabled
              </span>
            </div>
            <div class="space-y-1.5">
              <button
                v-for="(promptText, idx) in getTestPrompts(inspectedPlugin)"
                :key="idx"
                type="button"
                class="w-full text-left rounded-md border border-muted bg-default hover:border-primary/60 hover:bg-accented/30 px-2.5 py-2 text-xs text-default transition-colors flex items-center justify-between gap-2 group"
                @click="tryPromptInChat(inspectedPlugin.slug, promptText)"
              >
                <span class="leading-snug">{{ promptText }}</span>
                <span class="text-[11px] font-medium text-primary shrink-0 flex items-center gap-1 opacity-80 group-hover:opacity-100">
                  Try
                  <UIcon name="i-lucide-arrow-up-right" class="size-3" />
                </span>
              </button>
            </div>
          </div>

          <div v-if="inspectedPlugin.widgets?.some(widget => widget.definition.view)" class="rounded-lg border border-warning bg-warning/5 p-3 text-xs">
            <p class="font-semibold">Custom widget packages requested by this plugin</p>
            <p v-for="widget in inspectedPlugin.widgets.filter(item => item.definition.view)" :key="widget.id">{{ widget.name }}: {{ widget.definition.view?.package_id }} {{ widget.definition.view?.version }} · {{ widget.definition.view?.capabilities?.join(', ') || 'parameters only' }}</p>
            <p class="mt-1">{{ Object.keys(inspectedPlugin.widget_packages ?? {}).length }} verified package file(s) from @{{ inspectedPlugin.author_username }} will be installed on the selected connector. Custom views start disabled; enable one from its widget header after install.</p>
          </div>
          <label class="flex items-start gap-2 rounded-lg border border-muted bg-muted/30 p-3 cursor-pointer">
            <input v-model="reviewedConfirmed" type="checkbox" class="mt-0.5 rounded border-default">
            <span class="text-default">
              I have read the YAML manifest above and understand its commands, MCP servers, and any optional custom widget code and SDK capabilities.
            </span>
          </label>

          <!-- Server-side 1-click Skill enable (no local connector required!) -->
          <div v-if="inspectedPlugin.kind === 'skill'" class="rounded-lg border border-primary/30 bg-primary/5 p-3 space-y-2">
            <div class="flex items-center justify-between gap-2">
              <div class="space-y-0.5">
                <p class="font-medium text-highlighted flex items-center gap-1.5">
                  <UIcon name="i-lucide-sparkles" class="size-3.5 text-primary" />
                  Server-side Skill — works everywhere
                </p>
                <p class="text-[11px] text-muted">
                  No local connector or binaries needed. Enables immediately for your account on desktop and mobile.
                </p>
              </div>
              <UButton
                size="xs"
                color="primary"
                icon="i-lucide-check"
                :label="mySkills.some(s => s.slug === inspectedPlugin?.slug) ? 'Re-sync Skill' : 'Enable Skill'"
                :disabled="!reviewedConfirmed"
                :loading="enablingStoreSkill"
                @click="installStoreSkill(inspectedPlugin.slug)"
              />
            </div>
          </div>

          <!-- Remote 1-click connector management (only when connector opted in with --allow-remote-plugin-install) -->
          <div v-else class="rounded-lg border border-muted bg-default p-3 space-y-2">
            <div v-if="remoteCapableConnectors.length > 0" class="space-y-2">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <span class="font-medium text-highlighted flex items-center gap-1.5">
                  <UIcon name="i-lucide-laptop" class="size-3.5 text-primary" />
                  Manage on connected machine
                </span>
                <select
                  v-model="targetConnectorId"
                  aria-label="Target connector for plugin install"
                  class="rounded-md border border-default bg-elevated px-2 py-1 text-xs text-default"
                >
                  <option v-for="c in remoteCapableConnectors" :key="c.id" :value="c.id">
                    {{ c.device_name || c.id }}
                  </option>
                </select>
              </div>

              <div class="flex flex-wrap items-center gap-2">
                <template v-if="getInstalledOnTarget(inspectedPlugin.plugin_id || inspectedPlugin.slug)">
                  <UButton
                    v-if="findEditableConnectorForPlugin(inspectedPlugin.slug)"
                    size="xs"
                    color="neutral"
                    variant="outline"
                    icon="i-lucide-file-code-2"
                    label="Edit YAML"
                    @click="openEditPluginYAML(inspectedPlugin.slug)"
                  />
                  <UButton
                    v-if="getInstalledOnTarget(inspectedPlugin.plugin_id || inspectedPlugin.slug)?.enabled"
                    size="xs"
                    color="warning"
                    variant="soft"
                    icon="i-lucide-pause"
                    label="Disable"
                    :loading="managingRemote"
                    @click="manageOnConnector('disable', inspectedPlugin.slug)"
                  />
                  <UButton
                  v-else
                  size="xs"
                  color="primary"
                  variant="soft"
                  icon="i-lucide-play"
                  label="Enable"
                  :disabled="Boolean(inspectedPlugin.widgets?.some(widget => widget.definition.view)) && !reviewedConfirmed"
                  :loading="managingRemote"
                    @click="manageOnConnector('enable', inspectedPlugin.slug)"
                  />
                  <UButton
                    size="xs"
                    color="error"
                    variant="outline"
                    icon="i-lucide-trash-2"
                    label="Uninstall"
                    :loading="managingRemote"
                    @click="manageOnConnector('uninstall', inspectedPlugin.slug)"
                  />
                </template>
                <UButton
                  v-else
                  size="sm"
                  color="primary"
                  icon="i-lucide-download"
                  :label="componentInstallReview?.key === `${targetConnectorId}:${inspectedPlugin.slug}:${inspectedPlugin.manifest_sha256}` ? 'Confirm dependency plan and install' : `Review dependencies for ${selectedTargetConnector?.device_name || 'connector'}`"
                  :disabled="!reviewedConfirmed"
                  :loading="managingRemote"
                  @click="manageOnConnector('install', inspectedPlugin.slug)"
                />
              </div>
              <PluginsComponentDependencyReview v-if="componentInstallReview?.key === `${targetConnectorId}:${inspectedPlugin.slug}:${inspectedPlugin.manifest_sha256}`" title="Component dependency install preview" :lock="componentInstallReview.lock" :changed="componentInstallReview.changed" :new-permissions="componentInstallReview.new_permissions" />
              <PluginsComponentDependencyReview v-if="componentInspection" title="Installed component dependencies" :lock="componentInspection" />
            </div>
            <p v-else class="text-[11px] text-muted flex flex-wrap items-center justify-between gap-2">
              <span>Want 1-click install/disable/uninstall from this page? Run <code class="font-mono text-default">lma connect --allow-remote-plugin-install</code> on your machine, or use the CLI/YAML options below.</span>
              <UButton
                v-if="findEditableConnectorForPlugin(inspectedPlugin.slug)"
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-file-code-2"
                label="Edit installed YAML"
                @click="openEditPluginYAML(inspectedPlugin.slug)"
              />
            </p>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-muted">
            <UButton
              v-if="user && (inspectedPlugin.author_user_id === user.id)"
              size="xs"
              color="error"
              variant="ghost"
              icon="i-lucide-trash-2"
              label="Unpublish"
              @click="deletePlugin(inspectedPlugin.slug)"
            />
            <span v-else />

            <div class="flex flex-wrap items-center gap-2">
              <UButton
                size="sm"
                color="neutral"
                variant="outline"
                icon="i-lucide-download"
                label="Download YAML"
                :disabled="!reviewedConfirmed"
                @click="downloadPluginYAML"
              />
              <UButton
                size="sm"
                color="primary"
                icon="i-lucide-terminal"
                :label="`Copy: lma plugin install store:${inspectedPlugin.slug}`"
                :disabled="!reviewedConfirmed"
                @click="copyInstallCmd(inspectedPlugin.slug)"
              />
            </div>
          </div>
        </div>
      </template>
    </UModal>

    <!-- Publish Plugin / Skill Modal -->
    <UModal v-model:open="publishOpen" title="Publish Plugin or Skill to Store" :ui="{ content: 'max-w-2xl' }">
      <template #body>
        <form class="space-y-3 text-xs" @submit.prevent="publishPlugin">
          <div class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-muted bg-muted/25 px-3 py-2">
            <span class="text-muted">Starter template:</span>
            <div class="flex items-center gap-1.5">
              <UButton type="button" size="xs" color="neutral" variant="outline" label="Command" @click="applyPublishTemplate('command')" />
              <UButton type="button" size="xs" color="neutral" variant="outline" label="MCP" @click="applyPublishTemplate('mcp')" />
              <UButton type="button" size="xs" color="neutral" variant="outline" icon="i-lucide-sparkles" label="Skill" @click="applyPublishTemplate('skill')" />
            </div>
          </div>

          <div class="grid gap-3 sm:grid-cols-2">
            <UFormField label="Slug" hint="3-64 lowercase letters, digits, or hyphens">
              <UInput v-model="pubSlug" placeholder="e.g. homelab-docker" size="sm" class="w-full" required />
            </UFormField>
            <UFormField label="Display name">
              <UInput v-model="pubName" placeholder="e.g. Homelab Docker Info" size="sm" class="w-full" />
            </UFormField>
          </div>

          <UFormField label="Description">
            <UInput v-model="pubDescription" placeholder="What does this plugin or skill do?" size="sm" class="w-full" required />
          </UFormField>

          <UFormField label="Card summary" hint="Optional, up to 240 characters. Falls back to the description.">
            <UInput v-model="pubSummary" placeholder="A short store listing summary" maxlength="240" size="sm" class="w-full" />
          </UFormField>

          <UFormField label="Preview image" hint="Optional PNG, JPEG or GIF; up to 256 KiB and 1600 × 1600 pixels.">
            <input type="file" accept="image/png,image/jpeg,image/gif" class="block w-full text-xs" @change="onPreviewImageSelected">
          </UFormField>

          <UFormField label="Tags (comma-separated)" hint="e.g. dev, docker, monitoring, skill, readonly">
            <UInput v-model="pubTagsText" placeholder="system, monitoring, readonly" size="sm" class="w-full" />
          </UFormField>

          <UFormField label="Plugin / Skill YAML Manifest" hint="Never include real API tokens — use placeholders like REPLACE_WITH_YOUR_TOKEN.">
            <UTextarea v-model="pubYAML" :rows="11" class="w-full font-mono text-[11px]" required />
          </UFormField>

          <UFormField label="Widget sample data (JSON)" hint='Optional: {"widget-id":{"source-id":{"value":42}}}. Public sample data, never live connector data.'>
            <UTextarea v-model="pubWidgetPreviews" :rows="3" class="w-full font-mono text-[11px]" />
          </UFormField>

          <UFormField label="Custom widget package" hint="For a view entry, enter package_id/version/entry.html and upload the matching self-contained HTML file (256 KiB max).">
            <div class="space-y-2"><UInput v-model="pubWidgetPackageKey" placeholder="cider/1.0.0/player.html" size="sm" class="w-full" /><input type="file" accept=".html,text/html" class="block w-full text-xs" @change="onWidgetPackageSelected"></div>
          </UFormField>

          <!-- Pre-publish verification panel -->
          <div class="rounded-lg border border-muted bg-muted/25 p-3 space-y-2">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <label class="flex items-center gap-2 cursor-pointer text-default">
                <input v-model="requireVerifyBeforePublish" type="checkbox" class="rounded border-default">
                <span>Require verification checks to pass before publishing</span>
              </label>
              <UButton
                type="button"
                size="xs"
                :color="verifyReport?.ok ? 'success' : 'primary'"
                variant="soft"
                :icon="verifyReport?.ok ? 'i-lucide-shield-check' : 'i-lucide-shield'"
                :loading="verifying"
                :label="verifyReport?.ok ? 'Verified' : 'Verify manifest'"
                @click="verifyPublishManifest"
              />
            </div>

            <ul v-if="verifyReport" class="space-y-1 pt-1 border-t border-muted/60">
              <li
                v-for="chk in verifyReport.checks"
                :key="chk.name"
                class="flex items-start gap-2 text-[11px]"
              >
                <UIcon
                  :name="chk.passed ? 'i-lucide-check-circle-2' : 'i-lucide-x-circle'"
                  class="size-3.5 shrink-0 mt-0.5"
                  :class="chk.passed ? 'text-success' : 'text-error'"
                />
                <span class="text-default">
                  <strong class="text-highlighted">{{ chk.name }}:</strong> {{ chk.message }}
                </span>
              </li>
            </ul>
            <p v-else class="text-[11px] text-muted">
              Checks YAML schema, slug format, embedded secrets, shell-injection safety, parameter bindings, and skill instructions before making public.
            </p>
          </div>

          <div class="flex justify-end gap-2 pt-2">
            <UButton type="button" color="neutral" variant="ghost" label="Cancel" @click="publishOpen = false" />
            <UButton
              type="submit"
              color="primary"
              :loading="publishing"
              :disabled="requireVerifyBeforePublish && !verifyReport?.ok"
              label="Publish to Store"
            />
          </div>
        </form>
      </template>
    </UModal>

    <!-- Remote Edit Plugin YAML Modal -->
    <UModal v-model:open="editPluginOpen" :title="`Edit ${editPluginId}.yaml on ${editPluginConnectorName}`" :ui="{ content: 'max-w-2xl' }">
      <template #body>
        <div v-if="loadingPluginYAML" class="py-8 text-center text-xs text-muted">
          Loading local plugin YAML from {{ editPluginConnectorName }}…
        </div>
        <div v-else class="space-y-3 text-xs">
          <p class="text-muted">
            Changes are validated for YAML syntax, schema, and command safety before being written atomically to <code class="font-mono">~/.config/lma/plugins/{{ editPluginId }}.yaml</code> and hot-reloaded.
          </p>

          <UTextarea
            v-model="editPluginYAML"
            :rows="15"
            class="w-full font-mono text-[11px]"
            aria-label="Local plugin YAML"
          />

          <div
            v-if="editPluginValidation"
            class="rounded-lg border p-2.5 text-[11px] space-y-1"
            :class="editPluginValidation.ok ? 'border-success/50 bg-success/10 text-success' : 'border-error/50 bg-error/10 text-error'"
          >
            <p class="font-semibold flex items-center gap-1.5">
              <UIcon :name="editPluginValidation.ok ? 'i-lucide-check-circle-2' : 'i-lucide-x-circle'" class="size-3.5 shrink-0" />
              {{ editPluginValidation.ok ? (editPluginValidation.summary || 'Valid YAML — ready to save') : 'Validation failed' }}
            </p>
            <ul v-if="editPluginValidation.errors?.length" class="list-disc pl-5 space-y-0.5 text-default">
              <li v-for="(errMsg, idx) in editPluginValidation.errors" :key="idx">{{ errMsg }}</li>
            </ul>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-muted">
            <UButton
              type="button"
              size="xs"
              :color="editPluginValidation?.ok ? 'success' : 'neutral'"
              variant="outline"
              icon="i-lucide-shield-check"
              :loading="validatingPluginYAML"
              :label="editPluginValidation?.ok ? 'Validated' : 'Validate YAML'"
              @click="validateEditPluginYAML"
            />
            <div class="flex items-center gap-2">
              <UButton type="button" size="xs" color="neutral" variant="ghost" label="Cancel" @click="editPluginOpen = false" />
              <UButton
                type="button"
                size="xs"
                color="primary"
                icon="i-lucide-save"
                :loading="savingPluginYAML"
                :disabled="!editPluginValidation?.ok"
                label="Save & Hot-Reload"
                @click="saveEditPluginYAML"
              />
            </div>
          </div>
        </div>
      </template>
    </UModal>

    <!-- Import SKILL.md Modal -->
    <UModal v-model:open="importSkillOpen" title="Import SKILL.md" :ui="{ content: 'max-w-2xl' }">
      <template #body>
        <form class="space-y-3 text-xs" @submit.prevent="importSkill">
          <p class="text-muted">
            Paste any standard <code class="font-mono">SKILL.md</code> (with YAML frontmatter <code class="font-mono">name</code> + <code class="font-mono">description</code> and Markdown instructions) or upload a <code class="font-mono">.md</code> file.
          </p>
          <div class="flex items-center gap-2">
            <input
              type="file"
              accept=".md,.markdown,.txt"
              class="text-xs text-muted file:mr-2 file:rounded-md file:border file:border-muted file:bg-elevated file:px-2.5 file:py-1 file:text-xs file:text-default"
              @change="handleImportSkillFile"
            >
          </div>
          <UFormField label="SKILL.md content">
            <UTextarea
              v-model="importSkillMD"
              :rows="12"
              class="w-full font-mono text-[11px]"
              placeholder="---
name: Go Reviewer
description: Reviews Go code for concurrency bugs and clean error handling.
---
# Go Reviewer
..."
              required
            />
          </UFormField>
          <div class="flex justify-end gap-2 pt-2">
            <UButton type="button" color="neutral" variant="ghost" label="Cancel" @click="importSkillOpen = false" />
            <UButton type="submit" color="primary" icon="i-lucide-sparkles" :loading="importingSkill" label="Import & Enable Skill" />
          </div>
        </form>
      </template>
    </UModal>
  </div>
</template>
