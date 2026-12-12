export type WorkflowRunStatus =
  | 'created'
  | 'planning'
  | 'queued'
  | 'running'
  | 'waiting_approval'
  | 'waiting_resource'
  | 'paused'
  | 'canceling'
  | 'completed'
  | 'completed_with_warnings'
  | 'partial'
  | 'failed'
  | 'canceled'

export type WorkflowTaskStatus =
  | 'pending'
  | 'ready'
  | 'leased'
  | 'running'
  | 'waiting'
  | 'validating'
  | 'accepted'
  | 'failed'
  | 'skipped'
  | 'canceled'
  | 'unknown_effect'

export type CodingAutonomyLevel = 'read_only' | 'suggest' | 'implement' | 'autonomous'

export interface SecretMetadata {
  schema_version: string
  id: string
  owner_principal_id: string
  project_id: string
  storage_mode: 'hosted' | 'local'
  storage_connector_id?: string
  provider: string
  allowed_origins: string[]
  allowed_targets: string[]
  allowed_operations: string[]
  version: number
  policy_version: number
  key_version: string
  status: 'active' | 'revoked' | 'expired'
  expires_at?: string
  created_at: string
  updated_at: string
}

export interface GitHubRepository {
  id: number
  full_name: string
  private: boolean
}

export interface EventSubscription {
  id: string
  project_id: string
  owner_principal_id: string
  provider: string
  repo_immutable_id: string
  installation_id?: string
  allowed_events: string[]
  allowed_actors?: string[]
  template_id: string
  template_version: string
  enabled: boolean
  allow_auto_comment: boolean
  allow_fix_command: boolean
  allow_fork_tests: boolean
  storage_mode: 'hosted' | 'local'
  storage_connector_id?: string
  cooldown_seconds?: number
  created_at?: string
}

export interface WorkCapabilities {
  schema_version: string
  enabled: boolean
  execution_available?: boolean
  execution_unavailable_reason?: string
  supported_formats: string[]
  features: string[]
  supported_workflow_modes?: Array<'general' | 'coding' | 'review'>
  max_model_calls_limit?: number
}

export interface WorkflowBudget {
  max_tasks: number
  max_revisions: number
  max_model_calls: number
  max_tokens: number
  max_tool_calls: number
  max_repairs: number
  max_concurrency: number
  max_wall_time_ms: number
}

export interface WorkflowBudgetUsage {
  tasks_executed: number
  revisions: number
  model_calls: number
  tokens: number
  tool_calls: number
  repairs: number
  artifact_count: number
  artifact_bytes: number
  elapsed_ms: number
}

export interface WorkflowOutputRef {
  name: string
  task_id: string
  attempt_id: string
  payload_id: string
  content_hash: string
  media_type: string
  byte_size: number
  published: boolean
  committed_at?: string
}

export interface WorkflowRun {
  schema_version: string
  id: string
  status: WorkflowRunStatus
  validation_status: string
  source_coverage: string
  active_plan_revision: number
  version: number
  error_code?: string
  error_message?: string
  warnings?: string[]
  budget_usage: WorkflowBudgetUsage
  deliverable_outputs?: Record<string, WorkflowOutputRef>
  scope: {
    project_id: string
    principal_id: string
    storage_mode: 'hosted' | 'local'
    storage_connector_id?: string
  }
  snapshot: {
    objective: string
    allow_cross_device?: boolean
    context_mode?: 'default' | 'auto' | 'fixed'
    context_max_tokens?: number
    constraints?: string[]
    initial_inputs?: Record<string, unknown>[]
    deliverables?: Record<string, unknown>[]
    reliability_policy: {
      mode: 'off' | 'fast' | 'balanced' | 'strict'
      profile: string
      require_independent_verifier?: boolean
    }
    budget: WorkflowBudget
    template?: { template_id: string; template_version: string; template_hash?: string }
  }
  created_at: string
  updated_at: string
  completed_at?: string
}

export interface WorkflowTaskState {
  task_id: string
  status: WorkflowTaskStatus
  latest_attempt_id?: string
  accepted_attempt_id?: string
  accepted_output?: WorkflowOutputRef
  validation_status: string
  attempt_count: number
  error_code?: string
  error_message?: string
  updated_at: string
}

export interface WorkflowPlanTask {
  id: string
  name: string
  description?: string
  kind: string
  model?: { role?: string }
  capability?: { capability_id: string }
  expected_output: { output_name: string; media_type: string }
}

