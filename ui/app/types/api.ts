export interface AuthUser {
  id: string
  username: string
  avatar_url?: string
  is_admin?: boolean
  discoverable?: boolean
  personal_workspace_id?: string
  default_project_id?: string
}

export interface ProjectPresenceMember {
  project_id: string
  user_id: string
  username: string
  avatar_url?: string
  conversation_id?: string
  activity: 'viewing' | 'prompting' | 'idle'
  updated_at: string
}

export type RegistrationMode = 'invite' | 'allowlist' | 'closed' | 'open'

export interface RegistrationPolicy {
  registration_mode: RegistrationMode
  invite_required: boolean
  registration_enabled: boolean
}

export interface RegistrationInvite {
  id: string
  code_prefix: string
  allowed_username?: string
  note?: string
  max_uses: number
  used_count: number
  created_by: string
  expires_at?: string
  revoked_at?: string
  created_at: string
  active: boolean
}

export interface WorkspaceInvitationRecord {
  id: string
  workspace_id: string
  workspace_name?: string
  inviter_user_id: string
  inviter_username?: string
  invitee_user_id: string
  role: string
  all_projects_access?: boolean
  status: string
  expires_at?: string
  created_at: string
}

export interface ConnectorCapabilities {
  services?: string[]
  ollama?: {
    provider?: 'ollama' | 'strata'
    models?: Array<string | OllamaModelInfo>
    running_models?: Array<{ name: string }>
    gpu_info?: string
  }
  mcp?: {
    servers?: Array<{
      id: string
      name: string
      tools_count?: number
    }>
  }
  data?: {
    enabled: boolean
    encrypted?: boolean
    store_version?: string
  }
  files?: {
    enabled: boolean
    allow_write?: boolean
    allow_delete?: boolean
    allow_execute?: boolean
    roots?: Array<{
      id: string
      label: string
      read_only?: boolean
    }>
  }
  plugins?: {
    enabled: boolean
    allow_remote_install: boolean
    allow_remote_edit?: boolean
    allow_remote_config_edit?: boolean
    installed?: Array<{
      id: string
      name?: string
      description?: string
      kind: string
      enabled: boolean
      tools?: Array<{ name: string; description?: string; read_only?: boolean; require_confirmation?: boolean }>
      widget_count?: number
    }>
    widgets?: Array<{ plugin_id: string; definition: import('~/types/widgets').WidgetDefinition }>
  }
  opencode?: {
    enabled: boolean
    repos?: string[]
    execute_mode?: string
  }
  remote_update?: {
    supported: boolean
    enabled: boolean
    os?: string
    arch?: string
  }
  hardware?: {
    os?: string
    arch?: string
    cpu_cores?: number
    storage_free_bytes?: number
    ram_total_bytes?: number
    ram_available_bytes?: number
    vram_total_bytes?: number
    vram_available_bytes?: number
    gpu_utilization_pct?: number
    external_vram_used_bytes?: number
    external_gpu_busy?: boolean
    external_gpu_busy_reason?: string
  }
}

export interface RemoteUpdateResponse {
  ok: boolean
  previous_version?: string
  target_version?: string
  method?: string
  restarting?: boolean
  message?: string
  error?: string
}

export type ConnectorStatusState = 'available' | 'working' | 'at_capacity' | 'queued' | 'offline'

export interface ConnectorSummary {
  id: string
  owner_user_id?: string
  device_name: string
  client_version?: string
  connected: boolean
  draining?: boolean
  healthy: boolean
  inference_paused?: boolean
  single_model_per_device?: boolean
  capacity: number
  active_count: number
  queued_count?: number
  active_model?: string
  shared?: boolean
  capabilities?: ConnectorCapabilities
  updated_at?: string
}

export interface ConnectorEvent {
  type: 'snapshot' | 'updated' | 'disconnected' | 'heartbeat'
  connectors?: ConnectorSummary[]
  connector?: ConnectorSummary
  timestamp?: string
}

