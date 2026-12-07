package wreliability

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/wcontext"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

// StageAdapterConfig wires LMA's reliability.Engine and reliability.Corrector
// into the workflow engine's StageValidator port.
type StageAdapterConfig struct {
	Engine            *reliability.Engine
	Corrector         *reliability.Corrector
	EvidenceStore     *wcontext.RunEvidenceStore
	GrantChecker      wcontext.GrantChecker
	Budget            wscheduler.BudgetAccountant
	ServerConstraints *reliability.ServerConstraints
	TargetConnectorID string
	Clock             workflow.Clock
}

// StageReliabilityAdapter implements workflow.StageValidator using LMA's
// existing reliability.Engine and reliability.Corrector, enforcing shared run
// budgets, provenance rehydration, verified-only isolation, and explicit
// outcome gating.
type StageReliabilityAdapter struct {
	cfg StageAdapterConfig
}

// NewStageReliabilityAdapter creates a StageReliabilityAdapter.
func NewStageReliabilityAdapter(cfg StageAdapterConfig) (*StageReliabilityAdapter, error) {
	if cfg.Engine == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "wreliability requires a reliability.Engine")
	}
	if cfg.Clock == nil {
		cfg.Clock = workflow.RealClock{}
	}
	return &StageReliabilityAdapter{cfg: cfg}, nil
}

// ValidateStage implements workflow.StageValidator.
func (a *StageReliabilityAdapter) ValidateStage(ctx context.Context, auth reliability.AuthContext, req workflow.StageValidationRequest) (workflow.StageValidationResult, error) {
	res, _, err := a.EvaluateStage(ctx, auth, req, nil, false)
	return res, err
}

