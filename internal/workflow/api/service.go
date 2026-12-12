package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/artifact"
	"github.com/DarlingGoose/lma/internal/workflow/broker"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/events"
	"github.com/DarlingGoose/lma/internal/workflow/recovery"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

const (
	// MaxRequestBodyBytes bounds incoming Work API JSON payloads.
	MaxRequestBodyBytes = 256 * 1024
)

// AuthenticatedPrincipal is the server-verified caller identity resolved from
// LMA's browser session (+ CSRF) or external app OAuth/PKCE token.
// Callers can never supply raw grants in request bodies.
type AuthenticatedPrincipal struct {
	PrincipalID   string
	PrincipalKind workflow.PrincipalKind
	AppID         string
	WorkspaceID   string
	StorageMode   workflow.StorageMode
	ConnectorID   string
	AuthContext   reliability.AuthContext
}

// Authenticator authenticates an HTTP request and verifies project membership
// and action consent for projectID.
type Authenticator interface {
	AuthenticateProject(r *http.Request, projectID, action string) (AuthenticatedPrincipal, error)
}

// ServiceConfig wires the versioned Work HTTP API service.
type ServiceConfig struct {
	Enabled bool
	// ExecutionUnavailableReason is set by hosts that expose durable Work storage
	// without a wired workflow executor. Such hosts must not accept inert runs.
	ExecutionUnavailableReason string
	GlobalReadiness            func(context.Context) error
	// Readiness checks dependencies for the authenticated project at submission time.
	Readiness func(context.Context, string, AuthenticatedPrincipal) error
	// Dispatch starts or resumes durable execution after a run has been stored.
	Dispatch          func(workflow.Run)
	BudgetUsage       func(context.Context, string) (workflow.BudgetUsage, error)
	Store             workflow.RunStore
	Artifacts         *artifact.Service
	Lifecycle         *recovery.LifecycleController
	Approvals         *security.ApprovalStore
	Mutations         *security.MutationLedger
	Budgets           *security.DurableBudgetLedger
	Vault             *broker.SecretVault
	Webhooks          *events.WebhookReceiver
	Auth              Authenticator
	ServerBudgetCap   workflow.Budget
	ServerConstraints *reliability.ServerConstraints
	// Specialized modes are advertised only after their executor and capabilities
	// have been wired by the host. A template label alone never enables a mode.
	CodingEnabled bool
	ReviewEnabled bool
	Capabilities  workflow.CapabilityCatalog
	Clock         workflow.Clock
}

// Service exposes project-scoped, versioned Work HTTP and SSE endpoints.
type Service struct {
	cfg ServiceConfig
}

// NewService constructs a Work API Service.
func NewService(cfg ServiceConfig) *Service {
	if cfg.Clock == nil {
		cfg.Clock = workflow.RealClock{}
	}
	if cfg.ServerBudgetCap == (workflow.Budget{}) {
		cfg.ServerBudgetCap = workflow.DefaultBudget()
	}
	return &Service{cfg: cfg}
}

// CapabilitiesResponse advertises Work API schema version and feature flags for
// backward-compatible discovery by older clients.
type CapabilitiesResponse struct {
	SchemaVersion              string   `json:"schema_version"`
	Enabled                    bool     `json:"enabled"`
	ExecutionAvailable         bool     `json:"execution_available"`
	ExecutionUnavailableReason string   `json:"execution_unavailable_reason,omitempty"`
	SupportedFormats           []string `json:"supported_formats"`
	Features                   []string `json:"features"`
	SupportedWorkflowModes     []string `json:"supported_workflow_modes"`
	MaxModelCallsLimit         int      `json:"max_model_calls_limit"`
}

type runCheckSummary struct {
	Validator string `json:"validator"`
	Status    string `json:"status"`
	Summary   string `json:"summary,omitempty"`
}

type runAttemptSummary struct {
	ID                string           `json:"id"`
	TaskID            string           `json:"task_id"`
	Status            string           `json:"status"`
	ValidationStatus  string           `json:"validation_status"`
	SourceCoverage    string           `json:"source_coverage"`
	ErrorMessage      string           `json:"error_message,omitempty"`
	RouteAudit        *runRouteSummary `json:"route_audit,omitempty"`
	StartedAt         time.Time        `json:"started_at"`
	CompletedAt       *time.Time       `json:"completed_at,omitempty"`
	ReliabilityReport *struct {
		Checks []runCheckSummary `json:"checks"`
	} `json:"reliability_report,omitempty"`
}