export interface DeviceRecord {
  id: string
  device_name: string
  created_at: string
  expires_at?: string | null
  expiry_policy?: 'default' | 'custom' | 'never'
  last_used_at?: string
  revoked_at?: string
}

export interface OllamaModelInfo {
  name: string
  size?: number
  digest?: string
  family?: string
  parameter_size?: string
  quantization?: string
  modified_at?: string
  running?: boolean
  loaded?: boolean
  context_length?: number
  max_context_length?: number
  recommended_context_length?: number
  configured_context_mode?: string
  configured_context_length?: number
  capabilities?: string[]
  capability_source?: string
}

export interface ModelPullPreflight {
  name: string
  connector_id?: string
  estimated_total_bytes?: number | null
  estimated_download_bytes?: number | null
  free_disk_bytes?: number | null
  disk_headroom_bytes?: number | null
  disk_fit: 'fits' | 'tight' | 'insufficient' | 'unknown' | string
  memory_fit?: string
  memory_confidence?: string
  assessment_reason?: string
  requires_memory_ack?: boolean
  preflight_token?: string
  expires_at?: string
}

export interface MCPToolRecord {
  name: string
  description: string
  ui?: { app_resource_uri?: string; a2ui_resource_uri?: string }
  input_schema?: Record<string, unknown>
  allowed?: boolean
  require_confirmation?: boolean
  read_only_hint?: boolean
  destructive_hint?: boolean
  app_only?: boolean
  policy?: {
    mode: 'allow' | 'ask' | 'deny'
  }
}

export interface MCPAuthMetadata {
  type: 'none' | 'oauth2'
  credential_scope?: 'owner' | 'caller'
  credential_key?: string
  provider?: string
  inject?: 'bearer_header' | 'env'
  auth_url?: string
  token_url?: string
  resource_url?: string
  client_id?: string
  scopes?: string[]
}

export interface OAuthCredentialSummary {
  integration_key: string
  provider: string
  scopes?: string[]
  expires_at?: string | null
  has_refresh_token: boolean
  account_label?: string
  trusted_connectors?: string[]
  version: number
  updated_at: string
}

export interface PluginCredentialSummary {
  key: string
  kind: 'api_key' | 'bearer' | 'basic'
  username?: string
  account_label?: string
  project_id?: string
  connector_id?: string
  allowed_origin?: string
  trusted_connectors?: string[]
  version: number
  updated_at: string
}

export interface CredentialSetupField {
  name: string
  label: string
  type: 'text' | 'password' | 'url' | 'select'
  required?: boolean
  write_only?: boolean
  when?: string
  options?: string[]
}

export interface MCPPromptArgument {
  name: string
  description?: string
  required?: boolean
}

export interface MCPPromptSummary {
  name: string
  description?: string
  arguments?: MCPPromptArgument[]
}

export interface MCPServerRecord {
  id?: string
  connector_id: string
  server_id: string
  name: string
  transport: string
  status?: string
  healthy?: boolean
  enabled?: boolean
  shared?: boolean
  auth?: MCPAuthMetadata
  tools?: MCPToolRecord[]
  prompts?: MCPPromptSummary[]
}

export interface UserSkillRecord {
  id: string
  slug: string
  name: string
  description: string
  instructions: string
  source: 'store' | 'custom' | 'connector'
  connector_id?: string
  enabled: boolean
}

export interface MCPGrantRecord {
  id: string
  connector_id: string
  server_id: string
  tool_name: string
  grantee_scope: string
  created_at: string
}

export interface MCPAuditRecord {
  id: string
  actor_id: string
  operation: string
  target_id: string
  server_id?: string
  tool_name?: string
  decision: string
  created_at: string
}

export interface WorkspaceRecord {
  id: string
  name: string
  kind: 'personal' | 'shared'
  owner_user_id: string
  role?: 'owner' | 'admin' | 'member'
  storage_mode?: 'hosted' | 'local'
  storage_connector_id?: string
  storage_policy?: string
  created_at?: string
}