// EvaluateStage evaluates a staged task output with optional corrective repair
// via reliability.Corrector.Resolve. Repair never replays side-effecting tools
// and counts all validator/repair calls against the shared run budget.
func (a *StageReliabilityAdapter) EvaluateStage(
	ctx context.Context,
	auth reliability.AuthContext,
	req workflow.StageValidationRequest,
	allowedAncestorTaskIDs map[string]bool,
	enableCorrectiveRepair bool,
) (workflow.StageValidationResult, string, error) {
	if err := ctx.Err(); err != nil {
		return workflow.StageValidationResult{
			Status:       workflow.ValidationStatusFailed,
			Accepted:     false,
			ErrorCode:    workflow.ErrCodeCanceled,
			ErrorMessage: "validation canceled; interrupted output is never verified",
		}, "", err
	}

	schemaProvided := len(strings.TrimSpace(string(req.Task.ExpectedOutput.Schema))) > 0
	policy, err := ResolveEffectivePolicy(req.Run.Snapshot.ReliabilityPolicy, req.Task.Validation, a.cfg.ServerConstraints, schemaProvided)
	if err != nil {
		return workflow.StageValidationResult{
			Status:       workflow.ValidationStatusFailed,
			Accepted:     false,
			ErrorCode:    workflow.CodeOf(err),
			ErrorMessage: err.Error(),
		}, "", err
	}

	// Build scoped EvidenceLedger from RunEvidenceStore (with grant & staleness recheck).
	var ledger *reliability.EvidenceLedger
	var staleCount, deniedCount int
	if a.cfg.EvidenceStore != nil {
		rehydrated, rerr := a.cfg.EvidenceStore.RehydrateForValidator(
			ctx, auth, allowedAncestorTaskIDs, nil, a.cfg.TargetConnectorID, a.cfg.GrantChecker,
		)
		if rerr != nil {
			return workflow.StageValidationResult{
				Status:       workflow.ValidationStatusFailed,
				Accepted:     false,
				ErrorCode:    workflow.CodeOf(rerr),
				ErrorMessage: rerr.Error(),
			}, "", rerr
		}
		ledger = rehydrated.Ledger
		staleCount = len(rehydrated.StaleIDs)
		deniedCount = len(rehydrated.DeniedIDs)
	} else {
		ledger = reliability.NewEvidenceLedger(req.Run.Scope.ProjectID, reliability.DefaultEvidenceLimits())
	}

	// Record execution receipts into the turn ledger (failed receipts go to RecordFailedCall).
	for _, rc := range req.Receipts {
		if rc.Status == workflow.ReceiptSucceeded {
			_, _ = ledger.Add(reliability.EvidenceInput{
				Kind:             reliability.EvidenceKindExecutionReceipt,
				Origin:           reliability.OriginTool,
				Scope:            req.Run.Scope.ProjectID,
				ConnectorID:      rc.ConnectorID,
				ServerID:         rc.ServerID,
				ToolName:         rc.ToolName,
				ToolCallID:       rc.CallID,
				RetrievedAt:      rc.ExecutedAt,
				RetrievedContent: fmt.Sprintf("receipt:%s status=%s hash=%s", rc.CapabilityID, rc.Status, rc.OutputHash),
			})
		} else {
			ledger.RecordFailedCall(reliability.FailedToolCall{
				CallID:      rc.CallID,
				ServerID:    rc.ServerID,
				ToolName:    rc.ToolName,
				ConnectorID: rc.ConnectorID,
				FailedAt:    rc.ExecutedAt,
				Error:       rc.ErrorMessage,
			})
		}
	}

	// Reserve shared run budget before any model-assisted verification/repair.
	var budgetRes wscheduler.BudgetReservation
	needsModelBudget := a.cfg.Budget != nil && (policy.Mode == reliability.ModeBalanced || policy.Mode == reliability.ModeStrict)
	if needsModelBudget {
		estCalls := 1
		if enableCorrectiveRepair && policy.Budget.MaxRepairs > 0 {
			estCalls += policy.Budget.MaxRepairs
		}
		budgetRes, err = a.cfg.Budget.Reserve(ctx, req.Run.ID, req.Task.ID+":reliability", int64(estCalls*512), estCalls, 0)
		if err != nil {
			return workflow.StageValidationResult{
				Status:       workflow.ValidationStatusFailed,
				Accepted:     false,
				ErrorCode:    workflow.ErrCodeBudgetExhausted,
				ErrorMessage: err.Error(),
			}, "", err
		}
	}

	var genModel reliability.ModelRef
	if req.Attempt.RouteAudit != nil {
		genModel = reliability.ModelRef{
			Model:       req.Attempt.RouteAudit.Model,
			ConnectorID: req.Attempt.RouteAudit.ConnectorID,
			Family:      req.Attempt.RouteAudit.Family,
		}
	}

	in := reliability.Input{
		TurnID:   req.Attempt.ID,
		Prompt:   req.Run.Snapshot.Objective,
		Response: string(req.Payload),
		Schema:   req.Task.ExpectedOutput.Schema,
		Profile:  policy.Profile,
		Ledger:   ledger,
		Model:    genModel,
		Auth:     auth,
		Metadata: map[string]any{"run_id": req.Run.ID, "task_id": req.Task.ID},
	}

	var (
		report     reliability.Report
		finalText  = string(req.Payload)
		resAction  reliability.ResolutionAction
		totalUsage reliability.Usage
		evalErr    error
	)

	if enableCorrectiveRepair && a.cfg.Corrector != nil && policy.Mode != reliability.ModeOff && policy.Mode != reliability.ModeFast {
		cres, cerr := a.cfg.Corrector.Resolve(ctx, reliability.CorrectiveRequest{
			Policy: policy,
			Input:  in,
		})
		report = cres.FinalReport
		finalText = cres.FinalResponse
		resAction = cres.Action
		totalUsage = cres.TotalUsage
		evalErr = cerr
	} else {
		report, evalErr = a.cfg.Engine.Evaluate(ctx, policy, in)
		totalUsage = report.Usage
	}

	if needsModelBudget {
		_ = a.cfg.Budget.Reconcile(ctx, budgetRes, wscheduler.ActualUsage{
			Tokens:    int64(totalUsage.Tokens),
			ModelCall: totalUsage.ModelCalls,
		})
	}

	// Never upgrade an interrupted/canceled evaluation to accepted.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return workflow.StageValidationResult{
			Status:       workflow.ValidationStatusFailed,
			Accepted:     false,
			Report:       &report,
			ErrorCode:    workflow.ErrCodeCanceled,
			ErrorMessage: "validation interrupted by cancellation",
		}, "", ctxErr
	}

	// Build explicit warnings (staleness, denied evidence, disclaimer).
	warnings := []string{ValidationDisclaimer}
	if staleCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d evidence source(s) exceeded freshness window", staleCount))
	}
	if deniedCount > 0 {
		warnings = append(warnings, fmt.Sprintf("%d evidence source(s) omitted due to grant/privacy denial", deniedCount))
	}
	for _, u := range report.UncheckedScope {
		warnings = append(warnings, "unchecked:"+u)
	}

	if evalErr != nil {
		code := mapReliabilityErrorCode(evalErr)
		return workflow.StageValidationResult{
			Status:         workflow.ValidationStatusFailed,
			SourceCoverage: deriveSourceCoverage(ledger, staleCount, deniedCount),
			Accepted:       false,
			Report:         &report,
			Warnings:       warnings,
			ErrorCode:      code,
			ErrorMessage:   evalErr.Error(),
		}, finalText, nil
	}

	// Map reliability.Report.Outcome and ResolutionAction explicitly to workflow gating.
	out := mapOutcomeToStageResult(report, resAction, req.Task.Validation.AllowWarnings, warnings, deriveSourceCoverage(ledger, staleCount, deniedCount))
	return out, finalText, nil
}

