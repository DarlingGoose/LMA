<script setup lang="ts">
interface DraftTask {
  id: string
  name: string
  kind: 'generate' | 'reason' | 'tool' | 'validate' | 'artifact'
  dependencies: string[]
  capability_id: string
  output_name: string
  media_type: string
}

const api = useApi()
const { activeProject } = useWorkspaceContext()

const templateId = ref('custom.workflow')
const templateVersion = ref('1.0.0')
const templateName = ref('Two-Stage Structured Workflow')
const templateDescription = ref('Declarative template compiled into a validated PlanRevision.')

const tasks = ref<DraftTask[]>([
  {
    id: 'stage_1',
    name: 'Draft initial findings',
    kind: 'generate',
    dependencies: [],
    capability_id: '',
    output_name: 'draft',
    media_type: 'text/markdown',
  },
  {
    id: 'stage_2',
    name: 'Synthesize final report',
    kind: 'generate',
    dependencies: ['stage_1'],
    capability_id: '',
    output_name: 'final_report',
    media_type: 'text/markdown',
  },
])

const importText = ref('')
const serverValidation = ref<{ valid: boolean; errors?: string[]; content_hash?: string } | null>(null)
const validating = ref(false)
const importError = ref('')

const taskKinds = [
  { label: 'Generate', value: 'generate' },
  { label: 'Reason', value: 'reason' },
  { label: 'Tool (authorized capability)', value: 'tool' },
  { label: 'Validate', value: 'validate' },
  { label: 'Artifact', value: 'artifact' },
]

const capabilityPresets = [
  { label: 'None (model / pure stage)', value: '' },
  { label: 'repo.inventory (read-only)', value: 'repo.inventory' },
  { label: 'coding.session.open (isolated session)', value: 'coding.session.open' },
  { label: 'coding.file.apply (isolated edit)', value: 'coding.file.apply' },
  { label: 'coding.session.diff (read-only diff)', value: 'coding.session.diff' },
  { label: 'verify.check.run (approved sandbox check)', value: 'verify.check.run' },
  { label: 'git.repo.inspect (read-only repo/PR)', value: 'git.repo.inspect' },
  { label: 'git.branch.push (approval required, run-owned branch)', value: 'git.branch.push' },
]

// Advisory local cycle/dependency warning; server validation is authoritative.
const localWarnings = computed(() => {
  const warnings: string[] = []
  const ids = new Set(tasks.value.map(t => t.id.trim()).filter(Boolean))
  for (const t of tasks.value) {
    for (const dep of t.dependencies) {
      if (dep === t.id) warnings.push(`Task "${t.id}" cannot depend on itself.`)
      else if (!ids.has(dep)) warnings.push(`Task "${t.id}" references unknown dependency "${dep}".`)
    }
  }
  return warnings
})

