<script setup lang="ts">
import { DOC_GUIDES } from '~/data/docs'
import { parseContentSegments } from '~/utils/markdown'
import { activityRows, legacyActivityRows } from '~/utils/activity'
import type { SlashCommandItem } from '~/components/ChatComposer.vue'
import type { ChatPluginSuggestion } from '~/components/PluginSuggestionCard.vue'
import type { ChatPluginDraft, EphemeralSkillPayload } from '~/components/PluginDraftCard.vue'
import type { WidgetBlock } from '~/types/widgets'
import { MAX_CANVAS_WIDGETS, MAX_PINNED_SIDE_WIDGETS, legacyWidgetLayoutKey, parseWidgetLayout, widgetLayoutDirtyKey, widgetLayoutKey, type WidgetLayout, type WidgetLayoutEntry, type WidgetPlacement } from '~/utils/widgetLayout'
import type {
  ActivityEventItem,
  ActivityEventV1,
  AttachmentRef,
  ChatMessage,
  ChatSearchHit,
  CompactionCheckpoint,
  ConnectorFileEntry,
  ConversationDetail,
  ConversationSummary,
  DividedRoleSpec,
  DividedSubtaskResult,
  MCPServerRecord,
  OllamaModelInfo,
  PendingFollowUp,
  ProjectPresenceMember,
  RoutePreviewResponse,
  TurnReliabilityOverride,
  UserInstructions,
} from '~/types/api'

const api = useApi()
const toast = useToast()
const { prefs: reliabilityPrefs, fetchPreferences: fetchReliabilityPrefs } = useReliabilityPreferences()
const turnReliabilityOverride = ref<TurnReliabilityOverride>({})
const ephemeralSkills = ref<EphemeralSkillPayload[]>([])
const activeEphemeralSkillSlugs = computed(() => ephemeralSkills.value.map(s => s.slug.toLowerCase()))

function toggleEphemeralSkill(skill: EphemeralSkillPayload) {
  const key = skill.slug.toLowerCase()
  const idx = ephemeralSkills.value.findIndex(s => s.slug.toLowerCase() === key)
  if (idx >= 0) {
    ephemeralSkills.value.splice(idx, 1)
    toast.add({ title: `Stopped testing skill "${skill.name}"`, color: 'neutral' })
  } else {
    ephemeralSkills.value.push({ ...skill, slug: key })
    toast.add({
      title: `Testing skill "${skill.name}" in this chat`,
      description: 'Active for this browser session only until you save or remove it.',
      color: 'success',
    })
  }
}

function removeEphemeralSkill(slug: string) {
  const key = slug.toLowerCase()
  ephemeralSkills.value = ephemeralSkills.value.filter(s => s.slug.toLowerCase() !== key)
}
const {
  connectors,
  activeRoute,
  refresh: refreshConnectors,
  stale: connectorsStale,
  loading: connectorsLoading,
  hasValidSnapshot: connectorsLoaded,
  discoveryState: connectorDiscoveryState,
} = useConnectors()
const { workspaces, projects, activeProject, activeProjectId, isLocalOffline, selectProject, refreshAll: refreshWorkspaces } = useWorkspaceContext()
const { pin: pinOverviewWidget } = useWidgetDashboard()
const { items: widgetDashboards, list: listWidgetDashboards, pin: pinNamedWidget } = useNamedWidgetDashboards()
const widgetDestination = ref('overview')
watch(activeProjectId, id => { widgetDestination.value = 'overview'; void listWidgetDashboards(id).catch(() => {}) }, { immediate: true })
async function pinChatWidget(block: WidgetBlock) {
  if (!activeProjectId.value) { toast.add({ title: 'Choose a project first', color: 'warning' }); return }
  try {
    if (widgetDestination.value === 'overview') await pinOverviewWidget(block, activeProjectId.value)
    else await pinNamedWidget(block, activeProjectId.value, widgetDestination.value)
    toast.add({ title: 'Widget pinned to dashboard', color: 'success' })
  } catch (error) { toast.add({ title: 'Could not pin widget', description: extractApiError(error).message, color: 'error' }) }
}
const {
  artifact: activeArtifact,
  panelOpen: artifactPanelOpen,
  syncWithChat: canvasSyncWithChat,
  openArtifact,
  updateArtifactContent,
  setArtifactFile,
  togglePanel: toggleArtifactPanel,
  closePanel: closeArtifactPanel,
} = useChatArtifact()

const canvasMode = ref<'preview' | 'edit'>('preview')
const canvasFilePath = ref('')
const savingCanvas = ref(false)
const defaultFileSaveConnectorId = ref('')
const defaultFileSaveDir = ref('')

interface MessageSavedFileChip {
  path: string
  name: string
  connectorId: string
  isImage: boolean
  isCanvasable: boolean
}

interface MessageCanvasChip {
  kind: 'html' | 'slides'
  label: string
  title: string
  content: string
}

