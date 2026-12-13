package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/contextsize"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/routing"
)

const (
	// ReliabilityEventVersion is the version field attached to reliability SSE events.
	ReliabilityEventVersion = 1

	// MaxVerifiedBufferBytes bounds buffered candidate responses in verified_only mode.
	MaxVerifiedBufferBytes = 512 * 1024
)

// StreamDeliveryMode controls how assistant text is streamed relative to verification.
type StreamDeliveryMode string

const (
	DeliveryModeLive         StreamDeliveryMode = "live"
	DeliveryModeProvisional  StreamDeliveryMode = "provisional"
	DeliveryModeVerifiedOnly StreamDeliveryMode = "verified_only"
)

// Valid reports whether d is a recognized StreamDeliveryMode.
func (d StreamDeliveryMode) Valid() bool {
	switch d {
	case DeliveryModeLive, DeliveryModeProvisional, DeliveryModeVerifiedOnly:
		return true
	default:
		return false
	}
}

// TurnReliabilityRequest is the optional per-turn reliability configuration
// accepted on HandleStreamTurn. Omitted fields inherit defaults (ModeOff).
type TurnReliabilityRequest struct {
	Mode                 *reliability.Mode            `json:"mode,omitempty"`
	Profile              *reliability.Profile         `json:"profile,omitempty"`
	Delivery             StreamDeliveryMode           `json:"delivery,omitempty"`
	Schema               json.RawMessage              `json:"schema,omitempty"`
	StoreEvidenceContent bool                         `json:"store_evidence_content,omitempty"`
	Retrieval            *reliability.RetrievalPolicy `json:"retrieval,omitempty"`
}

// ResolveTurnReliability resolves the effective Policy and StreamDeliveryMode
// for a turn. Unknown modes, profiles, or delivery modes fail closed.
func ResolveTurnReliability(req *TurnReliabilityRequest, server *reliability.ServerConstraints) (reliability.Policy, StreamDeliveryMode, error) {
	if req == nil {
		pol, err := reliability.ResolvePolicy(reliability.PolicyLayers{Server: server})
		if err != nil {
			return reliability.Policy{}, "", err
		}
		del, err := streamDeliveryForPolicy(pol, "")
		return pol, del, err
	}

	if req.Delivery != "" && !req.Delivery.Valid() {
		return reliability.Policy{}, "", reliability.NewError(reliability.ErrCodeInvalidConfig, fmt.Sprintf("invalid stream delivery mode %q", req.Delivery))
	}

	reqOverride := &reliability.PolicyOverride{
		Mode:      req.Mode,
		Profile:   req.Profile,
		Retrieval: req.Retrieval,
	}
	pol, err := reliability.ResolvePolicy(reliability.PolicyLayers{
		Request:        reqOverride,
		Server:         server,
		SchemaProvided: len(strings.TrimSpace(string(req.Schema))) > 0,
	})
	if err != nil {
		return reliability.Policy{}, "", err
	}

	del, err := streamDeliveryForPolicy(pol, req.Delivery)
	if err != nil {
		return reliability.Policy{}, "", err
	}
	return pol, del, nil
}

func streamDeliveryForPolicy(pol reliability.Policy, explicit StreamDeliveryMode) (StreamDeliveryMode, error) {
	if pol.Mode == reliability.ModeOff {
		if explicit != "" && !explicit.Valid() {
			return "", reliability.NewError(reliability.ErrCodeInvalidConfig, fmt.Sprintf("invalid stream delivery mode %q", explicit))
		}
		return DeliveryModeLive, nil
	}
	if explicit != "" {
		if !explicit.Valid() {
			return "", reliability.NewError(reliability.ErrCodeInvalidConfig, fmt.Sprintf("invalid stream delivery mode %q", explicit))
		}
		return explicit, nil
	}
	switch pol.Delivery {
	case reliability.DeliveryBuffered:
		return DeliveryModeVerifiedOnly, nil
	case reliability.DeliveryStreamThenVerify:
		return DeliveryModeProvisional, nil
	default:
		return DeliveryModeLive, nil
	}
}