export interface ProjectMember {
  user_id: string
  username?: string
  role: 'owner' | 'editor' | 'viewer'
}

export interface ProjectRecord {
  id: string
  workspace_id: string
  name: string
  description?: string
  is_default?: boolean
  storage_mode: 'hosted' | 'local'
  storage_connector_id?: string
  storage_connector_name?: string
  storage_online?: boolean
  my_role?: 'owner' | 'editor' | 'viewer'
  contributor_storage_notice?: string
  instructions?: string
  default_model?: string
  allowed_models?: string[]
  allowed_mcp_servers?: string[]
  members?: ProjectMember[]
}

export interface StorageModeResponse {
  mode: 'hosted' | 'local'
  connector_id?: string
  connector_name?: string
  online: boolean
  encrypted?: boolean
  project_id?: string
  storage_notice?: string
}

export interface AttachmentRef {
  file_id: string
  connector_id: string
  name: string
  content_type: string
  size_bytes: number
  path?: string
  auth_state?: 'permitted' | 'revoked' | 'offline'
}

export interface ToolCallRecord {
  id?: string
  call_id?: string
  artifact_id?: string
  ui_format?: 'a2ui' | 'app'
  server_id: string
  tool_name: string
  connector_id?: string
  status: 'started' | 'finished' | 'partial' | 'failed'
  summary?: string
  duration_ms?: number
}

export interface CompactionCheckpoint {
  id: string
  conversation_id: string
  revision: number
  trigger: 'auto' | 'manual'
  status?: 'running' | 'completed' | 'failed'
  covered_until_message_id: string
  retained_turns?: number
  summary: string
  tokens_before?: number
  tokens_after?: number
  error?: string
  created_at: string
  version?: number
  strategy?: string
  reason?: string
  source_message_ids?: string[]
  retained_source_ids?: string[]
  retrieved_source_ids?: string[]
  latency_ms?: number
  verification_result?: string
  fallback_reason?: string
  parent_checkpoint_id?: string
  model?: string
}

export interface TurnSpeedMetrics {
  tokens_per_second?: number
  eval_count?: number
  prompt_eval_count?: number
  eval_duration_ns?: number
  rolling_avg_tps?: number
  rolling_sample_count?: number
}

export interface ActualRouteInfo {
  connector_id: string
  device_name?: string
  model: string
  mode?: string
  digest?: string
}

export interface LoadedModelSuggestion {
  model: string
  connector_id: string
  device_name: string
  estimated_wait_ms: number
  reason: string
}

export interface RoutePreviewResponse {
  eligible: boolean
  error?: string
  decision: {
    mode: string
    model: string
    pinned: boolean
    queued: boolean
    reason: string
    selected?: {
      connector_id: string
      device_name: string
    }
    loaded_suggestion?: LoadedModelSuggestion
  }
}

export interface DividedRoleSpec {
  name: string
  prompt: string
  connector_id: string
  model: string
}

export interface DividedSubtaskResult {
  role: string
  connector_id: string
  device_name?: string
  model: string
  status: 'running' | 'completed' | 'failed' | 'cancelled'
  output?: string
  error?: string
  duration_ms?: number
}

export type ReliabilityMode = 'off' | 'fast' | 'balanced' | 'strict'
export type ReliabilityDelivery = 'live' | 'provisional' | 'verified_only'
export type ReliabilityVerifierStrategy = 'auto' | 'same' | 'independent' | 'exact'

export interface ReliabilityEvidenceMetadata {
  id: string
  alias?: string
  kind: string
  origin?: string
  generator_visible?: boolean
  source_uri?: string
  source_path?: string
  title?: string
  tool_call_id?: string
  content_hash?: string
  content_bytes?: number
  model_visible_bytes?: number
  truncated?: boolean
  model_truncated?: boolean
  retrieved_at?: string
}