function extractMessageSavedFiles(msg: ChatMessage): MessageSavedFileChip[] {
  if (!msg.tool_calls?.length) return []
  const seen = new Set<string>()
  const out: MessageSavedFileChip[] = []
  const add = (rawPath: string, connectorId: string) => {
    const p = rawPath.trim().replace(/^[`'"]+|[`'",.)]+$/g, '')
    if (!p || seen.has(p)) return
    seen.add(p)
    const lower = p.toLowerCase()
    const isImage = /\.(png|jpe?g|webp|gif|svg|avif|bmp)$/.test(lower)
    const isCanvasable = /\.(md|markdown|html?|svg|go|py|js|ts|tsx|jsx|sh|yaml|yml|json|sql|css|vue)$/.test(lower)
    out.push({
      path: p,
      name: p.split('/').pop() || p,
      connectorId,
      isImage,
      isCanvasable,
    })
  }
  for (const tc of msg.tool_calls) {
    if (tc.status === 'failed' || !tc.summary) continue
    const connId = tc.connector_id || ''
    // Matches: "Wrote path/file.md (123 bytes)." or "Saved image to path/img.png (123 bytes..."
    const mSingle = tc.summary.match(/(?:Wrote|Saved image to)\s+([^\s(]+)/)
    if (mSingle?.[1]) add(mSingle[1], connId)
    // Matches: "Saved output files (...): path1, path2"
    const mMulti = tc.summary.match(/Saved output files[^:]*:\s*([^\n]+)/)
    if (mMulti?.[1]) {
      for (const part of mMulti[1].split(',')) {
        add(part, connId)
      }
    }
    const mSource = tc.summary.match(/Saved source file:\s*([^\s]+)/)
    if (mSource?.[1]) add(mSource[1], connId)
  }
  for (const run of msg.sandbox_runs || []) {
    if (run.source_file) add(run.source_file, run.connector_id)
    for (const path of run.saved_files) add(path, run.connector_id)
  }
  return out
}

function extractMessageCanvasArtifacts(content: string): MessageCanvasChip[] {
  if (!content) return []
  const out: MessageCanvasChip[] = []
  const fenceRe = /```([a-zA-Z0-9_-]*)\n([\s\S]*?)```/g
  let match: RegExpExecArray | null
  let htmlIdx = 0
  let svgIdx = 0
  let slideIdx = 0
  while ((match = fenceRe.exec(content)) !== null) {
    const lang = (match[1] || '').toLowerCase()
    const body = (match[2] || '').trim()
    if (!body) continue
    if (lang === 'html' || lang === 'htm') {
      htmlIdx++
      out.push({
        kind: 'html',
        label: htmlIdx > 1 ? `Live Canvas · HTML #${htmlIdx}` : 'Live Canvas · HTML',
        title: htmlIdx > 1 ? `HTML Preview #${htmlIdx}` : 'HTML Preview',
        content: body,
      })
    } else if (lang === 'svg' || (lang === 'xml' && /^\s*(?:<\?[\s\S]*?\?>\s*|<!--[\s\S]*?-->\s*|<!DOCTYPE[\s\S]*?>\s*)*<svg[\s>]/i.test(body))) {
      svgIdx++
      out.push({
        kind: 'html',
        label: svgIdx > 1 ? `Live Canvas · SVG #${svgIdx}` : 'Live Canvas · SVG',
        title: svgIdx > 1 ? `SVG Graphic #${svgIdx}` : 'SVG Graphic',
        content: `<!DOCTYPE html><html><body style="margin:0;display:flex;align-items:center;justify-content:center;min-height:100vh;background:#fff">${body}</body></html>`,
      })
    } else if ((lang === 'markdown' || lang === 'md' || lang === 'marp') && /\b(?:marp|presentation):\s*true/i.test(body)) {
      slideIdx++
      out.push({
        kind: 'slides',
        label: slideIdx > 1 ? `Live Canvas · Slides #${slideIdx}` : 'Live Canvas · Slides',
        title: slideIdx > 1 ? `Slide Deck #${slideIdx}` : 'Slide Deck',
        content: body,
      })
    }
  }
  return out
}

function openSavedFileChip(chip: MessageSavedFileChip) {
  const connId = chip.connectorId || defaultFileSaveConnectorId.value || onlineConnectors.value.find(c => c.capabilities?.files?.enabled)?.id || ''
  if (!connId) {
    toast.add({ title: 'No file connector online', color: 'warning' })
    return
  }
  if (chip.isCanvasable) {
    void openFileInCanvas({
      id: chip.path,
      name: chip.name,
      path: chip.path,
      is_dir: false,
      size_bytes: 0,
      connector_id: connId,
    })
    return
  }
  const url = api.resolveUrl(`/v1/connectors/${encodeURIComponent(connId)}/files/download?path=${encodeURIComponent(chip.path)}`)
  window.open(url, '_blank', 'noopener,noreferrer')
}

async function loadUserFilePrefs() {
  try {
    const prefs = await api.request<{ default_connector_id?: string; default_save_dir?: string }>('/v1/files/preferences')
    defaultFileSaveConnectorId.value = prefs.default_connector_id || ''
    defaultFileSaveDir.value = prefs.default_save_dir || ''
  } catch {
    // Ignore
  }
}
const isWideScreen = ref(true)

let wideScreenMql: MediaQueryList | null = null
function onWideScreenChange(ev: MediaQueryListEvent) {
  isWideScreen.value = ev.matches
}

function deriveCanvasFilePath(art: { kind: string; language?: string; title: string; filePath?: string }): string {
  if (art.filePath) return art.filePath
  if (art.kind === 'code' && /\.[a-z0-9]{1,8}$/i.test(art.title || '')) {
    return art.title
  }
  const slug = (art.title || 'document')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48) || 'document'
  if (art.kind === 'code') {
    const lang = (art.language || '').toLowerCase()
    const extMap: Record<string, string> = {
      go: '.go', python: '.py', py: '.py', javascript: '.js', js: '.js', typescript: '.ts', ts: '.ts',
      bash: '.sh', sh: '.sh', sql: '.sql', yaml: '.yaml', yml: '.yaml', json: '.json', css: '.css', rust: '.rs', vue: '.vue',
    }
    return `${slug}${extMap[lang] || '.txt'}`
  }
  const ext = art.kind === 'html' ? '.html' : '.md'
  return `${slug}${ext}`
}

const canRunCanvasInSandbox = computed(() => {
  const art = activeArtifact.value
  if (!art || art.kind !== 'code' || sandboxExecConnectors.value.length === 0) return false
  const lang = (art.language || '').toLowerCase()
  return lang === 'go' || lang === 'golang' || lang === 'python' || lang === 'py'
})

interface CanvasSandboxRun {
  artifactId: string
  connectorId: string
  runtime: 'go' | 'python_uv'
  command: string[]
  code: string
  state: 'running' | 'finished' | 'failed' | 'cancelled'
  jobId: string
  sourceFile: string
  stdout: string
  stderr: string
  exitCode?: number
  error?: string
}

const canvasRunDraft = ref<{ artifactId: string; connectorId: string; runtime: 'go' | 'python_uv'; code: string } | null>(null)
const canvasRun = ref<CanvasSandboxRun | null>(null)
const canvasRunAbort = ref<AbortController | null>(null)
const canvasRunCommand = computed(() => canvasRunDraft.value?.runtime === 'go'
  ? ['go', 'run', 'main.go']
  : ['python', 'script.py'])
const canvasTerminalVisible = computed(() => !!activeArtifact.value && (canvasRunDraft.value?.artifactId === activeArtifact.value.id || canvasRun.value?.artifactId === activeArtifact.value.id))
const canvasTerminalDraft = computed(() => canvasRunDraft.value && canvasRunDraft.value.artifactId === activeArtifact.value?.id
  ? { runtime: canvasRunDraft.value.runtime, command: canvasRunCommand.value, connectorName: sandboxExecConnectors.value.find(c => c.id === canvasRunDraft.value?.connectorId)?.device_name || canvasRunDraft.value.connectorId }
  : null)

function runCanvasInSandbox() {
  const art = activeArtifact.value
  if (!art || !canRunCanvasInSandbox.value || canvasRunAbort.value) return
  const lang = (art.language || '').toLowerCase()
  const isGo = lang === 'go' || lang === 'golang'
  const target = sandboxExecConnectors.value.find(c => c.id === art.connectorId)
    || sandboxExecConnectors.value.find(c => c.id === defaultFileSaveConnectorId.value)
    || sandboxExecConnectors.value[0]
  if (!target || !art.content.trim()) {
    toast.add({ title: 'Add code and connect an execution-enabled file connector first', color: 'warning' })
    return
  }
  canvasRunDraft.value = { artifactId: art.id, connectorId: target.id, runtime: isGo ? 'go' : 'python_uv', code: art.content }
  artifactPanelOpen.value = true
  canvasMode.value = 'edit'
}

async function confirmCanvasRun() {
  const draft = canvasRunDraft.value
  if (!draft || canvasRunAbort.value) return
  const command = [...canvasRunCommand.value]
  canvasRunDraft.value = null
  const controller = new AbortController()
  canvasRunAbort.value = controller
  const run = reactive<CanvasSandboxRun>({ artifactId: draft.artifactId, connectorId: draft.connectorId, runtime: draft.runtime, command, code: draft.code, state: 'running', jobId: '', sourceFile: '', stdout: '', stderr: '' })
  canvasRun.value = run
  try {
    await api.streamSSE(`/v1/connectors/${encodeURIComponent(draft.connectorId)}/files/execute/events`, {
      runtime: draft.runtime,
      code: draft.code,
      command,
      output_dir: defaultFileSaveDir.value || undefined,
      confirm: true,
    }, (ev) => {
      if (ev.event !== 'sandbox_run') return
      const event = JSON.parse(ev.data) as { type: string; job_id?: string; data?: string; source_file?: string; result?: { exit_code: number; source_file?: string; stdout?: string; stderr?: string } }
      if (event.job_id) run.jobId = event.job_id
      if (event.source_file) run.sourceFile = event.source_file
      if (event.type === 'stdout') run.stdout += event.data || ''
      if (event.type === 'stderr') run.stderr += event.data || ''
      if (event.type === 'result') {
        run.state = 'finished'
        run.exitCode = event.result?.exit_code ?? 0
        if (event.result?.source_file) run.sourceFile = event.result.source_file
        if (!run.stdout && event.result?.stdout) run.stdout = event.result.stdout
        if (!run.stderr && event.result?.stderr) run.stderr = event.result.stderr
      }
      if (event.type === 'error') { run.state = 'failed'; run.error = event.data || 'Execution failed' }
    }, controller.signal)
    if (run.state === 'running') { run.state = 'failed'; run.error = 'Execution stream ended without a result' }
  } catch (error) {
    if (controller.signal.aborted) run.state = 'cancelled'
    else { run.state = 'failed'; run.error = error instanceof Error ? error.message : String(error) }
  } finally {
    if (canvasRunAbort.value === controller) canvasRunAbort.value = null
  }
}

watch(() => activeArtifact.value?.content, () => {
  if (canvasRunDraft.value?.artifactId === activeArtifact.value?.id) canvasRunDraft.value = null
})

function openCanvasRunSource() {
  const run = canvasRun.value
  if (!run?.sourceFile) return
  openSavedFileChip({ path: run.sourceFile, name: run.sourceFile.split('/').pop() || run.sourceFile, connectorId: run.connectorId, isImage: false, isCanvasable: true })
}

function stopCanvasRun() {
  canvasRunAbort.value?.abort()
}

watch(
  () => activeArtifact.value?.id,
  () => {
    canvasMode.value = activeArtifact.value?.kind === 'code' ? 'edit' : 'preview'
    if (activeArtifact.value && activeArtifact.value.kind !== 'url') {
      canvasFilePath.value = deriveCanvasFilePath(activeArtifact.value)
    } else {
      canvasFilePath.value = ''
    }
  },
  { immediate: true },
)

async function saveCanvasToFiles() {
  const art = activeArtifact.value
  if (!art || art.kind === 'url' || savingCanvas.value) return
  const targetConn = onlineConnectors.value.find(c => c.id === art.connectorId && c.capabilities?.files?.enabled)
    ?? onlineConnectors.value.find(c => c.id === defaultFileSaveConnectorId.value && c.capabilities?.files?.enabled)
    ?? onlineConnectors.value.find(c => c.capabilities?.files?.enabled)
  if (!targetConn) {
    toast.add({
      title: 'No Sandboxed Files connector online',
      description: 'Connect a local folder with lma files connect first.',
      color: 'warning',
    })
    return
  }
  let relPath = (canvasFilePath.value || deriveCanvasFilePath(art)).trim().replace(/^\/+/, '')
  if (!relPath) return
  if (defaultFileSaveDir.value && !relPath.includes('/') && (!defaultFileSaveConnectorId.value || targetConn.id === defaultFileSaveConnectorId.value)) {
    relPath = `${defaultFileSaveDir.value}/${relPath}`
  }
  savingCanvas.value = true
  try {
    let bodyText = art.content
    if (art.kind === 'slides' && !/^---\n[\s\S]{0,200}marp:\s*true/i.test(bodyText)) {
      bodyText = `---\nmarp: true\npaginate: true\n---\n\n${bodyText.trim()}\n`
    }
    const contentType = art.kind === 'html' ? 'text/html' : 'text/markdown'
    const url = api.resolveUrl(
      `/v1/connectors/${encodeURIComponent(targetConn.id)}/files/upload?path=${encodeURIComponent(relPath)}`,
    )
    const resp = await fetch(url, {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': contentType },
      body: bodyText,
    })
    if (!resp.ok) {
      throw new Error((await resp.text()) || `Save failed (${resp.status})`)
    }
    canvasFilePath.value = relPath
    setArtifactFile(relPath, targetConn.id, true)
    toast.add({
      title: `Saved ${relPath}`,
      description: `Uploaded to ${targetConn.device_name || targetConn.id.slice(0, 8)} sandboxed files.`,
      color: 'success',
    })
  } catch (e) {
    toast.add({
      title: 'Could not save document',
      description: e instanceof Error ? e.message : String(e),
      color: 'error',
    })
  } finally {
    savingCanvas.value = false
  }
}

async function savePluginDraftToDefaultFiles(draft: ChatPluginDraft) {
  if (!draft.yaml_manifest || !activeProjectId.value) return
  const target = onlineConnectors.value.find(c => c.id === defaultFileSaveConnectorId.value && c.capabilities?.files?.enabled)
    ?? onlineConnectors.value.find(c => c.capabilities?.files?.enabled)
  if (!target) {
    toast.add({ title: 'Draft kept in chat and Canvas', description: 'Connect Sandboxed Files to save a copy in your default Files folder.', color: 'warning' })
    return
  }
  const slug = (draft.slug || 'plugin').replace(/[^a-zA-Z0-9_-]/g, '-').slice(0, 80)
  const fingerprint = (draft.verification?.manifest_sha256 || '').slice(0, 12)
  const path = [defaultFileSaveDir.value, 'drafts', `${slug}${fingerprint ? `-${fingerprint}` : ''}.yaml`].filter(Boolean).join('/')
  try {
    const response = await fetch(api.resolveUrl(`/v1/connectors/${encodeURIComponent(target.id)}/files/upload?path=${encodeURIComponent(path)}`), {
      method: 'POST', credentials: 'include', headers: { 'Content-Type': 'text/yaml' }, body: draft.yaml_manifest,
    })
    if (!response.ok) throw new Error((await response.text()) || `Save failed (${response.status})`)
    if (activeArtifact.value?.id === `plugin-draft:${draft.slug}`) setArtifactFile(path, target.id, true)
    toast.add({ title: 'Draft saved to Files', description: path, color: 'success' })
  } catch (cause) {
    toast.add({ title: 'Draft kept in chat and Canvas', description: `Files save failed: ${cause instanceof Error ? cause.message : String(cause)}`, color: 'warning' })
  }
}

function isCanvasEditableEntry(entry: ConnectorFileEntry): boolean {
  const lower = (entry.name || '').toLowerCase()
  return /\.(md|markdown|html|htm|txt|go|py|js|ts|tsx|jsx|sh|yaml|yml|json|sql|css|vue)$/.test(lower)
}

async function openFileInCanvas(entry: ConnectorFileEntry) {
  const cid = entry.connector_id || attachConnectorId.value || onlineConnectors.value.find(c => c.capabilities?.files?.enabled)?.id
  if (!cid) return
  try {
    const url = api.resolveUrl(
      `/v1/connectors/${encodeURIComponent(cid)}/files/download?path=${encodeURIComponent(entry.path)}`,
    )
    const resp = await fetch(url, { credentials: 'include' })
    if (!resp.ok) {
      throw new Error((await resp.text()) || `Load failed (${resp.status})`)
    }
    const text = await resp.text()
    const lower = entry.name.toLowerCase()
    let kind: 'slides' | 'markdown' | 'html' | 'code' = 'markdown'
    let language: string | undefined
    if (lower.endsWith('.html') || lower.endsWith('.htm')) {
      kind = 'html'
    } else if ((lower.endsWith('.md') || lower.endsWith('.markdown')) && (/\b(?:marp|presentation):\s*true/i.test(text) || /\n---\n/.test(text))) {
      kind = 'slides'
    } else if (/\.(go|py|js|ts|tsx|jsx|sh|yaml|yml|json|sql|css|vue)$/.test(lower)) {
      kind = 'code'
      const ext = lower.slice(lower.lastIndexOf('.') + 1)
      language = ext === 'py' ? 'python' : ext === 'yml' ? 'yaml' : ext
    }
    openArtifact({
      id: `file-${cid}-${entry.path}`,
      kind,
      language,
      title: entry.name,
      content: text,
      filePath: entry.path,
      connectorId: cid,
      dirty: false,
    })
    attachModalOpen.value = false
  } catch (e) {
    toast.add({
      title: 'Could not open file in Live Canvas',
      description: e instanceof Error ? e.message : String(e),
      color: 'error',
    })
  }
}

function syncCanvasFromAssistantReply(replyText: string, target: { id: string; content: string; projectId: string } | null) {
  const art = activeArtifact.value
  if (!target || !art || art.id !== target.id || activeProjectId.value !== target.projectId || !canvasSyncWithChat.value || art.kind === 'url') return
  let lastMatch: string | null = null
  if (art.kind === 'code') {
    const aliases: Record<string, string> = { py: 'python', golang: 'go', javascript: 'js', typescript: 'ts', shell: 'sh', bash: 'sh', yml: 'yaml' }
    const normalizeLang = (lang: string) => aliases[lang.toLowerCase()] || lang.toLowerCase()
    const wantLang = normalizeLang(art.language || '')
    const re = /```([a-zA-Z0-9_-]*)\n([\s\S]*?)```/g
    let m: RegExpExecArray | null
    while ((m = re.exec(replyText || '')) !== null) {
      const l = (m[1] || '').toLowerCase()
      const norm = normalizeLang(l)
      if (!wantLang || norm === wantLang) {
        lastMatch = (m[2] || '').trimEnd()
      }
    }
  } else {
    const targetKind = art.kind === 'markdown' ? 'doc' : art.kind
    const segs = parseContentSegments(replyText || '').filter(s => s.kind === targetKind)
    lastMatch = segs.length > 0 ? segs[segs.length - 1]!.content : null
  }
  if (lastMatch && lastMatch !== art.content) {
    if (art.content !== target.content) {
      toast.add({ title: 'Canvas changed while Chat was working', description: 'The reply was not applied over your newer edits.', color: 'warning' })
      return
    }
    updateArtifactContent(lastMatch, true)
    toast.add({
      title: 'Live Canvas updated',
      description: `Applied changes to ${art.filePath || art.title}.`,
      color: 'primary',
    })
  }
}
const { preferredConnectorId, defaultModels, refreshPreferences } = useModelPreferences()
const { effectiveTimezone } = useUserTimezone()

// Sidebar & mobile drawer
const mobileHistoryOpen = ref(false)
const mobileControlsOpen = ref(false)
const chatOptionsOpen = ref(false)
const conversations = ref<ConversationSummary[]>([])
const activeConversationId = ref<string>('')
const messages = ref<ChatMessage[]>([])
const canvasWidgetId = ref('')
const canvasWidgetConversation = ref('')
const canvasWidget = ref<WidgetBlock | null>(null)
type PlacedWidget = { block: WidgetBlock | null; instanceId: string; conversationId: string; size: 'compact' | 'normal' | 'wide'; height: 0 | 1 | 2 }
const canvasWidgets = ref<PlacedWidget[]>([])
const sideWidgets = ref<PlacedWidget[]>([])
type RemoteWidgetLayout = { project_id: string; canvas_widgets: WidgetLayoutEntry[]; side_panels: WidgetLayoutEntry[]; revision?: string }
const workspaceLayoutRevision = ref('')
const workspaceLayoutAvailable = ref(false)
const workspaceLayoutError = ref('')
let workspaceLayoutGeneration = 0
let workspaceLayoutMutationGeneration = 0
let workspaceSaveQueue = Promise.resolve()
const mobileWidgetView = ref<'canvas' | 'side_panel'>('canvas')
let widgetFocusReturn: HTMLElement | null = null
const canvasArtifactProjectId = ref('')
watch(() => activeArtifact.value?.id, id => { if (id) canvasArtifactProjectId.value = activeProjectId.value }, { immediate: true })
const canvasWidgetDocument = computed(() => canvasArtifactProjectId.value === activeProjectId.value && activeArtifact.value && activeArtifact.value.kind !== 'url'
  ? { content: activeArtifact.value.content, language: activeArtifact.value.language || activeArtifact.value.kind, title: activeArtifact.value.title }
  : null)

async function authorizedWidgetBlock(id: string): Promise<WidgetBlock | null> {
  try {
    const result = await api.request<{ instance_id: string; connector_id: string; plugin_id: string; widget_id: string; revision: number; parameters?: Record<string, unknown>; mode: 'live' | 'snapshot'; name: string; placement?: WidgetBlock['placement']; preferred_size?: WidgetBlock['preferred_size']; snapshot?: WidgetBlock['snapshot'] }>(`/v1/widget-instances/${encodeURIComponent(id)}`)
    if (result.instance_id !== id) return null
    return { instance_id: id, connector_id: result.connector_id, plugin_id: result.plugin_id, widget_id: result.widget_id, revision: result.revision, parameters: result.parameters, mode: result.mode, label: result.name, placement: result.placement, preferred_size: result.preferred_size, snapshot: result.snapshot }
  } catch { return null }
}

async function restoreWidgetLayout(projectId: string) {
  const startedGeneration = ++workspaceLayoutGeneration
  const startedMutation = workspaceLayoutMutationGeneration
  canvasWidget.value = null
  canvasWidgets.value = []
  sideWidgets.value = []
  const local = import.meta.client && projectId ? parseWidgetLayout(localStorage.getItem(widgetLayoutKey(projectId)) || localStorage.getItem(legacyWidgetLayoutKey(projectId))) : {}
  const locallyUnsynced = import.meta.client && projectId && localStorage.getItem(widgetLayoutDirtyKey(projectId)) === '1'
  let layout: WidgetLayout = local
  workspaceLayoutRevision.value = ''
  workspaceLayoutAvailable.value = false
  workspaceLayoutError.value = ''
  if (projectId) {
    try {
      const remote = await api.request<RemoteWidgetLayout>('/v1/widgets/workspace-layout', { query: { project_id: projectId } })
      if (activeProjectId.value !== projectId || workspaceLayoutGeneration !== startedGeneration) return
      workspaceLayoutAvailable.value = true
      workspaceLayoutRevision.value = remote.revision || ''
      if (workspaceLayoutMutationGeneration !== startedMutation) { saveWidgetLayout(); return }
      if (remote.revision && locallyUnsynced) {
        workspaceLayoutAvailable.value = false
        workspaceLayoutError.value = 'This device has unsynced widget placement. Choose Sync this layout to use it on all devices.'
      } else if (remote.revision || (!local.canvas_widgets?.length && !local.side_panels?.length)) layout = remote
    } catch {
      if (activeProjectId.value !== projectId || workspaceLayoutGeneration !== startedGeneration) return
      workspaceLayoutError.value = 'Widget placement is saved on this device only until the workspace layout API is available.'
    }
  }
  const savedCanvas = layout.canvas_widgets || []
  canvasWidgetId.value = savedCanvas.at(-1)?.instance_id || ''
  canvasWidgetConversation.value = savedCanvas.at(-1)?.conversation_id || ''
  const savedSide = layout.side_panels || []
  const [canvas, side] = await Promise.all([
    Promise.all(savedCanvas.map(async item => ({ instanceId: item.instance_id, conversationId: item.conversation_id || '', block: await authorizedWidgetBlock(item.instance_id), size: item.size || 'normal' as const, height: item.height || 0 as const }))),
    Promise.all(savedSide.map(async item => ({ instanceId: item.instance_id, conversationId: item.conversation_id || '', block: await authorizedWidgetBlock(item.instance_id), size: item.size || 'normal' as const, height: item.height || 0 as const }))),
  ])
  if (activeProjectId.value !== projectId || workspaceLayoutGeneration !== startedGeneration || workspaceLayoutMutationGeneration !== startedMutation) return
  canvasWidgets.value = canvas
  canvasWidget.value = canvas.at(-1)?.block || null
  sideWidgets.value = side
  mobileWidgetView.value = canvasWidgetId.value ? 'canvas' : 'side_panel'
  if (import.meta.client && layout !== local) {
    localStorage.setItem(widgetLayoutKey(projectId), JSON.stringify({ canvas_widgets: layout.canvas_widgets || [], side_panels: layout.side_panels || [] }))
    localStorage.removeItem(widgetLayoutDirtyKey(projectId))
  }
  if (workspaceLayoutAvailable.value && !workspaceLayoutRevision.value && (canvas.length || side.length)) saveWidgetLayout()
  else if (import.meta.client && !localStorage.getItem(widgetLayoutKey(projectId)) && localStorage.getItem(legacyWidgetLayoutKey(projectId))) saveWidgetLayout()
}

function currentWorkspaceLayout(projectId: string): RemoteWidgetLayout {
  return { project_id: projectId, canvas_widgets: canvasWidgets.value.map(item => ({ instance_id: item.instanceId, conversation_id: item.conversationId, size: item.size, height: item.height })), side_panels: sideWidgets.value.map(item => ({ instance_id: item.instanceId, conversation_id: item.conversationId, size: item.size, height: item.height })) }
}
function saveWidgetLayout() {
  if (!import.meta.client || !activeProjectId.value) return
  workspaceLayoutMutationGeneration++
  const projectId = activeProjectId.value
  const layout = currentWorkspaceLayout(projectId)
  localStorage.setItem(widgetLayoutKey(projectId), JSON.stringify(layout))
  localStorage.setItem(widgetLayoutDirtyKey(projectId), '1')
  if (!workspaceLayoutAvailable.value) return
  workspaceSaveQueue = workspaceSaveQueue.then(async () => {
    if (activeProjectId.value !== projectId || !workspaceLayoutAvailable.value) return
    try {
      const saved = await api.request<RemoteWidgetLayout>('/v1/widgets/workspace-layout', { method: 'PUT', body: { ...layout, revision: workspaceLayoutRevision.value } })
      if (activeProjectId.value === projectId) {
        workspaceLayoutRevision.value = saved.revision || ''
        workspaceLayoutError.value = ''
        if (JSON.stringify(currentWorkspaceLayout(projectId)) === JSON.stringify(layout)) localStorage.removeItem(widgetLayoutDirtyKey(projectId))
      }
    } catch (reason) {
      if (activeProjectId.value !== projectId) return
      workspaceLayoutAvailable.value = false
      workspaceLayoutError.value = extractApiError(reason).message || 'Widget placement could not sync. It remains saved on this device.'
    }
  })
}
async function retryWorkspaceLayoutSync() {
  if (!activeProjectId.value) return
  try {
    const remote = await api.request<RemoteWidgetLayout>('/v1/widgets/workspace-layout', { query: { project_id: activeProjectId.value } })
    workspaceLayoutRevision.value = remote.revision || ''
    workspaceLayoutAvailable.value = true
    workspaceLayoutError.value = ''
    saveWidgetLayout()
  } catch (reason) { workspaceLayoutError.value = extractApiError(reason).message }
}

function clearPlacedWidget(placement: 'canvas' | 'side_panel') {
  if (placement === 'canvas') { canvasWidgets.value = []; canvasWidgetId.value = ''; canvasWidget.value = null; canvasWidgetConversation.value = '' }
  else { sideWidgets.value = []; mobileWidgetView.value = 'canvas' }
  saveWidgetLayout()
  void nextTick(() => { if (widgetFocusReturn?.isConnected) widgetFocusReturn.focus() })
}
function removeCanvasWidget(instanceId: string) {
  canvasWidgets.value = canvasWidgets.value.filter(item => item.instanceId !== instanceId)
  const current = canvasWidgets.value.at(-1)
  canvasWidgetId.value = current?.instanceId || ''
  canvasWidgetConversation.value = current?.conversationId || ''
  canvasWidget.value = current?.block || null
  saveWidgetLayout()
}

function reorderPlaced(placement: 'canvas' | 'side_panel', ids: string[]) {
  const target = placement === 'canvas' ? canvasWidgets : sideWidgets
  const byId = new Map(target.value.map(item => [item.instanceId, item]))
  if (ids.length !== byId.size || ids.some(id => !byId.has(id))) return
  target.value = ids.map(id => byId.get(id)!)
  saveWidgetLayout()
}
function resizePlaced(placement: 'canvas' | 'side_panel', id: string, size: 'compact' | 'normal' | 'wide', height: 0 | 1 | 2) {
  const target = placement === 'canvas' ? canvasWidgets : sideWidgets
  target.value = target.value.map(item => item.instanceId === id ? { ...item, size, height } : item)
  saveWidgetLayout()
}
const canvasTiles = computed(() => canvasWidgets.value.map(item => ({ id: item.instanceId, label: item.block?.label || 'Widget unavailable', size: item.size, height: item.height })))
const sideTiles = computed(() => sideWidgets.value.map(item => ({ id: item.instanceId, label: item.block?.label || 'Widget unavailable', size: item.size, height: item.height })))

function unpinSideWidget(instanceId: string) {
  sideWidgets.value = sideWidgets.value.filter(item => item.instanceId !== instanceId)
  if (!sideWidgets.value.length) mobileWidgetView.value = 'canvas'
  saveWidgetLayout()
}

async function placeWidget(block: WidgetBlock, placement: WidgetPlacement, sourceConversationId = '') {
  if (!activeProjectId.value) { toast.add({ title: 'Choose a project first', color: 'warning' }); return }
  if (placement === 'dashboard') { await pinChatWidget(block); return }
  if (placement === 'chat') {
    const conversationId = canvasWidgets.value.find(item => item.instanceId === block.instance_id)?.conversationId || sideWidgets.value.find(item => item.instanceId === block.instance_id)?.conversationId || ''
    if (canvasWidgets.value.some(item => item.instanceId === block.instance_id)) removeCanvasWidget(block.instance_id)
    unpinSideWidget(block.instance_id)
    saveWidgetLayout()
    if (conversationId && conversationId !== activeConversationId.value) await openConversation(conversationId)
    await nextTick()
    document.getElementById(`widget-chat-${block.instance_id}`)?.focus()
    return
  }
  const authorized = await authorizedWidgetBlock(block.instance_id)
  if (!authorized) { toast.add({ title: 'Widget unavailable', description: 'The saved instance or connector cannot be reached.', color: 'error' }); return }
  if (document.activeElement instanceof HTMLElement) widgetFocusReturn = document.activeElement
  const originConversation = sourceConversationId || (canvasWidgets.value.find(item => item.instanceId === block.instance_id)?.conversationId || sideWidgets.value.find(item => item.instanceId === block.instance_id)?.conversationId || '')
  const previousPlacement = canvasWidgets.value.find(item => item.instanceId === block.instance_id) || sideWidgets.value.find(item => item.instanceId === block.instance_id)
  if (placement === 'canvas') {
    if (!canvasWidgets.value.some(item => item.instanceId === block.instance_id)) {
      if (canvasWidgets.value.length >= MAX_CANVAS_WIDGETS) { toast.add({ title: `Up to ${MAX_CANVAS_WIDGETS} widgets can be placed in Canvas`, color: 'warning' }); return }
      canvasWidgets.value.push({ instanceId: block.instance_id, conversationId: originConversation, block: authorized, size: previousPlacement?.size || 'normal', height: previousPlacement?.height || 0 })
    }
    mobileWidgetView.value = 'canvas'
    canvasWidgetId.value = block.instance_id
    canvasWidgetConversation.value = originConversation
    canvasWidget.value = authorized
    unpinSideWidget(block.instance_id)
    if (artifactPanelOpen.value) closeArtifactPanel()
  } else {
    mobileWidgetView.value = 'side_panel'
    if (!sideWidgets.value.some(item => item.instanceId === block.instance_id)) {
      if (sideWidgets.value.length >= MAX_PINNED_SIDE_WIDGETS) { toast.add({ title: `Up to ${MAX_PINNED_SIDE_WIDGETS} widgets can be pinned right`, color: 'warning' }); return }
      sideWidgets.value.push({ instanceId: block.instance_id, conversationId: originConversation, block: authorized, size: previousPlacement?.size || 'normal', height: previousPlacement?.height || 0 })
    }
    if (canvasWidgets.value.some(item => item.instanceId === block.instance_id)) removeCanvasWidget(block.instance_id)
  }
  saveWidgetLayout()
}
watch(activeProjectId, id => { void restoreWidgetLayout(id) }, { immediate: true })
const checkpoints = ref<CompactionCheckpoint[]>([])
function compactionSourceLabel(id: string): string {
  const message = messages.value.find(item => item.id === id)
  if (!message) return id
  return `${message.role}: ${message.content.slice(0, 160)}${message.content.length > 160 ? '…' : ''}`
}

// Map each compaction checkpoint to the message right after which it occurred
// (using covered_until_message_id first, then falling back to created_at timestamp).
const checkpointTimeline = computed(() => {
  const byMsgId = new Map<string, CompactionCheckpoint[]>()
  const trailing: CompactionCheckpoint[] = []
  const msgIds = new Set(messages.value.map(m => m.id))

  for (const cp of checkpoints.value) {
    let anchorId = ''
    if (cp.covered_until_message_id && msgIds.has(cp.covered_until_message_id)) {
      anchorId = cp.covered_until_message_id
    } else if (cp.created_at && messages.value.length > 0) {
      const cpTime = Date.parse(cp.created_at)
      if (Number.isFinite(cpTime)) {
        for (const m of messages.value) {
          const mTime = m.created_at ? Date.parse(m.created_at) : NaN
          if (Number.isFinite(mTime) && mTime <= cpTime) {
            anchorId = m.id
          }
        }
      }
    }
    if (anchorId) {
      const arr = byMsgId.get(anchorId) ?? []
      arr.push(cp)
      byMsgId.set(anchorId, arr)
    } else {
      trailing.push(cp)
    }
  }
  return { byMsgId, trailing }
})
const loadingConversations = ref(false)

// Search with highlighted snippets
const searchQuery = ref('')
const searchHits = ref<ChatSearchHit[]>([])
const searching = ref(false)
const searchedQuery = ref('')
const conversationToDelete = ref<ConversationSummary | null>(null)
const deleteConfirmationOpen = ref(false)
const deletingConversation = ref(false)

// Connector, model & MCP tool selection
const selectedConnectorId = ref('auto')
const availableModels = ref<OllamaModelInfo[]>([])
const selectedModel = ref('')
const unloadingChatModel = ref(false)
const userPickedModel = ref(false)
const codingWorkspaceOpen = ref(false)
const codingWorkspaceMinimized = ref(false)
const codingWorkspacePlacement = ref<'inline' | 'side'>('inline')
const codingSession = ref<{ connector_id: string; session_id: string; repo_label: string } | null>(null)
const codingRefreshKey = ref(0)
function closeCodingWorkspace() {
  codingWorkspaceOpen.value = false
  codingWorkspaceMinimized.value = false
  codingSession.value = null
}
function toggleCodingWorkspace() {
  if (codingWorkspaceOpen.value) {
    closeCodingWorkspace()
  } else {
    codingWorkspaceOpen.value = true
    codingWorkspaceMinimized.value = false
  }
}
function setCodingWorkspacePlacement(next: 'inline' | 'side') {
  codingWorkspacePlacement.value = next
  if (next === 'side') {
    codingWorkspaceMinimized.value = false
    if (artifactPanelOpen.value) {
      closeArtifactPanel()
    }
  }
}
const mcpServers = ref<MCPServerRecord[]>([])
const selectedToolKeys = ref<string[]>([])
const followDiscoveredMCPPolicies = ref(false)
const routePreview = ref<RoutePreviewResponse | null>(null)

// Built-in tool permission policies: 'allow' (Auto), 'ask' (Prompt before running), 'off' (Disabled)
type ToolPolicyMode = 'allow' | 'ask' | 'off'
const BUILTIN_POLICY_STORAGE_KEY = 'lma-builtin-tool-policies'
const defaultBuiltinPolicies: Record<string, ToolPolicyMode> = {
  'builtin::lma_builtin::docs_search': 'ask',
  'builtin::lma_builtin::current_time': 'allow',
  'builtin::lma_builtin::chat_search': 'allow',
  'builtin::lma_builtin::memory_search': 'allow',
  'builtin::lma_builtin::web_search': 'ask',
  'builtin::lma_builtin::web_fetch': 'ask',
  'builtin::lma_builtin::download_image': 'ask',
  'builtin::lma_builtin::list_models': 'allow',
  'builtin::lma_builtin::list_devices': 'allow',
  'builtin::lma_builtin::set_context_size': 'ask',
  'builtin::lma_builtin::switch_model': 'ask',
  'builtin::lma_builtin::pull_model': 'ask',
  'builtin::lma_builtin::search_ollama_models': 'ask',
}
const builtinToolPolicies = ref<Record<string, ToolPolicyMode>>({ ...defaultBuiltinPolicies })
const chatSessionApprovedTools = ref<Record<string, boolean>>({})
const lastToolAvailability = ref<{ reason: string; detail?: string; exposed_count: number } | null>(null)

interface PendingToolApproval {
  call_id: string
  server_id: string
  tool_name: string
  reason?: string
  allow_chat_available?: boolean
  arguments?: Record<string, unknown>
}
const pendingToolApproval = ref<PendingToolApproval | null>(null)
const approvalPrompts = reactive<Record<string, PendingToolApproval>>({})
const respondingApproval = ref(false)

function showApproval(conversationId: string, payload: Record<string, unknown>) {
  const prompt: PendingToolApproval = {
    call_id: String(payload.call_id || ''),
    server_id: String(payload.server_id || ''),
    tool_name: String(payload.tool_name || ''),
    reason: payload.reason ? String(payload.reason) : undefined,
    allow_chat_available: payload.allow_chat_available !== false,
    arguments: payload.arguments && typeof payload.arguments === 'object' && !Array.isArray(payload.arguments)
      ? payload.arguments as Record<string, unknown> : undefined,
  }
  if (!prompt.call_id || !conversationId) return
  approvalPrompts[conversationId] = prompt
  if (activeConversationId.value === conversationId) pendingToolApproval.value = prompt
  registerPendingApproval({
    call_id: prompt.call_id,
    conversation_id: conversationId,
    conversation_title: conversations.value.find(c => c.id === conversationId)?.title,
    server_id: prompt.server_id,
    tool_name: prompt.tool_name,
    created_at: new Date().toISOString(),
  }, activeConversationId.value === conversationId)
}

function clearApproval(callId: string, conversationId?: string) {
  if (!callId) return
  clearPendingApproval(callId)
  if (conversationId && approvalPrompts[conversationId]?.call_id === callId) delete approvalPrompts[conversationId]
  if (pendingToolApproval.value?.call_id === callId) pendingToolApproval.value = null
}

function setBuiltinToolPolicy(key: string, mode: ToolPolicyMode) {
  builtinToolPolicies.value = { ...builtinToolPolicies.value, [key]: mode }
  if (import.meta.client) {
    try {
      localStorage.setItem(BUILTIN_POLICY_STORAGE_KEY, JSON.stringify(builtinToolPolicies.value))
    } catch {
      // Ignore storage errors.
    }
  }
}

const expandedToolPreviewKey = ref<string | null>(null)
function toggleToolPreview(key: string) {
  expandedToolPreviewKey.value = expandedToolPreviewKey.value === key ? null : key
}

const activeToolCount = computed(() => {
  const builtinEnabled = builtinTools.filter(t => (builtinToolPolicies.value[t.key] ?? 'off') !== 'off').length
  const sandboxCount = sandboxExecConnectors.value.length > 0 ? 2 : 0
  return builtinEnabled + selectedToolKeys.value.length + sandboxCount
})

const {
  pendingApprovals,
  init: initNotifications,
  registerPendingApproval,
  clearPendingApproval,
  clearConversationApprovals,
  notifyReplyFinished,
} = useNotifications()

const pendingApprovalsByConversation = computed<Record<string, typeof pendingApprovals.value>>(() => {
  const map: Record<string, typeof pendingApprovals.value> = {}
  for (const item of pendingApprovals.value) {
    if (!item.conversation_id) continue
    if (!map[item.conversation_id]) {
      map[item.conversation_id] = []
    }
    map[item.conversation_id]!.push(item)
  }
  return map
})

async function reconcileStalePendingApprovals() {
  const convIds = Array.from(new Set(
    pendingApprovals.value
      .map(p => p.conversation_id)
      .filter((id): id is string => Boolean(id)),
  ))
  if (convIds.length === 0) return
  await Promise.allSettled(convIds.map(async (convId) => {
    if (activeRuns[convId]?.streaming) return
    try {
      const act = await api.request<{ running?: boolean }>(
        `/v1/chat/conversations/${encodeURIComponent(convId)}/active`,
      )
      if (!act.running) {
        clearConversationApprovals(convId)
        if (activeConversationId.value === convId) {
          pendingToolApproval.value = null
        }
      }
    } catch {
      // If the conversation no longer exists or is unreachable, clear stale badge.
      clearConversationApprovals(convId)
    }
  }))
}

async function respondToolApproval(decision: 'allow_once' | 'allow_chat' | 'deny') {
  const current = pendingToolApproval.value
  if (!current) return
  respondingApproval.value = true
  try {
    await api.request(`/v1/chat/tool-approvals/${encodeURIComponent(current.call_id)}`, {
      method: 'POST',
      body: { decision },
    })
    if (decision === 'allow_chat') {
      chatSessionApprovedTools.value[`${current.server_id}::${current.tool_name}`] = true
    }
    clearApproval(current.call_id, activeConversationId.value)
  } catch (e) {
    const msg = String(e)
    // If the approval already expired or was resolved elsewhere, clear the stale prompt/badge.
    if (/404|409|410|not found|already|expired/i.test(msg)) {
      clearApproval(current.call_id, activeConversationId.value)
    } else {
      toast.add({ title: 'Could not submit tool decision', description: msg, color: 'error' })
    }
  } finally {
    respondingApproval.value = false
  }
}

// Optional Divided Work mode state
const dividedModalOpen = ref(false)
const dividedMode = ref<'sequential' | 'parallel'>('sequential')
const dividedPrompt = ref('')
const dividedRoles = ref<DividedRoleSpec[]>([
  { name: 'Planner', prompt: 'Outline a clear step-by-step plan.', connector_id: 'auto', model: '' },
  { name: 'Reviewer', prompt: 'Critique the plan and improve edge cases.', connector_id: 'auto', model: '' },
])
const dividedSubtasks = ref<DividedSubtaskResult[]>([])
const dividedRunning = ref(false)

// Global & per-chat custom instructions
const globalInstructions = ref<UserInstructions | null>(null)
const chatInstructionOverride = ref('')
const chatInstructionsDisabled = ref(false)

// Streaming & activity state
const streaming = ref(false)
const activeTurnId = ref('')
const abortController = ref<AbortController | null>(null)
const activityEvents = ref<ActivityEventItem[]>([])
const unsavedSession = ref(false)
const savingUnsaved = ref(false)

// Shared project live presence & live-watch (opt-in, shared projects only)
const { user } = useAuth()
const isSharedProject = ref(false)
const presenceMembers = ref<ProjectPresenceMember[]>([])
const hideMyPresence = ref(false)
const presenceDropdownOpen = ref(false)
const lastUserActivityAt = ref(Date.now())
const IDLE_THRESHOLD_MS = 2 * 60 * 1000
let presenceTimer: ReturnType<typeof setInterval> | null = null
let followUpRefreshTimer: ReturnType<typeof setInterval> | null = null

function markUserActive() {
  lastUserActivityAt.value = Date.now()
}

function currentMyActivity(): 'prompting' | 'viewing' | 'idle' {
  if (streaming.value) return 'prompting'
  if (import.meta.client && document.visibilityState !== 'visible') return 'idle'
  if (Date.now() - lastUserActivityAt.value >= IDLE_THRESHOLD_MS) return 'idle'
  return 'viewing'
}

function isMemberInactive(m: ProjectPresenceMember): boolean {
  return m.activity === 'idle'
}

function presenceStatusLabel(m: ProjectPresenceMember): string {
  if (m.activity === 'prompting') return 'Prompting model…'
  if (m.activity === 'idle') return 'Inactive'
  return 'Active'
}

function presenceConversationTitle(conversationId?: string): string {
  if (!conversationId) return 'Lobby (no chat open)'
  const found = conversations.value.find(c => c.id === conversationId)
  return found?.title || 'Untitled chat'
}

const presenceByConversation = computed<Record<string, ProjectPresenceMember[]>>(() => {
  const map: Record<string, ProjectPresenceMember[]> = {}
  if (!isSharedProject.value) return map
  for (const m of presenceMembers.value) {
    if (!m.conversation_id) continue
    // Show teammates on sidebar items (and include self only if others are not cluttering? Show others only so sidebar dots mean "someone else is here").
    if (m.user_id === user.value?.id) continue
    const list = map[m.conversation_id] ?? []
    list.push(m)
    map[m.conversation_id] = list
  }
  return map
})

const sortedPresenceMembers = computed(() => {
  const rank = (a: string) => (a === 'prompting' ? 0 : a === 'viewing' ? 1 : 2)
  return [...presenceMembers.value].sort((a, b) => rank(a.activity) - rank(b.activity))
})

async function syncPresence() {
  if (!activeProjectId.value) return
  try {
    await api.request(`/v1/projects/${encodeURIComponent(activeProjectId.value)}/presence`, {
      method: 'PUT',
      body: {
        conversation_id: activeConversationId.value || '',
        activity: currentMyActivity(),
        hidden: hideMyPresence.value,
      },
    })
    const res = await api.request<{ shared: boolean; members?: ProjectPresenceMember[] }>(
      `/v1/projects/${encodeURIComponent(activeProjectId.value)}/presence`,
    )
    isSharedProject.value = Boolean(res.shared)
    presenceMembers.value = res.members ?? []
  } catch {
    isSharedProject.value = false
    presenceMembers.value = []
  }
}

async function watchSharedConversation(conversationId: string, skipOpen = false) {
  if (!conversationId) return
  if (!skipOpen) {
    await openConversation(conversationId)
    return
  }
  // Reattach to live SSE stream if a background or teammate turn is active on the server.
  const controller = new AbortController()
  const stopWatchingConversation = watch(activeConversationId, id => {
    if (id !== conversationId) controller.abort()
  })
  try {
    const resp = await fetch(
      api.resolveUrl(`/v1/chat/conversations/${encodeURIComponent(conversationId)}/active?stream=1`),
      { credentials: 'include', signal: controller.signal },
    )
    if (!resp.ok || !resp.body) return
    streaming.value = true
    const reader = resp.body.getReader()
    const decoder = new TextDecoder()
    let buf = ''
    let eventName = ''
    let eventData: string[] = []
    let liveMsg: ChatMessage | null = null
    let sawFinal = false
    const dispatch = () => {
      if (!eventData.length) { eventName = ''; return }
      try {
        const payload = JSON.parse(eventData.join('\n')) as Record<string, any>
        if (eventName === 'text_delta') {
          if (!liveMsg) {
            liveMsg = { id: `watch-${Date.now()}`, role: 'assistant', content: '' }
            messages.value.push(liveMsg)
          }
          liveMsg.content += String(payload.delta ?? '')
          scrollToBottom()
        } else if (eventName === 'activity_event') {
          if (!liveMsg) {
            liveMsg = { id: `watch-${Date.now()}`, role: 'assistant', content: '' }
            messages.value.push(liveMsg)
          }
          appendActivityEvent(liveMsg, payload)
        } else if (eventName === 'tool_approval_required') {
          showApproval(conversationId, payload)
        } else if (eventName === 'tool_started' || eventName === 'tool_finished' || eventName === 'tool_failed') {
          clearApproval(String(payload.call_id || ''), conversationId)
        } else if (eventName === 'final') {
          sawFinal = true
          if (approvalPrompts[conversationId]) clearApproval(approvalPrompts[conversationId].call_id, conversationId)
        }
      } catch {
        // Ignore malformed or non-JSON events; continue reading the stream.
      }
      eventName = ''
      eventData = []
    }
    while (true) {
      const { value, done } = await reader.read()
      if (done) break
      if (activeConversationId.value !== conversationId) break
      buf += decoder.decode(value, { stream: true })
      const lines = buf.split(/\r?\n/)
      buf = lines.pop() ?? ''
      for (const line of lines) {
        if (line === '') dispatch()
        else if (line.startsWith('event:')) eventName = line.slice(6).trim()
        else if (line.startsWith('data:')) eventData.push(line.slice(5).trimStart())
      }
    }
    void reader.cancel().catch(() => {})
    if (activeConversationId.value === conversationId) streaming.value = false
    if (activeConversationId.value === conversationId) {
      // Sync the server-owned queue after the turn finishes.
      await openConversation(conversationId)
      if (sawFinal) await loadPersistedQueue(conversationId)
    }
  } catch {
    if (activeConversationId.value === conversationId) streaming.value = false
  } finally {
    stopWatchingConversation()
  }
}

// Smart auto-scroll for the message list
const messagesContainerRef = ref<HTMLElement | null>(null)
const userScrolledUp = ref(false)
const hasMessagesBelow = ref(false)
let lastScrollTop = 0
let lastTouchY: number | null = null
let programmaticScroll = false

function updateMessagesBelow() {
  const el = messagesContainerRef.value
  hasMessagesBelow.value = Boolean(el && el.scrollHeight - el.scrollTop - el.clientHeight > 64)
}

function handleMessagesWheel(e: WheelEvent) {
  const el = messagesContainerRef.value
  if (e.deltaY < 0 && el && el.scrollTop > 2) {
    userScrolledUp.value = true
  }
}

function handleMessagesTouchStart(e: TouchEvent) {
  lastTouchY = e.touches[0]?.clientY ?? null
}

function handleMessagesTouchMove(e: TouchEvent) {
  const y = e.touches[0]?.clientY
  if (y == null) return
  if (lastTouchY != null && y > lastTouchY + 2 && (messagesContainerRef.value?.scrollTop ?? 0) > 2) {
    // Finger dragging downward scrolls the viewport upward toward earlier messages.
    userScrolledUp.value = true
  }
  lastTouchY = y
}

function handleMessagesScroll() {
  const el = messagesContainerRef.value
  if (!el) return
  const currentTop = el.scrollTop
  const distFromBottom = el.scrollHeight - currentTop - el.clientHeight
  hasMessagesBelow.value = distFromBottom > 64
  if (programmaticScroll) {
    lastScrollTop = currentTop
    return
  }
  if (currentTop < lastScrollTop - 2) {
    // Any intentional upward scroll immediately pauses auto-scroll.
    userScrolledUp.value = true
  } else if (distFromBottom <= 24) {
    // Re-engage auto-scroll only when the user returns to the bottom.
    userScrolledUp.value = false
  }
  lastScrollTop = currentTop
}

function scrollToBottom(force = false) {
  if (force) {
    userScrolledUp.value = false
  } else if (userScrolledUp.value) {
    nextTick(updateMessagesBelow)
    return
  }
  nextTick(() => {
    if (!force && userScrolledUp.value) return
    const el = messagesContainerRef.value
    if (!el) return
    programmaticScroll = true
    el.scrollTop = el.scrollHeight
    lastScrollTop = el.scrollTop
    updateMessagesBelow()
    if (import.meta.client) {
      requestAnimationFrame(() => {
        programmaticScroll = false
      })
    } else {
      programmaticScroll = false
    }
  })
}

// Per-conversation active streaming runs (lets users switch chats or start a new chat mid-stream)
interface ActiveConversationRun {
  convKey: string
  conversationId: string
  turnId: string
  abortController: AbortController
  messages: ChatMessage[]
  activityEvents: ActivityEventItem[]
  checkpoints: CompactionCheckpoint[]
  streaming: boolean
}
const draftKey = ref(`draft-${Date.now()}`)
const prefillPrompt = ref('')
const activeViewKey = computed(() => activeConversationId.value || draftKey.value)
const activeRuns = reactive<Record<string, ActiveConversationRun>>({})
const failedTurnPrompts = reactive<Record<string, { prompt: string; error: string }>>({})
const turnMemorySummary = reactive<Record<string, { recalledCount: number; savedCount: number; savedStatus: string }>>({})

// Live context window usage meter for auto-compaction visibility
interface ContextUsageInfo {
  used_tokens: number
  limit_tokens: number
  model_max_tokens?: number
  requested_context_tokens?: number
  recommended_max_tokens?: number
  percent: number
  auto_compact_at_percent?: number
  auto_compact_enabled?: boolean
  source?: string
  strategy?: string
  available_tokens?: number
  history_capacity_tokens?: number
  output_reservation_tokens?: number
  safety_tokens?: number
}
const serverContextUsage = ref<ContextUsageInfo | null>(null)
interface CompactionSettings {
  strategy?: string
  effective_window?: number
  high_watermark?: number
  low_watermark?: number
  output_reservation?: number
  safety_margin?: number
  summary?: { provider?: string, allow_inference?: boolean, max_tokens?: number }
  retrieval?: { mode?: string, max_passages?: number }
  adaptive?: { inference_budget?: number, allow_inference?: boolean }
  allow_additional_inference?: boolean
}
const contextInspectorOpen = ref(false)
const compactionScope = ref<'global' | 'model' | 'conversation'>('global')
const compactionDraft = ref<CompactionSettings>({})
const globalCompaction = ref<CompactionSettings>({})
const modelCompaction = ref<Record<string, CompactionSettings>>({})
const conversationCompaction = ref<CompactionSettings>({})
const savingCompaction = ref(false)
const recommendedCompaction = computed(() => {
  const tokens = effectiveCompaction.value.effective_window || effectiveContextUsage.value.limitTokens
  const size = Number.parseFloat(selectedModelInfo.value?.parameter_size || selectedModel.value.split(':').pop() || '')
  if (tokens <= 2048) return 'sliding_window'
  if (tokens <= 4096) return size > 0 && size <= 3 ? 'structured' : 'extractive'
  if (tokens <= 8192) return 'extractive'
  if (tokens <= 32768) return 'retrieval'
  return 'adaptive'
})
const effectiveCompaction = computed<CompactionSettings>(() => ({
  ...globalCompaction.value,
  ...(modelCompaction.value[selectedModel.value] || {}),
  ...conversationCompaction.value,
}))
const selectedCompactionStrategy = computed(() => {
  const configured = effectiveCompaction.value.strategy
  return !configured || configured === 'automatic' ? recommendedCompaction.value : configured
})
function loadCompactionDraft() {
  const source = compactionScope.value === 'global' ? globalCompaction.value
    : compactionScope.value === 'model' ? modelCompaction.value[selectedModel.value] || {}
      : conversationCompaction.value
  compactionDraft.value = JSON.parse(JSON.stringify(source))
}
function setCompactionVerification(event: Event) {
  const value = (event.target as HTMLSelectElement).value
  turnReliabilityOverride.value = {
    ...turnReliabilityOverride.value,
    mode: value === 'inherit' ? undefined : value as 'off' | 'fast' | 'balanced' | 'strict',
  }
}
function setSummaryProvider(event: Event) {
  const provider = (event.target as HTMLSelectElement).value
  compactionDraft.value.summary = { ...compactionDraft.value.summary, provider, allow_inference: provider !== 'none' }
  compactionDraft.value.allow_additional_inference = provider !== 'none'
}
watch([compactionScope, selectedModel, activeConversationId], loadCompactionDraft)
async function saveCompactionSettings() {
  const p = compactionDraft.value
  const high = p.high_watermark || .8
  const low = p.low_watermark || .55
  if (low >= high || high > 1 || low <= 0 || (p.safety_margin || .05) >= 1) {
    toast.add({ title: 'Target must be below trigger; percentages must be between 0 and 100', color: 'error' })
    return
  }
  savingCompaction.value = true
  try {
    if (compactionScope.value === 'conversation') {
      if (!activeConversationId.value) throw new Error('Open a saved conversation first')
      await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}`, {
        method: 'PATCH', body: { project_id: activeProjectId.value || undefined, compaction_policy: p },
      })
      conversationCompaction.value = { ...p }
    } else {
      if (compactionScope.value === 'global') globalCompaction.value = { ...p }
      else modelCompaction.value = { ...modelCompaction.value, [selectedModel.value]: { ...p } }
      localStorage.setItem('lma-compaction-settings', JSON.stringify({ global: globalCompaction.value, models: modelCompaction.value }))
    }
    toast.add({ title: 'Compaction settings saved', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Could not save compaction settings', description: extractApiError(e).message, color: 'error' })
  } finally { savingCompaction.value = false }
}
const contextMode = ref<'default' | 'auto' | 'fixed'>('auto')
const contextMaxTokens = ref(0)
const continuationLimit = ref(1)
const contextChoices = [4096, 8192, 16384, 32768, 65536, 131072]
const defaultCustomToolLimits = { max_rounds: 18, max_calls: 60, max_parallel_calls: 4, max_inline_tokens: 16384, max_transport_bytes: 16777216 }
const toolBudgetMode = ref<'inherit' | 'automatic' | 'conservative' | 'extended' | 'custom'>('inherit')
const customToolLimits = ref({ ...defaultCustomToolLimits })
const memoryRecallLimit = ref(0)

watch([toolBudgetMode, customToolLimits, memoryRecallLimit], () => {
  if (!import.meta.client) return
  localStorage.setItem('lma-chat-budgets', JSON.stringify({
    mode: toolBudgetMode.value,
    limits: customToolLimits.value,
    memoryRecallLimit: memoryRecallLimit.value,
  }))
}, { deep: true })

watch([contextMode, contextMaxTokens, continuationLimit], () => {
  serverContextUsage.value = null
  if (!import.meta.client) return
  localStorage.setItem('lma-chat-context', JSON.stringify({
    mode: contextMode.value,
    max: contextMaxTokens.value,
    continuations: continuationLimit.value,
  }))
})

// Optional web link previews (opt-in, stored in localStorage)
const webPreviewsEnabled = ref(false)
function toggleWebPreviews() {
  webPreviewsEnabled.value = !webPreviewsEnabled.value
  if (import.meta.client) {
    try {
      localStorage.setItem('lma-web-previews', webPreviewsEnabled.value ? '1' : '0')
    } catch {
      // ignore storage errors
    }
  }
}

function formatCompactTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(n >= 10_000 ? 0 : 1)}k`
  return String(Math.round(n))
}

const selectedModelInfo = computed(() => availableModels.value.find(m => m.name === selectedModel.value))
const contextRecommendation = computed(() => {
  if (selectedConnectorId.value === 'auto') {
    const routeId = routePreview.value?.decision.selected?.connector_id
    const routeConnector = onlineConnectors.value.find(c => c.id === routeId)
    const routeModel = routeConnector?.capabilities?.ollama?.models?.find(m => typeof m !== 'string' && m.name === selectedModel.value)
    if (routeModel && typeof routeModel !== 'string' && routeModel.recommended_context_length) return { tokens: routeModel.recommended_context_length, known: true }
  }
  const tokens = serverContextUsage.value?.recommended_max_tokens || (selectedConnectorId.value !== 'auto' ? selectedModelInfo.value?.recommended_context_length : undefined)
  return { tokens: tokens || 8192, known: Boolean(tokens) }
})
const recommendedContextMax = computed(() => contextRecommendation.value.tokens)
const effectiveContextUsage = computed(() => {
  const selModel = selectedModelInfo.value
  const allocated = selModel?.context_length || serverContextUsage.value?.limit_tokens || 4096
  const supported = selModel?.max_context_length || 0
  const requestedCap = contextMaxTokens.value || recommendedContextMax.value
  const cap = supported > 0 ? Math.min(requestedCap, supported) : requestedCap

  let usedTokens = 0
  if (serverContextUsage.value && serverContextUsage.value.used_tokens > 0) {
    usedTokens = serverContextUsage.value.used_tokens
  } else {
    // Estimate tokens (~4 chars/token) from active messages since last compaction checkpoint.
    const lastCP = checkpoints.value[checkpoints.value.length - 1]
    let chars = lastCP?.summary?.length ?? 0
    let startIdx = 0
    if (lastCP?.covered_until_message_id) {
      const idx = messages.value.findIndex(m => m.id === lastCP.covered_until_message_id)
      if (idx >= 0) startIdx = idx + 1
    }
    for (let i = startIdx; i < messages.value.length; i++) {
      chars += (messages.value[i]?.content?.length ?? 0)
    }
    usedTokens = Math.round(chars / 4)
  }

  let modelLimit = allocated
  if (contextMode.value === 'fixed') modelLimit = cap
  if (contextMode.value === 'auto') {
    if (allocated <= cap) {
      modelLimit = Math.max(4096, allocated)
      while (modelLimit < usedTokens + 1024 && modelLimit < cap) modelLimit = Math.min(cap, modelLimit * 2)
    }
  }
  if (serverContextUsage.value?.limit_tokens && !streaming.value) {
    modelLimit = serverContextUsage.value.limit_tokens
  }
  const pct = modelLimit > 0 ? Math.min(100, Math.round((usedTokens / modelLimit) * 100)) : 0
  return {
    usedTokens,
    limitTokens: modelLimit,
    capTokens: cap,
    percent: pct,
    autoCompactAt: serverContextUsage.value?.auto_compact_at_percent ?? 80,
    source: serverContextUsage.value?.source || (contextMode.value === 'default' ? (selModel?.context_length ? 'ollama' : 'estimated') : 'requested'),
    supported,
  }
})

// Pending follow-ups & draft attachments
const pendingFollowUps = ref<PendingFollowUp[]>([])
const followUpSending = ref(false)
const followUpPostsInFlight = ref(0)
const queuePaused = ref(false)
const draftAttachments = ref<AttachmentRef[]>([])

// Inline Attach & Upload File modal state
const attachModalOpen = ref(false)
const attachConnectorId = ref('')
const attachDirPath = ref('')
const attachEntries = ref<ConnectorFileEntry[]>([])
const attachLoading = ref(false)
const attachUploading = ref(false)
const attachError = ref('')
const attachPreviewEntry = ref<ConnectorFileEntry | null>(null)
const attachPreviewText = ref('')
const attachPreviewImageUrl = ref('')

const fileConnectors = computed(() => {
  const withFiles = onlineConnectors.value.filter(c => c.capabilities?.files?.enabled)
  return withFiles.length > 0 ? withFiles : onlineConnectors.value
})

const sandboxExecConnectors = computed(() =>
  onlineConnectors.value.filter(c => c.capabilities?.files?.enabled && c.capabilities?.files?.allow_execute),
)

async function browseAttachDir(path = '') {
  if (!attachConnectorId.value) return
  attachLoading.value = true
  attachError.value = ''
  attachDirPath.value = path
  attachPreviewEntry.value = null
  try {
    const res = await api.request<{ entries?: ConnectorFileEntry[] }>(
      `/v1/connectors/${encodeURIComponent(attachConnectorId.value)}/files`,
      { query: path ? { path } : undefined },
    )
    attachEntries.value = (res.entries ?? []).map(e => ({
      ...e,
      connector_id: attachConnectorId.value,
    }))
  } catch (e) {
    attachEntries.value = []
    attachError.value = e instanceof Error ? e.message : 'File connector unavailable. Run `lma connect` with files configured.'
  } finally {
    attachLoading.value = false
  }
}

async function openAttachModal() {
  attachModalOpen.value = true
  attachPreviewEntry.value = null
  if (!attachConnectorId.value || !fileConnectors.value.some(c => c.id === attachConnectorId.value)) {
    attachConnectorId.value = fileConnectors.value[0]?.id ?? ''
  }
  if (attachConnectorId.value) {
    await browseAttachDir(attachDirPath.value)
  }
}

function attachEntryToDraft(entry: ConnectorFileEntry) {
  const fileId = entry.id || `${entry.connector_id}:${entry.path}`
  if (draftAttachments.value.some(a => a.file_id === fileId || a.path === entry.path)) {
    toast.add({ title: `${entry.name} is already attached`, color: 'info' })
    return
  }
  draftAttachments.value.push({
    file_id: fileId,
    connector_id: entry.connector_id,
    name: entry.name,
    content_type: entry.content_type || 'application/octet-stream',
    size_bytes: entry.size_bytes,
    path: entry.path,
    auth_state: 'permitted',
  })
  toast.add({ title: `Attached ${entry.name}`, color: 'success' })
}

async function handleChatFileUpload(ev: Event) {
  const input = ev.target as HTMLInputElement
  const filesList = Array.from(input.files ?? [])
  if (filesList.length === 0 || !attachConnectorId.value) return
  attachUploading.value = true
  attachError.value = ''
  try {
    for (const file of filesList) {
      const targetPath = attachDirPath.value ? `${attachDirPath.value}/${file.name}` : file.name
      const url = api.resolveUrl(
        `/v1/connectors/${encodeURIComponent(attachConnectorId.value)}/files/upload?path=${encodeURIComponent(targetPath)}`,
      )
      const resp = await fetch(url, {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': file.type || 'application/octet-stream' },
        body: file,
      })
      if (!resp.ok) {
        const msg = await resp.text()
        throw new Error(msg || `Upload failed (${resp.status})`)
      }
      attachEntryToDraft({
        id: `${attachConnectorId.value}:${targetPath}`,
        connector_id: attachConnectorId.value,
        name: file.name,
        path: targetPath,
        is_dir: false,
        size_bytes: file.size,
        content_type: file.type || 'application/octet-stream',
      })
    }
    await browseAttachDir(attachDirPath.value)
  } catch (e) {
    attachError.value = e instanceof Error ? e.message : String(e)
  } finally {
    attachUploading.value = false
    input.value = ''
  }
}

async function previewAttachFile(entry: ConnectorFileEntry) {
  attachPreviewEntry.value = entry
  attachPreviewText.value = ''
  attachPreviewImageUrl.value = ''
  const isImg = (entry.content_type || '').startsWith('image/') || /\.(png|jpe?g|webp|gif|svg)$/i.test(entry.name || '')
  if (isImg) {
    attachPreviewImageUrl.value = api.resolveUrl(
      `/v1/connectors/${encodeURIComponent(attachConnectorId.value)}/files/download?path=${encodeURIComponent(entry.path)}`,
    )
    return
  }
  const url = api.resolveUrl(
    `/v1/connectors/${encodeURIComponent(attachConnectorId.value)}/files/download?path=${encodeURIComponent(entry.path)}&preview=1`,
  )
  try {
    const resp = await fetch(url, { credentials: 'include' })
    if (!resp.ok) {
      attachPreviewText.value = `Preview unavailable (${resp.status}).`
      return
    }
    const text = await resp.text()
    attachPreviewText.value = text.length > 4000 ? `${text.slice(0, 4000)}\n… (truncated)` : text
  } catch (e) {
    attachPreviewText.value = e instanceof Error ? e.message : 'Preview failed.'
  }
}

function goAttachParentDir() {
  if (!attachDirPath.value) return
  const parts = attachDirPath.value.split('/').filter(Boolean)
  parts.pop()
  browseAttachDir(parts.join('/'))
}

// Manual compaction preview modal
const compactModalOpen = ref(false)
const compactLoading = ref(false)
const compactApplying = ref(false)
const compactPreview = ref<{
  covered_until_message_id: string
  proposed_summary: string
  retained_turns?: number
  tokens_before?: number
  tokens_after?: number
} | null>(null)

const onlineConnectors = computed(() => connectors.value.filter(c => c.connected && c.healthy))
const selectedModelLoadedConnector = computed(() => {
  const matches = onlineConnectors.value.filter(c => !c.shared && c.capabilities?.ollama?.running_models?.some(m => m.name === selectedModel.value))
  if (selectedConnectorId.value !== 'auto') return matches.find(c => c.id === selectedConnectorId.value)
  return matches.find(c => c.id === activeRoute.value?.connectorId && activeRoute.value?.model === selectedModel.value) || matches[0]
})

async function unloadSelectedChatModel() {
  const connector = selectedModelLoadedConnector.value
  const model = selectedModel.value
  if (!connector || !model || unloadingChatModel.value || streaming.value) return
  unloadingChatModel.value = true
  try {
    const result = await api.request<{ unloaded_models?: string[] }>(`/v1/connectors/${encodeURIComponent(connector.id)}/unload-models`, {
      method: 'POST',
      body: { model },
    })
    await refreshConnectors()
    await loadModelsForConnector(selectedConnectorId.value)
    toast.add({
      title: result.unloaded_models?.includes(model) ? `${model} unloaded` : `${model} is no longer loaded`,
      description: `Ollama on ${connector.device_name} can load it again when needed.`,
      color: 'success',
    })
  } catch (err) {
    toast.add({ title: 'Could not unload model', description: err instanceof Error ? err.message : String(err), color: 'error' })
  } finally {
    unloadingChatModel.value = false
  }
}

const builtinTools = [
  {
    key: 'builtin::lma_builtin::docs_search',
    serverId: 'lma_builtin',
    toolName: 'docs_search',
    connectorId: '',
    label: 'LMA Guides & Repo Search',
    description: 'Search built-in LMA docs, setup guides, and repo manifests',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::web_search',
    serverId: 'lma_builtin',
    toolName: 'web_search',
    connectorId: '',
    label: 'Web Search',
    description: 'Search the public web for up-to-date information',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::web_fetch',
    serverId: 'lma_builtin',
    toolName: 'web_fetch',
    connectorId: '',
    label: 'Web Page Fetch',
    description: 'Open and extract clean text from public http(s) URLs',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::download_image',
    serverId: 'lma_builtin',
    toolName: 'download_image',
    connectorId: '',
    label: 'Download Image to Files',
    description: 'Download public web images (PNG/JPEG/WebP/GIF/SVG) into connected writable file storage',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::list_models',
    serverId: 'lma_builtin',
    toolName: 'list_models',
    connectorId: '',
    label: 'Inspect Models',
    description: 'Inspect connected Ollama devices, VRAM/RAM, and available models to recommend the best device/model',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::list_devices',
    serverId: 'lma_builtin',
    toolName: 'list_devices',
    connectorId: '',
    label: 'List Connected Devices',
    description: 'List all online connected devices (owned & shared) and their active services (Ollama, Files, Sandbox, MCP/Plugins, OpenCode, Data)',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::set_context_size',
    serverId: 'lma_builtin',
    toolName: 'set_context_size',
    connectorId: '',
    label: 'Adjust Context Size',
    description: 'Allow the model to request adjusting its active context window (num_ctx) mid-turn',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::switch_model',
    serverId: 'lma_builtin',
    toolName: 'switch_model',
    connectorId: '',
    label: 'Switch Device / Model',
    description: 'Allow the model to recommend and switch to another connected device or model mid-turn',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::pull_model',
    serverId: 'lma_builtin',
    toolName: 'pull_model',
    connectorId: '',
    label: 'Pull Ollama Model',
    description: 'Allow the chat to download and install a new Ollama model onto a connected device (always prompts for your approval first)',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::search_ollama_models',
    serverId: 'lma_builtin',
    toolName: 'search_ollama_models',
    connectorId: '',
    label: 'Search Ollama Catalog',
    description: 'Search local models on ollama.com/search?c=local and inspect available tags, sizes, and capabilities',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::current_time',
    serverId: 'lma_builtin',
    toolName: 'current_time',
    connectorId: '',
    label: 'Current Date & Time',
    description: 'Return current date, time, and timezone',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::chat_search',
    serverId: 'lma_builtin',
    toolName: 'chat_search',
    connectorId: '',
    label: 'Search Past Chats',
    description: 'Search your previous conversations in the current project',
    builtin: true,
  },
  {
    key: 'builtin::lma_builtin::memory_search',
    serverId: 'lma_builtin',
    toolName: 'memory_search',
    connectorId: '',
    label: 'Search Project Memories',
    description: 'Search your saved opt-in memories in the current project',
    builtin: true,
  },
]

const projectAllowedModelsSet = computed(() => {
  const list = activeProject.value?.allowed_models ?? []
  return new Set(list.map(m => m.trim().toLowerCase()).filter(Boolean))
})

const projectAllowedMCPSet = computed(() => {
  const list = activeProject.value?.allowed_mcp_servers ?? []
  return new Set(list.map(s => s.trim().toLowerCase()).filter(Boolean))
})

const projectFilteredModels = computed(() => {
  if (projectAllowedModelsSet.value.size === 0) return availableModels.value
  return availableModels.value.filter(m => projectAllowedModelsSet.value.has(m.name.trim().toLowerCase()))
})

const mcpAvailableTools = computed(() => {
  const byTool = new Map<string, {
    key: string
    serverId: string
    toolName: string
    connectorId: string
    label: string
    description?: string
    deviceCount: number
    builtin?: boolean
  }>()
  const allowSet = projectAllowedMCPSet.value
  for (const srv of mcpServers.value) {
    const sid = srv.server_id || srv.id || srv.name
    if (allowSet.size > 0 && !allowSet.has(sid.trim().toLowerCase())) {
      continue
    }
    for (const t of srv.tools ?? []) {
      const dedupeKey = `mcp::${sid}::${t.name}`
      const existing = byTool.get(dedupeKey)
      if (!existing) {
        byTool.set(dedupeKey, {
          key: dedupeKey,
          serverId: sid,
          toolName: t.name,
          connectorId: srv.connector_id,
          label: `${srv.name || sid} / ${t.name}`,
          description: t.description,
          deviceCount: 1,
        })
      } else {
        existing.deviceCount += 1
        // Multiple devices expose this tool: let backend auto-pick the healthiest/preferred connector.
        existing.connectorId = ''
      }
    }
  }
  return Array.from(byTool.values())
})

const allAvailableTools = computed(() => [
  ...builtinTools,
  ...mcpAvailableTools.value,
])

const slashCommands = computed<SlashCommandItem[]>(() => {
  const base: SlashCommandItem[] = [
    {
      command: 'help',
      usage: 'help [topic]',
      description: 'Show available slash commands or search LMA docs (e.g. /help mcp, /help files)',
      category: 'Help & Docs',
      icon: 'i-lucide-help-circle',
    },
    {
      command: 'docs',
      usage: 'docs <question>',
      description: 'Search built-in LMA documentation and guides with the assistant',
      category: 'Help & Docs',
      icon: 'i-lucide-book-open',
    },
    {
      command: 'slides',
      usage: 'slides <topic>',
      description: 'Generate an interactive Markdown presentation deck right in chat',
      category: 'Tools',
      icon: 'i-lucide-presentation',
    },
    {
      command: 'web',
      usage: 'web <query>',
      description: 'Search the live web using the web_search tool',
      category: 'Tools',
      icon: 'i-lucide-globe',
    },
    {
      command: 'fetch',
      usage: 'fetch <url>',
      description: 'Fetch and summarize a public web page using web_fetch',
      category: 'Tools',
      icon: 'i-lucide-link',
    },
    {
      command: 'remember',
      usage: 'remember [fact | chat]',
      description: 'Save a fact immediately, or run with no args to extract memories from this chat',
      category: 'Tools',
      icon: 'i-lucide-bookmark-plus',
    },
    {
      command: 'memory',
      usage: 'memory <query>',
      description: 'Search your opt-in project memories',
      category: 'Tools',
      icon: 'i-lucide-brain',
    },
    {
      command: 'forget',
      usage: 'forget <topic>',
      description: 'Find and delete a saved memory',
      category: 'Tools',
      icon: 'i-lucide-eraser',
    },
    {
      command: 'time',
      usage: 'time',
      description: 'Ask the model for the current date and time via current_time',
      category: 'Tools',
      icon: 'i-lucide-clock',
      immediate: true,
    },
    {
      command: 'files',
      usage: 'files [question]',
      description: 'Open Attach/Upload files modal, or ask about your sandboxed files',
      category: 'Actions',
      icon: 'i-lucide-folder-open',
    },
    {
      command: 'preview',
      usage: 'preview <https://url>',
      description: 'Open a website in the collapsible right-hand preview panel',
      category: 'Actions',
      icon: 'i-lucide-panel-right',
    },
    {
      command: 'new',
      usage: 'new',
      description: 'Start a fresh chat conversation',
      category: 'Actions',
      icon: 'i-lucide-plus',
      immediate: true,
    },
    {
      command: 'compact',
      usage: 'compact',
      description: 'Preview and compact older turns in this conversation',
      category: 'Actions',
      icon: 'i-lucide-layers',
      immediate: true,
    },
    {
      command: 'divided',
      usage: 'divided',
      description: 'Open Divided Work multi-model mode',
      category: 'Actions',
      icon: 'i-lucide-git-branch',
      immediate: true,
    },
  ]

  const mcpCmds: SlashCommandItem[] = mcpAvailableTools.value.map(t => ({
    command: t.toolName,
    usage: `${t.toolName} [prompt]`,
    description: t.description || `Run MCP tool ${t.label}`,
    category: 'MCP Plugins',
    icon: 'i-lucide-plug',
  }))

  const skillCmds: SlashCommandItem[] = userSkills.value.map(sk => ({
    command: sk.slug,
    usage: `${sk.slug} [request]`,
    description: sk.description || `Apply skill "${sk.name}"`,
    category: 'Skills',
    icon: 'i-lucide-sparkles',
  }))

  const mcpPromptCmds: SlashCommandItem[] = []
  for (const srv of mcpServers.value) {
    if (srv.enabled === false || !srv.healthy) continue
    for (const pr of srv.prompts ?? []) {
      const cmdKey = `${srv.server_id}:${pr.name}`
      mcpPromptCmds.push({
        command: cmdKey,
        usage: `${cmdKey} [args]`,
        description: pr.description || `Run MCP prompt ${pr.name} from ${srv.name}`,
        category: 'MCP Prompts',
        icon: 'i-lucide-wand-sparkles',
      })
    }
  }

  return [...base, ...skillCmds, ...mcpPromptCmds, ...mcpCmds]
})

function handleSlashCommand(command: string, args: string) {
  const cmd = command.toLowerCase().trim()
  const q = args.trim()

  if (cmd === 'help' || cmd === 'about') {
    const matches = q
      ? DOC_GUIDES.filter(g =>
          g.title.toLowerCase().includes(q.toLowerCase())
          || g.summary.toLowerCase().includes(q.toLowerCase())
          || g.slug.toLowerCase().includes(q.toLowerCase())
          || g.markdown.toLowerCase().includes(q.toLowerCase()),
        )
      : DOC_GUIDES

    const lines: string[] = []
    if (q) {
      lines.push(`### LMA Help — Results for \`${q}\``)
      if (matches.length === 0) {
        lines.push(`No documentation guides matched \`${q}\`. Try \`/docs ${q}\` to ask the assistant, or browse [About & Guides](/doc).`)
      } else {
        for (const g of matches.slice(0, 5)) {
          lines.push(`- **[${g.title}](/doc/${g.slug})** — ${g.summary}`)
        }
        lines.push('', `Tip: Run \`/docs ${q}\` to have your local model read and summarize these docs for you.`)
      }
    } else {
      lines.push('### Local Model Anywhere — Slash Commands & Docs')
      lines.push('Type `/` in the chat bar to browse commands and connected MCP tools:')
      lines.push('')
      lines.push('- `/help [topic]` — Show this guide or search LMA docs instantly')
      lines.push('- `/docs <question>` — Ask the model to search LMA guides & docs')
      lines.push('- `/web <query>` — Search the live web (`web_search`)')
      lines.push('- `/fetch <url>` — Fetch and summarize a web page (`web_fetch`)')
      lines.push('- `/slides <topic>` — Generate an interactive Markdown slide presentation in chat')
      lines.push('- `/files [question]` — Attach/upload files or ask about your sandboxed directory')
      lines.push('- `/remember [fact]` — Save a fact immediately, or omit the fact (`/remember` or `/remember chat`) to extract durable memories from this conversation')
      lines.push('- `/memory <query>` — Search opt-in project memories')
      lines.push('- `/forget <topic>` — Find and delete a saved memory')
      lines.push('- `/compact`, `/divided`, `/new` — Compact chat, open Divided Work, or start a new chat')
      if (mcpAvailableTools.value.length > 0) {
        lines.push(`- **Connected MCP tools**: ${mcpAvailableTools.value.map(t => `\`/${t.toolName}\``).join(', ')}`)
      }
      lines.push('', '**Documentation Guides:**')
      for (const g of DOC_GUIDES) {
        lines.push(`- [${g.title}](/doc/${g.slug}) — ${g.summary}`)
      }
    }

    messages.value.push({
      id: `local-help-${Date.now()}`,
      role: 'assistant',
      content: lines.join('\n'),
      created_at: new Date().toISOString(),
    })
    scrollToBottom(true)
    return
  }

  if (cmd === 'preview') {
    if (!q || !/^https?:\/\//i.test(q)) {
      toast.add({ title: 'Enter a valid http(s) URL', description: 'Example: /preview https://example.com', color: 'warning' })
      return
    }
    openArtifact({
      id: `url-${Date.now()}`,
      kind: 'url',
      title: q.replace(/^https?:\/\//i, '').slice(0, 48),
      content: q,
    })
    return
  }

  if (cmd === 'new') {
    startNewChat()
    return
  }
  if (cmd === 'compact') {
    if (!activeConversationId.value || unsavedSession.value) {
      toast.add({ title: 'Nothing to compact yet', description: 'Send a few messages in a saved chat first.', color: 'info' })
      return
    }
    openCompactPreview()
    return
  }
  if (cmd === 'divided') {
    dividedModalOpen.value = true
    return
  }
  if (cmd === 'files') {
    if (!q) {
      openAttachModal()
      return
    }
    sendMessage(`Using my connected sandboxed files: ${q}`)
    return
  }

  const ensureBuiltinEnabled = (key: string) => {
    if ((builtinToolPolicies.value[key] ?? 'off') === 'off') {
      setBuiltinToolPolicy(key, 'ask')
    }
  }

  if (cmd === 'slides') {
    const topic = q || 'Local Model Anywhere overview'
    sendMessage(
      `Create a concise, well-structured Markdown presentation about: ${topic}.\n`
      + 'Wrap the entire deck inside a single fenced ```slides code block, separating each slide with a line containing only `---`. '
      + 'Include 5 to 7 slides with clear headings, crisp bullet points, and optional speaker notes using `<!-- notes: ... -->`.',
    )
    return
  }

  if (cmd === 'web') {
    ensureBuiltinEnabled('builtin::lma_builtin::web_search')
    sendMessage(q ? `Use web_search to look up: ${q}` : 'Search the web for the latest news.')
    return
  }
  if (cmd === 'fetch') {
    ensureBuiltinEnabled('builtin::lma_builtin::web_fetch')
    sendMessage(q ? `Use web_fetch to read and summarize: ${q}` : 'Which URL would you like me to fetch?')
    return
  }
  if (cmd === 'docs') {
    ensureBuiltinEnabled('builtin::lma_builtin::docs_search')
    sendMessage(q ? `Use docs_search to answer this about Local Model Anywhere: ${q}` : 'Use docs_search to summarize Local Model Anywhere features.')
    return
  }
  if (cmd === 'remember') {
    const lowerQ = q.toLowerCase()
    if (!q || lowerQ === 'this' || lowerQ === 'chat' || lowerQ === 'conversation' || lowerQ === 'this chat') {
      ensureBuiltinEnabled('builtin::lma_builtin::memory_search')
      sendMessage(
        'Review this conversation and extract any durable facts, user preferences, goals, tools/workflows, or important decisions worth remembering long-term. '
        + 'First check existing memories with lma_memory__search to avoid duplicates, then save each new durable item using lma_memory__remember (with concise, self-contained statements). '
        + 'Finally, list the exact memories you saved (or tell me if nothing new needed saving).',
      )
      return
    }
    void (async () => {
      try {
        const saved = await api.request<{ id: string; content: string; category?: string; status?: string }>('/v1/chat/memories', {
          method: 'POST',
          body: {
            project_id: activeProjectId.value || undefined,
            status: 'confirmed',
            category: 'fact',
            content: q,
            source_conversation_id: activeConversationId.value || '',
            retain_on_chat_delete: true,
          },
        })
        toast.add({
          title: 'Saved to memory',
          description: saved.content || q,
          color: 'success',
        })
        messages.value.push({
          id: `mem-saved-${Date.now()}`,
          role: 'assistant',
          content: `Saved to long-term memory: **${saved.content || q}** *(Manage in [Settings → Memory](/settings?tab=memory))*`,
        })
        scrollToBottom(true)
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e)
        const disabled = /memory_disabled|memory_opt_in/i.test(msg)
        toast.add({
          title: disabled ? 'Long-term memory is turned off' : 'Could not save memory',
          description: disabled
            ? 'Enable opt-in memory in Settings → Memory first.'
            : msg,
          color: 'warning',
        })
      }
    })()
    return
  }
  if (cmd === 'memory') {
    ensureBuiltinEnabled('builtin::lma_builtin::memory_search')
    sendMessage(q ? `Use memory_search to check my saved memories about: ${q}` : 'Search my saved memories.')
    return
  }
  if (cmd === 'forget') {
    ensureBuiltinEnabled('builtin::lma_builtin::memory_search')
    sendMessage(q ? `Use lma_memory__search to find my saved memories about "${q}" and use lma_memory__forget to remove the matching one.` : 'Search my saved memories and ask me which one to forget.')
    return
  }
  if (cmd === 'time') {
    ensureBuiltinEnabled('builtin::lma_builtin::current_time')
    sendMessage('Use current_time to tell me the current date and time.')
    return
  }

  // Dynamic User Skill slash command (/<skill-slug>)
  const matchedSkill = userSkills.value.find(sk => sk.slug.toLowerCase() === cmd)
  if (matchedSkill) {
    const promptBody = q
      ? `Apply the "${matchedSkill.name}" skill (load it via lma_builtin__load_skill with id="${matchedSkill.slug}") to handle this request:\n\n${q}`
      : `Load the "${matchedSkill.name}" skill (lma_builtin__load_skill with id="${matchedSkill.slug}") and ask me what I'd like to work on.`
    sendMessage(promptBody)
    return
  }

  // Dynamic MCP Prompt slash command (/<server_id>:<prompt_name>)
  if (cmd.includes(':')) {
    const [srvKey, ...restParts] = cmd.split(':')
    const promptName = restParts.join(':')
    const matchedSrv = mcpServers.value.find(s => s.server_id.toLowerCase() === srvKey && (s.prompts ?? []).some(p => p.name.toLowerCase() === promptName))
    const matchedPrompt = matchedSrv?.prompts?.find(p => p.name.toLowerCase() === promptName)
    if (matchedSrv && matchedPrompt) {
      const promptArgs: Record<string, string> = {}
      if (q && matchedPrompt.arguments?.length) {
        // Parse key=value pairs or assign the whole query to the first argument.
        const kvRe = /(\w+)=("([^"]+)"|'([^']+)'|(\S+))/g
        let foundKV = false
        let m: RegExpExecArray | null
        while ((m = kvRe.exec(q)) !== null) {
          foundKV = true
          if (m[1]) promptArgs[m[1]] = m[3] ?? m[4] ?? m[5] ?? ''
        }
        if (!foundKV && matchedPrompt.arguments[0]?.name) {
          promptArgs[matchedPrompt.arguments[0].name] = q
        }
      }
      void (async () => {
        try {
          const res = await api.request<{ result?: { messages?: Array<{ role?: string; content?: unknown }> } }>(
            `/v1/mcp/servers/${encodeURIComponent(matchedSrv.server_id)}/prompts/${encodeURIComponent(matchedPrompt.name)}`,
            {
              method: 'POST',
              body: { connector_id: matchedSrv.connector_id, arguments: promptArgs },
            },
          )
          const parts: string[] = []
          for (const msg of res.result?.messages ?? []) {
            if (typeof msg.content === 'string') {
              parts.push(msg.content)
            } else if (msg.content && typeof msg.content === 'object' && 'text' in msg.content && typeof (msg.content as { text?: unknown }).text === 'string') {
              parts.push((msg.content as { text: string }).text)
            }
          }
          const expanded = parts.join('\n\n').trim()
          if (expanded) {
            sendMessage(expanded)
          } else {
            toast.add({ title: `Prompt "${matchedPrompt.name}" returned no text`, color: 'warning' })
          }
        } catch (e) {
          toast.add({ title: `Failed to load MCP prompt "${matchedPrompt.name}"`, description: String(e), color: 'error' })
        }
      })()
      return
    }
  }

  // Dynamic MCP tool slash command
  const mcpTool = mcpAvailableTools.value.find(t => t.toolName.toLowerCase() === cmd)
  if (mcpTool) {
    if (!selectedToolKeys.value.includes(mcpTool.key)) {
      selectedToolKeys.value = [...selectedToolKeys.value, mcpTool.key]
    }
    sendMessage(q ? `Use the ${mcpTool.toolName} tool: ${q}` : `Run the ${mcpTool.toolName} tool and summarize the result.`)
    return
  }

  sendMessage(`/${cmd}${q ? ` ${q}` : ''}`)
}

const effectiveInstructionsPreview = computed(() => {
  if (chatInstructionsDisabled.value) return 'Disabled for this chat'
  const parts: string[] = []
  if (globalInstructions.value?.enabled) {
    if (globalInstructions.value.background) parts.push(globalInstructions.value.background)
    if (globalInstructions.value.tone) parts.push(globalInstructions.value.tone)
    if (globalInstructions.value.guidance) parts.push(globalInstructions.value.guidance)
  }
  if (chatInstructionOverride.value.trim()) {
    parts.push(`Chat override: ${chatInstructionOverride.value.trim()}`)
  }
  const combined = parts.join(' · ')
  return combined.length > 140 ? `${combined.slice(0, 140)}…` : combined
})

function highlightSnippetParts(snippet: string, query: string): Array<{ text: string; match: boolean }> {
  const q = query.trim()
  if (!q) return [{ text: snippet, match: false }]
  const escaped = q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const regex = new RegExp(`(${escaped})`, 'gi')
  return snippet.split(regex).filter(Boolean).map(part => ({
    text: part,
    match: part.toLowerCase() === q.toLowerCase(),
  }))
}

const CONVERSATION_PAGE_SIZE = 50
const hasMoreConversations = ref(false)
const loadingMoreConversations = ref(false)

function formatChatTimestamp(conv: ConversationSummary): string {
  const raw = conv.last_activity_at || conv.updated_at || conv.created_at
  if (!raw) return ''
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return ''
  const diffSec = Math.max(0, Math.floor((Date.now() - d.getTime()) / 1000))
  if (diffSec < 60) return 'Just now'
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h ago`
  if (diffSec < 172800) return 'Yesterday'
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
}

function formatChatFullTimestamp(conv: ConversationSummary): string {
  const raw = conv.last_activity_at || conv.updated_at || conv.created_at
  if (!raw) return ''
  const d = new Date(raw)
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleString()
}

const lastSyncedConvUpdatedAt = ref('')
const LAST_CONVERSATION_STORAGE_KEY = 'lma-last-conversation-id'

function saveLastConversationId(conversationId: string) {
  if (!import.meta.client) return
  try {
    if (conversationId) {
      sessionStorage.setItem(LAST_CONVERSATION_STORAGE_KEY, conversationId)
    } else {
      sessionStorage.removeItem(LAST_CONVERSATION_STORAGE_KEY)
    }
  } catch {
    // Ignore storage failures.
  }
}

function getLastConversationId(): string {
  if (!import.meta.client) return ''
  try {
    return (sessionStorage.getItem(LAST_CONVERSATION_STORAGE_KEY) || '').trim()
  } catch {
    return ''
  }
}

async function refreshConversationsQuietly(forceSyncActive = false) {
  if (isLocalOffline.value) return
  try {
    const res = await api.request<{ conversations?: ConversationSummary[] } | ConversationSummary[]>(
      '/v1/chat/conversations',
      {
        query: {
          project_id: activeProjectId.value || undefined,
          limit: Math.max(CONVERSATION_PAGE_SIZE, conversations.value.length),
          offset: 0,
        },
      },
    )
    const list = Array.isArray(res) ? res : (res.conversations ?? [])
    conversations.value = list
    hasMoreConversations.value = list.length >= CONVERSATION_PAGE_SIZE

    // If the currently open conversation was updated (e.g. while away from the tab or from another device),
    // quietly sync its messages and reattach if a server turn is still running.
    if (activeConversationId.value && !streaming.value && !unsavedSession.value) {
      const targetId = activeConversationId.value
      const currentMeta = list.find(c => c.id === targetId)
      const needsSync = forceSyncActive
        || (currentMeta?.updated_at && currentMeta.updated_at !== lastSyncedConvUpdatedAt.value)
      if (currentMeta && needsSync) {
        const detail = await api.request<ConversationDetail>(
          `/v1/chat/conversations/${encodeURIComponent(targetId)}`,
          { query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined },
        )
        if (!streaming.value && activeConversationId.value === targetId) {
          messages.value = detail.messages ?? []
          checkpoints.value = detail.checkpoints ?? []
          if (currentMeta.updated_at) {
            lastSyncedConvUpdatedAt.value = currentMeta.updated_at
          }
        }
      }
      if (!streaming.value && activeConversationId.value === targetId) {
        try {
          const act = await api.request<{ running?: boolean }>(
            `/v1/chat/conversations/${encodeURIComponent(targetId)}/active`,
          )
          if (act.running && !streaming.value && activeConversationId.value === targetId) {
            void watchSharedConversation(targetId, true)
          } else if (!act.running && !streaming.value && activeConversationId.value === targetId) {
            await loadPersistedQueue(targetId)
          }
        } catch {
          // Ignore active-status check failures.
        }
      }
    }
  } catch {
    // Keep existing list on transient network errors.
  }
}

async function loadConversations() {
  loadingConversations.value = true
  try {
    const res = await api.request<{ conversations?: ConversationSummary[] } | ConversationSummary[]>(
      '/v1/chat/conversations',
      {
        query: {
          project_id: activeProjectId.value || undefined,
          limit: CONVERSATION_PAGE_SIZE,
          offset: 0,
        },
      },
    )
    const list = Array.isArray(res) ? res : (res.conversations ?? [])
    conversations.value = list
    hasMoreConversations.value = list.length >= CONVERSATION_PAGE_SIZE
  } catch {
    conversations.value = []
    hasMoreConversations.value = false
  } finally {
    loadingConversations.value = false
  }
}

async function loadMoreConversations() {
  if (loadingMoreConversations.value || !hasMoreConversations.value) return
  loadingMoreConversations.value = true
  try {
    const res = await api.request<{ conversations?: ConversationSummary[] } | ConversationSummary[]>(
      '/v1/chat/conversations',
      {
        query: {
          project_id: activeProjectId.value || undefined,
          limit: CONVERSATION_PAGE_SIZE,
          offset: conversations.value.length,
        },
      },
    )
    const next = Array.isArray(res) ? res : (res.conversations ?? [])
    const existingIds = new Set(conversations.value.map(c => c.id))
    for (const item of next) {
      if (!existingIds.has(item.id)) {
        conversations.value.push(item)
      }
    }
    hasMoreConversations.value = next.length >= CONVERSATION_PAGE_SIZE
  } catch {
    hasMoreConversations.value = false
  } finally {
    loadingMoreConversations.value = false
  }
}

async function loadPersistedQueue(conversationId: string) {
  if (!conversationId || isLocalOffline.value) {
    pendingFollowUps.value = []
    followUpSending.value = false
    queuePaused.value = false
    return
  }
  try {
    const res = await api.request<{ items?: PendingFollowUp[]; paused?: boolean }>(
      `/v1/chat/conversations/${encodeURIComponent(conversationId)}/queue`,
    )
    if (activeConversationId.value !== conversationId || followUpPostsInFlight.value > 0) return
    const wasSending = followUpSending.value
    followUpSending.value = (res.items ?? []).some(item => item.status === 'sending')
    pendingFollowUps.value = (res.items ?? []).filter(item => item.status !== 'sending')
    queuePaused.value = Boolean(res.paused)
    if (wasSending && !followUpSending.value && !streaming.value) {
      void openConversation(conversationId)
    }
  } catch {
    if (activeConversationId.value === conversationId) {
      pendingFollowUps.value = []
      followUpSending.value = false
      queuePaused.value = false
    }
  }
}

async function openConversation(conversationId: string) {
  activeConversationId.value = conversationId
  pendingToolApproval.value = approvalPrompts[conversationId] ?? null
  saveLastConversationId(conversationId)
  mobileHistoryOpen.value = false
  unsavedSession.value = false
  userScrolledUp.value = false
  pendingFollowUps.value = []
  followUpSending.value = false
  queuePaused.value = false
  serverContextUsage.value = null

  // If this conversation is already streaming in this browser tab, reattach immediately!
  const inFlight = activeRuns[conversationId]
  if (inFlight && inFlight.streaming) {
    messages.value = inFlight.messages
    checkpoints.value = inFlight.checkpoints
    activityEvents.value = inFlight.activityEvents
    streaming.value = true
    activeTurnId.value = inFlight.turnId
    abortController.value = inFlight.abortController
    scrollToBottom(true)
    void loadPersistedQueue(conversationId)
    return
  }

  streaming.value = false
  activeTurnId.value = ''
  abortController.value = null
  activityEvents.value = []

  try {
    const detail = await api.request<ConversationDetail>(
      `/v1/chat/conversations/${encodeURIComponent(conversationId)}`,
      { query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined },
    )
    if (activeConversationId.value !== conversationId) return
    messages.value = detail.messages ?? []
    checkpoints.value = detail.checkpoints ?? []
    conversationCompaction.value = (detail.conversation?.compaction_policy || {}) as CompactionSettings
    loadCompactionDraft()
    chatInstructionOverride.value = detail.conversation?.instruction_override ?? ''
    chatInstructionsDisabled.value = Boolean(detail.conversation?.instructions_disabled)
    if (detail.conversation?.connector_id) {
      selectedConnectorId.value = detail.conversation.connector_id
    }
    if (detail.conversation?.model) {
      selectedModel.value = detail.conversation.model
    }
    scrollToBottom(true)
    await loadPersistedQueue(conversationId)

    // If a detached turn is still running on the server (e.g. after a tab reload or phone lock), reattach live!
    try {
      const act = await api.request<{ running?: boolean; turn_id?: string }>(
        `/v1/chat/conversations/${encodeURIComponent(conversationId)}/active`,
      )
      if (act.running && activeConversationId.value === conversationId) {
        void watchSharedConversation(conversationId, true)
      } else if (!act.running && activeConversationId.value === conversationId) {
        clearConversationApprovals(conversationId)
        delete approvalPrompts[conversationId]
        pendingToolApproval.value = null
      }
    } catch {
      // Ignore active-status check failures.
    }
  } catch (e) {
    toast.add({
      title: 'Could not open conversation',
      description: e instanceof Error ? e.message : 'Storage may be offline.',
      color: 'warning',
    })
  }
}

function startNewChat() {
  draftKey.value = `draft-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`
  activeConversationId.value = ''
  pendingToolApproval.value = null
  conversationCompaction.value = {}
  saveLastConversationId('')
  messages.value = []
  checkpoints.value = []
  activityEvents.value = []
  pendingFollowUps.value = []
  followUpSending.value = false
  queuePaused.value = false
  serverContextUsage.value = null
  streaming.value = false
  activeTurnId.value = ''
  abortController.value = null
  chatInstructionOverride.value = ''
  chatInstructionsDisabled.value = false
  unsavedSession.value = isLocalOffline.value
  mobileHistoryOpen.value = false
  userScrolledUp.value = false
}

// Move conversation to another project/workspace
const moveModalOpen = ref(false)
const moveConvId = ref('')
const moveConvTitle = ref('')
const moveTargetProjectId = ref('')
const movingConversation = ref(false)

const movableTargetProjects = computed(() =>
  projects.value
    .filter(p => p.id !== activeProjectId.value)
    .map((p) => {
      const ws = workspaces.value.find(w => w.id === p.workspace_id)
      const wsLabel = ws ? `${ws.name} (${ws.kind})` : 'workspace'
      return { id: p.id, label: `${wsLabel} → ${p.name}` }
    }),
)

function openMoveConversationModal(conv: ConversationSummary) {
  moveConvId.value = conv.id
  moveConvTitle.value = conv.title || 'Untitled conversation'
  moveTargetProjectId.value = movableTargetProjects.value[0]?.id ?? ''
  moveModalOpen.value = true
}

async function confirmMoveConversation() {
  if (!moveConvId.value || !moveTargetProjectId.value) return
  movingConversation.value = true
  try {
    const res = await api.request<{ conversation: ConversationSummary; target_project_id: string }>(
      `/v1/chat/conversations/${encodeURIComponent(moveConvId.value)}/move`,
      {
        method: 'POST',
        body: {
          source_project_id: activeProjectId.value || undefined,
          target_project_id: moveTargetProjectId.value,
        },
      },
    )
    const targetLabel = movableTargetProjects.value.find(p => p.id === moveTargetProjectId.value)?.label || 'target project'
    toast.add({
      title: 'Conversation moved',
      description: `Moved "${moveConvTitle.value}" to ${targetLabel}.`,
      color: 'success',
    })
    moveModalOpen.value = false
    const movedWasActive = activeConversationId.value === moveConvId.value
    await loadConversations()
    if (movedWasActive && res.target_project_id) {
      await selectProject(res.target_project_id)
      await loadConversations()
      if (res.conversation?.id) {
        await openConversation(res.conversation.id)
      }
    }
  } catch (e) {
    toast.add({ title: 'Move failed', description: String(e), color: 'error' })
  } finally {
    movingConversation.value = false
  }
}

function requestDeleteConversation(conversationId: string) {
  conversationToDelete.value = conversations.value.find(conv => conv.id === conversationId) ?? null
  deleteConfirmationOpen.value = Boolean(conversationToDelete.value)
}

async function deleteConversation(conversationId: string): Promise<boolean> {
  try {
    await api.request(`/v1/chat/conversations/${encodeURIComponent(conversationId)}`, {
      method: 'DELETE',
      query: activeProjectId.value ? { project_id: activeProjectId.value } : undefined,
    })
    if (activeConversationId.value === conversationId) {
      startNewChat()
    }
    await loadConversations()
    toast.add({ title: 'Conversation deleted', color: 'success' })
    return true
  } catch (e) {
    toast.add({ title: 'Delete failed', description: String(e), color: 'error' })
    return false
  }
}

async function confirmDeleteConversation() {
  if (!conversationToDelete.value || deletingConversation.value) return
  deletingConversation.value = true
  try {
    if (await deleteConversation(conversationToDelete.value.id)) {
      deleteConfirmationOpen.value = false
      conversationToDelete.value = null
    }
  } finally {
    deletingConversation.value = false
  }
}

async function runSearch() {
  const q = searchQuery.value.trim()
  if (!q) {
    searchHits.value = []
    searchedQuery.value = ''
    return
  }
  searching.value = true
  try {
    const res = await api.request<{ hits?: ChatSearchHit[] }>('/v1/chat/search', {
      query: { q, project_id: activeProjectId.value || undefined },
    })
    if (searchQuery.value.trim() === q) {
      searchHits.value = res.hits ?? []
      searchedQuery.value = q
    }
  } catch {
    searchHits.value = []
    searchedQuery.value = ''
  } finally {
    searching.value = false
  }
}

watch(searchQuery, () => {
  searchHits.value = []
  searchedQuery.value = ''
})

async function refreshRoutePreview() {
  if (!selectedModel.value) {
    routePreview.value = null
    return
  }
  try {
    routePreview.value = await api.request<RoutePreviewResponse>('/v1/routing/preview', {
      method: 'POST',
      body: {
        connector_id: selectedConnectorId.value || 'auto',
        model: selectedModel.value,
      },
    })
  } catch {
    routePreview.value = null
  }
}

function applyLoadedSuggestion() {
  const sug = routePreview.value?.decision?.loaded_suggestion
  if (!sug) return
  selectedConnectorId.value = sug.connector_id
  selectedModel.value = sug.model
}

async function runDividedWork() {
  if (!dividedPrompt.value.trim()) return
  const roles = dividedRoles.value
    .filter(r => r.name.trim() && (r.model.trim() || selectedModel.value))
    .map(r => ({
      ...r,
      model: r.model.trim() || selectedModel.value,
      connector_id: r.connector_id || 'auto',
    }))
  if (roles.length === 0) {
    toast.add({ title: 'Assign at least one model to a role', color: 'warning' })
    return
  }

  const turnId = `div-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`
  activeTurnId.value = turnId
  dividedRunning.value = true
  dividedSubtasks.value = roles.map(r => ({
    role: r.name,
    connector_id: r.connector_id,
    model: r.model,
    status: 'running',
  }))

  const ctrl = new AbortController()
  abortController.value = ctrl

  try {
    await api.streamSSE(
      '/v1/chat/divided',
      {
        turn_id: turnId,
        mode: dividedMode.value,
        prompt: dividedPrompt.value.trim(),
        roles,
      },
      (ev) => {
        let payload: Record<string, any> = {}
        try {
          payload = JSON.parse(ev.data)
        } catch {
          return
        }
        if (ev.event === 'subtask_finished' || ev.event === 'subtask_failed' || ev.event === 'subtask_cancelled') {
          const idx = Number(payload.index ?? -1)
          const sub = dividedSubtasks.value[idx]
          if (sub) {
            sub.status = ev.event === 'subtask_finished' ? 'completed' : ev.event === 'subtask_cancelled' ? 'cancelled' : 'failed'
            sub.connector_id = payload.connector_id || sub.connector_id
            sub.device_name = payload.device_name
            sub.output = payload.output
            sub.error = payload.error
            sub.duration_ms = payload.duration_ms
          }
        } else if (ev.event === 'final') {
          if (Array.isArray(payload.subtasks)) {
            dividedSubtasks.value = payload.subtasks
          }
          messages.value.push(
            {
              id: `div-u-${turnId}`,
              role: 'user',
              content: `[Divided ${dividedMode.value}] ${dividedPrompt.value.trim()}`,
              created_at: new Date().toISOString(),
            },
            {
              id: `div-a-${turnId}`,
              role: 'assistant',
              content: String(payload.final_answer || ''),
              actual_route: {
                connector_id: String(payload.final_connector_id || ''),
                model: String(payload.final_model || ''),
                mode: `divided:${dividedMode.value}`,
              },
              created_at: new Date().toISOString(),
            },
          )
        }
      },
      ctrl.signal,
    )
  } catch (e) {
    if ((e as Error)?.name !== 'AbortError') {
      toast.add({ title: 'Divided task failed', description: String(e), color: 'error' })
    }
  } finally {
    dividedRunning.value = false
    abortController.value = null
    activeTurnId.value = ''
  }
}

function isModelLoaded(m: OllamaModelInfo): boolean {
  return Boolean(m.loaded || m.running)
}

function applyPreferredDefaultModel() {
  const candidates = projectFilteredModels.value
  if (candidates.length === 0) {
    selectedModel.value = ''
    return
  }
  // Sort loaded models first so they are immediately visible at the top.
  availableModels.value.sort((a, b) => Number(isModelLoaded(b)) - Number(isModelLoaded(a)))
  const sortedCandidates = projectFilteredModels.value
  const projectDefault = (activeProject.value?.default_model || '').trim()
  const projectDefaultMatch = projectDefault
    ? sortedCandidates.find(m => m.name.trim().toLowerCase() === projectDefault.toLowerCase())?.name || ''
    : ''
  const targetConn = selectedConnectorId.value === 'auto' ? preferredConnectorId.value : selectedConnectorId.value
  const configuredDefault = (targetConn ? defaultModels.value[targetConn] : '') || ''
  const defaultExists = Boolean(configuredDefault && sortedCandidates.some(m => m.name === configuredDefault))
  const loadedModel = sortedCandidates.find(m => isModelLoaded(m))
  const currentStillExists = sortedCandidates.some(m => m.name === selectedModel.value)
  const currentIsLoaded = sortedCandidates.some(m => m.name === selectedModel.value && isModelLoaded(m))

  const preferred = projectDefaultMatch || (defaultExists ? configuredDefault : '')
  if (!selectedModel.value || !currentStillExists) {
    selectedModel.value = preferred || loadedModel?.name || sortedCandidates[0]?.name || ''
  } else if (!userPickedModel.value && preferred) {
    selectedModel.value = preferred
  } else if (!userPickedModel.value && loadedModel && !currentIsLoaded) {
    selectedModel.value = loadedModel.name
  }
}

async function loadModelsForConnector(connectorId: string) {
  if (!connectorId || connectorId === 'auto') {
    const runningSet = new Set<string>()
    for (const c of onlineConnectors.value) {
      for (const rm of c.capabilities?.ollama?.running_models ?? []) {
        if (rm?.name) runningSet.add(rm.name)
      }
    }
    const seen = new Map<string, OllamaModelInfo>()
    for (const c of onlineConnectors.value) {
      for (const m of c.capabilities?.ollama?.models ?? []) {
        const raw: OllamaModelInfo = typeof m === 'string' ? { name: m } : { ...m }
        if (!raw.name) continue
        const isLoaded = Boolean(raw.loaded || runningSet.has(raw.name))
        if (!isLoaded && !raw.max_context_length) raw.context_length = undefined
        const existing = seen.get(raw.name)
        if (!existing) {
          seen.set(raw.name, { ...raw, loaded: isLoaded })
        } else if (isLoaded && !existing.loaded) {
          seen.set(raw.name, { ...existing, loaded: true })
        }
      }
    }
    availableModels.value = Array.from(seen.values())
    applyPreferredDefaultModel()
    await refreshRoutePreview()
    return
  }
  try {
    const res = await api.request<{ items?: OllamaModelInfo[]; models?: OllamaModelInfo[] } | OllamaModelInfo[]>(
      `/v1/connectors/${encodeURIComponent(connectorId)}/models`,
    )
    availableModels.value = Array.isArray(res) ? [...res] : [...(res.items ?? res.models ?? [])]
    applyPreferredDefaultModel()
  } catch {
    availableModels.value = []
    selectedModel.value = ''
  }
  await refreshRoutePreview()
}

const userSkills = ref<import('~/types/api').UserSkillRecord[]>([])

async function loadMetadata() {
  const [mcpRes, instRes, skillsRes] = await Promise.allSettled([
    api.request<{ items?: MCPServerRecord[]; servers?: MCPServerRecord[] } | MCPServerRecord[]>('/v1/mcp/servers'),
    api.request<UserInstructions>('/v1/chat/instructions'),
    api.request<{ skills?: import('~/types/api').UserSkillRecord[] }>('/v1/skills?enabled=true'),
  ])
  if (mcpRes.status === 'fulfilled') {
    const raw = Array.isArray(mcpRes.value) ? mcpRes.value : (mcpRes.value.items ?? mcpRes.value.servers ?? [])
    mcpServers.value = raw.map(s => ({
      ...s,
      server_id: s.server_id || s.id || s.name,
    }))
  }
  if (instRes.status === 'fulfilled') {
    globalInstructions.value = instRes.value
  }
  if (skillsRes.status === 'fulfilled') {
    userSkills.value = skillsRes.value.skills ?? []
  }
}

function pushActivity(kind: ActivityEventItem['kind'], label: string, detail?: string, status?: ActivityEventItem['status']) {
  activityEvents.value.push({
    id: `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    kind,
    label,
    detail,
    status,
    timestamp: new Date().toISOString(),
  })
}