// ollamaRoundOptions carries typed round execution options for streamOllamaRoundWithOptions.
type ollamaRoundOptions struct {
	NumCtx      int
	Temperature *float64
	MaxTokens   int
	Format      json.RawMessage
}

// chatAuthContext wraps a verified authz.Principal into reliability.AuthContext.
type chatAuthContext struct {
	actor            authz.Principal
	projectID        string
	allowCrossDevice bool
}

func (c chatAuthContext) ActorID() string        { return c.actor.UserID }
func (c chatAuthContext) ScopeID() string        { return c.projectID }
func (c chatAuthContext) AllowCrossDevice() bool { return c.allowCrossDevice }
func (c chatAuthContext) Opaque() any            { return c.actor }

// chatModelResolver adapts Service.ResolveReliabilityRoute to reliability.ModelResolver.
type chatModelResolver struct {
	svc               *Service
	originConnectorID string
	originModel       string
}

func (r chatModelResolver) Resolve(ctx context.Context, auth reliability.AuthContext, req reliability.ModelResolveRequest) (reliability.ResolvedModel, error) {
	if r.svc == nil || auth == nil {
		return reliability.ResolvedModel{}, reliability.NewError(reliability.ErrCodeAuthDenied, "missing authorized context")
	}
	actor, ok := auth.Opaque().(authz.Principal)
	if !ok {
		return reliability.ResolvedModel{}, reliability.NewError(reliability.ErrCodeAuthDenied, "invalid authorization principal")
	}
	wreq := routing.WorkloadRouteRequest{
		Role:                   routing.WorkloadRole(req.Role),
		OriginConnectorID:      r.originConnectorID,
		OriginModel:            r.originModel,
		RequireIndependent:     req.RequireIndependent,
		AllowCrossDevice:       req.AllowCrossDevice,
		AllowSameModelFallback: req.AllowSameModelFallback,
	}
	if req.Preferred != nil {
		wreq.PreferredModel = req.Preferred.Model
		wreq.PreferredConnectorID = req.Preferred.ConnectorID
		if req.Preferred.Pinned {
			wreq.PinnedConnectorID = req.Preferred.ConnectorID
			wreq.PinnedModel = req.Preferred.Model
		}
	}
	dec, _, err := r.svc.ResolveReliabilityRoute(ctx, actor, wreq)
	if err != nil {
		if err == authz.ErrForbidden {
			return reliability.ResolvedModel{}, reliability.WrapError(reliability.ErrCodeAuthDenied, "route authorization denied", err)
		}
		return reliability.ResolvedModel{}, reliability.WrapError(reliability.ErrCodeModelUnavailable, dec.Reason, err)
	}
	return reliability.ResolvedModel{
		Model: reliability.ModelRef{
			Model:       dec.Model,
			ConnectorID: dec.Selected.ConnectorID,
			Family:      dec.Family,
		},
		Independent: dec.Independent,
		CrossDevice: dec.CrossDevice,
		Grant:       dec.Selected.ConnectorID,
	}, nil
}

// chatModelExecutor adapts Service.streamOllamaRoundWithOptions to reliability.ModelExecutor.
type chatModelExecutor struct {
	svc           *Service
	ContextTokens int
}