export interface ReliabilityRecord {
  policy_version: string
  mode: ReliabilityMode | string
  profile?: string
  delivery?: string
  outcome?: string
  failure_action?: string
  budget_exceeded?: boolean
  checked_scope?: string[]
  unchecked_scope?: string[]
  evidence?: ReliabilityEvidenceMetadata[]
  failed_tool_calls?: number
  claim_count?: number
  issue_count?: number
  duration_ms?: number
  error_code?: string
  planned_checks?: string[]
  executed_checks?: string[]
  skipped_checks?: string[]
  extracted_claims?: number
  action_claims?: number
  tool_receipts?: number
  checked_claims?: number
  omitted_claims?: number
  visible_evidence?: number
  supported_claims?: number
  contradicted_claims?: number
  unsupported_claims?: number
  unknown_claims?: number
  verifier_model?: string
  semantic_independent?: boolean
  model_calls?: number
  repairs?: number
  substantive_evaluation?: boolean
  no_evidence_reason?: string
  source_fidelity_only?: boolean
  evaluated_claims?: number
  ambiguous_claims?: number
  unverifiable_claims?: number
  retrieval?: { policy: 'disabled' | 'selective' | 'required'; eligible: boolean; reason?: string; rounds: number; attempts: number; tool_calls: number; results: number; failures: number; bytes_acquired: number; evidence_ids?: string[] }
  tool_availability?: { reason: string; detail?: string; model_route?: string; requested_count: number; authorized_count: number; exposed_count: number; invoked_count: number; succeeded_count: number; failed_count: number; exposed_tools?: string[] }
  recorded_at?: string
}

export interface TurnReliabilityOverride {
  mode?: ReliabilityMode
  delivery?: ReliabilityDelivery
  retrieval?: 'disabled' | 'selective' | 'required'
}

export interface ReliabilityBudget {
  max_model_calls: number
  max_repairs: number
  max_tokens: number
  max_evidence_bytes: number
  max_duration: number
  max_concurrency: number
  max_retrieval_rounds?: number
  max_retrieval_tool_calls?: number
  max_retrieval_evidence_bytes?: number
}

export interface ReliabilityPolicy {
  version: string
  mode: ReliabilityMode
  profile: string
  delivery: string
  on_failure: string
  on_unverifiable: string
  allow_model_verification: boolean
  require_independent_verifier: boolean
  allow_cross_device_transfer: boolean
  allow_same_model_fallback: boolean
  budget: ReliabilityBudget
  retrieval?: 'disabled' | 'selective' | 'required'
}

export interface ScopedReliabilityPreference {
  scope_kind: 'user' | 'project' | 'conversation'
  scope_id: string
  override?: {
    mode?: ReliabilityMode
    retrieval?: 'disabled' | 'selective' | 'required'
    allow_cross_device_transfer?: boolean
    budget?: Partial<ReliabilityBudget>
  }
  verifier_strategy?: ReliabilityVerifierStrategy | ''
  verifier_model?: string
  verifier_context_tokens?: number
  delivery?: ReliabilityDelivery | ''
  allow_repair?: boolean
  updated_at?: string
}

export interface ReliabilityPreferencesResponse {
  user?: ScopedReliabilityPreference
  project?: ScopedReliabilityPreference
  conversation?: ScopedReliabilityPreference
  effective: ReliabilityPolicy
  effective_delivery: ReliabilityDelivery
  verifier_strategy: ReliabilityVerifierStrategy | string
  verifier_model?: string
  verifier_context_tokens?: number
  server_caps?: {
    max_mode?: ReliabilityMode
    allow_model_verification?: boolean
    allow_cross_device_transfer?: boolean
    max_budget?: Partial<ReliabilityBudget>
  }
}