function appendActivityEvent(message: ChatMessage, payload: Record<string, unknown>) {
  if (payload.version !== 1 || typeof payload.event_id !== 'string' || typeof payload.activity_seq !== 'number') return
  message.activity_events ||= []
  if (message.activity_events.some(event => event.event_id === payload.event_id)) return
  message.activity_events.push(payload as unknown as ActivityEventV1)
}

function displayActivity(message: ChatMessage, isLatest: boolean): ActivityEventItem[] {
  if (message.activity_events?.length) return activityRows(message.activity_events)
  if (isLatest && streaming.value) return activityEvents.value
  return legacyActivityRows(message)
}

async function sendMessage(content: string, opts?: { truncateFromMessageId?: string }) {
  if (!selectedConnectorId.value || !selectedModel.value) {
    toast.add({
      title: 'Select a connector and model first',
      description: 'Connect an online Ollama machine on the Devices page or pick one in the header.',
      color: 'warning',
    })
    return
  }

  const turnId = `turn-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
  const initialConvId = activeConversationId.value
  const initialKey = activeViewKey.value
  const ctrl = new AbortController()

  const attachmentsToSend = [...draftAttachments.value]
  draftAttachments.value = []

  const userMsg: ChatMessage = {
    id: `local-u-${turnId}`,
    turn_id: turnId,
    role: 'user',
    content,
    attachments: attachmentsToSend,
    created_at: new Date().toISOString(),
  }
  const assistantMsg: ChatMessage = {
    id: `local-a-${turnId}`,
    turn_id: turnId,
    role: 'assistant',
    content: '',
    tool_calls: [],
    created_at: new Date().toISOString(),
  }
  messages.value.push(userMsg, assistantMsg)

  const run: ActiveConversationRun = reactive({
    convKey: initialKey,
    conversationId: initialConvId,
    turnId,
    abortController: ctrl,
    messages: messages.value,
    activityEvents: [],
    checkpoints: checkpoints.value,
    streaming: true,
  })
  activeRuns[initialKey] = run

  const isViewingRun = () => activeViewKey.value === run.convKey

  activeTurnId.value = turnId
  streaming.value = true
  abortController.value = ctrl
  activityEvents.value = run.activityEvents
  userScrolledUp.value = false
  scrollToBottom(true)

  const pushRunActivity = (kind: ActivityEventItem['kind'], label: string, detail?: string, status?: ActivityEventItem['status']) => {
    run.activityEvents.push({
      id: `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
      kind,
      label,
      detail,
      status,
      timestamp: new Date().toISOString(),
    })
  }

  const builtinAllowed = builtinTools
    .filter(t => (builtinToolPolicies.value[t.key] ?? 'off') !== 'off')
    .map((t) => {
      const configured = builtinToolPolicies.value[t.key] ?? 'ask'
      const effectivePolicy = configured === 'ask' && chatSessionApprovedTools.value[`${t.serverId}::${t.toolName}`]
        ? 'allow'
        : configured
      return {
        server_id: t.serverId,
        tool_name: t.toolName,
        connector_id: t.connectorId,
        policy: effectivePolicy,
      }
    })
  const mcpAllowed = selectedToolKeys.value
    .map(k => mcpAvailableTools.value.find(t => t.key === k))
    .filter((t): t is NonNullable<typeof t> => Boolean(t))
    .map(t => ({
      server_id: t.serverId,
      tool_name: t.toolName,
      connector_id: t.connectorId,
      policy: 'allow',
    }))
  const allowedTools = [...builtinAllowed, ...mcpAllowed]

  const endpoint = initialConvId && !unsavedSession.value
    ? `/v1/chat/conversations/${encodeURIComponent(initialConvId)}/messages`
    : '/v1/chat/stream'

  const body: Record<string, unknown> = {
    project_id: activeProjectId.value || undefined,
    conversation_id: initialConvId || undefined,
    turn_id: turnId,
    connector_id: selectedConnectorId.value,
    model: selectedModel.value,
    content,
    attachments: attachmentsToSend,
    allowed_tools: allowedTools,
    follow_discovered_mcp_policies: followDiscoveredMCPPolicies.value,
    context_mode: contextMode.value,
    context_max_tokens: contextMaxTokens.value,
    tool_budget: toolBudgetMode.value === 'inherit' ? undefined : toolBudgetMode.value === 'custom'
      ? { mode: 'custom', limits: { ...customToolLimits.value } }
      : { mode: toolBudgetMode.value },
    memory_recall_limit: memoryRecallLimit.value || undefined,
    compaction: effectiveCompaction.value,
    continuation_limit: continuationLimit.value,
    instruction_override: chatInstructionOverride.value.trim() || undefined,
    instructions_disabled: chatInstructionsDisabled.value,
    timezone: effectiveTimezone.value,
    truncate_from_message_id: opts?.truncateFromMessageId || undefined,
  }

  if (codingWorkspaceOpen.value && codingSession.value) {
    body.opencode_session = codingSession.value
  }
  if (turnReliabilityOverride.value.mode || turnReliabilityOverride.value.delivery) {
    body.reliability = {
      ...(turnReliabilityOverride.value.mode ? { mode: turnReliabilityOverride.value.mode } : {}),
      ...(turnReliabilityOverride.value.delivery ? { delivery: turnReliabilityOverride.value.delivery } : {}),
    }
  }
  if (ephemeralSkills.value.length > 0) {
    body.ephemeral_skills = ephemeralSkills.value
  }

  const canvasTarget = activeArtifact.value
    && canvasArtifactProjectId.value === activeProjectId.value
    && canvasSyncWithChat.value
    && activeArtifact.value.kind !== 'url'
    ? { id: activeArtifact.value.id, content: activeArtifact.value.content, projectId: activeProjectId.value }
    : null
  if (canvasTarget && activeArtifact.value) {
    body.active_document = {
      kind: activeArtifact.value.kind,
      language: activeArtifact.value.language || '',
      title: activeArtifact.value.title,
      file_path: activeArtifact.value.filePath || canvasFilePath.value || '',
      content: activeArtifact.value.content,
    }
  }

  if (isLocalOffline.value || unsavedSession.value) {
    body.ephemeral_messages = run.messages
      .slice(0, -2)
      .map(m => ({ role: m.role, content: m.content }))
  }

  const rekeyRunIfNeeded = (newConvId?: string, unsaved?: boolean) => {
    if (!newConvId || unsaved || run.conversationId === newConvId) return
    const wasViewing = isViewingRun()
    const oldKey = run.convKey
    run.conversationId = newConvId
    run.convKey = newConvId
    activeRuns[newConvId] = run
    if (oldKey !== newConvId) {
      delete activeRuns[oldKey]
    }
    if (wasViewing) {
      activeConversationId.value = newConvId
      saveLastConversationId(newConvId)
    }
  }

  let resumeServerTurn = false
  try {
    let sawFinal = false
    await api.streamSSE(
      endpoint,
      body,
      (ev) => {
        let payload: Record<string, any> = {}
        try {
          payload = JSON.parse(ev.data)
        } catch {
          payload = { text: ev.data }
        }

        if (ev.event === 'connection_selected') {
          rekeyRunIfNeeded(payload.conversation_id, Boolean(payload.unsaved))
          const conn = connectors.value.find(c => c.id === payload.connector_id)
          activeRoute.value = {
            connectorId: payload.connector_id || selectedConnectorId.value,
            connectorName: conn?.device_name || payload.connector_id || selectedConnectorId.value,
            model: payload.model || selectedModel.value,
          }
          if (payload.unsaved && isViewingRun()) {
            unsavedSession.value = true
          }
          const ctxSuffix = Number(payload.context_tokens) > 0 ? ` · ${formatCompactTokens(Number(payload.context_tokens))} ctx` : ''
          pushRunActivity('connection', 'Connected to model', `${activeRoute.value.connectorName} · ${activeRoute.value.model}${ctxSuffix}`, 'completed')
        } else if (ev.event === 'status') {
          pushRunActivity('status', String(payload.state || 'working').replace(/_/g, ' '), payload.detail, 'running')
        } else if (ev.event === 'activity_event') {
          appendActivityEvent(assistantMsg, payload)
        } else if (ev.event === 'text_delta') {
          if (payload.provisional) {
            assistantMsg.provisional = true
          }
          assistantMsg.content += String(payload.delta ?? payload.content ?? '')
          if (isViewingRun()) {
            scrollToBottom()
          }
        } else if (ev.event === 'tool_availability') {
          lastToolAvailability.value = {
            reason: String(payload.reason || 'not_requested'),
            detail: payload.detail ? String(payload.detail) : undefined,
            exposed_count: Number(payload.exposed_count || 0),
          }
        } else if (ev.event === 'verification_started') {
          pushRunActivity('verification', `Verifying response (${payload.mode || 'managed'})`, undefined, 'running')
        } else if (ev.event === 'verification_check') {
          const checkStatus = payload.status === 'failed' || payload.status === 'error' ? 'failed' : 'completed'
          pushRunActivity('verification', `Check ${payload.validator || 'validator'}: ${payload.status || 'done'}`, payload.error_code ? String(payload.error_code) : undefined, checkStatus)
        } else if (ev.event === 'repair_started') {
          pushRunActivity('repair', `Repairing response (attempt ${payload.attempt || 1})`, payload.model ? String(payload.model) : undefined, 'running')
        } else if (ev.event === 'response_replaced') {
          assistantMsg.provisional = false
          assistantMsg.content = String(payload.content ?? '')
          pushRunActivity('verification', 'Response updated after verification', payload.reason ? String(payload.reason) : undefined, 'completed')
          if (isViewingRun()) {
            scrollToBottom()
          }
        } else if (ev.event === 'verification_finished') {
          const finStatus = payload.outcome === 'rejected' || payload.outcome === 'error' ? 'failed' : 'completed'
          pushRunActivity('verification', `Verification ${payload.outcome || 'finished'}`, payload.error_code ? String(payload.error_code) : undefined, finStatus)
        } else if (ev.event === 'tool_approval_required') {
          const convId = String(
            payload.conversation_id
            || (run.convKey && !run.convKey.startsWith('draft-') ? run.convKey : '')
            || activeConversationId.value
            || '',
          )
          showApproval(convId, payload)
          pushRunActivity('status', `Waiting for approval: ${payload.tool_name}`, undefined, 'running')
        } else if (ev.event === 'sandbox_run') {
          const callId = String(payload.call_id || '')
          if (callId) {
            assistantMsg.sandbox_runs ||= []
            let run = assistantMsg.sandbox_runs.find(item => item.call_id === callId)
            if (!run) {
              run = { call_id: callId, runtime: String(payload.runtime || ''), connector_id: String(payload.connector_id || ''), command: Array.isArray(payload.command) ? payload.command.map(String) : [], code: String(payload.code || ''), stdout: '', stderr: '', saved_files: [], state: 'preparing' }
              assistantMsg.sandbox_runs.push(run)
            }
            run.state = String(payload.state || run.state)
            if (payload.job_id) run.job_id = String(payload.job_id)
            if (payload.source_file) run.source_file = String(payload.source_file)
            if (payload.state === 'stdout') run.stdout += String(payload.data || '')
            if (payload.state === 'stderr') run.stderr += String(payload.data || '')
            if (payload.state === 'error') run.stderr += String(payload.data || '')
            if (Array.isArray(payload.saved_files)) run.saved_files = payload.saved_files.map(String)
            if (typeof payload.exit_code === 'number') run.exit_code = payload.exit_code
          }
        } else if (ev.event === 'tool_execution_stats') {
          if (payload.stats) {
            assistantMsg.tool_execution = payload.stats
            const used = Number(payload.stats.context_used_tokens || 0)
            const limit = Number(payload.stats.context_limit_tokens || 0)
            if (isViewingRun() && limit > 0) {
              serverContextUsage.value = {
                ...serverContextUsage.value,
                used_tokens: used,
                limit_tokens: limit,
                percent: Math.min(100, Math.round(used * 100 / limit)),
                available_tokens: Math.max(0, limit - used),
                source: 'estimated',
              }
            }
          }
        } else if (ev.event === 'tool_started') {
          clearApproval(String(payload.call_id || ''), run.convKey)
          const callId = String(payload.call_id || '')
          if (!assistantMsg.tool_calls?.some(tc => tc.call_id === callId)) {
            assistantMsg.tool_calls?.push({
              call_id: callId,
              server_id: payload.server_id || '',
              tool_name: payload.tool_name || '',
              connector_id: payload.connector_id,
              status: 'started',
            })
          }
          if (!run.activityEvents.some(item => item.operation_id === callId && item.kind === 'tool')) {
            run.activityEvents.push({
              id: callId || `${Date.now()}-tool`,
              operation_id: callId,
              kind: 'tool',
              label: `Calling tool ${payload.server_id}/${payload.tool_name}`,
              status: 'running',
              timestamp: new Date().toISOString(),
            })
          }
        } else if (ev.event === 'tool_finished' || ev.event === 'tool_failed') {
          const failed = ev.event === 'tool_failed'
          if (payload.server_id === 'lma_opencode') codingRefreshKey.value++
          const existing = assistantMsg.tool_calls?.find(
            tc => tc.call_id === payload.call_id,
          )
          if (existing?.status === 'started') {
            existing.status = failed ? 'failed' : 'finished'
            existing.summary = payload.error || payload.summary
            existing.artifact_id = payload.artifact_id
            existing.ui_format = payload.ui_format
          } else if (!existing) {
            assistantMsg.tool_calls?.push({
              call_id: String(payload.call_id || ''),
              server_id: payload.server_id || '',
              tool_name: payload.tool_name || '',
              connector_id: payload.connector_id,
              status: failed ? 'failed' : 'finished',
              summary: payload.error || payload.summary,
              artifact_id: payload.artifact_id,
              ui_format: payload.ui_format,
            })
          }
          const callId = String(payload.call_id || '')
          const activity = run.activityEvents.find(item => item.operation_id === callId && item.kind === 'tool')
          if (activity?.status === 'running') {
            activity.label = failed ? `Tool failed: ${payload.tool_name}` : `Tool finished: ${payload.tool_name}`
            activity.detail = payload.error
            activity.status = failed ? 'failed' : 'completed'
          } else if (!activity) {
            run.activityEvents.push({
              id: callId || `${Date.now()}-tool`,
              operation_id: callId,
              kind: 'tool',
              label: failed ? `Tool failed: ${payload.tool_name}` : `Tool finished: ${payload.tool_name}`,
              detail: payload.error,
              status: failed ? 'failed' : 'completed',
              timestamp: new Date().toISOString(),
            })
          }
        } else if (ev.event === 'widget_block') {
          const block = payload.block as WidgetBlock | undefined
          if (block?.instance_id && block.connector_id && block.plugin_id && block.widget_id) {
            if (!assistantMsg.widget_blocks) assistantMsg.widget_blocks = []
            if (!assistantMsg.widget_blocks.some(item => item.instance_id === block.instance_id)) assistantMsg.widget_blocks.push(block)
          }
        } else if (ev.event === 'composed_ui') {
          const block = payload.block as import('~/types/api').ComposedUIBlock | undefined
          if (block?.id && Array.isArray(block.components)) {
            if (!assistantMsg.composed_ui) assistantMsg.composed_ui = []
            if (!assistantMsg.composed_ui.some(item => item.id === block.id)) assistantMsg.composed_ui.push(block)
          }
        } else if (ev.event === 'plugin_suggestions') {
          const list = Array.isArray(payload.plugins) ? (payload.plugins as ChatPluginSuggestion[]) : []
          if (list.length > 0) {
            if (!assistantMsg.plugin_suggestions) assistantMsg.plugin_suggestions = []
            assistantMsg.plugin_suggestions.push({
              query: typeof payload.query === 'string' ? payload.query : '',
              plugins: list,
            })
            pushRunActivity('status', `Suggested ${list.length} plugin${list.length === 1 ? '' : 's'} from store`, undefined, 'completed')
          }
        } else if (ev.event === 'plugin_draft') {
          if (payload.draft) {
            const draft = payload.draft as ChatPluginDraft
            if (!assistantMsg.plugin_drafts) assistantMsg.plugin_drafts = []
            const existingIdx = assistantMsg.plugin_drafts.findIndex((d: ChatPluginDraft) => d.slug === draft.slug)
            if (existingIdx >= 0) {
              assistantMsg.plugin_drafts[existingIdx] = draft
            } else {
              assistantMsg.plugin_drafts.push(draft)
            }
            if (activeArtifact.value?.id === `plugin-draft:${draft.slug}`) {
              updateArtifactContent(draft.yaml_manifest, false)
            } else {
              openArtifact({ id: `plugin-draft:${draft.slug}`, kind: 'code', language: 'yaml', title: `${draft.slug || 'plugin'}.yaml`, content: draft.yaml_manifest })
            }
            void savePluginDraftToDefaultFiles(draft)
            pushRunActivity(
              'status',
              draft.verification?.ok ? `Drafted plugin "${draft.name || draft.slug}"` : `Draft "${draft.slug}" needs validation fixes`,
              undefined,
              draft.verification?.ok ? 'completed' : 'failed',
            )
          }
        } else if (ev.event === 'compaction') {
          const cpStatus = payload.status === 'failed'
            ? 'failed'
            : payload.status === 'running'
              ? 'running'
              : 'completed'
          pushRunActivity('compaction', `Context compaction ${cpStatus}`, payload.error, cpStatus)
          if (payload.checkpoint) {
            run.checkpoints.push(payload.checkpoint)
          } else if (cpStatus === 'failed') {
            run.checkpoints.push({
              id: `cp-err-${Date.now()}`,
              conversation_id: run.conversationId,
              revision: run.checkpoints.length + 1,
              trigger: 'auto',
              status: 'failed',
              covered_until_message_id: '',
              summary: '',
              error: payload.error || 'Automatic compaction failed',
              created_at: new Date().toISOString(),
            })
          }
        } else if (ev.event === 'memory') {
          const count = Number(payload.count || 0)
          if (count > 0) {
            const cur = turnMemorySummary[assistantMsg.id] ?? { recalledCount: 0, savedCount: 0, savedStatus: 'candidate' }
            if (payload.action === 'recalled') {
              cur.recalledCount = count
              pushRunActivity('status', `Recalled ${count} ${count === 1 ? 'memory' : 'memories'}`, undefined, 'completed')
            } else if (payload.action === 'saved') {
              cur.savedCount += count
              cur.savedStatus = String(payload.status || 'candidate')
              const label = cur.savedStatus === 'confirmed'
                ? `Saved ${count} ${count === 1 ? 'memory' : 'memories'}`
                : `Saved ${count} memory ${count === 1 ? 'candidate' : 'candidates'} for review`
              pushRunActivity('status', label, undefined, 'completed')
            }
            turnMemorySummary[assistantMsg.id] = cur
          }
        } else if (ev.event === 'cancelled') {
          assistantMsg.interrupted = true
          pushRunActivity('cancelled', 'Generation stopped by user', undefined, 'completed')
        } else if (ev.event === 'error') {
          const errText = payload.error || payload.message || 'Streaming error'
          pushRunActivity('error', 'Error', errText, 'failed')
          assistantMsg.interrupted = true
          if (!assistantMsg.content) {
            failedTurnPrompts[assistantMsg.id] = { prompt: content, error: errText }
          }
        } else if (ev.event === 'final') {
          sawFinal = true
          if (codingWorkspaceOpen.value) codingRefreshKey.value++
          if (payload.message?.content !== undefined) {
            assistantMsg.content = String(payload.message.content)
          }
          if (Array.isArray(payload.message?.widget_blocks)) assistantMsg.widget_blocks = payload.message.widget_blocks as WidgetBlock[]
          if (Array.isArray(payload.message?.composed_ui)) assistantMsg.composed_ui = payload.message.composed_ui as import('~/types/api').ComposedUIBlock[]
          assistantMsg.provisional = false
          if (payload.reliability || payload.message?.reliability) {
            assistantMsg.reliability = payload.reliability || payload.message.reliability
          }
          if (payload.tool_execution || payload.message?.tool_execution) {
            assistantMsg.tool_execution = payload.tool_execution || payload.message.tool_execution
          }
          assistantMsg.interrupted = Boolean(payload.interrupted)
          assistantMsg.interrupt_reason = String(payload.message?.interrupt_reason || '')
          rekeyRunIfNeeded(payload.conversation_id, Boolean(payload.unsaved))
          const doneConvId = String(payload.conversation_id || activeConversationId.value || '')
          clearConversationApprovals(doneConvId)
          delete approvalPrompts[doneConvId]
          const doneTitle = conversations.value.find(c => c.id === doneConvId)?.title
          notifyReplyFinished(doneConvId, doneTitle)
          if (payload.unsaved && isViewingRun()) {
            unsavedSession.value = true
          }
          if (isViewingRun() && assistantMsg.content) {
            syncCanvasFromAssistantReply(assistantMsg.content, canvasTarget)
          }
          if (payload.metrics || payload.tokens_per_second !== undefined) {
            assistantMsg.metrics = payload.metrics ?? {
              tokens_per_second: payload.tokens_per_second,
              eval_count: payload.eval_count,
              prompt_eval_count: payload.prompt_eval_count,
              rolling_avg_tps: payload.rolling_avg_tps,
              rolling_sample_count: payload.rolling_sample_count,
            }
          }
          if (payload.actual_route) {
            assistantMsg.actual_route = payload.actual_route
          }
          if (payload.tool_limit_reached) {
            assistantMsg.tool_limit_reached = true
          }
          if (payload.memory_summary) {
            const ms = payload.memory_summary
            const recalled = Number(ms.recalled_count || 0)
            const saved = Number(ms.saved_count || 0)
            if (recalled > 0 || saved > 0) {
              turnMemorySummary[assistantMsg.id] = {
                recalledCount: recalled,
                savedCount: saved,
                savedStatus: String(ms.saved_status || 'candidate'),
              }
            }
          }
          if (payload.context_usage && isViewingRun()) {
            serverContextUsage.value = payload.context_usage
          }
          if (payload.tool_execution && isViewingRun()) {
            const stats = payload.tool_execution
            const limits = stats.limits || {}
            const retrievedKiB = (Number(stats.retrieved_bytes || 0) / 1024).toFixed(1)
            pushRunActivity(
              'status',
              `Tool calls: ${stats.calls || 0}/${limits.max_calls || 0} · Rounds: ${stats.rounds || 0}/${limits.max_rounds || 0}`,
              `Current prompt: ${Number(stats.context_used_tokens || 0).toLocaleString()}/${Number(stats.context_limit_tokens || 0).toLocaleString()} tokens · Retrieved: ${retrievedKiB} KiB · Tool output used: ${Number(stats.inline_tokens || 0).toLocaleString()}/${Number(limits.max_inline_tokens || 0).toLocaleString()} tokens this turn`,
              stats.exhausted ? 'failed' : 'completed',
            )
          }
          if (payload.tool_limit_reached) {
            pushRunActivity('status', 'Tool budget exhausted; work may be incomplete', undefined, 'failed')
          } else if (!assistantMsg.interrupted) {
            pushRunActivity('status', 'Completed', undefined, 'completed')
          }
        }
      },
      ctrl.signal,
    )

    if (!sawFinal) {
      if (run.conversationId && !unsavedSession.value) {
        try {
          const act = await api.request<{ running?: boolean }>(
            `/v1/chat/conversations/${encodeURIComponent(run.conversationId)}/active`,
          )
          resumeServerTurn = Boolean(act.running)
        } catch {
          // Status can be checked again when the page becomes visible.
        }
      }
      if (resumeServerTurn) {
        if (isViewingRun()) setTimeout(() => void watchSharedConversation(run.conversationId, true), 0)
      } else {
        assistantMsg.interrupted = true
        assistantMsg.interrupt_reason = 'stream_disconnected'
        const errText = 'The connection closed before the response finished. Retry the message.'
        pushRunActivity('error', 'Stream disconnected', errText, 'failed')
        if (!assistantMsg.content) failedTurnPrompts[assistantMsg.id] = { prompt: content, error: errText }
      }
    } else if (assistantMsg.interrupted && !assistantMsg.content && !failedTurnPrompts[assistantMsg.id]) {
      failedTurnPrompts[assistantMsg.id] = { prompt: content, error: 'The model did not return an answer. Retry the message.' }
    }

    if (!unsavedSession.value) {
      await loadConversations()
    }
    if (isViewingRun() && activeConversationId.value) await loadPersistedQueue(activeConversationId.value)
  } catch (e) {
    const errName = (e as Error)?.name || ''
    const errMsg = e instanceof Error ? e.message : String(e)
    const isNetworkDrop = errName !== 'AbortError'
      && (document.visibilityState === 'hidden'
        || /network|failed to fetch|load failed|input stream|body stream|stream|connection|reset|closed|timeout/i.test(errMsg))

    if (isNetworkDrop && run.conversationId && !unsavedSession.value) {
      // Phone locked or tab backgrounded dropped the SSE socket, while the server turn continues in the background.
      // Quietly re-check server status instead of pausing the queue or showing a false error!
      const convId = run.conversationId
      try {
        const act = await api.request<{ running?: boolean }>(
          `/v1/chat/conversations/${encodeURIComponent(convId)}/active`,
        )
        resumeServerTurn = Boolean(act.running)
        if (activeConversationId.value === convId) {
          if (resumeServerTurn) setTimeout(() => void watchSharedConversation(convId, true), 0)
          else await openConversation(convId)
        }
      } catch {
        // Will resync automatically on visibilitychange when user returns.
      }
    } else {
      if (isViewingRun() && activeConversationId.value) void loadPersistedQueue(activeConversationId.value)
      if (errName !== 'AbortError') {
        pushRunActivity('error', 'Stream failed', errMsg, 'failed')
        assistantMsg.interrupted = true
        if (!assistantMsg.content) {
          failedTurnPrompts[assistantMsg.id] = { prompt: content, error: errMsg }
        }
        toast.add({
          title: 'Chat stream error',
          description: errMsg,
          color: 'error',
        })
      }
    }
  } finally {
    run.streaming = false
    if (run.convKey && !resumeServerTurn) {
      clearConversationApprovals(run.convKey)
      delete approvalPrompts[run.convKey]
    }
    if (activeRuns[run.convKey] === run) {
      delete activeRuns[run.convKey]
    }
    if (isViewingRun()) {
      streaming.value = false
      abortController.value = null
      activeTurnId.value = ''
      if (!resumeServerTurn) pendingToolApproval.value = null
    }
  }
}