export interface WorkflowPlan {
  revision: number
  tasks: WorkflowPlanTask[]
}

export interface WorkflowAttempt {
  id: string
  task_id: string
  status: string
  validation_status: string
  source_coverage: string
  error_message?: string
  started_at?: string
  completed_at?: string
  route_audit?: {
    model?: string
    connector_id?: string
    input_tokens?: number
    output_tokens?: number
    duration_ms?: number
  }
  reliability_report?: {
    checks?: Array<{ validator: string; status: string; summary?: string }>
    extracted_claims?: number
  }
}

export interface WorkflowApproval {
  id: string
  task_id: string
  capability_id: string
  target?: string
  reason: string
  expires_at: string
  state?: 'pending' | 'approved' | 'denied' | 'consumed' | 'expired'
}

export interface WorkflowMutation {
  op_id: string
  task_id: string
  capability_id: string
  status: 'dispatched' | 'confirmed_succeeded' | 'confirmed_failed' | 'unknown_effect'
  provider_receipt_id?: string
  resolution_note?: string
}

export interface WorkflowEvent {
  sequence: number
  event_id: string
  run_id: string
  project_id: string
  task_id?: string
  attempt_id?: string
  type: string
  status?: string
  created_at: string
}

export interface CreateWorkRunInput {
  objective: string
  context_mode?: 'default' | 'auto' | 'fixed'
  context_max_tokens?: number
  constraints?: string[]
  allow_cross_device?: boolean
  initial_inputs?: Record<string, unknown>[]
  deliverables?: Record<string, unknown>[]
  template?: { template_id: string; template_version: string; template_hash?: string }
  reliability_mode?: 'off' | 'fast' | 'balanced' | 'strict'
  budget?: Partial<WorkflowBudget>
  max_model_calls?: number
  workflow?: {
    mode: 'coding' | 'review'
    repo_id: string
    pr_number?: number
    autonomy?: CodingAutonomyLevel
  }
  idempotency_key?: string
}