type runRouteSummary struct {
	Model        string `json:"model,omitempty"`
	ConnectorID  string `json:"connector_id,omitempty"`
	InputTokens  int64  `json:"input_tokens,omitempty"`
	OutputTokens int64  `json:"output_tokens,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
}

type runEventSummary struct {
	Sequence  int64     `json:"sequence"`
	EventID   string    `json:"event_id"`
	Type      string    `json:"type"`
	TaskID    string    `json:"task_id,omitempty"`
	AttemptID string    `json:"attempt_id,omitempty"`
	Status    string    `json:"status,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type runApprovalSummary struct {
	ID           string    `json:"id"`
	TaskID       string    `json:"task_id"`
	CapabilityID string    `json:"capability_id"`
	Target       string    `json:"target,omitempty"`
	Reason       string    `json:"reason"`
	ExpiresAt    time.Time `json:"expires_at"`
	State        string    `json:"state,omitempty"`
}

type runMutationSummary struct {
	OpID              string `json:"op_id"`
	TaskID            string `json:"task_id"`
	CapabilityID      string `json:"capability_id"`
	Status            string `json:"status"`
	ProviderReceiptID string `json:"provider_receipt_id,omitempty"`
	ResolutionNote    string `json:"resolution_note,omitempty"`
}

// WorkflowSelection is a typed, server-validated selection of a built-in plan.
type WorkflowSelection struct {
	Mode     string               `json:"mode"`
	RepoID   string               `json:"repo_id"`
	PRNumber int                  `json:"pr_number,omitempty"`
	Autonomy coding.AutonomyLevel `json:"autonomy,omitempty"`
}

// CreateRunRequest is the strict JSON payload for POST /v1/projects/{projectId}/runs.
type CreateRunRequest struct {
	Objective            string                       `json:"objective"`
	AllowCrossDevice     bool                         `json:"allow_cross_device,omitempty"`
	Constraints          []string                     `json:"constraints,omitempty"`
	InitialInputs        []workflow.InputRef          `json:"initial_inputs,omitempty"`
	Deliverables         []workflow.DeliverableSpec   `json:"deliverables,omitempty"`
	Template             *workflow.TemplateProvenance `json:"template,omitempty"`
	Workflow             *WorkflowSelection           `json:"workflow,omitempty"`
	ReliabilityMode      *reliability.Mode            `json:"reliability_mode,omitempty"`
	ReliabilityProfile   *reliability.Profile         `json:"reliability_profile,omitempty"`
	Budget               *workflow.Budget             `json:"budget,omitempty"`
	MaxModelCalls        *int                         `json:"max_model_calls,omitempty"`
	ContextMode          string                       `json:"context_mode,omitempty"`
	ContextMaxTokens     int                          `json:"context_max_tokens,omitempty"`
	IdempotencyKey       string                       `json:"idempotency_key,omitempty"`
	ConversationOriginID string                       `json:"conversation_origin_id,omitempty"`
}

// CreateRunResponse returns durable run metadata asynchronously.
type CreateRunResponse struct {
	Run             workflow.Run       `json:"run"`
	Deduplicated    bool               `json:"deduplicated,omitempty"`
	EffectiveBudget workflow.Budget    `json:"effective_budget"`
	EffectivePolicy reliability.Policy `json:"effective_policy"`
}

// ApprovalDecisionRequest is the strict payload for POST .../approvals/{approvalId}.
type ApprovalDecisionRequest struct {
	Approve bool   `json:"approve"`
	Note    string `json:"note,omitempty"`
}

type MutationReconcileRequest struct {
	ConfirmedSucceeded *bool  `json:"confirmed_succeeded"`
	Note               string `json:"note"`
}