func mapOutcomeToStageResult(
	report reliability.Report,
	action reliability.ResolutionAction,
	allowWarnings bool,
	warnings []string,
	coverage workflow.SourceCoverageStatus,
) workflow.StageValidationResult {
	rCopy := report
	switch report.Outcome {
	case reliability.OutcomeBypassed:
		// Bypassed means no reliability inference ran, NOT verified.
		return workflow.StageValidationResult{
			Status:         workflow.ValidationStatusBypassed,
			SourceCoverage: coverage,
			Accepted:       true,
			Report:         &rCopy,
			Warnings:       warnings,
		}
	case reliability.OutcomeAccepted:
		return workflow.StageValidationResult{
			Status:         workflow.ValidationStatusPassed,
			SourceCoverage: coverage,
			Accepted:       true,
			Report:         &rCopy,
			Warnings:       warnings,
		}
	case reliability.OutcomeAcceptedWithWarnings:
		// Mandatory deterministic failures (schema/citation/manifest) or disallowed
		// warnings must block acceptance even if Fast preset defaults to ActionWarn.
		hasRequiredFailure := false
		for _, chk := range report.Checks {
			if chk.Required && chk.Status == reliability.StatusFailed {
				hasRequiredFailure = true
				break
			}
		}
		if hasRequiredFailure || (!allowWarnings && action == reliability.ResolutionRejected) {
			return workflow.StageValidationResult{
				Status:         workflow.ValidationStatusFailed,
				SourceCoverage: coverage,
				Accepted:       false,
				Report:         &rCopy,
				Warnings:       warnings,
				ErrorCode:      workflow.ErrCodeValidationFailed,
				ErrorMessage:   "required validation check failed",
			}
		}
		return workflow.StageValidationResult{
			Status:         workflow.ValidationStatusPassedWithWarning,
			SourceCoverage: coverage,
			Accepted:       true,
			Report:         &rCopy,
			Warnings:       warnings,
		}
	case reliability.OutcomeNeedsRepair:
		return workflow.StageValidationResult{
			Status:         workflow.ValidationStatusFailed,
			SourceCoverage: coverage,
			Accepted:       false,
			Report:         &rCopy,
			Warnings:       warnings,
			ErrorCode:      workflow.ErrCodeValidationFailed,
			ErrorMessage:   "candidate requires repair and remains provisional",
		}
	case reliability.OutcomeAbstained, reliability.OutcomeRejected, reliability.OutcomeError:
		return workflow.StageValidationResult{
			Status:         workflow.ValidationStatusFailed,
			SourceCoverage: coverage,
			Accepted:       false,
			Report:         &rCopy,
			Warnings:       warnings,
			ErrorCode:      workflow.ErrCodeValidationFailed,
			ErrorMessage:   fmt.Sprintf("reliability outcome %q blocked acceptance", report.Outcome),
		}
	default:
		return workflow.StageValidationResult{
			Status:         workflow.ValidationStatusFailed,
			SourceCoverage: coverage,
			Accepted:       false,
			Report:         &rCopy,
			Warnings:       warnings,
			ErrorCode:      workflow.ErrCodeValidationFailed,
			ErrorMessage:   fmt.Sprintf("unrecognized reliability outcome %q", report.Outcome),
		}
	}
}