function retryFailedTurn(assistantMsgId: string) {
  if (streaming.value) return
  let truncateFromId: string | undefined
  const idx = messages.value.findIndex(m => m.id === assistantMsgId)
  if (idx < 1 || messages.value[idx - 1]?.role !== 'user') return
  const userMessage = messages.value[idx - 1]!
  const prompt = failedTurnPrompts[assistantMsgId]?.prompt || userMessage.content
  if (!prompt) return
  truncateFromId = userMessage.id.startsWith('local-') && userMessage.turn_id
    ? `u-${userMessage.turn_id}`
    : userMessage.id
  // Replace the failed turn, including its user message, in local and persisted history.
  messages.value.splice(idx - 1)
  delete failedTurnPrompts[assistantMsgId]
  void sendMessage(prompt, { truncateFromMessageId: truncateFromId })
}

async function stopGeneration() {
  const turn = activeTurnId.value
  abortController.value?.abort()
  if (turn) {
    try {
      await api.request(`/v1/chat/turns/${encodeURIComponent(turn)}/cancel`, { method: 'POST' })
    } catch {
      // Upstream already aborted.
    }
  }
}

// The server owns follow-up order and delivery; this state is a view of its queue.
const chatComposerRef = ref<{ restoreDraft: (text: string) => void } | null>(null)