func (e chatModelExecutor) Execute(ctx context.Context, auth reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
	if e.svc == nil || auth == nil {
		return reliability.ModelResponse{}, reliability.NewError(reliability.ErrCodeAuthDenied, "missing authorized context")
	}
	actor, ok := auth.Opaque().(authz.Principal)
	if !ok {
		return reliability.ModelResponse{}, reliability.NewError(reliability.ErrCodeAuthDenied, "invalid authorization principal")
	}
	connID, _ := req.Grant.(string)
	if connID == "" {
		return reliability.ModelResponse{}, reliability.NewError(reliability.ErrCodeAuthDenied, "missing verified connector route grant")
	}
	msgs := make([]map[string]any, 0, 2)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": req.SystemPrompt})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": req.Prompt})
	allocated, supported := 0, 0
	if e.svc.Connectors.DB != nil {
		if rec, err := e.svc.Connectors.GetConnector(ctx, connID); err == nil {
			allocated, supported, _ = contextsize.ForModel(&rec.Capabilities, req.Target.Model)
		}
	}
	numCtx := verifierContextForModel(e.ContextTokens, allocated, supported)

	start := time.Now()
	text, _, _, usage, err := e.svc.streamOllamaRoundWithOptions(
		ctx, actor, connID, req.Target.Model, msgs, nil, nil, nil,
		ollamaRoundOptions{
			NumCtx:      numCtx,
			Temperature: req.Temperature,
			MaxTokens:   req.MaxTokens,
			Format:      req.JSONSchema,
		},
	)
	if err != nil {
		return reliability.ModelResponse{}, err
	}
	out := reliability.ModelResponse{
		Content:     text,
		Model:       req.Target,
		Independent: req.RequireIndependent,
		Duration:    time.Since(start),
	}
	if usage != nil {
		out.InputTokens = int(usage.PromptTokens)
		out.OutputTokens = int(usage.EvalCount)
	}
	return out, nil
}

func verifierContextForModel(requested, allocated, supported int) int {
	if requested <= 0 {
		requested = 16384
	}
	if supported > 0 {
		requested = min(requested, supported)
	} else if allocated > 0 {
		requested = min(requested, allocated)
	}
	return min(1<<20, max(1, requested))
}

func verifierCriticOptions(contextTokens int) reliability.CriticOptions {
	if contextTokens <= 0 {
		contextTokens = 16384
	}
	// Leave room for the system prompt, claim manifest, and verifier response.
	evidenceTokens := max(256, contextTokens-2048-1024-1024)
	return reliability.CriticOptions{
		MaxPromptBytes:    4096,
		MaxEvidenceBytes:  min(128<<10, evidenceTokens*3),
		MaxResponseTokens: 2048,
	}
}

type sseReliabilityObserver struct {
	turnID    string
	sendEvent func(event string, payload map[string]any)
}

func (o sseReliabilityObserver) OnEvaluationStart(context.Context, reliability.EventMeta) {}

func (o sseReliabilityObserver) OnCheckComplete(_ context.Context, _ reliability.EventMeta, summary reliability.CheckSummary) {
	if o.sendEvent == nil {
		return
	}
	o.sendEvent("verification_check", map[string]any{
		"version":     ReliabilityEventVersion,
		"turn_id":     o.turnID,
		"validator":   summary.Validator,
		"required":    summary.Required,
		"status":      summary.Status,
		"issue_count": summary.IssueCount,
		"duration_ms": summary.DurationMS,
		"error_code":  summary.ErrorCode,
	})
}

func (o sseReliabilityObserver) OnEvaluationComplete(context.Context, reliability.EventMeta, reliability.ReportSummary) {
}

// FinalizeTurnInput supplies turn state to TurnFinalizationCoordinator.Finalize.
type FinalizeTurnInput struct {
	TurnID           string
	ProjectID        string
	Prompt           string
	DraftContent     string
	Model            string
	ConnectorID      string
	Policy           reliability.Policy
	Delivery         StreamDeliveryMode
	Schema           json.RawMessage
	Ledger           *reliability.EvidenceLedger
	CallerReferences []CallerReference
	LegacyRefs       []sourceRef
	ToolRecords      []datastore.ToolCallRecord
	GenerationUsage  *datastore.TurnUsage
	Interrupted      bool
	InterruptReason  string
	PersistPolicy    datastore.ReliabilityPersistencePolicy
	Auth             reliability.AuthContext
	SendEvent        func(event string, payload map[string]any)
	ActiveStream     *ActiveTurnStream
	ToolAvailability *reliability.ToolAvailabilitySummary
	Retriever        reliability.EvidenceRetriever
}