export interface ChatMessage {
  id: string
  conversation_id?: string
  turn_id?: string
  role: 'user' | 'assistant' | 'system' | 'tool'
  content: string
  widget_blocks?: import('./widgets').WidgetBlock[]
  composed_ui?: ComposedUIBlock[]
  attachments?: AttachmentRef[]
  tool_calls?: ToolCallRecord[]
  activity_events?: ActivityEventV1[]
  sandbox_runs?: Array<{
    call_id: string
    runtime: string
    connector_id: string
    command: string[]
    code: string
    job_id?: string
    source_file?: string
    stdout: string
    stderr: string
    saved_files: string[]
    state: string
    exit_code?: number
  }>
  tool_execution?: {
    limits: { max_rounds: number; max_calls: number; max_parallel_calls: number; max_inline_tokens: number; max_transport_bytes: number }
    rounds: number
    calls: number
    parallel_calls: number
    failed_calls: number
    retrieved_bytes: number
    inline_tokens: number
    duration_ms: number
    context_used_tokens: number
    context_limit_tokens: number
    exhausted: boolean
    tool_search?: {
      searches: number
      misses: number
      selected_count: number
      selections?: Array<{ alias: string; outcome: 'unused' | 'attempted' | 'succeeded' | 'failed' }>
    }
  }
  instruction_revision_id?: string
  interrupted?: boolean
  interrupt_reason?: string
  tool_limit_reached?: boolean
  metrics?: TurnSpeedMetrics
  actual_route?: ActualRouteInfo
  reliability?: ReliabilityRecord
  provisional?: boolean
  plugin_suggestions?: Array<{ query?: string; plugins: any[] }>
  plugin_drafts?: any[]
  created_at?: string
}

export interface ComposedUIBlock {
  id: string
  title: string
  components: Array<{
    type: 'text' | 'metric' | 'widget'
    text?: string
    label?: string
    value?: string
    widget?: import('./widgets').WidgetBlock
  }>
}

export interface ActivityEventV1 {
  version: 1
  event_id: string
  turn_id: string
  activity_seq: number
  timestamp: string
  operation_id: string
  parent_id?: string
  source: string
  kind: string
  state: 'queued' | 'running' | 'waiting' | 'approval_required' | 'succeeded' | 'failed' | 'rejected' | 'cancelled' | 'interrupted' | 'budget_exhausted'
  payload?: Record<string, string | number | boolean>
}

export interface ConversationSummary {
  id: string
  project_id: string
  title: string
  compaction_policy?: Record<string, unknown>
  tool_budget_policy?: { mode?: 'automatic' | 'conservative' | 'extended' | 'custom'; limits?: NonNullable<ChatMessage['tool_execution']>['limits'] }
  model?: string
  connector_id?: string
  archived?: boolean
  instruction_override?: string
  instructions_disabled?: boolean
  updated_at: string
  last_activity_at?: string
  created_at?: string
}

export interface ConversationDetail {
  conversation: ConversationSummary
  messages: ChatMessage[]
  checkpoints: CompactionCheckpoint[]
}

export interface ChatSearchHit {
  conversation_id: string
  conversation_title: string
  message_id: string
  role: string
  snippet: string
  created_at: string
}

export interface UserInstructions {
  background: string
  tone: string
  guidance: string
  enabled: boolean
  revision_id?: string
  updated_at?: string
}

export interface MemoryRecord {
  id: string
  project_id: string
  status: 'candidate' | 'confirmed' | 'rejected'
  category?: 'general' | 'preference' | 'fact' | 'project' | 'workflow' | string
  content: string
  source_conversation_id?: string
  source_message_id?: string
  retain_on_chat_delete?: boolean
  expires_at?: string
  created_at: string
}

export interface RetentionPolicy {
  chat_retention_days: number
  memory_retention_days: number
  memory_opt_in: boolean
  memory_auto_confirm?: boolean
  memory_extractor_model?: string
  memory_embedding_model?: string
  stats_opt_in?: boolean
  stats_overview_widget?: boolean
  next_chat_expiry?: string
  next_memory_expiry?: string
}

export type UsageStatsRange = 'day' | 'week' | 'month' | 'all'

export interface UsageSummaryTotals {
  turns: number
  interrupted_turns: number
  prompt_tokens: number
  eval_tokens: number
  total_tokens: number
  eval_duration_ns: number
  load_duration_ns: number
  total_duration_ns: number
  avg_tokens_per_second: number
  tool_calls: number
  tool_successes: number
  tool_failures: number
  compactions: number
  reliability_checked: number
  reliability_repairs: number
  reliability_issues: number
}