// HandleCapabilities serves GET /v1/work/capabilities.
func (s *Service) HandleCapabilities(w http.ResponseWriter, r *http.Request) {
	reason := s.cfg.ExecutionUnavailableReason
	if reason == "" && s.cfg.GlobalReadiness != nil {
		if err := s.cfg.GlobalReadiness(r.Context()); err != nil {
			reason = err.Error()
		}
	}
	modes := []string{"general"}
	if s.cfg.Capabilities != nil && s.cfg.CodingEnabled {
		modes = append(modes, "coding")
	}
	if s.cfg.Capabilities != nil && s.cfg.ReviewEnabled {
		modes = append(modes, "review")
	}
	features := []string{"durable_runs", "sse_cursor_replay", "deterministic_artifacts"}
	if s.cfg.Enabled && s.cfg.Approvals != nil && s.cfg.Mutations != nil {
		features = append(features, "single_use_approvals")
	}
	writeJSON(w, http.StatusOK, CapabilitiesResponse{
		SchemaVersion:              workflow.SchemaVersion,
		Enabled:                    s.cfg.Enabled,
		ExecutionAvailable:         s.cfg.Enabled && reason == "",
		ExecutionUnavailableReason: reason,
		SupportedFormats:           []string{"text/plain", "text/markdown", "application/json", "text/csv", "application/zip"},
		Features:                   features,
		SupportedWorkflowModes:     modes,
		MaxModelCallsLimit:         s.cfg.ServerBudgetCap.MaxModelCalls,
	})
}

