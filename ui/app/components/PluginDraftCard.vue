<script setup lang="ts">
export interface ChatPluginVerifyCheck {
  name: string
  passed: boolean
  message: string
}

export interface ChatPluginDraftParam {
  name: string
  type: string
  description?: string
  required?: boolean
  default?: string
  enum?: string[]
}

export interface ChatPluginDraftTool {
  name: string
  description: string
  command: string
  execution_target: string
  sandbox_image?: string
  sandbox_network?: boolean
  read_only?: boolean
  require_confirmation?: boolean
  parameters?: ChatPluginDraftParam[]
}

export interface ChatPluginDraft {
  slug: string
  name: string
  description: string
  kind: 'skill' | 'command' | 'mcp' | string
  tags?: string[]
  yaml_manifest: string
  verification: {
    ok: boolean
    kind?: string
    manifest_sha256?: string
    checks?: ChatPluginVerifyCheck[]
  }
  risk_level: 'low' | 'medium' | 'high' | string
  test_mode: 'ephemeral_skill' | 'sandbox_command' | 'download_only' | string
  warnings?: string[]
  instructions?: string
  tools?: ChatPluginDraftTool[]
  example_prompts?: string[]
  test_tool_name?: string
  test_args?: Record<string, unknown>
}

export interface EphemeralSkillPayload {
  slug: string
  name: string
  description: string
  instructions: string
}

const props = defineProps<{
  draft: ChatPluginDraft
  activeEphemeralSlugs?: string[]
}>()

const emit = defineEmits<{
  (e: 'toggle-ephemeral-skill', skill: EphemeralSkillPayload): void
  (e: 'try-prompt', prompt: string): void
}>()

const api = useApi()
const toast = useToast()
const { artifact, panelOpen, openArtifact } = useChatArtifact()
const { connectors } = useConnectors()

const draftArtifactId = computed(() => `plugin-draft:${props.draft.slug || 'draft'}`)
const isOpenInCanvas = computed(() => panelOpen.value && artifact.value?.id === draftArtifactId.value)
const effectiveYaml = computed(() =>
  isOpenInCanvas.value && typeof artifact.value?.content === 'string'
    ? artifact.value.content
    : props.draft.yaml_manifest,
)
const hasCanvasEdits = computed(() => effectiveYaml.value !== props.draft.yaml_manifest)

const liveVerification = ref<ChatPluginDraft['verification'] | null>(null)
const verifyingLive = ref(false)
watch(
  () => props.draft.yaml_manifest,
  () => {
    liveVerification.value = null
  },
)
const activeVerification = computed(() => liveVerification.value ?? props.draft.verification)

function openDraftInCanvas() {
  openArtifact({
    id: draftArtifactId.value,
    kind: 'code',
    language: 'yaml',
    title: `${props.draft.slug || 'plugin'}.yaml`,
    content: effectiveYaml.value,
  })
}

async function reverifyCanvasYaml() {
  verifyingLive.value = true
  try {
    const res = await api.request<ChatPluginDraft['verification']>('/v1/plugins/store/verify', {
      method: 'POST',
      body: {
        slug: props.draft.slug,
        description: props.draft.description,
        yaml_manifest: effectiveYaml.value,
      },
    })
    liveVerification.value = res
    showChecks.value = !res.ok
    toast.add({
      title: res.ok ? 'Canvas YAML passed verification' : 'Canvas YAML has validation issues',
      color: res.ok ? 'success' : 'warning',
    })
  } catch (err) {
    toast.add({
      title: 'Verification failed',
      description: String(err),
      color: 'error',
    })
  } finally {
    verifyingLive.value = false
  }
}