export interface UsageDailyPoint {
  day: string
  turns: number
  prompt_tokens: number
  eval_tokens: number
  total_tokens: number
  total_duration_ns: number
  tool_calls: number
  tool_failures: number
}

export interface UsageModelSummary {
  model: string
  turns: number
  interrupted_turns: number
  prompt_tokens: number
  eval_tokens: number
  total_tokens: number
  eval_duration_ns: number
  load_duration_ns: number
  total_duration_ns: number
  avg_tokens_per_second: number
}

export interface UsageDeviceSummary {
  connector_id: string
  device_name?: string
  turns: number
  total_tokens: number
  eval_duration_ns: number
  total_duration_ns: number
  avg_tokens_per_second: number
}

export interface UsageToolSummary {
  server_id: string
  tool_name: string
  call_count: number
  success_count: number
  failure_count: number
  failure_rate: number
  avg_duration_ms: number
  total_duration_ms: number
  last_error?: string
}

export interface UsageStatsResponse {
  opted_in: boolean
  show_overview_widget: boolean
  range: string
  project_id?: string
  from_day?: string
  to_day?: string
  totals: UsageSummaryTotals
  daily: UsageDailyPoint[]
  models: UsageModelSummary[]
  tools: UsageToolSummary[]
  devices: UsageDeviceSummary[]
  generated_at: string
}

export interface PendingFollowUp {
  id: string
  turn_id?: string
  content: string
  attachments: AttachmentRef[]
  connector_id?: string
  model?: string
  follow_chat_selection?: boolean
  status?: 'waiting' | 'sending' | 'paused' | 'failed'
  position: number
  pause_reason?: string
  createdAt: string
}

export interface ActivityEventItem {
  id: string
  operation_id?: string
  seq?: number
  kind: 'connection' | 'status' | 'tool' | 'retrieval' | 'compaction' | 'verification' | 'repair' | 'error' | 'cancelled'
  label: string
  detail?: string
  status?: 'running' | 'completed' | 'failed'
  timestamp: string
  started_at?: string
  parent_id?: string
  server_id?: string
  tool_name?: string
  connector_id?: string
  duration_ms?: number
  outcome?: string
  artifact_id?: string
  argument_fields?: string
  failure_code?: string
  transport_status?: string
  turn_outcome?: string
}

export interface ConnectorFileEntry {
  id: string
  name: string
  path: string
  is_dir: boolean
  size_bytes: number
  content_type?: string
  modified_at?: string
  connector_id: string
}

export type OnboardingStatus = 'not_started' | 'in_progress' | 'skipped' | 'completed'

export type OnboardingStepId =
  | 'welcome'
  | 'devices'
  | 'workspaces'
  | 'storage-memory'
  | 'reliability'
  | 'capabilities'
  | 'finish'

export type OnboardingFeatureId =
  | 'ollama-compute'
  | 'workspaces-projects'
  | 'local-storage'
  | 'agent-memory'
  | 'custom-instructions'
  | 'reliability-verification'
  | 'opencode'
  | 'mcp-tools'
  | 'plugins'
  | 'sandboxed-files'
  | 'external-apps'

export interface OnboardingState {
  user_id: string
  version: number
  status: OnboardingStatus
  current_step: OnboardingStepId
  completed_steps: OnboardingStepId[]
  skipped_steps: OnboardingStepId[]
  selected_features: OnboardingFeatureId[]
  guide_eligible: boolean
  eligible_for_auto_prompt: boolean
  revision: number
  updated_at: string
  completed_at?: string | null
}

export interface OnboardingConflictResponse {
  error: 'revision_conflict' | 'terminal_state' | string
  message: string
  state?: OnboardingState
}

export type UserStartPage = 'chat' | 'overview' | 'last_visited'

export interface UserUIPreferences {
  start_page: UserStartPage
  updated_at?: string
}