// HandleCreateRun serves POST /v1/projects/{projectId}/runs.
func (s *Service) HandleCreateRun(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	if s.cfg.ExecutionUnavailableReason != "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]string{"code": "execution_unavailable", "message": s.cfg.ExecutionUnavailableReason},
		})
		return
	}
	projectID := mux.Vars(r)["projectId"]
	principal, ok := s.authenticate(w, r, projectID, "runs:create")
	if !ok {
		return
	}
	if s.cfg.Readiness != nil {
		if err := s.cfg.Readiness(r.Context(), projectID, principal); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]string{"code": "execution_unavailable", "message": err.Error()}})
			return
		}
	}

	var req CreateRunRequest
	if err := decodeStrictJSON(r, &req); err != nil {
		writeWorkflowError(w, err)
		return
	}
	if strings.TrimSpace(req.Objective) == "" {
		writeWorkflowError(w, workflow.FieldError(workflow.ErrCodeInvalidContract, "objective", "objective is required"))
		return
	}
	if len(req.Objective) > workflow.DefaultMaxObjectiveBytes {
		writeWorkflowError(w, workflow.FieldError(workflow.ErrCodePayloadTooLarge, "objective", "objective exceeds maximum length"))
		return
	}
	for _, in := range req.InitialInputs {
		if err := in.Validate(projectID); err != nil {
			writeWorkflowError(w, err)
			return
		}
	}
	if req.Workflow != nil && req.Template != nil {
		writeWorkflowError(w, workflow.FieldError(workflow.ErrCodeInvalidContract, "template", "template cannot be supplied with workflow selection"))
		return
	}
	if req.Workflow != nil && (len(req.InitialInputs) > 0 || len(req.Deliverables) > 0) {
		writeWorkflowError(w, workflow.FieldError(workflow.ErrCodeInvalidContract, "workflow", "selected workflows define their own inputs and deliverables"))
		return
	}

	// Resolve reliability policy using existing reliability precedence (default Off unless explicitly selected).
	var reqOverride *reliability.PolicyOverride
	if req.ReliabilityMode != nil || req.ReliabilityProfile != nil {
		reqOverride = &reliability.PolicyOverride{
			Mode:    req.ReliabilityMode,
			Profile: req.ReliabilityProfile,
		}
	}
	effPolicy, err := reliability.ResolvePolicy(reliability.PolicyLayers{
		Request: reqOverride,
		Server:  s.cfg.ServerConstraints,
	})
	if err != nil {
		writeWorkflowError(w, workflow.WrapError(workflow.ErrCodeInvalidContract, "invalid reliability configuration", err))
		return
	}

	// Clamp requested budget strictly to server ceiling (caller cannot increase budget).
	effBudget := s.cfg.ServerBudgetCap
	if req.Budget != nil {
		if err := req.Budget.Validate(); err != nil {
			writeWorkflowError(w, err)
			return
		}
		effBudget = security.EffectiveBudget(*req.Budget, s.cfg.ServerBudgetCap)
	}
	if req.MaxModelCalls != nil {
		if *req.MaxModelCalls < 1 || *req.MaxModelCalls > s.cfg.ServerBudgetCap.MaxModelCalls {
			writeWorkflowError(w, workflow.FieldError(workflow.ErrCodeInvalidArguments, "max_model_calls", "must be within the server model-call limit"))
			return
		}
		if *req.MaxModelCalls < effBudget.MaxModelCalls {
			effBudget.MaxModelCalls = *req.MaxModelCalls
		}
	}

	storageMode := principal.StorageMode
	if storageMode == "" {
		storageMode = workflow.StorageModeHosted
	}
	scope := workflow.Scope{
		WorkspaceID:        principal.WorkspaceID,
		ProjectID:          projectID,
		PrincipalID:        principal.PrincipalID,
		PrincipalKind:      principal.PrincipalKind,
		AppID:              principal.AppID,
		StorageMode:        storageMode,
		StorageConnectorID: principal.ConnectorID,
	}

	subHash, err := workflow.ComputeCanonicalHash(req)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	now := s.cfg.Clock.Now().UTC()
	run := workflow.Run{
		SchemaVersion:    workflow.SchemaVersion,
		ID:               "run-" + uuid.NewString(),
		Status:           workflow.RunStatusCreated,
		ValidationStatus: workflow.ValidationStatusNotRun,
		SourceCoverage:   workflow.SourceCoverageUnknown,
		Scope:            scope,
		IdempotencyKey:   strings.TrimSpace(req.IdempotencyKey),
		SubmissionHash:   subHash,
		Snapshot: workflow.RunSnapshot{
			Objective:         req.Objective,
			AllowCrossDevice:  req.AllowCrossDevice,
			ContextMode:       req.ContextMode,
			ContextMaxTokens:  req.ContextMaxTokens,
			Constraints:       req.Constraints,
			InitialInputs:     req.InitialInputs,
			Deliverables:      req.Deliverables,
			ReliabilityPolicy: effPolicy,
			Budget:            effBudget,
			Template:          req.Template,
			CreatedAt:         now,
		},
		Version:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}

	var initialPlan *workflow.PlanRevision
	if req.Workflow != nil {
		plan, err := s.planSelectedWorkflow(r.Context(), principal.AuthContext, run, *req.Workflow)
		if err != nil {
			writeWorkflowError(w, err)
			return
		}
		initialPlan = &plan
		run.Snapshot.Template = plan.Template
		run.Snapshot.Deliverables = plan.Deliverables
	}
	created, isNew, err := s.cfg.Store.CreateRun(r.Context(), run, initialPlan)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	dedup := !isNew
	if s.cfg.Budgets != nil && isNew {
		s.cfg.Budgets.BindRun(created.ID, effBudget, now)
	}
	if s.cfg.Dispatch != nil && isNew {
		s.cfg.Dispatch(created)
	}

	status := http.StatusAccepted
	if dedup {
		status = http.StatusOK
	}
	writeJSON(w, status, CreateRunResponse{
		Run:             created,
		Deduplicated:    dedup,
		EffectiveBudget: effBudget,
		EffectivePolicy: effPolicy,
	})
}

// HandleListRuns serves GET /v1/projects/{projectId}/runs.
func (s *Service) HandleListRuns(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	if _, ok := s.authenticate(w, r, projectID, "runs:read"); !ok {
		return
	}
	limit := parseIntQuery(r, "limit", 50, 1, 200)
	offset := parseIntQuery(r, "offset", 0, 0, 100000)
	statusFilter := workflow.RunStatus(strings.TrimSpace(r.URL.Query().Get("status")))

	runs, err := s.cfg.Store.ListRuns(r.Context(), workflow.ListRunsFilter{
		ProjectID: projectID,
		Status:    statusFilter,
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"runs":   runs,
		"limit":  limit,
		"offset": offset,
	})
}