// FinalizeTurnResult is the authoritative post-verification turn result.
type FinalizeTurnResult struct {
	FinalContent         string
	FinalUsage           *datastore.TurnUsage
	ReliabilityRecord    *datastore.ReliabilityRecord
	AllowAssistantMemory bool
	TerminalReject       bool
	PauseFollowUpReason  string
	Action               reliability.ResolutionAction
}

func verifierToolReceipts(records []datastore.ToolCallRecord) []reliability.ToolReceipt {
	receipts := make([]reliability.ToolReceipt, 0, len(records))
	for _, tr := range records {
		receipts = append(receipts, reliability.ToolReceipt{
			CallID: tr.CallID, ArtifactID: tr.ArtifactID, ServerID: tr.ServerID,
			ToolName: tr.ToolName, ConnectorID: tr.ConnectorID, Status: tr.Status, Error: tr.Error,
		})
	}
	return receipts
}

// TurnFinalizationCoordinator orchestrates post-generation reliability checks,
// delivery mode semantics, usage aggregation, source rendering, memory gating,
// and follow-up queue pause decisions outside HandleStreamTurn.
type TurnFinalizationCoordinator struct {
	Registry  *reliability.Registry
	Resolver  reliability.ModelResolver
	Executor  reliability.ModelExecutor
	Admission reliability.AdmissionController
	Retriever reliability.EvidenceRetriever
}

// NewDefaultFinalizationCoordinator constructs a coordinator with built-in
// deterministic validators and optional semantic verifier.
func NewDefaultFinalizationCoordinator(resolver reliability.ModelResolver, executor reliability.ModelExecutor, admission reliability.AdmissionController, criticOptions ...reliability.CriticOptions) *TurnFinalizationCoordinator {
	reg := reliability.NewRegistry()
	_ = reg.RegisterBuiltinDeterministicValidators(reliability.SchemaOptions{})
	opts := reliability.CriticOptions{}
	if len(criticOptions) > 0 {
		opts = criticOptions[0]
	}
	_ = reg.Register(reliability.NewSemanticValidator(reliability.NewLLMCriticVerifier(opts), reliability.DeterministicClaimExtractor{}, nil))
	return &TurnFinalizationCoordinator{
		Registry:  reg,
		Resolver:  resolver,
		Executor:  executor,
		Admission: admission,
	}
}