func deriveSourceCoverage(ledger *reliability.EvidenceLedger, staleCount, deniedCount int) workflow.SourceCoverageStatus {
	if ledger == nil || len(ledger.Items()) == 0 {
		return workflow.SourceCoverageUnknown
	}
	if deniedCount > 0 || staleCount > 0 {
		return workflow.SourceCoveragePartial
	}
	return workflow.SourceCoverageComplete
}

func mapReliabilityErrorCode(err error) workflow.ErrorCode {
	switch reliability.CodeOf(err) {
	case reliability.ErrCodeAuthDenied, reliability.ErrCodePrivacyDenied:
		return workflow.ErrCodeForbidden
	case reliability.ErrCodeBudgetExhausted:
		return workflow.ErrCodeBudgetExhausted
	case reliability.ErrCodeCanceled:
		return workflow.ErrCodeCanceled
	case reliability.ErrCodeModelUnavailable:
		return workflow.ErrCodeCapabilityNotFound
	default:
		return workflow.ErrCodeValidationFailed
	}
}

// FinalValidationReport summarizes final run-level deliverable byte/hash
// verification without leaking raw evidence bodies by default.
type FinalValidationReport struct {
	RunID             string               `json:"run_id"`
	Passed            bool                 `json:"passed"`
	Disclaimer        string               `json:"disclaimer"`
	DeliverableCount  int                  `json:"deliverable_count"`
	MissingRequired   []string             `json:"missing_required,omitempty"`
	MismatchedHashes  []string             `json:"mismatched_hashes,omitempty"`
	CheckResult       reliability.CheckResult `json:"check_result"`
	EvaluatedAt       time.Time            `json:"evaluated_at"`
}

// ValidateFinalDeliverables loads actual persisted deliverable bytes from
// RunStore, recomputes their SHA-256 hashes, verifies every required deliverable
// in plan.Deliverables is published and byte-exact, and runs DeliverableManifestValidator.
func ValidateFinalDeliverables(
	ctx context.Context,
	store workflow.RunStore,
	run workflow.Run,
	plan workflow.PlanRevision,
	now time.Time,
) (FinalValidationReport, error) {
	rep := FinalValidationReport{
		RunID:       run.ID,
		Disclaimer:  ValidationDisclaimer,
		EvaluatedAt: now.UTC(),
	}

	var required []string
	for _, d := range plan.Deliverables {
		if d.Required {
			required = append(required, d.Name)
		}
	}

	var entries []DeliverableManifestEntry
	for _, d := range plan.Deliverables {
		outRef, ok := run.DeliverableOutputs[d.Name]
		if !ok {
			if d.Required {
				rep.MissingRequired = append(rep.MissingRequired, d.Name)
			}
			continue
		}
		_, data, err := store.ReadPayload(ctx, run.Scope.ProjectID, outRef.PayloadID, false)
		if err != nil {
			rep.MismatchedHashes = append(rep.MismatchedHashes, d.Name)
			entries = append(entries, DeliverableManifestEntry{
				Name:        d.Name,
				Required:    d.Required,
				MediaType:   d.MediaType,
				PayloadID:   outRef.PayloadID,
				ContentHash: outRef.ContentHash,
				Published:   false,
			})
			continue
		}
		actualHash := ComputeSHA256Hex(data)
		if actualHash != outRef.ContentHash {
			rep.MismatchedHashes = append(rep.MismatchedHashes, d.Name)
		}
		entries = append(entries, DeliverableManifestEntry{
			Name:        d.Name,
			Required:    d.Required,
			MediaType:   outRef.MediaType,
			PayloadID:   outRef.PayloadID,
			ContentHash: outRef.ContentHash,
			ActualHash:  actualHash,
			ByteSize:    int64(len(data)),
			Published:   outRef.Published,
		})
	}

	manifestBytes, _ := json.Marshal(DeliverableManifestPayload{
		RunID:        run.ID,
		Required:     required,
		Deliverables: entries,
	})
	v := &DeliverableManifestValidator{}
	checkRes, err := v.Validate(ctx, reliability.ValidatorContext{}, reliability.Input{
		TurnID:   run.ID + ":final",
		Response: string(manifestBytes),
	})
	if err != nil {
		return rep, err
	}
	rep.DeliverableCount = len(entries)
	rep.CheckResult = checkRes
	rep.Passed = checkRes.Status == reliability.StatusPassed && len(rep.MissingRequired) == 0 && len(rep.MismatchedHashes) == 0
	return rep, nil
}