// HandleGetRun serves GET /v1/projects/{projectId}/runs/{runId}.
func (s *Service) HandleGetRun(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID := vars["projectId"], vars["runId"]
	principal, ok := s.authenticate(w, r, projectID, "runs:read")
	if !ok {
		return
	}
	run, err := s.cfg.Store.GetRun(r.Context(), projectID, runID)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	if s.cfg.BudgetUsage != nil {
		if usage, uerr := s.cfg.BudgetUsage(r.Context(), runID); uerr == nil {
			run.BudgetUsage = usage
		}
	}
	tasks, err := s.cfg.Store.ListTaskStates(r.Context(), projectID, runID)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	attempts, err := s.cfg.Store.ListAttempts(r.Context(), projectID, runID, "")
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	latest := make(map[string]workflow.TaskAttempt, len(tasks))
	for _, att := range attempts {
		latest[att.ID] = att
	}
	attemptSummaries := make([]runAttemptSummary, 0, len(tasks))
	for _, state := range tasks {
		att, ok := latest[state.LatestAttemptID]
		if !ok {
			continue
		}
		summary := runAttemptSummary{ID: att.ID, TaskID: att.TaskID, Status: string(att.Status), ValidationStatus: string(att.ValidationStatus), SourceCoverage: string(att.SourceCoverage), ErrorMessage: att.ErrorMessage, StartedAt: att.StartedAt, CompletedAt: att.CompletedAt}
		if att.RouteAudit != nil {
			summary.RouteAudit = &runRouteSummary{Model: att.RouteAudit.Model, ConnectorID: att.RouteAudit.ConnectorID, InputTokens: att.RouteAudit.InputTokens, OutputTokens: att.RouteAudit.OutputTokens, DurationMS: att.RouteAudit.DurationMS}
		}
		if att.ReliabilityReport != nil {
			summary.ReliabilityReport = &struct {
				Checks []runCheckSummary `json:"checks"`
			}{Checks: make([]runCheckSummary, 0, len(att.ReliabilityReport.Checks))}
			for _, check := range att.ReliabilityReport.Checks {
				summary.ReliabilityReport.Checks = append(summary.ReliabilityReport.Checks, runCheckSummary{Validator: string(check.Validator), Status: string(check.Status), Summary: check.Summary})
			}
		}
		attemptSummaries = append(attemptSummaries, summary)
	}
	approvals := make([]runApprovalSummary, 0)
	approvalHistory := make([]runApprovalSummary, 0)
	if s.cfg.Approvals != nil {
		records, err := s.cfg.Approvals.ListForRun(r.Context(), projectID, runID, principal.PrincipalID)
		if err != nil {
			writeWorkflowError(w, err)
			return
		}
		for _, rec := range records {
			state := string(rec.State)
			if (rec.State == security.ApprovalPending || rec.State == security.ApprovalApproved) && !s.cfg.Clock.Now().UTC().Before(rec.ExpiresAt) {
				state = string(security.ApprovalExpired)
			}
			summary := runApprovalSummary{ID: rec.ID, TaskID: rec.Binding.TaskID, CapabilityID: rec.Binding.CapabilityID, Target: rec.Binding.Target, Reason: rec.Reason, ExpiresAt: rec.ExpiresAt, State: state}
			approvalHistory = append(approvalHistory, summary)
			if state == string(security.ApprovalPending) {
				approvals = append(approvals, summary)
			}
		}
	}
	mutationOutcomes := make([]runMutationSummary, 0)
	if s.cfg.Mutations != nil {
		operations, err := s.cfg.Mutations.ListForRun(r.Context(), runID)
		if err != nil {
			writeWorkflowError(w, err)
			return
		}
		for _, op := range operations {
			mutationOutcomes = append(mutationOutcomes, runMutationSummary{OpID: op.OpID, TaskID: op.TaskID, CapabilityID: op.CapabilityID, Status: string(op.Status), ProviderReceiptID: op.ProviderReceiptID, ResolutionNote: op.ResolutionNote})
		}
	}
	var plan *workflow.PlanRevision
	if run.ActivePlanRevision > 0 {
		if p, perr := s.cfg.Store.GetPlanRevision(r.Context(), projectID, runID, run.ActivePlanRevision); perr == nil {
			plan = &p
		}
	}
	storedEvents, err := s.cfg.Store.ListEvents(r.Context(), projectID, runID, 0, 500)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	eventSummaries := make([]runEventSummary, 0, len(storedEvents))
	for _, ev := range storedEvents {
		eventSummaries = append(eventSummaries, runEventSummary{Sequence: ev.Sequence, EventID: ev.EventID, Type: ev.Type, TaskID: ev.TaskID, AttemptID: ev.AttemptID, Status: ev.Status, CreatedAt: ev.CreatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"run":               run,
		"plan":              plan,
		"tasks":             tasks,
		"attempts":          attemptSummaries,
		"approvals":         approvals,
		"approval_history":  approvalHistory,
		"mutation_outcomes": mutationOutcomes,
		"events":            eventSummaries,
	})
}

// HandleListTasks serves GET /v1/projects/{projectId}/runs/{runId}/tasks.
func (s *Service) HandleListTasks(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID := vars["projectId"], vars["runId"]
	if _, ok := s.authenticate(w, r, projectID, "runs:read"); !ok {
		return
	}
	if _, err := s.cfg.Store.GetRun(r.Context(), projectID, runID); err != nil {
		writeWorkflowError(w, err)
		return
	}
	tasks, err := s.cfg.Store.ListTaskStates(r.Context(), projectID, runID)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	attempts, _ := s.cfg.Store.ListAttempts(r.Context(), projectID, runID, "")
	writeJSON(w, http.StatusOK, map[string]any{
		"tasks":    tasks,
		"attempts": attempts,
	})
}

// HandleEventsSSE serves GET /v1/projects/{projectId}/runs/{runId}/events?after_sequence=N.
// Streams ordered durable outbox events with bounded replay and privacy-safe payloads.
func (s *Service) HandleEventsSSE(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID := vars["projectId"], vars["runId"]
	if _, ok := s.authenticate(w, r, projectID, "runs:read"); !ok {
		return
	}
	if _, err := s.cfg.Store.GetRun(r.Context(), projectID, runID); err != nil {
		writeWorkflowError(w, err)
		return
	}
	afterSeq := int64(parseIntQuery(r, "after_sequence", 0, 0, 1<<30))
	limit := parseIntQuery(r, "limit", 100, 1, 500)

	events, err := s.cfg.Store.ListEvents(r.Context(), projectID, runID, afterSeq, limit)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	for _, ev := range events {
		payload, _ := json.Marshal(ev)
		_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Sequence, ev.Type, payload)
	}
	// Emit terminal heartbeat / cursor snapshot event for clean client reconnect.
	_, _ = fmt.Fprintf(w, "event: heartbeat\ndata: {\"run_id\":%q,\"replayed\":%d}\n\n", runID, len(events))
	if flusher != nil {
		flusher.Flush()
	}
}