export function useWorkflow() {
  const api = useApi()

  const capabilities = useState<WorkCapabilities | null>('work-capabilities', () => null)
  const unsupportedServer = useState<boolean>('work-unsupported', () => false)
  const runs = useState<WorkflowRun[]>('work-runs', () => [])
  const currentRun = useState<WorkflowRun | null>('work-current-run', () => null)
  const currentTasks = useState<WorkflowTaskState[]>('work-current-tasks', () => [])
  const currentPlan = useState<WorkflowPlan | null>('work-current-plan', () => null)
  const currentAttempts = useState<WorkflowAttempt[]>('work-current-attempts', () => [])
  const currentApprovals = useState<WorkflowApproval[]>('work-current-approvals', () => [])
  const approvalHistory = useState<WorkflowApproval[]>('work-approval-history', () => [])
  const mutationOutcomes = useState<WorkflowMutation[]>('work-mutation-outcomes', () => [])
  const events = useState<WorkflowEvent[]>('work-events', () => [])
  const lastSequence = useState<number>('work-last-seq', () => 0)
  const loading = useState<boolean>('work-loading', () => false)
  const error = useState<string>('work-error', () => '')

  function reset() {
    capabilities.value = null
    unsupportedServer.value = false
    runs.value = []
    currentRun.value = null
    currentTasks.value = []
    currentPlan.value = null
    currentAttempts.value = []
    currentApprovals.value = []
    approvalHistory.value = []
    mutationOutcomes.value = []
    events.value = []
    lastSequence.value = 0
    loading.value = false
    error.value = ''
  }

  async function fetchCapabilities(): Promise<WorkCapabilities | null> {
    try {
      const res = await api.request<WorkCapabilities>('/v1/work/capabilities')
      capabilities.value = res
      unsupportedServer.value = false
      return res
    } catch {
      // Older server without Work API degrades explicitly and gracefully.
      capabilities.value = null
      unsupportedServer.value = true
      return null
    }
  }

  async function listRuns(projectId: string): Promise<WorkflowRun[]> {
    if (!projectId) {
      runs.value = []
      return []
    }
    loading.value = true
    error.value = ''
    try {
      const res = await api.request<{ runs: WorkflowRun[] }>(`/v1/projects/${encodeURIComponent(projectId)}/runs`)
      runs.value = Array.isArray(res.runs) ? res.runs : []
      return runs.value
    } catch (err) {
      error.value = extractApiError(err).message
      runs.value = []
      return []
    } finally {
      loading.value = false
    }
  }

  async function createRun(projectId: string, input: CreateWorkRunInput): Promise<WorkflowRun | null> {
    if (!projectId) return null
    loading.value = true
    error.value = ''
    try {
      const res = await api.request<{ run: WorkflowRun }>(`/v1/projects/${encodeURIComponent(projectId)}/runs`, {
        method: 'POST',
        body: input as unknown as Record<string, unknown>,
      })
      if (res.run) {
        runs.value = [res.run, ...runs.value.filter(r => r.id !== res.run.id)]
        currentRun.value = res.run
      }
      return res.run ?? null
    } catch (err) {
      error.value = extractApiError(err).message
      return null
    } finally {
      loading.value = false
    }
  }

  async function fetchRunDetail(projectId: string, runId: string): Promise<void> {
    if (!projectId || !runId) return
    loading.value = true
    error.value = ''
    try {
      const res = await api.request<{ run: WorkflowRun; tasks: WorkflowTaskState[]; plan?: WorkflowPlan; attempts?: WorkflowAttempt[]; approvals?: WorkflowApproval[]; approval_history?: WorkflowApproval[]; mutation_outcomes?: WorkflowMutation[]; events?: WorkflowEvent[] }>(
        `/v1/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}`,
      )
      currentRun.value = res.run ?? null
      currentTasks.value = Array.isArray(res.tasks) ? res.tasks : []
      currentPlan.value = res.plan ?? null
      currentAttempts.value = Array.isArray(res.attempts) ? res.attempts : []
      currentApprovals.value = Array.isArray(res.approvals) ? res.approvals : []
      approvalHistory.value = Array.isArray(res.approval_history) ? res.approval_history : []
      mutationOutcomes.value = Array.isArray(res.mutation_outcomes) ? res.mutation_outcomes : []
      events.value = Array.isArray(res.events) ? res.events : []
    } catch (err) {
      error.value = extractApiError(err).message
      currentRun.value = null
      currentTasks.value = []
      currentPlan.value = null
      currentAttempts.value = []
      currentApprovals.value = []
      approvalHistory.value = []
      mutationOutcomes.value = []
      events.value = []
    } finally {
      loading.value = false
    }
  }

  async function pauseRun(projectId: string, runId: string): Promise<void> {
    error.value = ''
    try {
      const res = await api.request<{ run: WorkflowRun }>(
        `/v1/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}/pause`,
        { method: 'POST' },
      )
      if (res.run) currentRun.value = res.run
    } catch (err) {
      error.value = extractApiError(err).message
    }
  }

  async function resumeRun(projectId: string, runId: string): Promise<void> {
    error.value = ''
    try {
      const res = await api.request<{ run: WorkflowRun }>(
        `/v1/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}/resume`,
        { method: 'POST' },
      )
      if (res.run) currentRun.value = res.run
    } catch (err) {
      error.value = extractApiError(err).message
    }
  }

  async function cancelRun(projectId: string, runId: string): Promise<string> {
    error.value = ''
    try {
      const res = await api.request<{ run: WorkflowRun; notice: string }>(
        `/v1/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}/cancel`,
        { method: 'POST' },
      )
      if (res.run) currentRun.value = res.run
      return res.notice || ''
    } catch (err) {
      error.value = extractApiError(err).message
      return ''
    }
  }

  async function decideApproval(projectId: string, runId: string, approvalId: string, approve: boolean): Promise<boolean> {
    error.value = ''
    try {
      await api.request(
        `/v1/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}/approvals/${encodeURIComponent(approvalId)}`,
        { method: 'POST', body: { approve } },
      )
      return true
    } catch (err) {
      error.value = extractApiError(err).message
      return false
    }
  }

  async function reconcileMutation(projectId: string, runId: string, opId: string, confirmedSucceeded: boolean, note: string): Promise<boolean> {
    error.value = ''
    try {
      await api.request(
        `/v1/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}/mutations/${encodeURIComponent(opId)}/reconcile`,
        { method: 'POST', body: { confirmed_succeeded: confirmedSucceeded, note } },
      )
      return true
    } catch (err) {
      error.value = extractApiError(err).message
      return false
    }
  }

  function artifactDownloadUrl(projectId: string, runId: string, artifactId: string): string {
    return api.resolveUrl(
      `/v1/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}/artifacts/${encodeURIComponent(artifactId)}/content`,
    )
  }

  function appendUniqueEvent(ev: WorkflowEvent) {
    if (ev.sequence <= lastSequence.value) return
    lastSequence.value = ev.sequence
    events.value = [...events.value, ev]
  }

  async function listSecrets(projectId: string): Promise<SecretMetadata[]> {
    if (!projectId) return []
    try {
      const res = await api.request<{ secrets: SecretMetadata[] }>(`/v1/projects/${encodeURIComponent(projectId)}/secrets`)
      return Array.isArray(res.secrets) ? res.secrets : []
    } catch (err) {
      error.value = extractApiError(err).message
      return []
    }
  }

  async function createSecret(projectId: string, body: {
    provider: string
    storage_mode: 'hosted' | 'local'
    allowed_origins: string[]
    allowed_targets: string[]
    allowed_operations: string[]
    secret_value: string
  }): Promise<SecretMetadata | null> {
    if (!projectId) return null
    error.value = ''
    try {
      const res = await api.request<{ secret: SecretMetadata }>(`/v1/projects/${encodeURIComponent(projectId)}/secrets`, {
        method: 'POST',
        body: body as unknown as Record<string, unknown>,
      })
      return res.secret ?? null
    } catch (err) {
      error.value = extractApiError(err).message
      return null
    }
  }

  async function updateSecret(projectId: string, secretId: string, body: {
    expected_version: number
    allowed_origins: string[]
    allowed_targets: string[]
    allowed_operations: string[]
    secret_value?: string
  }): Promise<SecretMetadata | null> {
    if (!projectId || !secretId) return null
    error.value = ''
    try {
      const res = await api.request<{ secret: SecretMetadata }>(
        `/v1/projects/${encodeURIComponent(projectId)}/secrets/${encodeURIComponent(secretId)}`,
        { method: 'PUT', body },
      )
      return res.secret ?? null
    } catch (err) {
      error.value = extractApiError(err).message
      return null
    }
  }

  async function listGitHubRepositories(projectId: string, secretValue: string): Promise<GitHubRepository[] | null> {
    if (!projectId || !secretValue) return null
    error.value = ''
    try {
      const res = await api.request<{ repositories: GitHubRepository[] }>(
        `/v1/projects/${encodeURIComponent(projectId)}/secrets/github-repositories`,
        { method: 'POST', body: { secret_value: secretValue } },
      )
      return Array.isArray(res.repositories) ? res.repositories : []
    } catch (err) {
      error.value = extractApiError(err).message
      return null
    }
  }

  async function revokeSecret(projectId: string, secretId: string): Promise<boolean> {
    if (!projectId || !secretId) return false
    error.value = ''
    try {
      await api.request(`/v1/projects/${encodeURIComponent(projectId)}/secrets/${encodeURIComponent(secretId)}`, {
        method: 'DELETE',
      })
      return true
    } catch (err) {
      error.value = extractApiError(err).message
      return false
    }
  }

  async function listEventSubscriptions(projectId: string): Promise<EventSubscription[]> {
    if (!projectId) return []
    try {
      const res = await api.request<{ subscriptions: EventSubscription[] }>(
        `/v1/projects/${encodeURIComponent(projectId)}/event-subscriptions`,
      )
      return Array.isArray(res.subscriptions) ? res.subscriptions : []
    } catch (err) {
      error.value = extractApiError(err).message
      return []
    }
  }

  async function upsertEventSubscription(projectId: string, body: Record<string, unknown>): Promise<EventSubscription | null> {
    if (!projectId) return null
    error.value = ''
    try {
      const res = await api.request<{ subscription: EventSubscription }>(
        `/v1/projects/${encodeURIComponent(projectId)}/event-subscriptions`,
        { method: 'POST', body },
      )
      return res.subscription ?? null
    } catch (err) {
      error.value = extractApiError(err).message
      return null
    }
  }

  return {
    capabilities,
    unsupportedServer,
    runs,
    currentRun,
    currentTasks,
    currentPlan,
    currentAttempts,
    currentApprovals,
    approvalHistory,
    mutationOutcomes,
    events,
    lastSequence,
    loading,
    error,
    reset,
    fetchCapabilities,
    listRuns,
    createRun,
    fetchRunDetail,
    pauseRun,
    resumeRun,
    cancelRun,
    decideApproval,
    reconcileMutation,
    artifactDownloadUrl,
    appendUniqueEvent,
    listSecrets,
    createSecret,
    updateSecret,
    listGitHubRepositories,
    revokeSecret,
    listEventSubscriptions,
    upsertEventSubscription,
  }
}