// Sanitized Mermaid graph preview (labels stripped of brackets/quotes; no JS/eval).
const mermaidPreview = computed(() => {
  const lines = ['graph TD']
  for (const t of tasks.value) {
    const safeId = t.id.replace(/[^a-zA-Z0-9_]/g, '_') || 'task'
    const safeLabel = t.name.replace(/["[\]<>]/g, '')
    lines.push(`  ${safeId}["${safeLabel}"]`)
    for (const dep of t.dependencies) {
      const safeDep = dep.replace(/[^a-zA-Z0-9_]/g, '_')
      lines.push(`  ${safeDep} --> ${safeId}`)
    }
  }
  return lines.join('\n')
})

function buildDefinitionJSON() {
  const last = tasks.value[tasks.value.length - 1]
  return {
    schema_version: '1',
    id: templateId.value.trim(),
    version: templateVersion.value.trim(),
    name: templateName.value.trim(),
    description: templateDescription.value.trim(),
    mode: 'fixed',
    tasks: tasks.value.map(t => ({
      id: t.id.trim(),
      name: t.name.trim(),
      kind: t.kind,
      dependencies: t.dependencies.filter(Boolean),
      retry_class: 'transient',
      ...(t.capability_id.trim()
        ? { capability: { capability_id: t.capability_id.trim(), effect_class: 'read_only', required: true } }
        : {}),
      expected_output: {
        output_name: t.output_name.trim() || 'output',
        media_type: t.media_type.trim() || 'text/markdown',
      },
    })),
    deliverables: last
      ? [{
          name: `${last.output_name || 'output'}.md`,
          required: true,
          media_type: last.media_type || 'text/markdown',
          source_task_id: last.id.trim(),
          output_name: last.output_name.trim() || 'output',
        }]
      : [],
  }
}

const exportedJSON = computed(() => JSON.stringify(buildDefinitionJSON(), null, 2))

function addTask() {
  const nextNum = tasks.value.length + 1
  const prev = tasks.value[tasks.value.length - 1]
  tasks.value.push({
    id: `stage_${nextNum}`,
    name: `Stage ${nextNum}`,
    kind: 'generate',
    dependencies: prev ? [prev.id] : [],
    capability_id: '',
    output_name: `out_${nextNum}`,
    media_type: 'text/markdown',
  })
}

function removeTask(index: number) {
  const removed = tasks.value[index]
  tasks.value.splice(index, 1)
  if (removed) {
    for (const t of tasks.value) {
      t.dependencies = t.dependencies.filter(d => d !== removed.id)
    }
  }
}

function importFromJSON() {
  importError.value = ''
  try {
    const parsed = JSON.parse(importText.value)
    if (!parsed || typeof parsed !== 'object' || !Array.isArray(parsed.tasks)) {
      importError.value = 'Imported JSON must contain a valid tasks array.'
      return
    }
    templateId.value = String(parsed.id || 'imported.template')
    templateVersion.value = String(parsed.version || '1.0.0')
    templateName.value = String(parsed.name || 'Imported Template')
    templateDescription.value = String(parsed.description || '')
    tasks.value = parsed.tasks.map((t: Record<string, unknown>, idx: number) => ({
      id: String(t.id || `stage_${idx + 1}`),
      name: String(t.name || `Stage ${idx + 1}`),
      kind: (t.kind as DraftTask['kind']) || 'generate',
      dependencies: Array.isArray(t.dependencies) ? t.dependencies.map(String) : [],
      capability_id: String((t.capability as Record<string, unknown> | undefined)?.capability_id || ''),
      output_name: String((t.expected_output as Record<string, unknown> | undefined)?.output_name || 'output'),
      media_type: String((t.expected_output as Record<string, unknown> | undefined)?.media_type || 'text/markdown'),
    }))
    importText.value = ''
  } catch (err) {
    importError.value = `Invalid JSON: ${String(err)}`
  }
}

async function validateOnServer() {
  if (!activeProject.value?.id) return
  validating.value = true
  serverValidation.value = null
  try {
    serverValidation.value = await api.request<{ valid: boolean; errors?: string[]; content_hash?: string }>(
      `/v1/projects/${encodeURIComponent(activeProject.value.id)}/templates/validate`,
      {
        method: 'POST',
        body: buildDefinitionJSON(),
      },
    )
  } catch (err) {
    serverValidation.value = { valid: false, errors: [extractApiError(err).message] }
  } finally {
    validating.value = false
  }
}
</script>

<template>
  <div class="mx-auto max-w-5xl space-y-6 px-4 py-6">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex items-center gap-2">
        <UButton to="/work" variant="ghost" size="sm" icon="i-lucide-arrow-left">
          Work
        </UButton>
        <div>
          <h1 class="text-2xl font-semibold tracking-tight">Workflow Templates &amp; Builder</h1>
          <p class="text-sm text-muted">
            Keyboard-accessible declarative DAG editor. Server validation is authoritative; editing plans never grants runtime permissions.
          </p>
        </div>
      </div>
      <UButton
        icon="i-lucide-shield-check"
        :loading="validating"
        :disabled="!activeProject?.id"
        @click="validateOnServer"
      >
        Validate on Server
      </UButton>
    </div>

    <UAlert
      v-if="localWarnings.length > 0"
      color="warning"
      variant="subtle"
      icon="i-lucide-alert-triangle"
      title="Advisory local graph warnings"
      :description="localWarnings.join(' ')"
    />

    <UAlert
      v-if="serverValidation"
      :color="serverValidation.valid ? 'success' : 'error'"
      variant="subtle"
      :icon="serverValidation.valid ? 'i-lucide-check-circle' : 'i-lucide-x-circle'"
      :title="serverValidation.valid ? 'Template passed server structural validation' : 'Server validation rejected template'"
      :description="serverValidation.valid ? `Canonical SHA-256: ${serverValidation.content_hash}` : (serverValidation.errors || []).join('; ')"
    />

    <UCard>
      <template #header>
        <h2 class="text-base font-medium">Template Metadata</h2>
      </template>
      <div class="grid gap-4 sm:grid-cols-3">
        <UFormField label="Template ID">
          <UInput v-model="templateId" />
        </UFormField>
        <UFormField label="Version">
          <UInput v-model="templateVersion" />
        </UFormField>
        <UFormField label="Name">
          <UInput v-model="templateName" />
        </UFormField>
      </div>
      <UFormField label="Description" class="mt-4">
        <UInput v-model="templateDescription" />
      </UFormField>
    </UCard>

    <UCard>
      <template #header>
        <div class="flex items-center justify-between">
          <h2 class="text-base font-medium">Task Nodes ({{ tasks.length }})</h2>
          <UButton size="xs" variant="outline" icon="i-lucide-plus" @click="addTask">
            Add Task Node
          </UButton>
        </div>
      </template>

      <div class="space-y-4">
        <div
          v-for="(task, idx) in tasks"
          :key="idx"
          class="rounded-lg border border-default p-4 space-y-3"
        >
          <div class="flex items-center justify-between">
            <span class="text-xs font-medium text-muted">Node #{{ idx + 1 }}</span>
            <UButton
              v-if="tasks.length > 1"
              size="xs"
              color="error"
              variant="ghost"
              icon="i-lucide-trash-2"
              aria-label="Remove task node"
              @click="removeTask(idx)"
            />
          </div>

          <div class="grid gap-3 sm:grid-cols-3">
            <UFormField label="Task ID">
              <UInput v-model="task.id" />
            </UFormField>
            <UFormField label="Task Label">
              <UInput v-model="task.name" />
            </UFormField>
            <UFormField label="Kind">
              <USelect v-model="task.kind" :items="taskKinds" value-key="value" label-key="label" />
            </UFormField>
          </div>

          <div class="grid gap-3 sm:grid-cols-3">
            <UFormField label="Dependencies (comma-separated IDs)">
              <UInput
                :model-value="task.dependencies.join(', ')"
                @update:model-value="v => task.dependencies = String(v).split(',').map(s => s.trim()).filter(Boolean)"
              />
            </UFormField>
            <UFormField label="Capability (server-authorized at dispatch)">
              <USelect
                v-model="task.capability_id"
                :items="capabilityPresets"
                value-key="value"
                label-key="label"
              />
            </UFormField>
            <UFormField label="Output Name">
              <UInput v-model="task.output_name" />
            </UFormField>
          </div>
        </div>
      </div>
    </UCard>

    <div class="grid gap-6 lg:grid-cols-2">
      <UCard>
        <template #header>
          <h2 class="text-base font-medium">Sanitized DAG Preview (Mermaid)</h2>
        </template>
        <pre class="overflow-x-auto rounded bg-elevated p-3 text-xs">{{ mermaidPreview }}</pre>
      </UCard>

      <UCard>
        <template #header>
          <h2 class="text-base font-medium">Canonical JSON Export &amp; Import</h2>
        </template>
        <pre class="max-h-48 overflow-auto rounded bg-elevated p-3 text-xs">{{ exportedJSON }}</pre>
        <div class="mt-4 space-y-2">
          <UTextarea v-model="importText" :rows="3" placeholder="Paste canonical template JSON to import into draft..." />
          <p v-if="importError" class="text-xs text-error">{{ importError }}</p>
          <UButton size="xs" variant="outline" :disabled="!importText.trim()" @click="importFromJSON">
            Import Draft JSON
          </UButton>
        </div>
      </UCard>
    </div>
  </div>
</template>