// HandlePauseRun serves POST /v1/projects/{projectId}/runs/{runId}/pause.
func (s *Service) HandlePauseRun(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID := vars["projectId"], vars["runId"]
	if _, ok := s.authenticate(w, r, projectID, "runs:control"); !ok {
		return
	}
	if s.cfg.Lifecycle == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "lifecycle controller unavailable"))
		return
	}
	run, err := s.cfg.Lifecycle.PauseRun(r.Context(), projectID, runID, "paused by user")
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

// HandleResumeRun serves POST /v1/projects/{projectId}/runs/{runId}/resume.
func (s *Service) HandleResumeRun(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID := vars["projectId"], vars["runId"]
	principal, ok := s.authenticate(w, r, projectID, "runs:control")
	if !ok {
		return
	}
	if s.cfg.Lifecycle == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "lifecycle controller unavailable"))
		return
	}
	run, err := s.cfg.Lifecycle.ResumeRun(r.Context(), principal.AuthContext, projectID, runID, s.cfg.ServerConstraints)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	if s.cfg.Dispatch != nil {
		s.cfg.Dispatch(run)
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

// HandleCancelRun serves POST /v1/projects/{projectId}/runs/{runId}/cancel.
func (s *Service) HandleCancelRun(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID := vars["projectId"], vars["runId"]
	if _, ok := s.authenticate(w, r, projectID, "runs:control"); !ok {
		return
	}
	if s.cfg.Lifecycle == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "lifecycle controller unavailable"))
		return
	}
	res, err := s.cfg.Lifecycle.CancelRun(r.Context(), projectID, runID, "canceled by user")
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// HandleApprovalDecision serves POST /v1/projects/{projectId}/runs/{runId}/approvals/{approvalId}.
func (s *Service) HandleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID, approvalID := vars["projectId"], vars["runId"], vars["approvalId"]
	principal, ok := s.authenticate(w, r, projectID, "runs:approve")
	if !ok {
		return
	}
	if s.cfg.Approvals == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "approval store unavailable"))
		return
	}
	var req ApprovalDecisionRequest
	if err := decodeStrictJSON(r, &req); err != nil {
		writeWorkflowError(w, err)
		return
	}
	_, found, err := s.cfg.Approvals.FindForRun(r.Context(), projectID, runID, principal.PrincipalID, approvalID)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	if !found {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeNotFound, "approval not found for this run"))
		return
	}
	rec, err := s.cfg.Approvals.Decide(approvalID, principal.PrincipalID, req.Approve)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	if s.cfg.Dispatch != nil {
		if run, err := s.cfg.Store.GetRun(r.Context(), projectID, runID); err == nil {
			s.cfg.Dispatch(run)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"approval": rec})
}