async function queueFollowUp(content: string) {
  const convId = activeConversationId.value
  if (!convId || unsavedSession.value || isLocalOffline.value) {
    chatComposerRef.value?.restoreDraft(content)
    toast.add({ title: 'Follow-up queue unavailable', description: 'Save this conversation when storage is online to queue messages.', color: 'warning' })
    return
  }
  const optimisticId = `pending-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`
  pendingFollowUps.value = [...pendingFollowUps.value, {
    id: optimisticId,
    content,
    attachments: [...draftAttachments.value],
    status: 'waiting',
    position: pendingFollowUps.value.length + 1,
    createdAt: new Date().toISOString(),
  }]
  followUpPostsInFlight.value++
  try {
    const queued = await api.request<PendingFollowUp>(`/v1/chat/conversations/${encodeURIComponent(convId)}/queue`, {
      method: 'POST',
      body: {
        project_id: activeProjectId.value || undefined,
        content,
        attachments: draftAttachments.value,
        connector_id: selectedConnectorId.value,
        model: selectedModel.value,
      },
    })
    draftAttachments.value = []
    if (activeConversationId.value === convId) {
      pendingFollowUps.value = pendingFollowUps.value.map(item => item.id === optimisticId ? queued : item)
      window.setTimeout(() => { void loadPersistedQueue(convId) }, 350)
    }
  } catch (e) {
    pendingFollowUps.value = pendingFollowUps.value.filter(item => item.id !== optimisticId)
    chatComposerRef.value?.restoreDraft(content)
    toast.add({ title: 'Could not queue follow-up', description: e instanceof Error ? e.message : String(e), color: 'error' })
  } finally {
    followUpPostsInFlight.value--
  }
}

async function pauseFollowUpQueue() {
  if (!activeConversationId.value || unsavedSession.value) return
  await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue/pause`, { method: 'POST' })
  await loadPersistedQueue(activeConversationId.value)
}

async function resumeFollowUpQueue() {
  if (!activeConversationId.value || unsavedSession.value) return
  await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue/resume`, { method: 'POST' })
  await loadPersistedQueue(activeConversationId.value)
}

async function clearFollowUpQueue() {
  if (!activeConversationId.value || unsavedSession.value) return
  await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue`, { method: 'DELETE' })
  await loadPersistedQueue(activeConversationId.value)
}

async function updateFollowUp(id: string, content: string) {
  if (!activeConversationId.value || unsavedSession.value) return
  await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue/${encodeURIComponent(id)}`, {
    method: 'PUT', body: { content },
  })
  await loadPersistedQueue(activeConversationId.value)
}

async function removeFollowUp(id: string) {
  if (!activeConversationId.value || unsavedSession.value) return
  await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue/${encodeURIComponent(id)}`, { method: 'DELETE' })
  await loadPersistedQueue(activeConversationId.value)
}

async function moveFollowUp(index: number, direction: -1 | 1) {
  const target = index + direction
  if (target < 0 || target >= pendingFollowUps.value.length) return
  const moved = pendingFollowUps.value[index]
  const neighbor = pendingFollowUps.value[target]
  if (!moved || !neighbor || !activeConversationId.value) return
  await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue/${encodeURIComponent(moved.id)}`, {
    method: 'PUT', body: { position: neighbor.position },
  })
  await api.request(`/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/queue/${encodeURIComponent(neighbor.id)}`, {
    method: 'PUT', body: { position: moved.position },
  })
  await loadPersistedQueue(activeConversationId.value)
}

// Manual compaction preview & apply
async function openCompactPreview() {
  if (!activeConversationId.value) {
    toast.add({ title: 'Save or start a persisted conversation before compacting', color: 'warning' })
    return
  }
  compactModalOpen.value = true
  compactLoading.value = true
  compactPreview.value = null
  try {
    compactPreview.value = await api.request(
      `/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/compact/preview`,
      {
        method: 'POST',
        body: { project_id: activeProjectId.value || undefined, keep_recent: 4 },
      },
    )
  } catch (e) {
    const parsed = extractApiError(e)
    if (parsed.code === 'nothing_to_compact') {
      toast.add({
        title: 'Nothing to compact yet',
        description: parsed.message,
        color: 'warning',
      })
    } else {
      toast.add({ title: 'Compaction preview failed', description: parsed.message, color: 'error' })
    }
    compactModalOpen.value = false
  } finally {
    compactLoading.value = false
  }
}

async function applyCompact() {
  if (!activeConversationId.value || !compactPreview.value) return
  compactApplying.value = true
  try {
    const res = await api.request<{ checkpoint?: CompactionCheckpoint }>(
      `/v1/chat/conversations/${encodeURIComponent(activeConversationId.value)}/compact/apply`,
      {
        method: 'POST',
        body: {
          project_id: activeProjectId.value || undefined,
          covered_until_message_id: compactPreview.value.covered_until_message_id,
          summary: compactPreview.value.proposed_summary,
          model: selectedModel.value,
          connector_id: selectedConnectorId.value,
        },
      },
    )
    if (res.checkpoint) {
      checkpoints.value.push(res.checkpoint)
    } else {
      await openConversation(activeConversationId.value)
    }
    compactModalOpen.value = false
    toast.add({ title: 'Compaction checkpoint saved', color: 'success' })
  } catch (e) {
    const parsed = extractApiError(e)
    toast.add({ title: 'Compaction apply failed', description: parsed.message, color: 'error' })
  } finally {
    compactApplying.value = false
  }
}

// Save recovered unsaved browser session after local data store reconnects
async function saveRecoveredUnsavedSession() {
  savingUnsaved.value = true
  try {
    const created = await api.request<ConversationSummary>('/v1/chat/conversations', {
      method: 'POST',
      body: {
        project_id: activeProjectId.value || undefined,
        title: messages.value[0]?.content.slice(0, 48) || 'Recovered session',
        model: selectedModel.value,
        connector_id: selectedConnectorId.value,
      },
    })
    activeConversationId.value = created.id
    saveLastConversationId(created.id)
    unsavedSession.value = false
    await loadConversations()
    toast.add({ title: 'Session saved to local data store', color: 'success' })
  } catch (e) {
    toast.add({ title: 'Could not save session', description: String(e), color: 'error' })
  } finally {
    savingUnsaved.value = false
  }
}

watch(selectedConnectorId, (id) => {
  serverContextUsage.value = null
  loadModelsForConnector(id)
})

const onlineConnectorSignature = computed(() =>
  onlineConnectors.value
    .map(c => `${c.id}:${c.capabilities?.ollama?.models?.length ?? 0}:${(c.capabilities?.ollama?.running_models ?? []).map(r => r.name).join(',')}`)
    .join('|'),
)

watch(onlineConnectorSignature, () => {
  loadModelsForConnector(selectedConnectorId.value)
})

watch(selectedModel, () => {
  serverContextUsage.value = null
  lastToolAvailability.value = null
  refreshRoutePreview()
})

// Per-project MCP tool preset persistence + message actions (Copy / Regenerate / Edit & Resend)
function loadProjectToolPreset(projectId: string) {
  if (!import.meta.client || !projectId) return
  selectedToolKeys.value = []
  try {
    const raw = localStorage.getItem(`lma-project-tools:${projectId}`)
    if (raw) {
      const parsed = JSON.parse(raw)
      if (Array.isArray(parsed)) {
        selectedToolKeys.value = parsed.filter((x): x is string => typeof x === 'string')
      }
    }
  } catch {
    // Ignore storage failures.
  }
}

watch(selectedToolKeys, (keys) => {
  if (!import.meta.client || !activeProjectId.value) return
  try {
    localStorage.setItem(`lma-project-tools:${activeProjectId.value}`, JSON.stringify(keys))
  } catch {
    // Ignore storage failures.
  }
}, { deep: true })

watch(followDiscoveredMCPPolicies, (enabled) => {
  if (!import.meta.client) return
  try {
    localStorage.setItem('lma-follow-discovered-mcp-policies', enabled ? '1' : '0')
  } catch {
    // Ignore storage failures.
  }
})

async function copyMessageContent(content: string) {
  try {
    await navigator.clipboard.writeText(content)
    toast.add({ title: 'Copied message Markdown', color: 'success' })
  } catch {
    toast.add({ title: 'Copy failed', color: 'warning' })
  }
}

function regenerateFromAssistant(msgIndex: number) {
  if (streaming.value) return
  for (let i = msgIndex - 1; i >= 0; i--) {
    const prev = messages.value[i]
    if (prev && prev.role === 'user' && prev.content.trim()) {
      const prompt = prev.content
      const truncateFromId = prev.id
      messages.value.splice(i)
      void sendMessage(prompt, { truncateFromMessageId: truncateFromId })
      return
    }
  }
}

const editingUserMsgId = ref<string | null>(null)
const editingUserText = ref('')

function startEditUserMessage(msg: ChatMessage) {
  editingUserMsgId.value = msg.id
  editingUserText.value = msg.content
}

function resendEditedUserMessage() {
  const targetId = editingUserMsgId.value
  const next = editingUserText.value.trim()
  editingUserMsgId.value = null
  editingUserText.value = ''
  if (!next || streaming.value) return
  let truncateFromId: string | undefined
  if (targetId) {
    const idx = messages.value.findIndex(m => m.id === targetId)
    if (idx >= 0) {
      truncateFromId = messages.value[idx]?.id
      messages.value.splice(idx)
    }
  }
  void sendMessage(next, { truncateFromMessageId: truncateFromId })
}

watch(activeProjectId, (id) => {
  userPickedModel.value = false
  startNewChat()
  loadConversations()
  syncPresence()
  if (id) loadProjectToolPreset(id)
  if (projectAllowedMCPSet.value.size > 0) {
    selectedToolKeys.value = selectedToolKeys.value.filter((k) => {
      if (!k.startsWith('mcp::')) return true
      const sid = (k.split('::')[1] || '').trim().toLowerCase()
      return projectAllowedMCPSet.value.has(sid)
    })
  }
  applyPreferredDefaultModel()
})

watch(activeProject, () => {
  if (projectAllowedMCPSet.value.size > 0) {
    selectedToolKeys.value = selectedToolKeys.value.filter((k) => {
      if (!k.startsWith('mcp::')) return true
      const sid = (k.split('::')[1] || '').trim().toLowerCase()
      return projectAllowedMCPSet.value.has(sid)
    })
  }
  applyPreferredDefaultModel()
})

watch([activeConversationId, streaming, hideMyPresence], () => {
  syncPresence()
})

function handleTabReturn() {
  if (document.visibilityState === 'visible') {
    markUserActive()
    void refreshConversationsQuietly(true)
    syncPresence()
  } else {
    // Immediately report idle when leaving the tab so shared workspace members see Inactive.
    syncPresence()
  }
}

onBeforeUnmount(() => {
  if (presenceTimer) clearInterval(presenceTimer)
  if (followUpRefreshTimer) clearInterval(followUpRefreshTimer)
  if (import.meta.client) {
    document.removeEventListener('visibilitychange', handleTabReturn)
    window.removeEventListener('focus', handleTabReturn)
    window.removeEventListener('pointerdown', markUserActive)
    window.removeEventListener('keydown', markUserActive)
    wideScreenMql?.removeEventListener('change', onWideScreenChange)
  }
})

onMounted(async () => {
  if (import.meta.client) {
    wideScreenMql = window.matchMedia('(min-width: 1280px)')
    isWideScreen.value = wideScreenMql.matches
    wideScreenMql.addEventListener('change', onWideScreenChange)
    try {
      const saved = localStorage.getItem(BUILTIN_POLICY_STORAGE_KEY)
      if (saved) {
        const parsed = JSON.parse(saved)
        if (parsed && typeof parsed === 'object') {
          builtinToolPolicies.value = { ...defaultBuiltinPolicies, ...parsed }
        }
      }
    } catch {
      // Ignore malformed stored policies.
    }
  }
  await Promise.allSettled([refreshConnectors(), refreshWorkspaces(), loadMetadata(), refreshPreferences(), loadUserFilePrefs(), fetchReliabilityPrefs(activeProjectId.value || undefined)])
  await loadConversations()
  void reconcileStalePendingApprovals()
  await syncPresence()
  if (import.meta.client) {
    document.addEventListener('visibilitychange', handleTabReturn)
    window.addEventListener('focus', handleTabReturn)
    window.addEventListener('pointerdown', markUserActive, { passive: true })
    window.addEventListener('keydown', markUserActive, { passive: true })
    presenceTimer = setInterval(() => {
      syncPresence()
      if (document.visibilityState === 'visible' && !streaming.value) {
        refreshConversationsQuietly()
      }
    }, 15000)
    followUpRefreshTimer = setInterval(() => {
      if (document.visibilityState === 'visible' && activeConversationId.value && (pendingFollowUps.value.length > 0 || followUpSending.value)) {
        void loadPersistedQueue(activeConversationId.value)
      }
    }, 2000)
  }

  if (preferredConnectorId.value && onlineConnectors.value.some(c => c.id === preferredConnectorId.value)) {
    selectedConnectorId.value = preferredConnectorId.value
  } else if (!selectedConnectorId.value && onlineConnectors.value.length > 0) {
    selectedConnectorId.value = onlineConnectors.value[0]?.id ?? ''
  }
  await loadModelsForConnector(selectedConnectorId.value)

  if (import.meta.client) {
    try {
      webPreviewsEnabled.value = localStorage.getItem('lma-web-previews') === '1'
      followDiscoveredMCPPolicies.value = localStorage.getItem('lma-follow-discovered-mcp-policies') === '1'
      const savedContext = JSON.parse(localStorage.getItem('lma-chat-context') || '{}')
      if (['default', 'auto', 'fixed'].includes(savedContext.mode)) contextMode.value = savedContext.mode
      if ([0, ...contextChoices].includes(Number(savedContext.max))) contextMaxTokens.value = Number(savedContext.max)
      if ([0, 1, 2, 3].includes(Number(savedContext.continuations))) continuationLimit.value = Number(savedContext.continuations)
      const savedBudgets = JSON.parse(localStorage.getItem('lma-chat-budgets') || '{}')
      if (['inherit', 'automatic', 'conservative', 'extended', 'custom'].includes(savedBudgets.mode)) toolBudgetMode.value = savedBudgets.mode
      if (savedBudgets.limits && typeof savedBudgets.limits === 'object') {
        for (const key of Object.keys(defaultCustomToolLimits) as Array<keyof typeof defaultCustomToolLimits>) {
          const value = Number(savedBudgets.limits[key])
          if (Number.isSafeInteger(value) && value > 0) customToolLimits.value[key] = value
        }
      }
      if (Number.isSafeInteger(savedBudgets.memoryRecallLimit) && savedBudgets.memoryRecallLimit >= 0 && savedBudgets.memoryRecallLimit <= 32) memoryRecallLimit.value = savedBudgets.memoryRecallLimit
      const savedCompaction = JSON.parse(localStorage.getItem('lma-compaction-settings') || '{}')
      globalCompaction.value = savedCompaction.global || {}
      modelCompaction.value = savedCompaction.models || {}
      loadCompactionDraft()
    } catch {
      // ignore
    }
  }

  // Handle "Try in Chat" and notification deep links (/?prompt=...&plugin=...&connector=... or /?conversation=...)
  initNotifications()
  const route = useRoute()
  const router = useRouter()
  const qConversation = typeof route.query.conversation === 'string' ? route.query.conversation.trim() : ''
  const qPrompt = typeof route.query.prompt === 'string' ? route.query.prompt.trim() : ''
  const qPlugin = typeof route.query.plugin === 'string' ? route.query.plugin.trim() : ''
  const qConnector = typeof route.query.connector === 'string' ? route.query.connector.trim() : ''
  if (route.query.code === '1') codingWorkspaceOpen.value = true
  if (qConversation) {
    await openConversation(qConversation)
    void router.replace({ query: {} })
  } else if (qPrompt || qPlugin) {
    startNewChat()
    if (qConnector && onlineConnectors.value.some(c => c.id === qConnector)) {
      selectedConnectorId.value = qConnector
      await loadModelsForConnector(qConnector)
    }
    if (qPlugin) {
      const matchingKeys: string[] = []
      for (const srv of mcpServers.value) {
        const sid = srv.server_id || srv.id || srv.name
        if (sid.toLowerCase() === qPlugin.toLowerCase()) {
          for (const t of srv.tools ?? []) {
            matchingKeys.push(`mcp::${sid}::${t.name}`)
          }
        }
      }
      if (matchingKeys.length > 0) {
        const merged = new Set([...selectedToolKeys.value, ...matchingKeys])
        selectedToolKeys.value = Array.from(merged)
      }
    }
    if (qPrompt) {
      prefillPrompt.value = qPrompt
    }
    void router.replace({ query: {} })
  } else {
    const lastConvId = getLastConversationId()
    if (lastConvId && conversations.value.some(c => c.id === lastConvId)) {
      await openConversation(lastConvId)
    }
  }

  // Pick up file attached from /files browser if present.
  const pendingAttach = useState<ConnectorFileEntry | null>('lma-pending-file-attach', () => null)
  if (pendingAttach.value) {
    draftAttachments.value.push({
      file_id: pendingAttach.value.id,
      connector_id: pendingAttach.value.connector_id,
      name: pendingAttach.value.name,
      content_type: pendingAttach.value.content_type || 'application/octet-stream',
      size_bytes: pendingAttach.value.size_bytes,
      path: pendingAttach.value.path,
      auth_state: 'permitted',
    })
    pendingAttach.value = null
  }
})
</script>