// Finalize runs post-generation reliability evaluation and enforces delivery,
// memory gating, and follow-up queue rules.
func (c *TurnFinalizationCoordinator) Finalize(ctx context.Context, in FinalizeTurnInput) FinalizeTurnResult {
	emit := func(event string, payload map[string]any) {
		if in.SendEvent != nil {
			in.SendEvent(event, payload)
		}
	}

	// Off mode preserves exact legacy behavior with zero reliability events.
	if in.Policy.Mode == "" || in.Policy.Mode == reliability.ModeOff {
		finalContent := in.DraftContent
		if sourced := appendSources(finalContent, in.LegacyRefs); sourced != finalContent {
			suffix := strings.TrimPrefix(sourced, finalContent)
			finalContent = sourced
			emit("text_delta", map[string]any{"delta": suffix})
		}
		pauseReason := ""
		if in.Interrupted {
			pauseReason = "previous turn " + in.InterruptReason
		}
		return FinalizeTurnResult{
			FinalContent:         finalContent,
			FinalUsage:           in.GenerationUsage,
			AllowAssistantMemory: !in.Interrupted && strings.TrimSpace(finalContent) != "",
			PauseFollowUpReason:  pauseReason,
			Action:               reliability.ResolutionAccepted,
		}
	}

	// Interrupted turns must NEVER silently become verified.
	if in.Interrupted {
		rec := buildReliabilityRecord(&reliability.Report{
			PolicyVersion:  reliability.PolicyVersion,
			Mode:           in.Policy.Mode,
			Profile:        in.Policy.Profile,
			Outcome:        reliability.OutcomeError,
			UncheckedScope: []string{"turn_interrupted:" + in.InterruptReason},
			ErrorCode:      reliability.ErrCodeCanceled,
		}, in.Ledger, nil, in.PersistPolicy)
		finalContent := in.DraftContent
		if in.Delivery == DeliveryModeVerifiedOnly {
			// Never leak unverified candidate text on interrupted verified_only turns.
			finalContent = ""
		}
		return FinalizeTurnResult{
			FinalContent:         finalContent,
			FinalUsage:           in.GenerationUsage,
			ReliabilityRecord:    rec,
			AllowAssistantMemory: false,
			TerminalReject:       true,
			PauseFollowUpReason:  "previous turn " + in.InterruptReason,
			Action:               reliability.ResolutionError,
		}
	}

	emit("verification_started", map[string]any{
		"version":        ReliabilityEventVersion,
		"turn_id":        in.TurnID,
		"mode":           in.Policy.Mode,
		"profile":        in.Policy.Profile,
		"delivery":       in.Delivery,
		"planned_checks": append(append([]string(nil), in.Policy.RequiredValidators...), in.Policy.OptionalValidators...),
	})

	obs := sseReliabilityObserver{turnID: in.TurnID, sendEvent: emit}
	engine, _ := reliability.NewEngine(
		c.Registry,
		reliability.WithResolver(c.Resolver),
		reliability.WithExecutor(c.Executor),
		reliability.WithObserver(obs),
	)
	corrector := reliability.NewCorrector(engine, c.Resolver, c.Executor, c.Admission)

	receipts := verifierToolReceipts(in.ToolRecords)
	if in.Ledger == nil && len(in.CallerReferences) > 0 {
		in.Ledger = reliability.NewEvidenceLedger(in.ProjectID, reliability.DefaultEvidenceLimits())
	}
	if len(in.CallerReferences) > 0 {
		recordCallerReferences(in.Ledger, in.CallerReferences)
	}
	retriever := in.Retriever
	if retriever == nil {
		retriever = c.Retriever
	}

	extractor := reliability.DeterministicClaimExtractor{}
	extracted, extractErr := extractor.Extract(ctx, in.DraftContent, in.Ledger)
	if extractErr != nil {
		emit("verification_finished", map[string]any{"version": ReliabilityEventVersion, "turn_id": in.TurnID, "error_code": reliability.CodeOf(extractErr)})
		return FinalizeTurnResult{TerminalReject: true, Action: reliability.ResolutionError, FinalContent: rejectedNotice(reliability.ResolutionError, reliability.CodeOf(extractErr))}
	}
	validated, _ := reliability.ValidateClaims(in.DraftContent, extracted, in.Ledger)

	corrOut, corrErr := corrector.Resolve(ctx, reliability.CorrectiveRequest{
		Policy:           in.Policy,
		ReextractClaims:  extractor,
		Retriever:        retriever,
		ToolAvailability: in.ToolAvailability,
		Input: reliability.Input{
			TurnID:   in.TurnID,
			Prompt:   in.Prompt,
			Response: in.DraftContent,
			Profile:  in.Policy.Profile,
			Model: reliability.ModelRef{
				Model:       in.Model,
				ConnectorID: in.ConnectorID,
				Family:      routing.ModelFamily(in.Model),
			},
			Schema:                   in.Schema,
			Claims:                   validated.Claims,
			ClaimCoverageLimitations: validated.CoverageLimitations,
			Ledger:                   in.Ledger,
			Metadata: map[string]any{
				reliability.MetadataKeyToolReceipts: receipts,
				reliability.MetadataKeyActionClaims: reliability.ExtractCompletedActions(validated.Claims),
			},
			Auth: in.Auth,
		},
	})

	// Emit repair_started summaries for any repair attempts recorded.
	for _, att := range corrOut.Attempts {
		if att.Role == reliability.RoleRepair {
			emit("repair_started", map[string]any{
				"version":      ReliabilityEventVersion,
				"turn_id":      in.TurnID,
				"attempt":      att.Attempt,
				"model":        att.Model.Model,
				"connector_id": att.Model.ConnectorID,
			})
		}
	}

	accepted := corrOut.Action == reliability.ResolutionAccepted ||
		corrOut.Action == reliability.ResolutionRepaired ||
		corrOut.Action == reliability.ResolutionEscalated ||
		corrOut.Action == reliability.ResolutionWarned

	terminalReject := !accepted

	var finalContent string
	if accepted {
		finalContent = corrOut.FinalResponse
		// Render validated sources from ledger when evidence IDs were cited.
		if in.Ledger != nil && len(in.Ledger.Items()) > 0 {
			var validIDs []string
			for _, item := range in.Ledger.Items() {
				if strings.Contains(finalContent, "["+item.ID+"]") {
					validIDs = append(validIDs, item.ID)
				}
			}
			if len(validIDs) > 0 {
				finalContent = renderTurnSources(in.Policy.Mode, finalContent, in.LegacyRefs, validIDs, in.Ledger)
			}
		}
	} else {
		finalContent = rejectedNotice(corrOut.Action, corrOut.FinalReport.ErrorCode)
	}

	// Enforce delivery mode emission guarantees.
	switch in.Delivery {
	case DeliveryModeVerifiedOnly:
		// Never emit rejected candidate content as text deltas!
		if accepted && finalContent != "" {
			emit("text_delta", map[string]any{"delta": finalContent})
		}
	case DeliveryModeProvisional:
		// Replace provisional draft atomically whenever content changed or was rejected.
		if finalContent != in.DraftContent || terminalReject {
			if in.ActiveStream != nil {
				in.ActiveStream.ReplaceProvisionalText(finalContent)
			}
			emit("response_replaced", map[string]any{
				"version": ReliabilityEventVersion,
				"turn_id": in.TurnID,
				"content": finalContent,
				"action":  corrOut.Action,
				"reason":  replacementReason(corrOut.Action, corrOut.FinalReport.ErrorCode),
			})
		}
	case DeliveryModeLive:
		if accepted && finalContent != in.DraftContent {
			if strings.HasPrefix(finalContent, in.DraftContent) {
				suffix := strings.TrimPrefix(finalContent, in.DraftContent)
				if suffix != "" {
					emit("text_delta", map[string]any{"delta": suffix})
				}
			} else {
				emit("response_replaced", map[string]any{
					"version": ReliabilityEventVersion,
					"turn_id": in.TurnID,
					"content": finalContent,
					"action":  corrOut.Action,
					"reason":  replacementReason(corrOut.Action, corrOut.FinalReport.ErrorCode),
				})
			}
		}
	}

	errCode := corrOut.FinalReport.ErrorCode
	if errCode == "" && corrErr != nil {
		errCode = reliability.CodeOf(corrErr)
	}
	var checkedClaims, omittedClaims *int
	for _, check := range corrOut.FinalReport.Checks {
		if check.Validator == reliability.ValidatorNameSemantic {
			checkedClaims, omittedClaims = check.CheckedClaims, check.OmittedClaims
		}
	}

	finishedPayload := map[string]any{
		"version":              ReliabilityEventVersion,
		"turn_id":              in.TurnID,
		"mode":                 in.Policy.Mode,
		"profile":              corrOut.FinalReport.Profile,
		"outcome":              corrOut.FinalReport.Outcome,
		"action":               corrOut.Action,
		"issue_count":          len(corrOut.FinalReport.Issues),
		"duration_ms":          corrOut.FinalReport.DurationMS,
		"budget_exceeded":      corrOut.FinalReport.BudgetExceeded,
		"fallback_unavailable": corrOut.FallbackUnavailable,
		"error_code":           errCode,
		"planned_checks":       corrOut.FinalReport.PlannedChecks,
		"executed_checks":      corrOut.FinalReport.ExecutedChecks,
		"skipped_checks":       corrOut.FinalReport.SkippedChecks,
		"extracted_claims":     corrOut.FinalReport.ExtractedClaims,
		"checked_claims":       checkedClaims,
		"omitted_claims":       omittedClaims,
	}
	if corrOut.FinalReport.SubstantiveEvaluation != nil {
		finishedPayload["substantive_evaluation"] = *corrOut.FinalReport.SubstantiveEvaluation
	}
	if corrOut.FinalReport.NoEvidenceReason != "" {
		finishedPayload["no_evidence_reason"] = corrOut.FinalReport.NoEvidenceReason
	}
	if corrOut.FinalReport.SourceFidelityOnly {
		finishedPayload["source_fidelity_only"] = true
	}
	if corrOut.FinalReport.Retrieval != nil {
		finishedPayload["retrieval"] = corrOut.FinalReport.Retrieval
		ret := corrOut.FinalReport.Retrieval
		emit("retrieval_finished", map[string]any{
			"policy": string(ret.Policy), "eligible": ret.Eligible,
			"rounds": ret.Rounds, "attempts": ret.Attempts,
			"tool_calls": ret.ToolCalls, "results": ret.Results,
			"failures": ret.Failures, "bytes_acquired": ret.BytesAcquired,
		})
	}
	if corrOut.FinalReport.ToolAvailability != nil {
		finishedPayload["tool_availability"] = corrOut.FinalReport.ToolAvailability
	}
	emit("verification_finished", finishedPayload)

	combinedUsage := mergeTurnUsage(in.GenerationUsage, corrOut.TotalUsage)
	rec := buildReliabilityRecord(&corrOut.FinalReport, in.Ledger, nil, in.PersistPolicy)
	if rec != nil {
		modelCalls, repairs := corrOut.TotalUsage.ModelCalls, corrOut.TotalUsage.Repairs
		rec.ModelCalls, rec.Repairs = &modelCalls, &repairs
	}

	pauseReason := ""
	if terminalReject {
		pauseReason = fmt.Sprintf("reliability %s", corrOut.Action)
	}

	return FinalizeTurnResult{
		FinalContent:         finalContent,
		FinalUsage:           combinedUsage,
		ReliabilityRecord:    rec,
		AllowAssistantMemory: accepted && strings.TrimSpace(finalContent) != "",
		TerminalReject:       terminalReject,
		PauseFollowUpReason:  pauseReason,
		Action:               corrOut.Action,
	}
}