// HandleMutationReconcile records an authorized, explicit outcome for a lost
// provider response. It never retries the external operation.
func (s *Service) HandleMutationReconcile(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID, opID := vars["projectId"], vars["runId"], vars["opId"]
	if _, ok := s.authenticate(w, r, projectID, "runs:approve"); !ok {
		return
	}
	if s.cfg.Mutations == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "mutation ledger unavailable"))
		return
	}
	if _, err := s.cfg.Store.GetRun(r.Context(), projectID, runID); err != nil {
		writeWorkflowError(w, err)
		return
	}
	var req MutationReconcileRequest
	if err := decodeStrictJSON(r, &req); err != nil {
		writeWorkflowError(w, err)
		return
	}
	if req.ConfirmedSucceeded == nil || strings.TrimSpace(req.Note) == "" || len(req.Note) > 500 {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInvalidArguments, "a reconciliation note of at most 500 characters is required"))
		return
	}
	operations, err := s.cfg.Mutations.ListForRun(r.Context(), runID)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	found := false
	for _, op := range operations {
		if op.OpID == opID {
			found = true
			break
		}
	}
	if !found {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeNotFound, "mutation operation not found for this run"))
		return
	}
	op, err := s.cfg.Mutations.ResolveUnknownEffect(opID, *req.ConfirmedSucceeded, mcp.RedactSecrets(req.Note, nil))
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mutation": runMutationSummary{OpID: op.OpID, TaskID: op.TaskID, CapabilityID: op.CapabilityID, Status: string(op.Status), ProviderReceiptID: op.ProviderReceiptID, ResolutionNote: op.ResolutionNote}})
}

// HandleDownloadArtifact serves GET /v1/projects/{projectId}/runs/{runId}/artifacts/{artifactId}/content.
func (s *Service) HandleDownloadArtifact(w http.ResponseWriter, r *http.Request) {
	if !s.requireEnabled(w) {
		return
	}
	vars := mux.Vars(r)
	projectID, runID, artifactID := vars["projectId"], vars["runId"], vars["artifactId"]
	if _, ok := s.authenticate(w, r, projectID, "artifacts:download"); !ok {
		return
	}
	if s.cfg.Artifacts != nil {
		dl, err := s.cfg.Artifacts.DownloadArtifact(r.Context(), projectID, artifactID)
		if err == nil {
			if dl.Artifact.RunID != runID {
				writeWorkflowError(w, workflow.NewError(workflow.ErrCodeNotFound, "artifact does not belong to run"))
				return
			}
			writeDownload(w, dl.ContentType, dl.ContentDisposition, dl.Artifact.ContentHash, dl.Bytes)
			return
		}
		if workflow.CodeOf(err) != workflow.ErrCodeNotFound {
			writeWorkflowError(w, err)
			return
		}
	}
	// Generic engine outputs are published in the run store rather than the
	// artifact service. Resolve them by the exact run's accepted deliverables.
	run, err := s.cfg.Store.GetRun(r.Context(), projectID, runID)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	for name, output := range run.DeliverableOutputs {
		if output.PayloadID != artifactID || !output.Published {
			continue
		}
		_, raw, readErr := s.cfg.Store.ReadPayload(r.Context(), projectID, artifactID, false)
		if readErr != nil {
			writeWorkflowError(w, readErr)
			return
		}
		if workflow.ComputeBytesHash(raw) != output.ContentHash {
			writeWorkflowError(w, workflow.NewError(workflow.ErrCodeValidationFailed, "output integrity check failed on download"))
			return
		}
		base := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
				return r
			}
			return '_'
		}, path.Base(name))
		writeDownload(w, output.MediaType, fmt.Sprintf(`attachment; filename="%s"`, base), output.ContentHash, raw)
		return
	}
	writeWorkflowError(w, workflow.NewError(workflow.ErrCodeNotFound, "published artifact not found"))
}