<template>
  <div class="h-[calc(100dvh-3.5rem)] overflow-hidden flex min-h-0 w-full">
    <!-- Left Sidebar (Desktop) -->
    <aside class="hidden lg:flex w-72 shrink-0 flex-col min-h-0 overflow-hidden border-r border-muted bg-elevated/60 p-3 gap-3">
      <WorkspaceProjectSwitcher />

      <UButton
        color="primary"
        block
        icon="i-lucide-plus"
        label="New chat"
        @click="startNewChat"
      />

      <!-- Chat search -->
      <form class="flex gap-1.5" @submit.prevent="runSearch">
        <UInput
          v-model="searchQuery"
          size="xs"
          icon="i-lucide-search"
          placeholder="Search chats…"
          class="flex-1"
          aria-label="Search chat messages"
        />
        <UButton
          v-if="searchQuery"
          type="button"
          size="xs"
          color="neutral"
          variant="ghost"
          icon="i-lucide-x"
          aria-label="Clear search"
          @click="searchQuery = ''; searchHits = []"
        />
      </form>

      <!-- Search results with highlighted snippets -->
      <div v-if="searchHits.length > 0" class="space-y-1.5 overflow-y-auto max-h-56 border-b border-muted pb-2">
        <p class="text-[11px] font-semibold uppercase tracking-wide text-muted px-1">
          Search hits ({{ searchHits.length }})
        </p>
        <button
          v-for="hit in searchHits"
          :key="`${hit.conversation_id}-${hit.message_id}`"
          type="button"
          class="w-full text-left rounded-md p-2 text-xs hover:bg-muted transition-colors"
          @click="openConversation(hit.conversation_id)"
        >
          <p class="font-medium text-highlighted truncate">{{ hit.conversation_title || 'Conversation' }}</p>
          <p class="text-muted line-clamp-2 mt-0.5">
            <template v-for="(seg, idx) in highlightSnippetParts(hit.snippet, searchQuery)" :key="idx">
              <mark v-if="seg.match" class="rounded bg-primary/20 text-highlighted px-0.5">{{ seg.text }}</mark>
              <span v-else>{{ seg.text }}</span>
            </template>
          </p>
        </button>
      </div>
      <p v-else-if="searchedQuery && !searching" class="text-xs text-muted px-2">No chats matched “{{ searchedQuery }}”.</p>

      <!-- Conversation list -->
      <div class="flex-1 overflow-y-auto space-y-1.5 pr-0.5" aria-label="Chat history">
        <p v-if="loadingConversations" class="text-xs text-muted px-2 py-3">Loading conversations…</p>
        <p v-else-if="conversations.length === 0" class="text-xs text-muted px-2 py-3">
          No saved chats in this project yet.
        </p>
        <div
          v-for="conv in conversations"
          :key="conv.id"
          class="group rounded-xl border px-2.5 py-2 text-xs transition-all flex items-start justify-between gap-2"
          :class="pendingApprovalsByConversation[conv.id]?.length
            ? (activeConversationId === conv.id
              ? 'border-warning bg-warning/10 shadow-xs'
              : 'border-warning/70 bg-warning/5 hover:border-warning hover:bg-warning/10')
            : (activeConversationId === conv.id
              ? 'border-primary/50 bg-accented/70 shadow-xs'
              : 'border-muted/70 bg-default/70 hover:border-default hover:bg-default')"
        >
          <button
            type="button"
            class="flex-1 min-w-0 text-left space-y-1 focus-visible:outline-2 focus-visible:outline-primary rounded"
            @click="openConversation(conv.id)"
          >
            <p
              class="truncate flex items-center gap-1.5"
              :class="activeConversationId === conv.id ? 'font-semibold text-highlighted' : 'font-medium text-default'"
            >
              <UIcon
                v-if="pendingApprovalsByConversation[conv.id]?.length"
                name="i-lucide-shield-alert"
                class="size-3.5 shrink-0 text-warning animate-pulse"
                aria-label="Needs approval"
              />
              <UIcon
                v-else-if="activeRuns[conv.id]?.streaming"
                name="i-lucide-loader-circle"
                class="size-3 shrink-0 animate-spin text-primary"
                aria-label="Generating response"
              />
              <span class="truncate">{{ conv.title || 'Untitled chat' }}</span>
            </p>
            <div
              v-if="pendingApprovalsByConversation[conv.id]?.length"
              class="flex items-center gap-1 text-[10px] font-medium text-warning"
              :title="pendingApprovalsByConversation[conv.id]!.map(a => `Waiting for approval: ${a.tool_name}`).join(', ')"
            >
              <span class="inline-block size-1.5 rounded-full bg-warning animate-pulse shrink-0" />
              <span class="truncate">
                Needs approval · {{ pendingApprovalsByConversation[conv.id]![0]!.tool_name }}
              </span>
            </div>

            <div class="flex items-center justify-between gap-1.5 text-[11px] text-muted">
              <div class="flex items-center gap-1.5 min-w-0">
                <span :title="formatChatFullTimestamp(conv)" class="shrink-0">
                  {{ formatChatTimestamp(conv) || 'Saved' }}
                </span>
                <span
                  v-if="conv.model"
                  class="rounded-full bg-muted/80 px-1.5 py-0.2 font-mono text-[10px] truncate max-w-28"
                  :title="conv.model"
                >
                  {{ conv.model }}
                </span>
              </div>
              <!-- Online teammates currently in this shared chat -->
              <div
                v-if="presenceByConversation[conv.id]?.length"
                class="flex items-center -space-x-1 shrink-0"
                :title="presenceByConversation[conv.id]!.map(m => `${m.username} (${presenceStatusLabel(m)})`).join(', ')"
              >
                <div
                  v-for="m in presenceByConversation[conv.id]!.slice(0, 3)"
                  :key="m.user_id"
                  class="relative"
                >
                  <UserAvatar
                    :username="m.username"
                    :avatar-url="m.avatar_url"
                    size="xs"
                    class="ring-1 ring-default"
                  />
                  <span
                    class="absolute -bottom-0.5 -right-0.5 size-1.5 rounded-full ring-1 ring-default"
                    :class="m.activity === 'prompting'
                      ? 'bg-primary animate-pulse'
                      : isMemberInactive(m)
                        ? 'bg-warning'
                        : 'bg-success'"
                  />
                </div>
                <span
                  v-if="presenceByConversation[conv.id]!.length > 3"
                  class="pl-1.5 text-[10px] font-medium text-muted"
                >
                  +{{ presenceByConversation[conv.id]!.length - 3 }}
                </span>
              </div>
            </div>
          </button>
          <div class="flex items-center gap-0.5 shrink-0">
            <UButton
              v-if="movableTargetProjects.length > 0"
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-lucide-folder-input"
              class="opacity-60 group-hover:opacity-100 focus:opacity-100"
              title="Move to another project / workspace"
              aria-label="Move conversation"
              @click.stop="openMoveConversationModal(conv)"
            />
            <UButton
              size="xs"
              color="error"
              variant="ghost"
              icon="i-lucide-trash-2"
              class="opacity-60 group-hover:opacity-100 focus:opacity-100"
              aria-label="Delete conversation"
              @click.stop="requestDeleteConversation(conv.id)"
            />
          </div>
        </div>
        <UButton
          v-if="hasMoreConversations"
          size="xs"
          color="neutral"
          variant="ghost"
          block
          :loading="loadingMoreConversations"
          label="Load more chats"
          class="mt-1"
          @click="loadMoreConversations"
        />
      </div>
    </aside>

    <!-- Mobile Chat History Slideover -->
    <USlideover v-model:open="mobileHistoryOpen" side="left" title="Project & Chat History">
      <template #body>
        <div class="space-y-3">
          <WorkspaceProjectSwitcher />
          <UButton color="primary" block icon="i-lucide-plus" label="New chat" @click="startNewChat" />
          <form class="flex gap-1.5" @submit.prevent="runSearch">
            <UInput
              v-model="searchQuery"
              size="sm"
              icon="i-lucide-search"
              placeholder="Search chats…"
              class="flex-1"
              aria-label="Search chat messages"
            />
            <UButton type="submit" size="sm" color="neutral" variant="outline" icon="i-lucide-search" :loading="searching" aria-label="Run chat search" />
            <UButton
              v-if="searchQuery"
              type="button"
              size="sm"
              color="neutral"
              variant="ghost"
              icon="i-lucide-x"
              aria-label="Clear chat search"
              @click="searchQuery = ''; searchHits = []"
            />
          </form>
          <div v-if="searchHits.length > 0" class="space-y-1.5 border-b border-muted pb-3">
            <p class="text-[11px] font-semibold uppercase tracking-wide text-muted">Search hits ({{ searchHits.length }})</p>
            <button
              v-for="hit in searchHits"
              :key="`${hit.conversation_id}-${hit.message_id}`"
              type="button"
              class="w-full text-left rounded-md p-2 text-xs hover:bg-muted focus-visible:outline-2 focus-visible:outline-primary"
              @click="openConversation(hit.conversation_id)"
            >
              <p class="font-medium text-highlighted truncate">{{ hit.conversation_title || 'Conversation' }}</p>
              <p class="text-muted line-clamp-2 mt-0.5">
                <template v-for="(seg, idx) in highlightSnippetParts(hit.snippet, searchQuery)" :key="idx">
                  <mark v-if="seg.match" class="rounded bg-primary/20 text-highlighted px-0.5">{{ seg.text }}</mark>
                  <span v-else>{{ seg.text }}</span>
                </template>
              </p>
            </button>
          </div>
          <p v-else-if="searchedQuery && !searching" class="text-xs text-muted">No chats matched “{{ searchedQuery }}”.</p>
          <div class="space-y-1.5">
            <div
              v-for="conv in conversations"
              :key="conv.id"
              class="rounded-xl border px-2.5 py-2 text-xs flex items-start justify-between gap-2 transition-all"
              :class="pendingApprovalsByConversation[conv.id]?.length
                ? 'border-warning/80 bg-warning/10'
                : (activeConversationId === conv.id
                  ? 'border-primary/50 bg-accented/70'
                  : 'border-muted/70 bg-default/70')"
            >
              <button
                type="button"
                class="flex-1 min-w-0 text-left space-y-1"
                @click="openConversation(conv.id)"
              >
                <p
                  class="truncate flex items-center gap-1.5"
                  :class="activeConversationId === conv.id ? 'font-semibold text-highlighted' : 'font-medium text-default'"
                >
                  <UIcon
                    v-if="pendingApprovalsByConversation[conv.id]?.length"
                    name="i-lucide-shield-alert"
                    class="size-3.5 shrink-0 text-warning animate-pulse"
                  />
                  <span class="truncate">{{ conv.title || 'Untitled chat' }}</span>
                </p>
                <div
                  v-if="pendingApprovalsByConversation[conv.id]?.length"
                  class="flex items-center gap-1 text-[10px] font-medium text-warning"
                >
                  <span class="inline-block size-1.5 rounded-full bg-warning animate-pulse shrink-0" />
                  <span class="truncate">
                    Needs approval · {{ pendingApprovalsByConversation[conv.id]![0]!.tool_name }}
                  </span>
                </div>
                <div class="flex items-center justify-between gap-1.5 text-[11px] text-muted">
                  <div class="flex items-center gap-1.5 min-w-0">
                    <span>{{ formatChatTimestamp(conv) || 'Saved' }}</span>
                    <span
                      v-if="conv.model"
                      class="rounded-full bg-muted/80 px-1.5 py-0.2 font-mono text-[10px] truncate max-w-32"
                    >
                      {{ conv.model }}
                    </span>
                  </div>
                  <div
                    v-if="presenceByConversation[conv.id]?.length"
                    class="flex items-center -space-x-1 shrink-0"
                    :title="presenceByConversation[conv.id]!.map(m => `${m.username} (${presenceStatusLabel(m)})`).join(', ')"
                  >
                    <div
                      v-for="m in presenceByConversation[conv.id]!.slice(0, 3)"
                      :key="m.user_id"
                      class="relative"
                    >
                      <UserAvatar
                        :username="m.username"
                        :avatar-url="m.avatar_url"
                        size="xs"
                        class="ring-1 ring-default"
                      />
                      <span
                        class="absolute -bottom-0.5 -right-0.5 size-1.5 rounded-full ring-1 ring-default"
                        :class="m.activity === 'prompting'
                          ? 'bg-primary animate-pulse'
                          : isMemberInactive(m)
                            ? 'bg-warning'
                            : 'bg-success'"
                      />
                    </div>
                  </div>
                </div>
              </button>
          <div class="flex items-center gap-0.5 shrink-0">
            <UButton
              v-if="movableTargetProjects.length > 0"
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-lucide-folder-input"
              aria-label="Move conversation"
              @click.stop="openMoveConversationModal(conv)"
            />
            <UButton
              size="xs"
              color="error"
              variant="ghost"
              icon="i-lucide-trash-2"
              aria-label="Delete conversation"
              @click.stop="requestDeleteConversation(conv.id)"
            />
          </div>
            </div>
            <UButton
              v-if="hasMoreConversations"
              size="xs"
              color="neutral"
              variant="outline"
              block
              :loading="loadingMoreConversations"
              label="Load more chats"
              class="mt-2"
              @click="loadMoreConversations"
            />
          </div>
        </div>
      </template>
    </USlideover>

    <UModal
      v-model:open="deleteConfirmationOpen"
      title="Delete conversation?"
      :description="`Delete ${conversationToDelete?.title || 'Untitled chat'}? This cannot be undone.`"
      :ui="{ footer: 'justify-end' }"
    >
      <template #footer="{ close }">
        <UButton label="Cancel" color="neutral" variant="outline" :disabled="deletingConversation" @click="close" />
        <UButton label="Delete conversation" color="error" :loading="deletingConversation" @click="confirmDeleteConversation" />
      </template>
    </UModal>

    <!-- Main Chat Area -->
    <section class="flex-1 flex flex-col min-w-0 min-h-0 overflow-hidden">
      <!-- Chat Toolbar: compact 1-row toggle on mobile; full controls on sm+ or when expanded -->
      <div class="border-b border-muted bg-elevated/40 px-3 sm:px-5 py-2 sm:py-2.5 space-y-2">
        <!-- Mobile compact header row -->
        <div class="flex sm:hidden items-center justify-between gap-2">
          <div class="flex items-center gap-2 min-w-0">
            <UButton
              icon="i-lucide-panel-left"
              color="neutral"
              variant="outline"
              size="xs"
              aria-label="Open chat history"
              @click="mobileHistoryOpen = true"
            />
            <button
              type="button"
              class="min-w-0 text-left flex items-center gap-1.5 text-xs truncate"
              @click="mobileControlsOpen = !mobileControlsOpen"
            >
              <span class="font-mono font-medium text-highlighted truncate">
                {{ selectedModel || 'Select model' }}
              </span>
              <UBadge v-if="activeToolCount > 0" color="primary" variant="soft" size="xs">
                {{ activeToolCount }} tools
              </UBadge>
              <UBadge v-if="unsavedSession || isLocalOffline" color="warning" variant="soft" size="xs">
                Unsaved
              </UBadge>
            </button>
          </div>
          <UButton
            size="xs"
            :color="mobileControlsOpen ? 'primary' : 'neutral'"
            :variant="mobileControlsOpen ? 'soft' : 'outline'"
            icon="i-lucide-sliders-horizontal"
            :trailing-icon="mobileControlsOpen ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
            label="Model &amp; tools"
            @click="mobileControlsOpen = !mobileControlsOpen"
          />
        </div>

        <!-- Full controls: always visible on sm+, collapsible on mobile -->
        <div
          class="flex-wrap items-center justify-between gap-2"
          :class="mobileControlsOpen ? 'flex' : 'hidden sm:flex'"
        >
          <div class="flex flex-wrap items-center gap-2 min-w-0">
            <UButton
              class="hidden sm:inline-flex lg:hidden"
              icon="i-lucide-panel-left"
              color="neutral"
              variant="outline"
              size="xs"
              aria-label="Open chat history"
              @click="mobileHistoryOpen = true"
            />

            <select
              v-model="selectedConnectorId"
              aria-label="Select Ollama connector"
              class="rounded-md border border-default bg-elevated px-2.5 py-1 text-xs text-default max-w-48"
            >
              <option value="auto">Auto (best permitted)</option>
              <option v-for="c in connectors" :key="c.id" :value="c.id">
                {{ c.device_name || c.id }} {{ c.connected ? '' : '(Offline)' }}
              </option>
            </select>

            <select
              v-model="selectedModel"
              aria-label="Select model"
              class="rounded-md border border-default bg-elevated px-2.5 py-1 text-xs font-mono text-default max-w-48"
              @change="userPickedModel = true"
            >
              <option value="" disabled>Select model…</option>
              <option v-for="m in projectFilteredModels" :key="m.name" :value="m.name">
                {{ m.name }}{{ isModelLoaded(m) ? ' (loaded)' : '' }}
              </option>
            </select>

            <UButton
              v-if="selectedModelLoadedConnector && selectedModelLoadedConnector.capabilities?.ollama?.provider !== 'strata'"
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-power"
              label="Unload model"
              :title="`Unload ${selectedModel} from ${selectedModelLoadedConnector.device_name} VRAM`"
              :loading="unloadingChatModel"
              :disabled="streaming"
              @click="unloadSelectedChatModel"
            />

            <UButton
              size="xs"
              :color="chatOptionsOpen ? 'primary' : 'neutral'"
              :variant="chatOptionsOpen ? 'soft' : 'outline'"
              icon="i-lucide-sliders-horizontal"
              :trailing-icon="chatOptionsOpen ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
              :label="`Tools & options${activeToolCount > 0 ? ` (${activeToolCount})` : ''}`"
              :aria-expanded="chatOptionsOpen"
              @click="chatOptionsOpen = !chatOptionsOpen"
            />
          </div>

          <div class="flex flex-wrap items-center gap-2">
            <UBadge v-if="unsavedSession || isLocalOffline" color="warning" variant="soft" size="xs" class="hidden sm:inline-flex">
              Unsaved session
            </UBadge>
            <!-- Context window usage meter remains visible when options are collapsed. -->
            <button
              type="button"
              class="inline-flex items-center gap-1.5 rounded-md border border-muted bg-default px-2 py-1 text-[11px] text-muted hover:text-highlighted hover:border-default transition-colors cursor-pointer"
              :title="`Context usage: ${effectiveContextUsage.usedTokens.toLocaleString()} / ${effectiveContextUsage.limitTokens.toLocaleString()} tokens. Open context inspector.`"
              aria-label="Open context inspector"
              @click="contextInspectorOpen = true"
            >
              <span class="font-mono">
                {{ formatCompactTokens(effectiveContextUsage.usedTokens) }}/{{ formatCompactTokens(effectiveContextUsage.limitTokens) }}
              </span>
              <span class="w-10 h-1.5 rounded-full bg-muted overflow-hidden inline-block">
                <span
                  class="block h-full rounded-full transition-all"
                  :class="effectiveContextUsage.percent >= 80 ? 'bg-error' : effectiveContextUsage.percent >= 60 ? 'bg-warning' : 'bg-primary'"
                  :style="{ width: `${Math.max(effectiveContextUsage.percent, effectiveContextUsage.usedTokens > 0 ? 4 : 0)}%` }"
                />
              </span>
              <span>{{ effectiveContextUsage.percent }}%</span>
            </button>
          </div>
        </div>

        <div
          v-if="chatOptionsOpen"
          id="chat-advanced-options"
          class="flex-wrap items-center gap-2 border-t border-muted pt-2"
          :class="mobileControlsOpen ? 'flex' : 'hidden sm:flex'"
        >

            <UPopover :content="{ align: 'start', sideOffset: 6 }">
              <UButton size="xs" color="neutral" variant="outline" icon="i-lucide-gauge" :label="`Context ${contextMode === 'default' ? 'Ollama' : contextMaxTokens === 0 && !contextRecommendation.known ? 'Auto (device)' : `${contextMode === 'auto' ? 'Auto ≤' : ''}${formatCompactTokens(effectiveContextUsage.capTokens)}`}`" />
              <template #content>
                <div class="w-72 max-w-[92vw] p-3 space-y-3 text-xs">
                  <p class="font-semibold text-highlighted">Model context</p>
                  <label class="block space-y-1">
                    <span>Allocation</span>
                    <select v-model="contextMode" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default">
                      <option value="default">Ollama default</option>
                      <option value="auto">Auto: grow when needed</option>
                      <option value="fixed">Fixed size</option>
                    </select>
                  </label>
                  <label v-if="contextMode !== 'default'" class="block space-y-1">
                    <span>{{ contextMode === 'auto' ? 'Maximum' : 'Size' }}</span>
                    <select v-model.number="contextMaxTokens" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default">
                      <option :value="0">Recommended for this device{{ contextRecommendation.known ? ` (${formatCompactTokens(recommendedContextMax)})` : ' (calculated on send)' }}</option>
                      <option v-for="size in contextChoices" :key="size" :value="size" :disabled="effectiveContextUsage.supported > 0 && size > effectiveContextUsage.supported">
                        {{ formatCompactTokens(size) }} tokens
                      </option>
                    </select>
                  </label>
                  <label class="block space-y-1">
                    <span>Continue after output limit</span>
                    <select v-model.number="continuationLimit" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default">
                      <option :value="0">Off</option>
                      <option :value="1">Once</option>
                      <option :value="2">Twice</option>
                      <option :value="3">Three times</option>
                    </select>
                  </label>
                  <p class="text-muted">{{ selectedModelInfo?.loaded ? 'Running allocation' : 'Configured allocation' }}: {{ selectedModelInfo?.context_length ? formatCompactTokens(selectedModelInfo.context_length) : 'unknown' }}; model supports up to {{ effectiveContextUsage.supported ? formatCompactTokens(effectiveContextUsage.supported) : 'unknown' }}. The device recommendation is an estimate based on free memory and model size. Settings are saved in this browser.</p>
                  <NuxtLink to="/doc/chat-context" class="inline-flex items-center gap-1 text-primary hover:underline">
                    Context and reply continuation guide
                    <UIcon name="i-lucide-arrow-up-right" class="size-3" />
                  </NuxtLink>
                </div>
              </template>
            </UPopover>

            <UPopover :content="{ align: 'start', sideOffset: 6 }">
              <UButton size="xs" color="neutral" variant="outline" icon="i-lucide-wrench" :label="`Tools: ${toolBudgetMode === 'inherit' ? 'default' : toolBudgetMode}`" />
              <template #content>
                <div class="w-72 max-w-[92vw] max-h-[75vh] overflow-y-auto p-3 space-y-3 text-xs">
                  <p class="font-semibold text-highlighted">Tools and memory</p>
                  <label class="block space-y-1"><span>Tool budget</span>
                    <select v-model="toolBudgetMode" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default">
                      <option value="inherit">Conversation or server default</option>
                      <option value="automatic">Automatic for context size</option>
                      <option value="conservative">Conservative</option>
                      <option value="extended">Extended</option>
                      <option value="custom">Custom</option>
                    </select>
                  </label>
                  <template v-if="toolBudgetMode === 'custom'">
                    <label class="block space-y-1"><span>Tool rounds</span><input v-model.number="customToolLimits.max_rounds" type="number" min="1" step="1" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                    <label class="block space-y-1"><span>Tool calls</span><input v-model.number="customToolLimits.max_calls" type="number" min="1" step="1" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                    <label class="block space-y-1"><span>Parallel calls</span><input v-model.number="customToolLimits.max_parallel_calls" type="number" min="1" step="1" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                    <label class="block space-y-1"><span>Inline tool output tokens</span><input v-model.number="customToolLimits.max_inline_tokens" type="number" min="1" step="128" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                    <label class="block space-y-1"><span>Tool transfer bytes</span><input v-model.number="customToolLimits.max_transport_bytes" type="number" min="1" step="1024" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                  </template>
                  <label class="block space-y-1"><span>Memories recalled per turn (0 = automatic)</span><input v-model.number="memoryRecallLimit" type="number" min="0" max="32" step="1" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                  <p class="text-muted">Saved in this browser. Server tool ceilings may lower custom values; effective limits appear in the turn usage summary.</p>
                </div>
              </template>
            </UPopover>

            <UPopover :content="{ align: 'start', sideOffset: 6 }">
              <UButton size="xs" color="neutral" variant="outline" icon="i-lucide-layers-3" :label="`Compaction: ${selectedCompactionStrategy.replaceAll('_', ' ')}`" />
              <template #content>
                <div class="w-80 max-w-[92vw] max-h-[75vh] overflow-y-auto p-3 space-y-3 text-xs">
                  <p class="font-semibold text-highlighted">Compaction settings</p>
                  <p class="text-muted">Recommended for this model and {{ formatCompactTokens(effectiveContextUsage.limitTokens) }} context: {{ recommendedCompaction.replaceAll('_', ' ') }}.</p>
                  <label class="block space-y-1"><span>Applies to</span>
                    <select v-model="compactionScope" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default">
                      <option value="global">Browser default</option><option value="model">This model in this browser</option><option value="conversation" :disabled="!activeConversationId">This conversation</option>
                    </select>
                  </label>
                  <label class="block space-y-1"><span>Strategy</span>
                    <select v-model="compactionDraft.strategy" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default">
                      <option value="automatic">Automatic (recommended)</option><option value="sliding_window">Sliding window</option><option value="extractive">Extractive</option><option value="structured">Structured memory</option><option value="rolling_summary">Rolling summary</option><option value="retrieval">Retrieval memory</option><option value="adaptive">Adaptive hybrid</option>
                    </select>
                  </label>
                  <label class="block space-y-1"><span>Effective window (tokens, 0 = allocation)</span><input v-model.number="compactionDraft.effective_window" type="number" min="0" step="1024" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                  <details class="space-y-2"><summary class="cursor-pointer font-medium">Advanced settings</summary>
                    <div class="space-y-2 pt-2">
                      <label class="block space-y-1"><span>Trigger utilization (0–1)</span><input v-model.number="compactionDraft.high_watermark" type="number" min="0.01" max="1" step="0.01" placeholder="0.80" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                      <label class="block space-y-1"><span>Target utilization (0–1)</span><input v-model.number="compactionDraft.low_watermark" type="number" min="0.01" max="0.99" step="0.01" placeholder="0.55" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                      <label class="block space-y-1"><span>Output reservation (tokens)</span><input v-model.number="compactionDraft.output_reservation" type="number" min="0" step="128" placeholder="Model default" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                      <label class="block space-y-1"><span>Safety margin (0–1)</span><input v-model.number="compactionDraft.safety_margin" type="number" min="0.01" max="0.99" step="0.01" placeholder="0.05" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" /></label>
                      <label class="block space-y-1"><span>Summary provider</span><select :value="compactionDraft.summary?.provider || 'none'" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" @change="setSummaryProvider"><option value="none">No additional inference</option><option value="current">Current chat model</option><option value="external">Configured summarizer</option></select></label>
                      <label class="block space-y-1"><span>Retrieval</span><select :value="compactionDraft.retrieval?.mode || 'bm25'" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" @change="compactionDraft.retrieval = { ...compactionDraft.retrieval, mode: ($event.target as HTMLSelectElement).value }"><option value="bm25">BM25</option><option value="hybrid">Hybrid</option><option value="vector">Vector</option></select></label>
                      <label class="block space-y-1"><span>Retrieved passages</span><input :value="compactionDraft.retrieval?.max_passages || 6" type="number" min="1" max="50" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" @input="compactionDraft.retrieval = { ...compactionDraft.retrieval, max_passages: Number(($event.target as HTMLInputElement).value) }" /></label>
                      <label class="flex items-center gap-2"><input v-model="compactionDraft.allow_additional_inference" type="checkbox" /><span>Allow extra summarization inference</span></label>
                      <label class="block space-y-1"><span>Additional inference budget (tokens)</span><input :value="compactionDraft.adaptive?.inference_budget || 0" type="number" min="0" step="128" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" @input="compactionDraft.adaptive = { ...compactionDraft.adaptive, inference_budget: Number(($event.target as HTMLInputElement).value), allow_inference: Number(($event.target as HTMLInputElement).value) > 0 }" /></label>
                      <label class="block space-y-1"><span>Response verification</span><select :value="turnReliabilityOverride.mode || 'inherit'" class="w-full rounded-md border border-default bg-elevated px-2 py-1.5 text-default" @change="setCompactionVerification"><option value="inherit">Use reliability default</option><option value="off">Off</option><option value="fast">Fast, deterministic</option><option value="balanced">Balanced, semantic</option><option value="strict">Strict, semantic</option></select></label>
                      <p class="text-muted">Source integrity and permission checks always apply. Response verification is a per-turn reliability setting.</p>
                    </div>
                  </details>
                  <UButton size="xs" color="primary" :loading="savingCompaction" label="Save settings" @click="saveCompactionSettings" />
                </div>
              </template>
            </UPopover>

            <!-- Built-in & MCP tool allowlist -->
            <UPopover :content="{ align: 'start', sideOffset: 6 }">
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-wrench"
                :label="`Tools (${activeToolCount})`"
              />
              <template #content>
                <div class="w-96 max-w-[92vw] p-3 space-y-3">
                  <div class="space-y-2">
                    <div class="flex items-center justify-between">
                      <p class="text-xs font-semibold text-highlighted">Built-in tools</p>
                      <span class="text-[11px] text-muted">Saved automatically</span>
                    </div>
                    <p v-if="lastToolAvailability" class="text-[11px] text-muted">
                      Last turn: {{ lastToolAvailability.exposed_count }} tools exposed ({{ lastToolAvailability.reason.replaceAll('_', ' ') }}). {{ lastToolAvailability.detail }}
                    </p>
                    <div
                      v-for="tool in builtinTools"
                      :key="tool.key"
                      class="flex items-center justify-between gap-2 text-xs rounded-lg border border-muted/60 bg-default/60 px-2.5 py-2"
                    >
                      <div class="min-w-0">
                        <span class="block font-medium text-highlighted truncate">{{ tool.label }}</span>
                        <span class="block text-[11px] text-muted truncate">{{ tool.description }}</span>
                      </div>
                      <div class="inline-flex shrink-0 rounded-md border border-muted bg-elevated p-0.5 text-[11px]">
                        <button
                          v-for="mode in (['allow', 'ask', 'off'] as const)"
                          :key="mode"
                          type="button"
                          class="px-1.5 py-0.5 rounded capitalize transition-colors"
                          :class="(builtinToolPolicies[tool.key] ?? 'off') === mode
                            ? 'bg-primary text-inverted font-medium'
                            : 'text-muted hover:text-default'"
                          @click="setBuiltinToolPolicy(tool.key, mode)"
                        >
                          {{ mode === 'allow' ? 'Auto' : mode }}
                        </button>
                      </div>
                    </div>
                  </div>

                  <div class="border-t border-muted pt-2.5 space-y-1.5">
                    <div class="flex items-center justify-between gap-2">
                      <p class="text-xs font-semibold text-highlighted">Sandboxed Code Execution</p>
                      <UBadge
                        v-if="sandboxExecConnectors.length > 0"
                        color="success"
                        variant="subtle"
                        size="xs"
                      >
                        Go &amp; Python · Ask
                      </UBadge>
                      <UBadge
                        v-else
                        color="neutral"
                        variant="subtle"
                        size="xs"
                      >
                        Disabled
                      </UBadge>
                    </div>
                    <p v-if="sandboxExecConnectors.length > 0" class="text-[11px] text-muted">
                      Active on {{ sandboxExecConnectors.map(c => c.device_name || c.id.slice(0, 8)).join(', ') }}.
                      Exposes <code class="font-mono">lma_sandbox__run_go</code> &amp; <code class="font-mono">lma_sandbox__run_python</code> with per-run approval.
                    </p>
                    <p v-else class="text-[11px] text-muted">
                      Run <code class="font-mono">lma files init --execute docker</code> (or set <code class="font-mono">execute_mode: docker</code> in <code class="font-mono">files.yaml</code>) to enable ephemeral Go &amp; Python (uv) containers.
                    </p>
                  </div>

                  <div class="border-t border-muted pt-2.5 space-y-1.5">
                    <p class="text-xs font-semibold text-highlighted">Allowed MCP tools</p>
                    <label class="flex items-start gap-2 text-xs text-default cursor-pointer">
                      <input v-model="followDiscoveredMCPPolicies" type="checkbox" class="mt-0.5 rounded border-default">
                      <span>
                        Use MCP policies for tools found through search
                        <span class="block text-[11px] text-muted">Allow runs automatically; Ask prompts; Deny hides the tool. Tools without a saved policy default to Allow. Server confirmation still prompts.</span>
                      </span>
                    </label>
                    <p v-if="mcpAvailableTools.length === 0" class="text-xs text-muted">
                      No MCP tools available. Configure servers in <NuxtLink to="/mcp" class="text-primary underline">MCP</NuxtLink>.
                    </p>
                    <div v-else class="space-y-1.5 max-h-48 overflow-y-auto">
                      <label
                        v-for="tool in mcpAvailableTools"
                        :key="tool.key"
                        class="flex items-center gap-2 text-xs text-default cursor-pointer"
                      >
                        <input
                          v-model="selectedToolKeys"
                          type="checkbox"
                          :value="tool.key"
                          class="rounded border-default"
                        >
                        <span class="truncate flex-1">{{ tool.label }}</span>
                        <UBadge v-if="tool.deviceCount > 1" color="neutral" variant="subtle" size="xs">
                          {{ tool.deviceCount }} devices · auto
                        </UBadge>
                      </label>
                    </div>
                  </div>
                </div>
              </template>
            </UPopover>

            <!-- Per-chat Custom Instructions override/disable -->
            <UPopover :content="{ align: 'start', sideOffset: 6 }">
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                icon="i-lucide-sliders-horizontal"
                label="Instructions"
              />
              <template #content>
                <div class="w-80 p-3.5 space-y-3">
                  <div class="flex items-center justify-between">
                    <p class="text-xs font-semibold text-highlighted">Per-chat instructions</p>
                    <USwitch v-model="chatInstructionsDisabled" label="Disable" size="xs" />
                  </div>
                  <UTextarea
                    v-model="chatInstructionOverride"
                    :disabled="chatInstructionsDisabled"
                    :rows="3"
                    size="xs"
                    placeholder="Optional instruction override for this conversation…"
                    class="w-full"
                  />
                  <NuxtLink to="/settings?tab=instructions" class="block text-xs text-primary hover:underline">
                    Edit global custom instructions →
                  </NuxtLink>
                </div>
              </template>
            </UPopover>
            <UButton
              size="xs"
              :color="webPreviewsEnabled ? 'primary' : 'neutral'"
              :variant="webPreviewsEnabled ? 'soft' : 'outline'"
              icon="i-lucide-globe"
              label="Previews"
              :title="webPreviewsEnabled ? 'Web link previews are ON (click to disable)' : 'Web link previews are OFF (click to enable rich link cards in chat)'"
              @click="toggleWebPreviews"
            />
            <UButton
              v-if="activeArtifact"
              size="xs"
              :color="artifactPanelOpen ? 'primary' : 'neutral'"
              :variant="artifactPanelOpen ? 'soft' : 'outline'"
              :icon="artifactPanelOpen ? 'i-lucide-panel-right-close' : 'i-lucide-panel-right-open'"
              :label="artifactPanelOpen ? 'Hide panel' : 'Show panel'"
              @click="toggleArtifactPanel"
            />
            <UButton
              size="xs"
              :color="codingWorkspaceOpen ? 'primary' : 'neutral'"
              :variant="codingWorkspaceOpen ? 'soft' : 'outline'"
              icon="i-lucide-terminal"
              :label="codingSession && codingWorkspaceOpen ? `Code: ${codingSession.repo_label}` : 'Code'"
              :title="codingWorkspaceOpen ? 'Close coding workspace' : 'Chat with a coding workspace'"
              @click="toggleCodingWorkspace"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-git-branch"
              label="Divided work"
              @click="dividedModalOpen = true"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="outline"
              icon="i-lucide-layers"
              label="Compact now"
              :disabled="!activeConversationId || unsavedSession"
              @click="openCompactPreview"
            />
        </div>
      </div>

      <!-- Effective route preview & optional faster loaded-model suggestion -->
      <div
        v-if="routePreview"
        class="border-b border-muted bg-muted/25 px-3 sm:px-5 py-1.5 flex-wrap items-center justify-between gap-2 text-xs"
        :class="mobileControlsOpen || routePreview.decision.loaded_suggestion ? 'flex' : 'hidden sm:flex'"
      >
        <span class="text-muted">
          <span class="font-medium text-default">Effective route:</span>
          {{ routePreview.decision.reason }}
        </span>
        <UButton
          v-if="routePreview.decision.loaded_suggestion"
          size="xs"
          color="primary"
          variant="soft"
          icon="i-lucide-zap"
          :label="`Switch to loaded ${routePreview.decision.loaded_suggestion.model} (${routePreview.decision.loaded_suggestion.device_name})`"
          @click="applyLoadedSuggestion"
        />
      </div>

      <!-- Shared project live presence bar (shared projects only) -->
      <div
        v-if="isSharedProject"
        class="border-b border-muted bg-elevated/30 px-3 sm:px-5 py-1.5 flex flex-wrap items-center justify-between gap-2 text-xs"
      >
        <div class="flex flex-wrap items-center gap-2">
          <UPopover v-model:open="presenceDropdownOpen" :content="{ align: 'start', sideOffset: 6 }">
            <button
              type="button"
              class="inline-flex items-center gap-2 rounded-full border border-muted bg-default hover:border-primary/50 px-2.5 py-1 text-xs transition-colors"
              aria-label="View online members in this shared workspace"
            >
              <span
                class="size-2 rounded-full"
                :class="presenceMembers.some(m => !isMemberInactive(m)) ? 'bg-success' : 'bg-warning'"
                aria-hidden="true"
              />
              <span class="font-medium text-highlighted">
                {{ presenceMembers.length }} online
              </span>
              <span v-if="sortedPresenceMembers.length > 0" class="flex -space-x-1.5">
                <UserAvatar
                  v-for="m in sortedPresenceMembers.slice(0, 4)"
                  :key="m.user_id"
                  :username="m.username"
                  :avatar-url="m.avatar_url"
                  size="xs"
                  class="ring-1 ring-default"
                />
              </span>
              <UIcon name="i-lucide-chevron-down" class="size-3.5 text-muted" />
            </button>

            <template #content>
              <div class="w-80 max-w-[90vw] p-3 space-y-2.5">
                <div class="flex items-center justify-between gap-2 border-b border-muted pb-2">
                  <div>
                    <p class="text-xs font-semibold text-highlighted">Online in Shared Project</p>
                    <p class="text-[11px] text-muted">
                      {{ presenceMembers.filter(m => !isMemberInactive(m)).length }} active ·
                      {{ presenceMembers.filter(m => isMemberInactive(m)).length }} inactive
                    </p>
                  </div>
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    icon="i-lucide-refresh-cw"
                    aria-label="Refresh presence"
                    @click="syncPresence"
                  />
                </div>

                <p v-if="sortedPresenceMembers.length === 0" class="text-xs text-muted py-2">
                  No visible members online right now.
                </p>

                <ul v-else class="space-y-2 max-h-72 overflow-y-auto">
                  <li
                    v-for="m in sortedPresenceMembers"
                    :key="m.user_id"
                    class="rounded-lg border border-muted bg-default p-2 flex items-start justify-between gap-2 text-xs"
                  >
                    <div class="flex items-start gap-2 min-w-0">
                      <div class="relative shrink-0 mt-0.5">
                        <UserAvatar :username="m.username" :avatar-url="m.avatar_url" size="xs" />
                        <span
                          class="absolute -bottom-0.5 -right-0.5 size-2 rounded-full ring-2 ring-default"
                          :class="m.activity === 'prompting'
                            ? 'bg-primary animate-pulse'
                            : isMemberInactive(m)
                              ? 'bg-warning'
                              : 'bg-success'"
                          :title="presenceStatusLabel(m)"
                        />
                      </div>
                      <div class="min-w-0">
                        <p class="font-medium text-highlighted truncate">
                          {{ m.username }}
                          <span v-if="m.user_id === user?.id" class="text-[10px] font-normal text-muted">(you)</span>
                        </p>
                        <p
                          class="text-[11px]"
                          :class="m.activity === 'prompting'
                            ? 'text-primary font-medium'
                            : isMemberInactive(m)
                              ? 'text-warning'
                              : 'text-success'"
                        >
                          {{ presenceStatusLabel(m) }}
                        </p>
                        <p class="text-[11px] text-muted truncate flex items-center gap-1 mt-0.5">
                          <UIcon name="i-lucide-message-square" class="size-3 shrink-0" />
                          <span class="truncate">{{ presenceConversationTitle(m.conversation_id) }}</span>
                        </p>
                      </div>
                    </div>

                    <UButton
                      v-if="m.conversation_id && m.conversation_id !== activeConversationId"
                      size="xs"
                      color="primary"
                      variant="soft"
                      :label="m.activity === 'prompting' ? 'Watch' : 'Open'"
                      class="shrink-0"
                      @click="presenceDropdownOpen = false; watchSharedConversation(m.conversation_id)"
                    />
                    <UBadge
                      v-else-if="m.conversation_id && m.conversation_id === activeConversationId"
                      color="neutral"
                      variant="subtle"
                      size="xs"
                      class="shrink-0"
                    >
                      Here
                    </UBadge>
                  </li>
                </ul>
              </div>
            </template>
          </UPopover>

          <!-- Compact inline pills on larger screens for quick glance -->
          <div class="hidden md:flex flex-wrap items-center gap-1.5">
            <div
              v-for="m in sortedPresenceMembers.slice(0, 4)"
              :key="m.user_id"
              class="inline-flex items-center gap-1.5 rounded-full border border-muted bg-default px-2 py-0.5"
              :title="`${m.username} · ${presenceStatusLabel(m)} · ${presenceConversationTitle(m.conversation_id)}`"
            >
              <span
                class="size-1.5 rounded-full shrink-0"
                :class="m.activity === 'prompting'
                  ? 'bg-primary animate-pulse'
                  : isMemberInactive(m)
                    ? 'bg-warning'
                    : 'bg-success'"
              />
              <span class="font-medium text-default">{{ m.username }}</span>
              <span class="text-muted">
                {{ m.activity === 'prompting' ? 'prompting' : isMemberInactive(m) ? 'inactive' : 'active' }}
              </span>
              <UButton
                v-if="m.user_id !== user?.id && m.conversation_id"
                size="xs"
                color="primary"
                variant="link"
                :label="m.activity === 'prompting' ? 'Watch' : 'Join'"
                @click="watchSharedConversation(m.conversation_id)"
              />
            </div>
          </div>
        </div>

        <USwitch v-model="hideMyPresence" label="Appear offline" size="xs" />
      </div>

      <!-- Storage / offline / shared contributor notices -->
      <div class="px-3 sm:px-5 pt-3">
        <StorageModeBanner
          :has-unsaved-session="unsavedSession && messages.length > 0"
          :saving-unsaved="savingUnsaved"
          @save-unsaved="saveRecoveredUnsavedSession"
          @discard-unsaved="unsavedSession = false"
        />
      </div>

      <!-- Messages & Compaction timeline -->
      <div
        ref="messagesContainerRef"
        class="flex-1 min-h-0 overflow-y-auto overscroll-contain px-3 sm:px-5 py-4 space-y-4"
        @scroll="handleMessagesScroll"
        @wheel.passive="handleMessagesWheel"
        @touchstart.passive="handleMessagesTouchStart"
        @touchmove.passive="handleMessagesTouchMove"
      >
        <div
          v-if="messages.length === 0"
          class="max-w-xl mx-auto my-10 text-center space-y-3 lma-panel p-6"
        >
          <div class="flex justify-center">
            <BrandMark size="lg" />
          </div>
          <h1 class="text-lg font-semibold text-highlighted">Start a local model chat</h1>
          <p v-if="connectorDiscoveryState === 'unreachable'" class="text-xs text-error">
            Unable to reach connector status right now. Existing conversation history and settings remain available.
          </p>
          <p v-else-if="connectorDiscoveryState === 'loading'" class="text-xs text-muted">
            Checking your authorized connectors and models…
          </p>
          <p v-else-if="connectorDiscoveryState === 'empty'" class="text-xs text-muted">
            No devices are connected yet. Connect a machine running Ollama or Strata when you are ready to run local models, or browse workspaces, history, and settings in the meantime.
          </p>
          <p v-else-if="connectorDiscoveryState === 'offline'" class="text-xs text-muted">
            Your registered connectors are currently offline. Bring a machine online to chat, or review past conversations and settings.
          </p>
          <p v-else-if="connectorDiscoveryState === 'no_models' || projectFilteredModels.length === 0" class="text-xs text-muted">
            No permitted models are currently available on your online connectors. Ensure Ollama or Strata is serving a model, or check project model allowlists.
          </p>
          <p v-else class="text-xs text-muted">
            Select an online Ollama connector and model above. Messages stream directly from your local machine, with optional MCP tools and private local storage.
          </p>
          <div
            v-if="projectFilteredModels.length === 0 && connectorDiscoveryState !== 'loading'"
            class="pt-2 flex flex-wrap items-center justify-center gap-2"
          >
            <UButton
              v-if="connectorDiscoveryState === 'unreachable'"
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-lucide-refresh-cw"
              label="Retry status"
              :loading="connectorsLoading"
              @click="refreshConnectors()"
            />
            <UButton to="/devices" color="primary" size="sm" icon="i-lucide-laptop" label="Connect a machine" />
            <UButton
              to="/onboarding"
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-lucide-rocket"
              label="Setup guide"
            />
            <UButton
              to="/doc/getting-started"
              color="neutral"
              variant="ghost"
              size="sm"
              icon="i-lucide-book-open"
              label="Documentation"
            />
          </div>
          <p v-if="connectorsStale && connectorsLoaded" class="text-[11px] text-warning">
            Connector status is stale — showing last known snapshot.
          </p>
        </div>

        <!-- Render messages -->
        <div
          v-for="(msg, msgIdx) in messages"
          :key="msg.id"
          class="w-full flex flex-col"
          :class="msg.role === 'user' ? 'items-end' : 'items-start'"
        >
          <!-- User label outside the bubble (iMessage-style) -->
          <div
            v-if="msg.role === 'user'"
            class="flex items-center gap-1.5 px-1.5 mb-1 text-[11px] font-medium text-muted"
          >
            <span>{{ user?.username || 'You' }}</span>
            <UserAvatar
              :username="user?.username || 'You'"
              :avatar-url="user?.avatar_url"
              size="xs"
            />
          </div>

          <article
            class="border transition-all"
            :class="msg.role === 'user'
                ? 'max-w-[88%] sm:max-w-[78%] space-y-2.5 rounded-2xl rounded-br-sm border-primary/30 bg-accented/40 px-4 py-2.5'
              : (streaming && msgIdx === messages.length - 1 && !msg.content)
                ? 'w-fit max-w-full space-y-1 rounded-2xl rounded-bl-sm border-muted bg-elevated px-3 py-2'
                : 'w-full space-y-2.5 rounded-2xl rounded-bl-sm border-muted bg-elevated p-4'"
          >
            <div
              v-if="msg.role !== 'user'"
              class="flex items-center justify-between gap-3 text-xs"
            >
              <span class="font-semibold text-highlighted capitalize flex items-center gap-1.5">
                <UIcon
                  name="i-lucide-bot"
                  class="size-3.5 text-primary"
                />
                Assistant
              </span>

              <div class="flex items-center gap-2 text-muted">
                <UBadge v-if="msg.actual_route?.model" color="neutral" variant="subtle" size="xs">
                  {{ msg.actual_route.model }}{{ msg.actual_route.device_name ? ` · ${msg.actual_route.device_name}` : '' }}
                </UBadge>
                <UBadge v-if="msg.interrupted" color="warning" variant="soft" size="xs">
                  Interrupted
                </UBadge>
                <span v-if="msg.metrics?.tokens_per_second" title="Completed-turn generation speed">
                  {{ msg.metrics.tokens_per_second.toFixed(1) }} tok/s
                </span>
                <span v-if="msg.metrics?.eval_count">
                  · {{ msg.metrics.eval_count }} tokens
                </span>
              </div>
            </div>

            <!-- Live status & tool activity inside the active assistant bubble (above streamed text, matching jpn-learning) -->
            <ActivityTimeline
              v-if="msg.role === 'assistant' && (msg.activity_events?.length || msg.tool_calls?.length || msg.interrupted || msgIdx === messages.length - 1)"
              :events="displayActivity(msg, msgIdx === messages.length - 1)"
              :tool-calls="msg.tool_calls"
              :streaming="streaming && msgIdx === messages.length - 1"
              :compact="!msg.content"
              :conversation-id="activeConversationId || undefined"
              :project-id="activeProjectId || undefined"
            />

            <div
              v-if="msg.provisional"
              class="mb-1.5 inline-flex items-center gap-1.5 rounded-full bg-warning/15 px-2.5 py-0.5 text-[11px] font-medium text-warning"
            >
              <UIcon name="i-lucide-shield-alert" class="size-3" />
              Provisional draft — verifying…
            </div>

            <MarkdownRenderer
              v-if="msg.content"
              :content="msg.content"
              :streaming="streaming && msgIdx === messages.length - 1"
            />
            <div v-for="run in (msg.sandbox_runs || [])" :key="run.call_id" class="mt-2 overflow-hidden rounded-lg border border-default bg-elevated text-xs">
              <div class="flex flex-wrap items-center gap-2 border-b border-default px-3 py-2">
                <UIcon name="i-lucide-terminal" class="size-4" />
                <span class="font-medium">{{ run.runtime === 'python_uv' ? 'Python' : 'Go' }} sandbox</span>
                <span class="text-muted">{{ run.state === 'result' ? `Exited ${run.exit_code ?? 0}` : run.state === 'error' ? 'Failed' : 'Running…' }}</span>
                <span v-if="run.job_id" class="font-mono text-muted">{{ run.job_id.slice(0, 8) }}</span>
              </div>
              <div class="space-y-2 p-3">
                <p v-if="run.command.length" class="font-mono text-muted">$ {{ run.command.join(' ') }}</p>
                <details v-if="run.code"><summary class="cursor-pointer">Source code</summary><pre class="mt-2 max-h-48 overflow-auto whitespace-pre-wrap break-all rounded bg-default p-2 font-mono">{{ run.code }}</pre></details>
                <UButton v-if="run.source_file" size="xs" variant="soft" icon="i-lucide-file-code" :label="`Saved source · ${run.source_file}`" @click="openSavedFileChip({ path: run.source_file, name: run.source_file.split('/').pop() || run.source_file, connectorId: run.connector_id, isImage: false, isCanvasable: true })" />
                <pre class="max-h-72 min-h-16 overflow-auto whitespace-pre-wrap break-all rounded bg-black p-3 font-mono text-green-200">{{ run.stdout }}<span v-if="run.stderr" class="text-red-300">{{ run.stderr }}</span><span v-if="!run.stdout && !run.stderr" class="text-gray-400">Waiting for output…</span></pre>
                <p v-if="run.state === 'error'" class="text-error">{{ run.stderr || 'Sandbox run failed.' }}</p>
              </div>
            </div>
            <div v-for="block in (msg.widget_blocks || [])" :id="`widget-chat-${block.instance_id}`" :key="block.instance_id" tabindex="-1" class="space-y-1">
              <WidgetsWidgetInstance :block="block" size="normal" />
              <WidgetsWidgetPlacementBar placement="chat" :dashboard-destination="widgetDestination" :dashboards="widgetDashboards" @update:dashboard-destination="widgetDestination = $event" @place="placeWidget(block, $event, activeConversationId)" @pin-dashboard="pinChatWidget(block)" />
            </div>
            <ComposedChatUI v-for="block in (msg.composed_ui || [])" :key="block.id" :block="block" class="mt-3" />
            <ReliabilityReportCard
              v-if="msg.role === 'assistant' && msg.reliability"
              :record="msg.reliability"
              :interrupt-reason="msg.interrupt_reason"
              :can-retry="!streaming && !!msg.content && msgIdx === messages.length - 1 && msgIdx > 0 && messages[msgIdx - 1]?.role === 'user'"
              @retry="retryFailedTurn(msg.id)"
            />
            <PluginSuggestionCard
              v-for="(sugg, sIdx) in (msg.plugin_suggestions || [])"
              :key="`ps-${msg.id}-${sIdx}`"
              :query="sugg.query"
              :plugins="sugg.plugins"
              @try-prompt="(p) => sendMessage(p)"
            />
            <PluginDraftCard
              v-for="(draft, dIdx) in (msg.plugin_drafts || [])"
              :key="`pd-${msg.id}-${draft.slug || dIdx}`"
              :draft="draft"
              :active-ephemeral-slugs="activeEphemeralSkillSlugs"
              @toggle-ephemeral-skill="toggleEphemeralSkill"
              @try-prompt="(p) => sendMessage(p)"
            />
            <p v-if="msg.interrupted && msg.content" class="mt-2 text-xs text-warning">
              {{ msg.interrupt_reason === 'output_limit'
                ? 'The model reached its output limit. Ask it to continue.'
                : 'This response was interrupted and may be incomplete.' }}
            </p>

            <!-- Optional rich web link previews (only on completed messages when opted in) -->
            <WebPreviewCard
              v-if="webPreviewsEnabled && msg.content && !(streaming && msgIdx === messages.length - 1)"
              :content="msg.content"
            />

            <!-- Inline retry when a turn failed before any text arrived -->
            <div
              v-else-if="failedTurnPrompts[msg.id]"
              class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-error/30 bg-error/10 px-3 py-2 text-xs text-error"
            >
              <span class="min-w-0 truncate">{{ failedTurnPrompts[msg.id]?.error || 'Response failed' }}</span>
              <UButton
                size="xs"
                color="error"
                variant="soft"
                icon="i-lucide-rotate-cw"
                label="Retry"
                :disabled="streaming"
                @click="retryFailedTurn(msg.id)"
              />
            </div>
            <div v-else-if="!streaming && !msg.content" class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-xs text-warning">
              <span>No answer was returned{{ msg.interrupt_reason ? ` (${msg.interrupt_reason.replaceAll('_', ' ')})` : '' }}.</span>
              <UButton v-if="msg.role === 'assistant' && msgIdx === messages.length - 1 && msgIdx > 0 && messages[msgIdx - 1]?.role === 'user'" size="xs" color="warning" variant="soft" icon="i-lucide-rotate-cw" label="Retry turn" @click="retryFailedTurn(msg.id)" />
            </div>

            <!-- Attached file cards -->
            <div v-if="msg.attachments && msg.attachments.length > 0" class="space-y-2 pt-1">
              <AttachmentCard
                v-for="att in msg.attachments"
                :key="att.file_id"
                :attachment="att"
              />
            </div>

            <!-- Live Canvas & Saved File badges for completed assistant messages -->
            <div
              v-if="msg.role === 'assistant' && !(streaming && msgIdx === messages.length - 1) && (extractMessageCanvasArtifacts(msg.content).length > 0 || extractMessageSavedFiles(msg).length > 0)"
              class="flex flex-wrap items-center gap-1.5 pt-1.5"
            >
              <UButton
                v-for="(artChip, aIdx) in extractMessageCanvasArtifacts(msg.content)"
                :key="`art-${aIdx}`"
                size="xs"
                color="primary"
                variant="soft"
                :icon="artChip.kind === 'slides' ? 'i-lucide-presentation' : 'i-lucide-panel-right-open'"
                :label="artChip.label"
                title="Open in Live Canvas"
                @click="openArtifact({ id: `msg-art-${msg.id}-${aIdx}`, kind: artChip.kind, title: artChip.title, content: artChip.content })"
              />
              <UButton
                v-for="fileChip in extractMessageSavedFiles(msg)"
                :key="`file-${fileChip.path}`"
                size="xs"
                color="success"
                variant="soft"
                :icon="fileChip.isImage ? 'i-lucide-image' : 'i-lucide-file-check'"
                :label="`File · ${fileChip.name}`"
                :title="fileChip.isCanvasable ? `Open ${fileChip.path} in Live Canvas` : `Open / download ${fileChip.path}`"
                @click="openSavedFileChip(fileChip)"
              />
            </div>

            <div v-if="msg.role === 'assistant' && msg.tool_calls?.some(tc => tc.ui_format && tc.artifact_id)" class="space-y-3 pt-2">
              <McpToolUI
                v-for="tc in msg.tool_calls.filter(tc => tc.ui_format && tc.artifact_id)"
                :key="tc.call_id || tc.artifact_id"
                :call="tc"
                :conversation-id="msg.conversation_id || activeConversationId"
                :project-id="activeProjectId"
              />
            </div>

            <!-- Tool calls & memory activity summary -->
            <div
              v-if="(msg.tool_calls && msg.tool_calls.length > 0 && !msg.activity_events?.length && !(streaming && msgIdx === messages.length - 1)) || turnMemorySummary[msg.id]"
              class="flex flex-wrap items-center gap-1.5 pt-1"
            >
              <template v-if="msg.tool_calls && msg.tool_calls.length > 0 && !msg.activity_events?.length && !(streaming && msgIdx === messages.length - 1)">
                <button
                  v-for="(tc, idx) in msg.tool_calls"
                  :key="idx"
                  type="button"
                  class="inline-flex focus-visible:outline-2 focus-visible:outline-primary rounded"
                  :class="tc.summary ? 'cursor-pointer' : 'cursor-default'"
                  :title="tc.summary ? 'Click to preview tool output' : undefined"
                  @click="tc.summary && toggleToolPreview(`${msg.id}:${idx}`)"
                >
                  <UBadge
                    :color="tc.status === 'failed' ? 'error' : tc.status === 'finished' ? 'success' : 'primary'"
                    variant="soft"
                    size="xs"
                  >
                    {{ tc.server_id }}/{{ tc.tool_name }} ({{ tc.status }}){{ tc.summary ? ' ▾' : '' }}
                  </UBadge>
                </button>
              </template>
              <NuxtLink
                v-if="turnMemorySummary[msg.id]?.recalledCount"
                to="/settings?tab=memory"
                class="inline-flex"
                title="View recalled memories in Settings"
              >
                <UBadge color="neutral" variant="subtle" size="xs" icon="i-lucide-brain">
                  Recalled {{ turnMemorySummary[msg.id]?.recalledCount }} {{ turnMemorySummary[msg.id]?.recalledCount === 1 ? 'memory' : 'memories' }}
                </UBadge>
              </NuxtLink>
              <NuxtLink
                v-if="turnMemorySummary[msg.id]?.savedCount"
                to="/settings?tab=memory"
                class="inline-flex"
                :title="turnMemorySummary[msg.id]?.savedStatus === 'confirmed' ? 'View saved memories in Settings' : 'Review memory candidates in Settings'"
              >
                <UBadge
                  :color="turnMemorySummary[msg.id]?.savedStatus === 'confirmed' ? 'success' : 'primary'"
                  variant="soft"
                  size="xs"
                  icon="i-lucide-bookmark-check"
                >
                  {{ turnMemorySummary[msg.id]?.savedStatus === 'confirmed'
                    ? `Saved ${turnMemorySummary[msg.id]?.savedCount} ${turnMemorySummary[msg.id]?.savedCount === 1 ? 'memory' : 'memories'}`
                    : `${turnMemorySummary[msg.id]?.savedCount} memory ${turnMemorySummary[msg.id]?.savedCount === 1 ? 'candidate' : 'candidates'} · Review` }}
                </UBadge>
              </NuxtLink>
            </div>

            <div v-if="msg.role === 'assistant' && msg.tool_execution && (msg.tool_execution.calls > 0 || msg.tool_execution.exhausted)" class="pt-1 text-[11px] text-muted">
              Tool calls: {{ msg.tool_execution.calls }}/{{ msg.tool_execution.limits.max_calls }} · Rounds: {{ msg.tool_execution.rounds }}/{{ msg.tool_execution.limits.max_rounds }} · Current prompt: {{ msg.tool_execution.context_used_tokens.toLocaleString() }}/{{ msg.tool_execution.context_limit_tokens.toLocaleString() }} tokens · Retrieved: {{ (msg.tool_execution.retrieved_bytes / 1024).toFixed(1) }} KiB · Tool output used: {{ msg.tool_execution.inline_tokens.toLocaleString() }}/{{ msg.tool_execution.limits.max_inline_tokens.toLocaleString() }} tokens this turn
            </div>

            <!-- Expanded inline tool output preview -->
            <div
              v-if="msg.tool_calls && expandedToolPreviewKey?.startsWith(`${msg.id}:`)"
              class="rounded-lg border border-muted bg-muted/40 px-3 py-2 text-[11px] font-mono text-muted whitespace-pre-wrap break-words"
            >
              {{ msg.tool_calls[Number(expandedToolPreviewKey.split(':')[1])]?.summary }}
            </div>

            <!-- Inline edit box for user messages -->
            <div v-if="editingUserMsgId === msg.id" class="pt-2 space-y-2">
              <UTextarea v-model="editingUserText" :rows="2" size="xs" class="w-full" />
              <div class="flex justify-end gap-1.5">
                <UButton size="xs" color="neutral" variant="ghost" label="Cancel" @click="editingUserMsgId = null" />
                <UButton size="xs" color="primary" label="Resend" @click="resendEditedUserMessage" />
              </div>
            </div>

            <!-- Continue after the resolved tool budget is exhausted -->
            <div v-if="(msg.tool_limit_reached || msg.tool_execution?.exhausted) && !streaming" class="pt-1">
              <UButton
                size="xs"
                color="primary"
                variant="soft"
                icon="i-lucide-play"
                label="Continue tool calls"
                @click="sendMessage('Please continue from where you left off.')"
              />
            </div>

            <!-- Compact assistant message actions (Copy, Regenerate) -->
            <div
              v-if="msg.role !== 'user' && msg.content"
              class="flex items-center justify-start gap-1 pt-1 opacity-75 hover:opacity-100 focus-within:opacity-100 transition-opacity"
            >
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-copy"
                label="Copy"
                @click="copyMessageContent(msg.content)"
              />
              <UButton
                v-if="msg.role === 'assistant' && !streaming"
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-lucide-refresh-cw"
                label="Regenerate"
                @click="regenerateFromAssistant(msgIdx)"
              />
            </div>
          </article>

          <!-- Compact user message actions outside the pill box -->
          <div
            v-if="msg.role === 'user' && msg.content && editingUserMsgId !== msg.id"
            class="flex items-center justify-end gap-1 mt-1 px-1 opacity-70 hover:opacity-100 focus-within:opacity-100 transition-opacity"
          >
            <button
              type="button"
              class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted hover:text-highlighted hover:bg-muted/60 transition-colors"
              @click="copyMessageContent(msg.content)"
            >
              <UIcon name="i-lucide-copy" class="size-3" />
              <span>Copy</span>
            </button>
            <button
              v-if="!streaming"
              type="button"
              class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted hover:text-highlighted hover:bg-muted/60 transition-colors"
              @click="startEditUserMessage(msg)"
            >
              <UIcon name="i-lucide-pencil" class="size-3" />
              <span>Edit &amp; resend</span>
            </button>
          </div>

          <!-- Inline compaction checkpoints that happened right after this message -->
          <div
            v-if="checkpointTimeline.byMsgId.get(msg.id)?.length"
            class="w-full mt-2 space-y-1"
          >
            <CompactionEventCard
              v-for="cp in checkpointTimeline.byMsgId.get(msg.id)"
              :key="cp.id"
              :checkpoint="cp"
            />
          </div>
        </div>

        <!-- Trailing compaction checkpoints (e.g. running/failed without a message anchor yet) -->
        <div v-if="checkpointTimeline.trailing.length > 0" class="w-full space-y-1">
          <CompactionEventCard
            v-for="cp in checkpointTimeline.trailing"
            :key="cp.id"
            :checkpoint="cp"
          />
        </div>

        <!-- Floating Jump to Latest button when user scrolls up -->
        <div
          v-if="userScrolledUp && hasMessagesBelow && messages.length > 0"
          class="sticky bottom-2 flex justify-center pointer-events-none z-10"
        >
          <UButton
            size="xs"
            color="neutral"
            variant="solid"
            icon="i-lucide-arrow-down"
            :label="streaming ? 'Jump to live output' : 'Jump to bottom'"
            class="pointer-events-auto shadow-md rounded-full"
            @click="scrollToBottom(true)"
          />
        </div>
      </div>

      <!-- Composer (pinned to bottom of dynamic viewport on mobile & desktop) -->
      <div class="shrink-0 sticky bottom-0 z-20 border-t border-muted bg-default/95 backdrop-blur px-2 sm:px-5 pt-1.5 sm:pt-2.5 pb-[max(0.5rem,env(safe-area-inset-bottom))] sm:pb-[max(0.75rem,env(safe-area-inset-bottom))]">
        <div class="w-full space-y-2">
          <OpenCodeChatWorkspace
            v-if="codingWorkspaceOpen && codingWorkspacePlacement === 'inline'"
            v-model:minimized="codingWorkspaceMinimized"
            placement="inline"
            :connectors="connectors"
            :refresh-key="codingRefreshKey"
            :active-session="codingSession"
            @select="codingSession = $event"
            @send="sendMessage"
            @update:placement="setCodingWorkspacePlacement"
            @close="closeCodingWorkspace"
          />
          <!-- Inline tool permission prompt when a tool is set to "Ask" -->
          <div
            v-if="pendingToolApproval"
            class="rounded-xl border border-primary/50 bg-elevated p-3 shadow-sm space-y-2.5 text-xs"
            role="alertdialog"
            aria-label="Tool permission request"
          >
            <div class="flex items-start justify-between gap-2">
              <div class="space-y-0.5 min-w-0">
                <p class="font-semibold text-highlighted flex items-center gap-1.5">
                  <UIcon name="i-lucide-shield-question" class="size-4 text-primary shrink-0" />
                  Allow <code class="font-mono text-primary">{{ pendingToolApproval.tool_name }}</code>?
                </p>
                <p class="text-muted">
                  {{ pendingToolApproval.reason || 'This tool requires your approval before it runs.' }}
                </p>
              </div>
              <UBadge color="warning" variant="soft" size="xs">Approval required</UBadge>
            </div>
            <pre
              v-if="pendingToolApproval.arguments && Object.keys(pendingToolApproval.arguments).length > 0"
              class="rounded-md bg-muted/50 px-2.5 py-1.5 font-mono text-[11px] text-default overflow-x-auto max-h-24"
            >{{ JSON.stringify(pendingToolApproval.arguments, null, 2) }}</pre>
            <div class="flex flex-wrap items-center justify-end gap-2">
              <UButton
                size="xs"
                color="error"
                variant="soft"
                :disabled="respondingApproval"
                label="Deny"
                @click="respondToolApproval('deny')"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                :loading="respondingApproval"
                label="Allow once"
                @click="respondToolApproval('allow_once')"
              />
              <UButton
                v-if="pendingToolApproval.allow_chat_available"
                size="xs"
                color="primary"
                :loading="respondingApproval"
                label="Allow for this chat"
                @click="respondToolApproval('allow_chat')"
              />
            </div>
          </div>

          <div
            v-if="ephemeralSkills.length > 0"
            class="mb-2 flex flex-wrap items-center gap-1.5 rounded-lg border border-primary/30 bg-primary/5 px-2.5 py-1.5 text-xs"
          >
            <UIcon name="i-lucide-flask-conical" class="w-3.5 h-3.5 text-primary shrink-0" />
            <span class="text-muted font-medium">Testing draft skill{{ ephemeralSkills.length > 1 ? 's' : '' }}:</span>
            <span
              v-for="sk in ephemeralSkills"
              :key="sk.slug"
              class="inline-flex items-center gap-1 rounded-full bg-primary/15 px-2 py-0.5 text-[11px] font-medium text-primary"
            >
              <span>{{ sk.name }}</span>
              <button
                type="button"
                class="hover:text-error cursor-pointer"
                :title="`Stop testing ${sk.name}`"
                @click="removeEphemeralSkill(sk.slug)"
              >
                ×
              </button>
            </span>
          </div>

          <div
            v-if="activeArtifact && canvasArtifactProjectId === activeProjectId && canvasSyncWithChat && activeArtifact.kind !== 'url'"
            class="flex items-center gap-1.5 rounded-md bg-primary/5 px-2 py-1 text-xs text-muted"
            role="status"
          >
            <UIcon name="i-lucide-file-pen" class="size-3.5 shrink-0 text-primary" />
            <span class="shrink-0">Editing in Canvas:</span>
            <button type="button" class="truncate font-medium text-primary hover:underline" :title="activeArtifact.filePath || activeArtifact.title" @click="artifactPanelOpen = true">
              {{ activeArtifact.filePath || activeArtifact.title }}
            </button>
            <span class="hidden sm:inline shrink-0">· sent with this chat</span>
          </div>
          <ChatComposer
            ref="chatComposerRef"
            :streaming="streaming"
            :queue-available="Boolean(activeConversationId) && !unsavedSession && !isLocalOffline"
            :pending-follow-ups="pendingFollowUps"
            :queue-paused="queuePaused"
            :draft-attachments="draftAttachments"
            :effective-instructions-preview="effectiveInstructionsPreview"
            :prefill-prompt="prefillPrompt"
            :slash-commands="slashCommands"
            :reliability-override="turnReliabilityOverride"
            :effective-reliability-mode="reliabilityPrefs?.effective?.mode ?? 'off'"
            @send="sendMessage"
            @update-reliability-override="(v) => { turnReliabilityOverride = v }"
            @slash-command="handleSlashCommand"
            @queue-follow-up="queueFollowUp"
            @update-follow-up="updateFollowUp"
            @remove-follow-up="removeFollowUp"
            @move-follow-up="moveFollowUp"
            @pause-queue="pauseFollowUpQueue"
            @resume-queue="resumeFollowUpQueue"
            @clear-queue="clearFollowUpQueue"
            @stop="stopGeneration"
            @add-attachment="(att) => { if (!draftAttachments.some(a => a.file_id === att.file_id)) draftAttachments.push(att) }"
            @remove-attachment="(fid) => draftAttachments = draftAttachments.filter(a => a.file_id !== fid)"
            @open-attach="openAttachModal"
          />
        </div>
      </div>
    </section>

    <!-- Project-scoped widget Canvas and pinned right-side widget. Instance IDs are
         restored through the authorized API before any widget data is mounted. -->
    <aside v-if="canvasWidgetId && !artifactPanelOpen" class="fixed inset-0 z-50 w-full min-h-0 flex-col overflow-hidden border-l border-muted bg-elevated xl:relative xl:inset-auto xl:z-auto xl:w-[38%] xl:min-w-[360px] xl:max-w-[680px] xl:shrink-0" :class="!isWideScreen && mobileWidgetView !== 'canvas' ? 'hidden xl:flex' : 'flex'" aria-label="Widget Canvas" @keydown.esc="clearPlacedWidget('canvas')">
      <div class="flex items-center justify-between gap-2 border-b border-muted px-3 py-2">
        <h2 class="font-semibold text-sm">Canvas · {{ canvasWidget?.label || 'Widget unavailable' }}</h2>
        <UButton v-if="sideWidgets.length && !isWideScreen" size="xs" variant="soft" :label="`Show ${sideWidgets.length} pinned`" @click="mobileWidgetView = 'side_panel'" />
        <UButton size="xs" variant="ghost" icon="i-lucide-x" aria-label="Close widget Canvas" @click="clearPlacedWidget('canvas')" />
      </div>
      <div class="min-h-0 flex-1 overflow-y-auto p-3 space-y-3">
        <div v-if="workspaceLayoutError" role="status" class="rounded border border-warning/40 p-2 text-xs text-muted">{{ workspaceLayoutError }} <UButton size="xs" variant="ghost" label="Sync this layout" @click="retryWorkspaceLayoutSync" /></div>
        <div v-if="canvasWidgetDocument" class="rounded border border-default p-2 space-y-2">
          <div class="flex items-center justify-between gap-2"><h3 class="text-xs font-medium">Current document · {{ canvasWidgetDocument.title }}</h3><UButton size="xs" variant="ghost" label="Open document" @click="toggleArtifactPanel" /></div>
          <textarea :value="canvasWidgetDocument.content" :aria-label="`Edit ${canvasWidgetDocument.title}`" rows="6" class="w-full rounded border border-default bg-default p-2 font-mono text-xs" @input="updateArtifactContent(($event.target as HTMLTextAreaElement).value)" />
        </div>
        <WidgetsWidgetTileGrid :tiles="canvasTiles" narrow @reorder="reorderPlaced('canvas', $event)" @resize="(id, size, height) => resizePlaced('canvas', id, size, height)">
          <template #default="{ tile }"><div v-for="item in canvasWidgets.filter(entry => entry.instanceId === tile.id)" :key="item.instanceId" class="space-y-2"><div class="flex items-center justify-between"><h3 class="truncate text-xs font-semibold">{{ item.block?.label || 'Widget unavailable' }}</h3><UButton size="xs" variant="ghost" icon="i-lucide-x" :aria-label="`Remove ${item.block?.label || 'widget'} from Canvas`" @click="removeCanvasWidget(item.instanceId)" /></div><template v-if="item.block"><WidgetsWidgetInstance :block="item.block" size="wide" :canvas-document="canvasWidgetDocument" /><WidgetsWidgetPlacementBar placement="canvas" :dashboard-destination="widgetDestination" :dashboards="widgetDashboards" @update:dashboard-destination="widgetDestination = $event" @place="placeWidget(item.block!, $event)" @pin-dashboard="pinChatWidget(item.block!)" /></template><div v-else role="status" class="text-sm text-muted">Widget unavailable. Reconnect its device and retry.</div></div></template>
        </WidgetsWidgetTileGrid>
      </div>
    </aside>
    <aside v-if="sideWidgets.length" class="fixed inset-0 z-50 w-full min-h-0 flex-col overflow-hidden border-l border-muted bg-elevated xl:relative xl:inset-auto xl:z-auto xl:w-[28%] xl:min-w-[320px] xl:max-w-[480px] xl:shrink-0" :class="!isWideScreen && (mobileWidgetView !== 'side_panel' && !!canvasWidgetId) ? 'hidden xl:flex' : 'flex'" aria-label="Pinned widgets side panel">
      <div class="flex items-center justify-between gap-2 border-b border-muted px-3 py-2"><h2 class="font-semibold text-sm">Pinned widgets <span class="text-muted">{{ sideWidgets.length }}</span></h2><UButton v-if="canvasWidgetId && !isWideScreen" size="xs" variant="soft" label="Show Canvas" @click="mobileWidgetView = 'canvas'" /><UButton size="xs" variant="ghost" icon="i-lucide-panel-right-close" aria-label="Clear pinned widgets" @click="clearPlacedWidget('side_panel')" /></div>
      <div class="min-h-0 flex-1 overflow-y-auto p-3 space-y-3">
        <div v-if="workspaceLayoutError" role="status" class="rounded border border-warning/40 p-2 text-xs text-muted">{{ workspaceLayoutError }} <UButton size="xs" variant="ghost" label="Sync this layout" @click="retryWorkspaceLayoutSync" /></div>
        <WidgetsWidgetTileGrid :tiles="sideTiles" narrow @reorder="reorderPlaced('side_panel', $event)" @resize="(id, size, height) => resizePlaced('side_panel', id, size, height)">
          <template #default="{ tile }"><section v-for="item in sideWidgets.filter(entry => entry.instanceId === tile.id)" :key="item.instanceId" class="rounded-xl border border-default bg-default/70 p-2 space-y-2">
          <div class="flex items-center justify-between gap-2"><h3 class="truncate text-xs font-semibold">{{ item.block?.label || 'Widget unavailable' }}</h3><UButton size="xs" variant="ghost" icon="i-lucide-x" :aria-label="`Unpin ${item.block?.label || 'widget'}`" @click="unpinSideWidget(item.instanceId)" /></div>
          <template v-if="item.block"><WidgetsWidgetInstance :block="item.block" size="wide" /><WidgetsWidgetPlacementBar placement="side_panel" :dashboard-destination="widgetDestination" :dashboards="widgetDashboards" @update:dashboard-destination="widgetDestination = $event" @place="placeWidget(item.block!, $event)" @pin-dashboard="pinChatWidget(item.block!)" /></template>
          <div v-else role="status" class="text-sm text-muted">Widget unavailable. <UButton size="xs" variant="ghost" label="Retry" @click="restoreWidgetLayout(activeProjectId)" /></div>
          </section></template>
        </WidgetsWidgetTileGrid>
      </div>
    </aside>
    <!-- Docked Right-Hand Coding Workspace Panel (wide screens: xl+) -->
    <aside
      v-if="codingWorkspaceOpen && codingWorkspacePlacement === 'side'"
      class="hidden xl:flex w-[38%] min-w-[360px] max-w-[640px] shrink-0 flex-col min-h-0 overflow-hidden border-l border-muted bg-elevated/60"
      aria-label="Coding workspace side panel"
    >
      <OpenCodeChatWorkspace
        placement="side"
        :connectors="connectors"
        :refresh-key="codingRefreshKey"
        :active-session="codingSession"
        @select="codingSession = $event"
        @send="sendMessage"
        @update:placement="setCodingWorkspacePlacement"
        @close="closeCodingWorkspace"
      />
    </aside>

    <!-- Slideover fallback for docked Coding Workspace on smaller screens (< xl) -->
    <USlideover
      v-if="codingWorkspaceOpen && codingWorkspacePlacement === 'side' && !isWideScreen"
      :open="codingWorkspaceOpen && codingWorkspacePlacement === 'side' && !isWideScreen"
      side="right"
      title="Coding workspace"
      @update:open="(v) => { if (!v) setCodingWorkspacePlacement('inline') }"
    >
      <template #body>
        <OpenCodeChatWorkspace
          placement="side"
          :connectors="connectors"
          :refresh-key="codingRefreshKey"
          :active-session="codingSession"
          @select="codingSession = $event"
          @send="sendMessage"
          @update:placement="setCodingWorkspacePlacement"
          @close="closeCodingWorkspace"
        />
      </template>
    </USlideover>

    <!-- Collapsible Right-Hand Artifact / Live Canvas Panel (wide screens: xl+) -->
    <aside
      v-if="activeArtifact && artifactPanelOpen"
      class="hidden xl:flex w-[46%] min-w-[420px] max-w-[820px] shrink-0 flex-col min-h-0 overflow-hidden border-l border-muted bg-elevated/60"
      aria-label="Live Canvas panel"
    >
      <div class="px-4 py-2.5 border-b border-muted bg-elevated flex items-center justify-between gap-2 text-xs shrink-0">
        <div class="flex items-center gap-2 min-w-0">
          <UIcon
            :name="activeArtifact.kind === 'slides' ? 'i-lucide-presentation' : activeArtifact.kind === 'html' ? 'i-lucide-code-2' : activeArtifact.kind === 'markdown' ? 'i-lucide-file-text' : 'i-lucide-globe'"
            class="size-4 text-primary shrink-0"
          />
          <span class="font-semibold text-highlighted truncate">{{ activeArtifact.title }}</span>
          <UBadge color="primary" variant="soft" size="xs" class="capitalize shrink-0">
            {{ activeArtifact.kind === 'html' ? 'Live HTML' : activeArtifact.kind === 'url' ? 'Website' : activeArtifact.kind === 'markdown' ? 'Document' : 'Slides' }}
          </UBadge>
          <UBadge v-if="activeArtifact.dirty" color="warning" variant="subtle" size="xs" class="shrink-0">
            Unsaved
          </UBadge>
        </div>
        <div class="flex items-center gap-1 shrink-0">
          <template v-if="activeArtifact.kind !== 'url'">
            <UButton
              size="xs"
              :color="canvasMode === 'preview' ? 'primary' : 'neutral'"
              :variant="canvasMode === 'preview' ? 'soft' : 'ghost'"
              icon="i-lucide-eye"
              label="Preview"
              @click="canvasMode = 'preview'"
            />
            <UButton
              size="xs"
              :color="canvasMode === 'edit' ? 'primary' : 'neutral'"
              :variant="canvasMode === 'edit' ? 'soft' : 'ghost'"
              icon="i-lucide-pencil"
              label="Edit"
              @click="canvasMode = 'edit'"
            />
            <UButton
              size="xs"
              :color="canvasSyncWithChat ? 'success' : 'neutral'"
              :variant="canvasSyncWithChat ? 'subtle' : 'ghost'"
              icon="i-lucide-refresh-cw"
              :label="canvasSyncWithChat ? 'Syncing' : 'Paused'"
              title="Automatically send this document to Chat and apply updates in place"
              @click="canvasSyncWithChat = !canvasSyncWithChat"
            />
          </template>
          <UButton
            v-if="activeArtifact.kind === 'url'"
            :to="activeArtifact.content"
            target="_blank"
            rel="noopener noreferrer"
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-external-link"
            aria-label="Open in new tab"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-panel-right-close"
            aria-label="Collapse Live Canvas panel"
            @click="closeArtifactPanel"
          />
        </div>
      </div>

      <!-- Save-to-Files bar for editable Canvas documents -->
      <div
        v-if="activeArtifact.kind !== 'url'"
        class="px-3 py-2 border-b border-muted bg-default/70 flex items-center gap-2 text-xs shrink-0"
      >
        <UIcon name="i-lucide-folder" class="size-3.5 text-muted shrink-0" />
        <input
          v-model="canvasFilePath"
          type="text"
          placeholder="path/to/document.md"
          aria-label="Sandboxed file path"
          class="flex-1 min-w-0 rounded border border-muted bg-default px-2 py-1 font-mono text-[11px] text-default focus:outline-none focus:border-primary"
        >
        <UButton
          v-if="canRunCanvasInSandbox"
          size="xs"
          color="success"
          variant="soft"
          icon="i-lucide-play"
          :disabled="!!canvasRunAbort"
          label="Run in Sandbox"
          @click="runCanvasInSandbox"
        />
        <UButton
          size="xs"
          color="primary"
          variant="soft"
          icon="i-lucide-save"
          :loading="savingCanvas"
          label="Save to Files"
          @click="saveCanvasToFiles"
        />
      </div>

      <div class="flex flex-1 min-h-0 flex-col p-3" :class="canvasTerminalVisible ? 'gap-2 overflow-hidden' : 'overflow-y-auto'">
        <textarea
          v-if="activeArtifact.kind !== 'url' && canvasMode === 'edit'"
          :value="activeArtifact.content"
          aria-label="Edit Live Canvas document"
          class="w-full flex-1 rounded-lg border border-muted bg-default p-3 font-mono text-xs text-default resize-none focus:outline-none focus:border-primary"
          :class="canvasTerminalVisible ? 'min-h-0' : 'min-h-[420px]'"
          @input="updateArtifactContent(($event.target as HTMLTextAreaElement).value, true)"
        />
        <div
          v-else-if="activeArtifact.kind === 'code'"
          class="rounded-xl border border-muted bg-default p-3"
          :class="canvasTerminalVisible ? 'flex-1 min-h-0 overflow-auto' : 'overflow-x-auto'"
        >
          <pre class="font-mono text-xs text-default whitespace-pre"><code>{{ activeArtifact.content }}</code></pre>
        </div>
        <SlideDeckViewer
          v-else-if="activeArtifact.kind === 'slides'"
          :source="activeArtifact.content"
          :title="activeArtifact.title"
          in-side-panel
          class="my-0"
        />
        <div
          v-else-if="activeArtifact.kind === 'markdown'"
          class="rounded-xl border border-muted bg-default p-4"
        >
          <MarkdownRenderer :content="activeArtifact.content" />
        </div>
        <iframe
          v-else-if="activeArtifact.kind === 'html'"
          sandbox="allow-scripts"
          :srcdoc="activeArtifact.content"
          :title="activeArtifact.title"
          class="w-full flex-1 min-h-[400px] rounded-lg border border-muted bg-white"
        />
        <div v-else-if="activeArtifact.kind === 'url'" class="flex-1 flex flex-col gap-2 min-h-0">
          <iframe
            sandbox="allow-scripts allow-same-origin allow-forms allow-popups"
            :src="activeArtifact.content"
            :title="activeArtifact.title"
            class="w-full flex-1 min-h-[400px] rounded-lg border border-muted bg-white"
          />
          <p class="text-[11px] text-muted px-1">
            Some websites block embedded frames via <code class="font-mono">X-Frame-Options</code>. Use the external link icon above to open directly.
          </p>
        </div>
        <div v-if="canvasTerminalVisible" class="h-[36%] min-h-[180px] max-h-[50%] shrink-0">
          <CanvasSandboxOutput
            docked
            :draft="canvasTerminalDraft"
            :run="!canvasTerminalDraft && canvasRun?.artifactId === activeArtifact.id ? canvasRun : undefined"
            @confirm="confirmCanvasRun"
            @cancel="canvasRunDraft = null"
            @stop="stopCanvasRun"
            @open-source="openCanvasRunSource"
          />
        </div>
      </div>
    </aside>

    <!-- Slideover fallback for Live Canvas Panel on smaller screens (< xl) -->
    <USlideover
      v-if="activeArtifact && !isWideScreen"
      :open="artifactPanelOpen && !isWideScreen"
      side="right"
      :title="activeArtifact.title"
      @update:open="(v) => { if (!v) closeArtifactPanel() }"
    >
      <template #body>
        <div class="flex h-full min-h-0 flex-col gap-3" :class="canvasTerminalVisible ? 'overflow-hidden' : 'overflow-y-auto'">
          <div v-if="activeArtifact.kind !== 'url'" class="flex flex-wrap items-center gap-2">
            <UButton
              size="xs"
              :color="canvasMode === 'preview' ? 'primary' : 'neutral'"
              :variant="canvasMode === 'preview' ? 'soft' : 'outline'"
              label="Preview"
              @click="canvasMode = 'preview'"
            />
            <UButton
              size="xs"
              :color="canvasMode === 'edit' ? 'primary' : 'neutral'"
              :variant="canvasMode === 'edit' ? 'soft' : 'outline'"
              label="Edit"
              @click="canvasMode = 'edit'"
            />
            <UButton
              v-if="canRunCanvasInSandbox"
              size="xs"
              color="success"
              variant="soft"
              icon="i-lucide-play"
              :disabled="!!canvasRunAbort"
              label="Run in Sandbox"
              @click="runCanvasInSandbox"
            />
            <UButton
              size="xs"
              color="primary"
              variant="soft"
              icon="i-lucide-save"
              :loading="savingCanvas"
              label="Save to Files"
              @click="saveCanvasToFiles"
            />
          </div>
          <textarea
            v-if="activeArtifact.kind !== 'url' && canvasMode === 'edit'"
            :value="activeArtifact.content"
            aria-label="Edit Live Canvas document"
            class="w-full flex-1 rounded-lg border border-muted bg-default p-3 font-mono text-xs text-default resize-none focus:outline-none focus:border-primary"
            :class="canvasTerminalVisible ? 'min-h-0' : 'min-h-[55vh]'"
            @input="updateArtifactContent(($event.target as HTMLTextAreaElement).value, true)"
          />
          <div
            v-else-if="activeArtifact.kind === 'code'"
            class="rounded-xl border border-muted bg-default p-3"
            :class="canvasTerminalVisible ? 'flex-1 min-h-0 overflow-auto' : 'overflow-x-auto'"
          >
            <pre class="font-mono text-xs text-default whitespace-pre"><code>{{ activeArtifact.content }}</code></pre>
          </div>
          <SlideDeckViewer
            v-else-if="activeArtifact.kind === 'slides'"
            :source="activeArtifact.content"
            :title="activeArtifact.title"
            in-side-panel
          />
          <div
            v-else-if="activeArtifact.kind === 'markdown'"
            class="rounded-xl border border-muted bg-default p-4"
          >
            <MarkdownRenderer :content="activeArtifact.content" />
          </div>
          <iframe
            v-else-if="activeArtifact.kind === 'html'"
            sandbox="allow-scripts"
            :srcdoc="activeArtifact.content"
            :title="activeArtifact.title"
            class="w-full flex-1 min-h-[65vh] rounded-lg border border-muted bg-white"
          />
          <iframe
            v-else-if="activeArtifact.kind === 'url'"
            sandbox="allow-scripts allow-same-origin allow-forms allow-popups"
            :src="activeArtifact.content"
            :title="activeArtifact.title"
            class="w-full flex-1 min-h-[65vh] rounded-lg border border-muted bg-white"
          />
          <div v-if="canvasTerminalVisible" class="h-[38%] min-h-[190px] shrink-0">
            <CanvasSandboxOutput
              docked
              :draft="canvasTerminalDraft"
              :run="!canvasTerminalDraft && canvasRun?.artifactId === activeArtifact.id ? canvasRun : undefined"
              @confirm="confirmCanvasRun"
              @cancel="canvasRunDraft = null"
              @stop="stopCanvasRun"
              @open-source="openCanvasRunSource"
            />
          </div>
        </div>
      </template>
    </USlideover>

    <!-- Move Conversation to Another Project / Workspace Modal -->
    <UModal v-model:open="moveModalOpen" title="Move Chat to Another Project">
      <template #body>
        <div class="space-y-4 text-xs">
          <p class="text-muted">
            Move <strong class="text-highlighted">{{ moveConvTitle }}</strong> (all messages and compaction checkpoints) into another project or shared workspace. Personal memories remain private.
          </p>
          <UFormField label="Destination project / workspace">
            <select
              v-model="moveTargetProjectId"
              aria-label="Destination project"
              class="w-full rounded-md border border-default bg-default px-2.5 py-2 text-xs text-default"
            >
              <option v-for="opt in movableTargetProjects" :key="opt.id" :value="opt.id">
                {{ opt.label }}
              </option>
            </select>
          </UFormField>
          <div class="flex justify-end gap-2 pt-2 border-t border-muted">
            <UButton size="xs" color="neutral" variant="ghost" label="Cancel" @click="moveModalOpen = false" />
            <UButton
              size="xs"
              color="primary"
              icon="i-lucide-folder-input"
              :loading="movingConversation"
              :disabled="!moveTargetProjectId"
              label="Move chat"
              @click="confirmMoveConversation"
            />
          </div>
        </div>
      </template>
    </UModal>

    <!-- Inline Attach & Upload File Modal -->
    <UModal v-model:open="attachModalOpen" title="Attach or Upload Files">
      <template #body>
        <div class="space-y-4 text-xs">
          <div v-if="fileConnectors.length === 0" class="rounded-lg border border-muted bg-muted/40 p-4 text-muted space-y-2">
            <p class="font-medium text-highlighted">No online file connector</p>
            <p>
              Run <code class="font-mono text-default">lma files setup</code> and <code class="font-mono text-default">lma connect</code> on your machine to upload and attach files.
            </p>
          </div>

          <template v-else>
            <div class="flex flex-wrap items-center justify-between gap-2">
              <select
                v-model="attachConnectorId"
                aria-label="Select file connector"
                class="rounded-md border border-default bg-elevated px-2.5 py-1.5 text-xs text-default flex-1 min-w-40"
                @change="browseAttachDir('')"
              >
                <option v-for="c in fileConnectors" :key="c.id" :value="c.id">
                  {{ c.device_name || c.id.slice(0, 8) }} ({{ c.id.slice(0, 8) }})
                </option>
              </select>

              <label class="inline-flex items-center gap-1.5 cursor-pointer rounded-md bg-primary text-inverted px-3 py-1.5 text-xs font-medium hover:opacity-90">
                <UIcon name="i-lucide-upload" class="size-3.5" />
                <span>{{ attachUploading ? 'Uploading…' : 'Upload & attach' }}</span>
                <input
                  type="file"
                  multiple
                  class="sr-only"
                  :disabled="attachUploading"
                  @change="handleChatFileUpload"
                >
              </label>
            </div>

            <div class="flex items-center justify-between gap-2 text-muted">
              <div class="flex items-center gap-1.5 min-w-0">
                <UButton
                  v-if="attachDirPath"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-arrow-up"
                  aria-label="Parent folder"
                  @click="goAttachParentDir"
                />
                <span class="font-mono truncate">/{{ attachDirPath || '' }}</span>
              </div>
              <NuxtLink to="/files" class="text-primary hover:underline shrink-0" @click="attachModalOpen = false">
                Full file manager →
              </NuxtLink>
            </div>

            <UAlert
              v-if="attachError"
              color="warning"
              variant="soft"
              icon="i-lucide-alert-triangle"
              :title="attachError"
            />

            <div v-else-if="attachLoading" class="py-6 text-center text-muted">
              Loading files…
            </div>

            <div v-else-if="attachEntries.length === 0" class="rounded-lg border border-dashed border-muted p-6 text-center text-muted">
              This folder is empty. Click <strong>Upload &amp; attach</strong> above to save a file here and attach it to your chat.
            </div>

            <ul v-else class="divide-y divide-muted rounded-lg border border-muted bg-default max-h-56 overflow-y-auto">
              <li
                v-for="entry in attachEntries"
                :key="entry.path"
                class="px-3 py-2 flex items-center justify-between gap-2 hover:bg-muted/40"
              >
                <button
                  type="button"
                  class="flex items-center gap-2 min-w-0 flex-1 text-left"
                  @click="entry.is_dir ? browseAttachDir(entry.path) : previewAttachFile(entry)"
                >
                  <UIcon
                    :name="entry.is_dir ? 'i-lucide-folder' : 'i-lucide-file-text'"
                    class="size-4 shrink-0"
                    :class="entry.is_dir ? 'text-primary' : 'text-muted'"
                  />
                  <span class="truncate text-default font-medium">{{ entry.name }}</span>
                </button>

                <div v-if="!entry.is_dir" class="flex items-center gap-1 shrink-0">
                  <UButton
                    v-if="isCanvasEditableEntry(entry)"
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    icon="i-lucide-panel-right"
                    label="Canvas"
                    title="Open in Live Canvas for multi-turn editing"
                    @click="openFileInCanvas(entry)"
                  />
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    label="Preview"
                    @click="previewAttachFile(entry)"
                  />
                  <UButton
                    size="xs"
                    color="primary"
                    variant="soft"
                    label="Attach"
                    @click="attachEntryToDraft(entry)"
                  />
                </div>
              </li>
            </ul>

            <!-- Inline file preview -->
            <div v-if="attachPreviewEntry" class="rounded-lg border border-muted bg-muted/30 p-3 space-y-2">
              <div class="flex items-center justify-between gap-2">
                <p class="font-medium text-highlighted truncate">
                  Preview: {{ attachPreviewEntry.name }}
                </p>
                <div class="flex items-center gap-1.5">
                  <UButton
                    size="xs"
                    color="primary"
                    variant="soft"
                    label="Attach to chat"
                    @click="attachEntryToDraft(attachPreviewEntry)"
                  />
                  <UButton
                    size="xs"
                    color="neutral"
                    variant="ghost"
                    icon="i-lucide-x"
                    aria-label="Close preview"
                    @click="attachPreviewEntry = null"
                  />
                </div>
              </div>
              <img
                v-if="attachPreviewImageUrl"
                :src="attachPreviewImageUrl"
                :alt="attachPreviewEntry.name"
                class="max-h-48 rounded border border-muted object-contain"
              >
              <pre
                v-else
                class="max-h-40 overflow-auto rounded bg-default p-2 font-mono text-[11px] text-default whitespace-pre-wrap"
              >{{ attachPreviewText || 'Loading preview…' }}</pre>
            </div>
          </template>
        </div>
      </template>

      <template #footer>
        <div class="flex justify-end w-full">
          <UButton color="primary" label="Done" @click="attachModalOpen = false" />
        </div>
      </template>
    </UModal>

    <!-- Optional Divided Work Mode Modal -->
    <UModal v-model:open="dividedModalOpen" title="Divided Work Mode (Multi-Model)">
      <template #body>
        <div class="space-y-4 text-xs">
          <p class="text-muted">
            Split a task across explicit roles (e.g. Planner &amp; Reviewer) with per-role model/connector assignment, provenance tracking, and unified cancellation.
          </p>

          <div class="flex items-center gap-2">
            <span class="font-medium text-default">Execution mode:</span>
            <UButton
              size="xs"
              :color="dividedMode === 'sequential' ? 'primary' : 'neutral'"
              :variant="dividedMode === 'sequential' ? 'soft' : 'outline'"
              label="Sequential"
              @click="dividedMode = 'sequential'"
            />
            <UButton
              size="xs"
              :color="dividedMode === 'parallel' ? 'primary' : 'neutral'"
              :variant="dividedMode === 'parallel' ? 'soft' : 'outline'"
              label="Parallel"
              @click="dividedMode = 'parallel'"
            />
          </div>

          <UFormField label="Task prompt">
            <UTextarea
              v-model="dividedPrompt"
              :rows="2"
              placeholder="Describe the task to divide across models…"
              class="w-full"
            />
          </UFormField>

          <div class="space-y-2">
            <div
              v-for="(role, idx) in dividedRoles"
              :key="idx"
              class="rounded-lg border border-muted bg-muted/30 p-2.5 grid gap-2 sm:grid-cols-3"
            >
              <UInput v-model="role.name" size="xs" placeholder="Role name" aria-label="Role name" />
              <UInput v-model="role.model" size="xs" placeholder="Model (or current)" aria-label="Role model" />
              <select
                v-model="role.connector_id"
                aria-label="Role connector"
                class="rounded-md border border-default bg-default px-2 py-1 text-xs text-default"
              >
                <option value="auto">Auto connector</option>
                <option v-for="c in connectors" :key="c.id" :value="c.id">
                  {{ c.device_name || c.id }}
                </option>
              </select>
              <UInput
                v-model="role.prompt"
                size="xs"
                placeholder="Role instructions"
                class="sm:col-span-3"
                aria-label="Role instructions"
              />
            </div>
          </div>

          <!-- Subtask provenance trail -->
          <div v-if="dividedSubtasks.length > 0" class="space-y-1.5 border-t border-muted pt-3">
            <p class="font-semibold text-highlighted">Subtask provenance</p>
            <div
              v-for="(sub, idx) in dividedSubtasks"
              :key="idx"
              class="rounded border border-muted bg-default p-2 flex items-center justify-between gap-2"
            >
              <div>
                <p class="font-medium text-highlighted">{{ sub.role }} · <span class="font-mono">{{ sub.model }}</span></p>
                <p class="text-muted">{{ sub.device_name || sub.connector_id || 'auto' }}</p>
              </div>
              <UBadge
                :color="sub.status === 'completed' ? 'success' : sub.status === 'failed' ? 'error' : sub.status === 'cancelled' ? 'warning' : 'primary'"
                variant="soft"
                size="xs"
              >
                {{ sub.status }}
              </UBadge>
            </div>
          </div>

          <div class="flex justify-end gap-2 pt-2">
            <UButton
              v-if="dividedRunning"
              color="error"
              variant="soft"
              size="sm"
              label="Cancel all subtasks"
              @click="stopGeneration"
            />
            <UButton
              color="primary"
              size="sm"
              :loading="dividedRunning"
              label="Run divided task"
              @click="runDividedWork"
            />
          </div>
        </div>
      </template>
    </UModal>

    <UModal v-model:open="contextInspectorOpen" title="Context inspector">
      <template #body>
        <div class="space-y-4 text-sm max-h-[70vh] overflow-y-auto">
          <div class="grid grid-cols-2 gap-2">
            <div class="rounded-lg border border-muted p-3"><p class="text-muted text-xs">Current utilization</p><p class="font-medium">{{ effectiveContextUsage.usedTokens.toLocaleString() }} / {{ effectiveContextUsage.limitTokens.toLocaleString() }} tokens ({{ effectiveContextUsage.percent }}%)</p></div>
            <div class="rounded-lg border border-muted p-3"><p class="text-muted text-xs">Available</p><p class="font-medium">{{ (serverContextUsage?.available_tokens ?? Math.max(0, effectiveContextUsage.limitTokens - effectiveContextUsage.usedTokens)).toLocaleString() }} tokens</p></div>
            <div class="rounded-lg border border-muted p-3"><p class="text-muted text-xs">Selected strategy</p><p class="font-medium capitalize">{{ selectedCompactionStrategy.replaceAll('_', ' ') }}</p></div>
            <div class="rounded-lg border border-muted p-3"><p class="text-muted text-xs">Trigger</p><p class="font-medium">{{ (effectiveCompaction.high_watermark || .8) * 100 }}%</p></div>
          </div>
          <p v-if="serverContextUsage?.history_capacity_tokens" class="text-xs text-muted">History budget {{ serverContextUsage.history_capacity_tokens.toLocaleString() }} tokens after protected content, tools, {{ serverContextUsage.output_reservation_tokens?.toLocaleString() }} output tokens, and {{ serverContextUsage.safety_tokens?.toLocaleString() }} safety tokens.</p>
          <div><p class="font-medium mb-2">Compaction history</p>
            <p v-if="!checkpoints.length" class="text-muted text-xs">No checkpoints yet. The full conversation remains available.</p>
            <div v-for="cp in [...checkpoints].reverse()" :key="cp.id" class="rounded-lg border border-muted p-3 mb-2 space-y-1">
              <p class="font-medium">{{ cp.strategy?.replaceAll('_', ' ') || cp.trigger || 'Compaction' }} · {{ cp.created_at ? new Date(cp.created_at).toLocaleString() : 'In progress' }}</p>
              <p class="text-xs text-muted">{{ cp.reason || cp.status || 'Saved' }} · {{ cp.source_message_ids?.length || 0 }} archived · {{ cp.retained_source_ids?.length || 0 }} retained messages</p>
              <p v-if="cp.tokens_before || cp.tokens_after" class="text-xs text-muted">{{ cp.tokens_before || '—' }} → {{ cp.tokens_after || '—' }} tokens</p>
              <p v-if="cp.latency_ms || cp.verification_result" class="text-xs text-muted">{{ cp.latency_ms ?? '—' }} ms · {{ cp.verification_result || 'Verification unavailable' }}</p>
              <p v-if="cp.fallback_reason" class="text-xs text-warning">Fallback: {{ cp.fallback_reason }}</p>
              <p v-if="cp.retained_source_ids?.length" class="text-xs text-muted">Retained IDs: {{ cp.retained_source_ids.join(', ') }}</p>
              <p v-if="cp.retrieved_source_ids?.length" class="text-xs text-muted">Retrieved memories: {{ cp.retrieved_source_ids.join(', ') }}</p>
              <details v-if="cp.summary"><summary class="text-xs cursor-pointer text-primary">Inspect retained context and sources</summary>
                <p class="text-xs font-medium mt-2">Archived source messages</p>
                <p v-for="id in cp.source_message_ids || [cp.covered_until_message_id]" :key="id" class="text-xs text-muted">{{ compactionSourceLabel(id) }}</p>
                <p class="text-xs font-medium mt-2">Compacted context</p><pre class="whitespace-pre-wrap text-xs mt-1">{{ cp.summary }}</pre>
              </details>
              <p v-if="cp.error" class="text-xs text-error">{{ cp.error }}</p>
            </div>
          </div>
          <p class="text-xs text-muted">Original messages are preserved. Retrieval uses original sources when available; summaries and passages appear in the checkpoint above. Latency and verification details appear when supplied by the runtime.</p>
          <UButton size="sm" color="primary" variant="soft" :disabled="!activeConversationId || unsavedSession" label="Compact now" @click="contextInspectorOpen = false; openCompactPreview()" />
        </div>
      </template>
    </UModal>

    <!-- Manual Compaction Preview Modal -->
    <UModal v-model:open="compactModalOpen" title="Compact Conversation Context">
      <template #body>
        <div v-if="compactLoading" class="py-6 text-center text-xs text-muted">
          Generating checkpoint preview…
        </div>
        <div v-else-if="compactPreview" class="space-y-3 text-xs">
          <p class="text-muted">
            Review the proposed summary checkpoint below. Applying it reduces prompt tokens for future turns while keeping your full original transcript intact.
          </p>
          <div class="rounded-lg border border-muted bg-muted/40 p-3 max-h-64 overflow-y-auto">
            <MarkdownRenderer :content="compactPreview.proposed_summary" />
          </div>
          <div class="flex justify-end gap-2 pt-2">
            <UButton color="neutral" variant="ghost" label="Cancel" @click="compactModalOpen = false" />
            <UButton color="primary" :loading="compactApplying" label="Apply checkpoint" @click="applyCompact" />
          </div>
        </div>
      </template>
    </UModal>
  </div>
</template>