function extractSkillInstructionsFromYaml(yamlText: string): string {
  const blockMatch = yamlText.match(/^instructions:\s*[|>]-?\s*\n((?:[ \t]+.*(?:\n|$))*)/m)
  if (blockMatch && blockMatch[1]) {
    const lines = blockMatch[1].split('\n')
    const nonEmpty = lines.filter(l => l.trim().length > 0)
    const minIndent = nonEmpty.reduce((min, l) => {
      const m = l.match(/^[ \t]*/)
      return Math.min(min, m ? m[0].length : 0)
    }, Infinity)
    if (Number.isFinite(minIndent)) {
      return lines.map(l => l.slice(minIndent)).join('\n').trim()
    }
  }
  const inlineMatch = yamlText.match(/^instructions:\s*["']?(.+?)["']?\s*$/m)
  if (inlineMatch && inlineMatch[1]) return inlineMatch[1].trim()
  return props.draft.instructions || ''
}

const showYaml = ref(false)
const showChecks = ref(!props.draft.verification?.ok)
const savingSkill = ref(false)
const skillSaved = ref(false)

// Sandbox command tester state
const testerOpen = ref(false)
const sandboxConnectors = computed(() =>
  connectors.value.filter(c => !c.shared && c.connected && c.healthy && c.capabilities?.files?.allow_execute),
)
const selectedSandboxConnId = ref('')
watch(
  sandboxConnectors,
  (list) => {
    if (!selectedSandboxConnId.value && list.length > 0) {
      selectedSandboxConnId.value = list[0]?.id ?? ''
    } else if (selectedSandboxConnId.value && !list.some(c => c.id === selectedSandboxConnId.value)) {
      selectedSandboxConnId.value = list[0]?.id ?? ''
    }
  },
  { immediate: true },
)

const selectedToolName = ref(props.draft.test_tool_name || props.draft.tools?.[0]?.name || '')
const selectedTool = computed(() =>
  props.draft.tools?.find(t => t.name === selectedToolName.value) ?? props.draft.tools?.[0] ?? null,
)
const paramInputs = reactive<Record<string, string>>({})

watch(
  selectedTool,
  (tool) => {
    if (!tool?.parameters) return
    for (const p of tool.parameters) {
      if (paramInputs[p.name] === undefined) {
        const pre = props.draft.test_args?.[p.name]
        paramInputs[p.name] = pre !== undefined ? String(pre) : (p.default ?? '')
      }
    }
  },
  { immediate: true },
)

const runningTest = ref(false)
const testResult = ref<{
  ok: boolean
  image?: string
  command?: string[]
  exit_code: number
  duration_ms: number
  timed_out?: boolean
  stdout?: string
  stderr?: string
  error?: string
} | null>(null)

const isTestingEphemeralSkill = computed(() =>
  Boolean(props.activeEphemeralSlugs?.includes(props.draft.slug.toLowerCase())),
)

const riskColor = computed<'success' | 'warning' | 'error'>(() => {
  if (props.draft.risk_level === 'low') return 'success'
  if (props.draft.risk_level === 'medium') return 'warning'
  return 'error'
})

function downloadYaml() {
  const blob = new Blob([effectiveYaml.value], { type: 'text/yaml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${props.draft.slug || 'plugin'}.yaml`
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  URL.revokeObjectURL(url)
}

function toggleEphemeralSkill() {
  const inst = hasCanvasEdits.value
    ? extractSkillInstructionsFromYaml(effectiveYaml.value)
    : (props.draft.instructions || '')
  if (!inst) return
  emit('toggle-ephemeral-skill', {
    slug: props.draft.slug.toLowerCase(),
    name: props.draft.name || props.draft.slug,
    description: props.draft.description,
    instructions: inst,
  })
}

async function saveDraftSkill() {
  savingSkill.value = true
  try {
    await api.request('/v1/skills', {
      method: 'POST',
      body: {
        yaml_manifest: effectiveYaml.value,
        enabled: true,
      },
    })
    skillSaved.value = true
    toast.add({
      title: `Skill "${props.draft.name || props.draft.slug}" saved`,
      description: 'Enabled in My Skills and ready in all chats.',
      color: 'success',
    })
  } catch (err) {
    toast.add({
      title: 'Failed to save skill',
      description: String(err),
      color: 'error',
    })
  } finally {
    savingSkill.value = false
  }
}

async function runSandboxTest() {
  if (!selectedSandboxConnId.value || !selectedTool.value) return
  runningTest.value = true
  testResult.value = null
  try {
    const args: Record<string, unknown> = {}
    for (const p of selectedTool.value.parameters ?? []) {
      const raw = paramInputs[p.name] ?? ''
      if (raw === '' && !p.required) continue
      if (p.type === 'integer') {
        args[p.name] = Number.parseInt(raw, 10)
      } else if (p.type === 'boolean') {
        args[p.name] = raw === 'true' || raw === '1'
      } else {
        args[p.name] = raw
      }
    }
    const res = await api.request<{
      ok: boolean
      image?: string
      command?: string[]
      exit_code: number
      duration_ms: number
      timed_out?: boolean
      stdout?: string
      stderr?: string
    }>('/v1/chat/plugins/test-draft', {
      method: 'POST',
      body: {
        connector_id: selectedSandboxConnId.value,
        yaml_manifest: effectiveYaml.value,
        tool_name: selectedTool.value.name,
        args,
      },
    })
    testResult.value = res
  } catch (err) {
    testResult.value = {
      ok: false,
      exit_code: -1,
      duration_ms: 0,
      error: String(err),
    }
  } finally {
    runningTest.value = false
  }
}
</script>

<template>
  <div class="mt-2.5 rounded-xl border border-default/70 bg-elevated/35 p-3 space-y-2.5">
    <div class="flex flex-wrap items-start justify-between gap-2">
      <div class="min-w-0 flex-1 space-y-1">
        <div class="flex flex-wrap items-center gap-1.5">
          <UIcon name="i-lucide-wrench" class="w-4 h-4 text-primary shrink-0" />
          <span class="text-xs font-semibold text-default">
            Draft Plugin: {{ draft.name || draft.slug }}
          </span>
          <code class="text-[10px] text-muted">{{ draft.slug }}</code>
          <UBadge v-if="draft.kind" size="xs" variant="subtle" color="neutral">{{ draft.kind }}</UBadge>
          <UBadge size="xs" variant="subtle" :color="activeVerification?.ok ? 'success' : 'error'">
            {{ activeVerification?.ok ? 'Valid' : 'Needs fixes' }}
          </UBadge>
          <UBadge size="xs" variant="subtle" :color="riskColor">
            {{ draft.risk_level }} risk
          </UBadge>
          <UBadge v-if="hasCanvasEdits" size="xs" variant="subtle" color="primary">
            Edited in Canvas
          </UBadge>
        </div>
        <p class="text-xs text-muted leading-snug">{{ draft.description }}</p>
      </div>

      <div class="flex flex-wrap items-center gap-1.5 shrink-0">
        <UButton
          v-if="hasCanvasEdits"
          size="xs"
          variant="soft"
          color="primary"
          icon="i-lucide-refresh-cw"
          :loading="verifyingLive"
          @click="reverifyCanvasYaml"
        >
          Re-verify
        </UButton>
        <UButton
          size="xs"
          :variant="isOpenInCanvas ? 'soft' : 'outline'"
          :color="isOpenInCanvas ? 'primary' : 'neutral'"
          icon="i-lucide-panel-right-open"
          @click="openDraftInCanvas"
        >
          {{ isOpenInCanvas ? 'In Canvas' : 'Open in Canvas' }}
        </UButton>
        <UButton
          size="xs"
          variant="ghost"
          color="neutral"
          icon="i-lucide-shield-check"
          @click="showChecks = !showChecks"
        >
          Checks
        </UButton>
        <UButton
          size="xs"
          variant="ghost"
          color="neutral"
          icon="i-lucide-file-code"
          @click="showYaml = !showYaml"
        >
          {{ showYaml ? 'Hide YAML' : 'YAML' }}
        </UButton>
        <UButton
          size="xs"
          variant="outline"
          color="neutral"
          icon="i-lucide-download"
          @click="downloadYaml"
        >
          Download
        </UButton>
      </div>
    </div>

    <!-- Warnings -->
    <div
      v-if="draft.warnings && draft.warnings.length > 0"
      class="rounded-lg border border-warning/40 bg-warning/10 px-2.5 py-2 text-[11px] text-default space-y-1"
    >
      <div class="flex items-center gap-1.5 font-medium text-warning">
        <UIcon name="i-lucide-alert-triangle" class="w-3.5 h-3.5 shrink-0" />
        <span>Safety notes</span>
      </div>
      <ul class="list-disc pl-4 space-y-0.5 text-muted">
        <li v-for="(w, i) in draft.warnings" :key="i">{{ w }}</li>
      </ul>
    </div>

    <!-- Validation checks -->
    <div
      v-if="showChecks && activeVerification?.checks?.length"
      class="rounded-lg border border-default/60 bg-default/70 px-2.5 py-2 space-y-1"
    >
      <div
        v-for="(chk, idx) in activeVerification.checks"
        :key="idx"
        class="flex items-start gap-1.5 text-[11px]"
      >
        <UIcon
          :name="chk.passed ? 'i-lucide-check-circle-2' : 'i-lucide-x-circle'"
          :class="chk.passed ? 'text-success' : 'text-error'"
          class="w-3.5 h-3.5 mt-0.5 shrink-0"
        />
        <div>
          <span class="font-medium text-default">{{ chk.name }}:</span>
          <span class="text-muted ml-1">{{ chk.message }}</span>
        </div>
      </div>
    </div>

    <!-- YAML preview -->
    <pre
      v-if="showYaml"
      class="text-[11px] font-mono bg-default/80 border border-default/60 rounded-md p-2.5 overflow-x-auto max-h-64 text-default"
    >{{ effectiveYaml }}</pre>

    <!-- Phase 2 Actions: Ephemeral Skill Testing -->
    <div v-if="draft.test_mode === 'ephemeral_skill' && activeVerification?.ok" class="flex flex-wrap items-center gap-2 pt-0.5">
      <UButton
        size="xs"
        :color="isTestingEphemeralSkill ? 'warning' : 'primary'"
        :variant="isTestingEphemeralSkill ? 'soft' : 'solid'"
        :icon="isTestingEphemeralSkill ? 'i-lucide-x' : 'i-lucide-flask-conical'"
        @click="toggleEphemeralSkill"
      >
        {{ isTestingEphemeralSkill ? 'Stop testing in this chat' : 'Test in this chat' }}
      </UButton>

      <UButton
        v-if="!skillSaved"
        size="xs"
        color="success"
        variant="soft"
        icon="i-lucide-bookmark-plus"
        :loading="savingSkill"
        @click="saveDraftSkill"
      >
        Save to My Skills
      </UButton>
      <UBadge v-else size="sm" color="success" variant="subtle">Saved to My Skills</UBadge>

      <UButton
        v-for="(prompt, idx) in (draft.example_prompts || []).slice(0, 1)"
        :key="idx"
        size="xs"
        variant="ghost"
        color="primary"
        icon="i-lucide-play"
        @click="emit('try-prompt', prompt)"
      >
        Try: {{ prompt.length > 42 ? prompt.slice(0, 42) + '…' : prompt }}
      </UButton>
    </div>

    <!-- Phase 2 Actions: Sandboxed Command Testing -->
    <div v-else-if="draft.test_mode === 'sandbox_command' && activeVerification?.ok" class="space-y-2 pt-0.5">
      <div class="flex flex-wrap items-center gap-2">
        <UButton
          size="xs"
          color="primary"
          variant="solid"
          icon="i-lucide-flask-conical"
          @click="testerOpen = !testerOpen"
        >
          {{ testerOpen ? 'Hide Sandbox Tester' : 'Test in Offline Sandbox' }}
        </UButton>
        <span class="text-[11px] text-muted">
          Runs in an isolated Docker container with network disabled.
        </span>
      </div>

      <div v-if="testerOpen" class="rounded-lg border border-default/60 bg-default/75 p-2.5 space-y-2.5">
        <div v-if="sandboxConnectors.length === 0" class="text-xs text-warning">
          No online connector with sandbox execution (`files.allow_execute`) is available. Download the YAML to test locally.
        </div>
        <template v-else>
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
            <label class="text-[11px] space-y-1">
              <span class="text-muted">Tool</span>
              <select
                v-model="selectedToolName"
                class="w-full rounded border border-default bg-default px-2 py-1 text-xs text-default"
              >
                <option v-for="t in draft.tools" :key="t.name" :value="t.name">
                  {{ t.name }} ({{ t.command }})
                </option>
              </select>
            </label>
            <label class="text-[11px] space-y-1">
              <span class="text-muted">Sandbox Device</span>
              <select
                v-model="selectedSandboxConnId"
                class="w-full rounded border border-default bg-default px-2 py-1 text-xs text-default"
              >
                <option v-for="c in sandboxConnectors" :key="c.id" :value="c.id">
                  {{ c.device_name }}
                </option>
              </select>
            </label>
          </div>

          <div v-if="selectedTool?.parameters?.length" class="space-y-1.5">
            <div v-for="p in selectedTool.parameters" :key="p.name" class="space-y-0.5">
              <label class="text-[11px] text-default flex items-center gap-1">
                <span>{{ p.name }}</span>
                <span class="text-muted">({{ p.type }}{{ p.required ? ', required' : '' }})</span>
              </label>
              <UInput
                v-model="paramInputs[p.name]"
                size="xs"
                :placeholder="p.description || p.default || `Enter ${p.name}`"
              />
            </div>
          </div>

          <div class="flex items-center gap-2">
            <UButton
              size="xs"
              color="primary"
              icon="i-lucide-play"
              :loading="runningTest"
              @click="runSandboxTest"
            >
              Run Offline Test
            </UButton>
            <span v-if="selectedTool" class="text-[10px] text-muted font-mono">
              image={{ selectedTool.sandbox_image || 'alpine:3.20' }} · --network=none
            </span>
          </div>

          <div v-if="testResult" class="rounded-md border border-default/60 bg-elevated/60 p-2 space-y-1 text-[11px]">
            <div class="flex items-center gap-2">
              <UBadge size="xs" :color="testResult.ok ? 'success' : 'error'" variant="subtle">
                {{ testResult.ok ? 'Passed' : 'Failed' }} (exit {{ testResult.exit_code }})
              </UBadge>
              <span v-if="testResult.duration_ms" class="text-muted">{{ testResult.duration_ms }}ms</span>
              <span v-if="testResult.timed_out" class="text-warning">Timed out</span>
            </div>
            <p v-if="testResult.error" class="text-error font-mono">{{ testResult.error }}</p>
            <pre v-if="testResult.stdout" class="font-mono text-[11px] whitespace-pre-wrap text-default max-h-40 overflow-y-auto">{{ testResult.stdout }}</pre>
            <pre v-if="testResult.stderr" class="font-mono text-[11px] whitespace-pre-wrap text-error max-h-32 overflow-y-auto">{{ testResult.stderr }}</pre>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>