func writeDownload(w http.ResponseWriter, mediaType, disposition, hash string, raw []byte) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Artifact-SHA256", hash)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Service) requireEnabled(w http.ResponseWriter) bool {
	if !s.cfg.Enabled {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]string{
				"code":    "feature_disabled",
				"message": "workflow execution is disabled on this server",
			},
		})
		return false
	}
	if s.cfg.Store == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeInternal, "workflow store not configured"))
		return false
	}
	return true
}

func (s *Service) authenticate(w http.ResponseWriter, r *http.Request, projectID, action string) (AuthenticatedPrincipal, bool) {
	if s.cfg.Auth == nil {
		writeWorkflowError(w, workflow.NewError(workflow.ErrCodeUnauthorized, "authenticator not configured"))
		return AuthenticatedPrincipal{}, false
	}
	p, err := s.cfg.Auth.AuthenticateProject(r, projectID, action)
	if err != nil {
		writeWorkflowError(w, err)
		return AuthenticatedPrincipal{}, false
	}
	return p, true
}

func decodeStrictJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return workflow.NewError(workflow.ErrCodeInvalidContract, "request body is required")
	}
	limited := io.LimitReader(r.Body, MaxRequestBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return workflow.WrapError(workflow.ErrCodeInvalidContract, "failed to read request body", err)
	}
	if len(raw) > MaxRequestBodyBytes {
		return workflow.NewError(workflow.ErrCodePayloadTooLarge, "request body exceeds maximum size")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return workflow.WrapError(workflow.ErrCodeInvalidContract, "invalid JSON request body", err)
	}
	return nil
}

func parseIntQuery(r *http.Request, name string, def, minVal, maxVal int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeWorkflowError(w http.ResponseWriter, err error) {
	code := workflow.CodeOf(err)
	status := http.StatusInternalServerError
	switch code {
	case workflow.ErrCodeInvalidContract, workflow.ErrCodeMalformedRef, workflow.ErrCodeInvalidArguments, workflow.ErrCodePlanInvalid, workflow.ErrCodeCycleDetected:
		status = http.StatusBadRequest
	case workflow.ErrCodePayloadTooLarge:
		status = http.StatusRequestEntityTooLarge
	case workflow.ErrCodeUnauthorized:
		status = http.StatusUnauthorized
	case workflow.ErrCodeForbidden, workflow.ErrCodeCapabilityDenied, workflow.ErrCodeCrossProjectRef:
		status = http.StatusForbidden
	case workflow.ErrCodeNotFound:
		status = http.StatusNotFound
	case workflow.ErrCodeConflict, workflow.ErrCodeIdempotencyMismatch, workflow.ErrCodeInvalidTransition, workflow.ErrCodeStaleLease:
		status = http.StatusConflict
	case workflow.ErrCodeBudgetExhausted:
		status = http.StatusTooManyRequests
	case workflow.ErrCodeStorageOffline:
		status = http.StatusServiceUnavailable
	case workflow.ErrCodeApprovalRequired, workflow.ErrCodeApprovalInvalid, workflow.ErrCodeValidationFailed:
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    string(code),
			"message": err.Error(),
		},
	})
}

var _ time.Time