func rejectedNotice(action reliability.ResolutionAction, code reliability.ErrorCode) string {
	switch action {
	case reliability.ResolutionAbstained:
		return "Unable to verify this response against available evidence; abstaining per reliability policy."
	case reliability.ResolutionFallbackUnavailable:
		return "Verification or repair model is unavailable under current policy; response withheld."
	case reliability.ResolutionError:
		if code == reliability.ErrCodeCanceled {
			return "Verification canceled."
		}
		return "Verification could not complete under current policy; response withheld."
	default:
		return "Response did not pass required reliability checks and was withheld."
	}
}

func replacementReason(action reliability.ResolutionAction, code reliability.ErrorCode) string {
	if code != "" {
		return string(code)
	}
	return string(action)
}

func mergeTurnUsage(gen *datastore.TurnUsage, extra reliability.Usage) *datastore.TurnUsage {
	if gen == nil && extra.Tokens == 0 && extra.DurationMS == 0 {
		return nil
	}
	out := &datastore.TurnUsage{}
	if gen != nil {
		*out = *gen
	}
	if extra.Tokens > 0 {
		out.EvalCount += int64(extra.Tokens)
	}
	if extra.DurationMS > 0 {
		out.TotalDurationNS += extra.DurationMS * int64(time.Millisecond)
	}
	return out
}
