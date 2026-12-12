package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/google/uuid"
)

// PlanOutcomeKind classifies the result of dynamic planning.
type PlanOutcomeKind string

const (
	PlanOutcomeReady              PlanOutcomeKind = "ready"
	PlanOutcomeNeedsClarification PlanOutcomeKind = "needs_clarification"
	PlanOutcomeBlocked            PlanOutcomeKind = "blocked"
	PlanOutcomeFailed             PlanOutcomeKind = "failed"
)

// PlanLimits caps dynamic planning rounds, repair retries, discovery calls,
// and token budget globally so small models cannot loop unboundedly.
type PlanLimits struct {
	MaxRounds         int
	MaxRepairRetries  int
	MaxDiscoveryCalls int
	MaxTokens         int
	DAGLimits         engine.DAGLimits
}

// DefaultPlanLimits returns conservative planning caps suitable for small local models.
func DefaultPlanLimits() PlanLimits {
	return PlanLimits{
		MaxRounds:         6,
		MaxRepairRetries:  2,
		MaxDiscoveryCalls: 4,
		MaxTokens:         32768,
		DAGLimits:         engine.DefaultDAGLimits(),
	}
}

func (l PlanLimits) withDefaults() PlanLimits {
	def := DefaultPlanLimits()
	if l.MaxRounds <= 0 {
		l.MaxRounds = def.MaxRounds
	}
	if l.MaxRepairRetries < 0 {
		l.MaxRepairRetries = 0
	}
	if l.MaxDiscoveryCalls <= 0 {
		l.MaxDiscoveryCalls = def.MaxDiscoveryCalls
	}
	if l.MaxTokens <= 0 {
		l.MaxTokens = def.MaxTokens
	}
	return l
}

// PlanValidationReport captures deterministic and optional semantic checks run on a plan.
type PlanValidationReport struct {
	DeterministicPassed bool                `json:"deterministic_passed"`
	SemanticStatus      string              `json:"semantic_status"` // skipped | passed | warnings | failed
	SemanticReport      *reliability.Report `json:"semantic_report,omitempty"`
	Warnings            []string            `json:"warnings,omitempty"`
	Errors              []string            `json:"errors,omitempty"`
}

// PlanSemanticValidator is an optional hook (wired to reliability in AGT-10)
// that checks goal coverage, duplicate work, and unnecessary permission requests.
type PlanSemanticValidator interface {
	ValidatePlanSemantics(ctx context.Context, auth reliability.AuthContext, run workflow.Run, plan workflow.PlanRevision, draft PlanDraft) (PlanValidationReport, error)
}

// PlanPreviewResult is returned by PreviewPlan without persisting or executing.
type PlanPreviewResult struct {
	Outcome                PlanOutcomeKind             `json:"outcome"`
	Plan                   *workflow.PlanRevision      `json:"plan,omitempty"`
	DAG                    *engine.ValidatedDAG        `json:"-"`
	ValidationReport       PlanValidationReport        `json:"validation_report"`
	ObservedFacts          []string                    `json:"observed_facts,omitempty"`
	UserRequirements       []string                    `json:"user_requirements,omitempty"`
	Assumptions            []string                    `json:"assumptions,omitempty"`
	ProposedChanges        []string                    `json:"proposed_changes,omitempty"`
	ClarificationQuestions []string                    `json:"clarification_questions,omitempty"`
	BlockedReason          string                      `json:"blocked_reason,omitempty"`
	MissingCapabilities    []string                    `json:"missing_capabilities,omitempty"`
	DiscoveryReceipts      []workflow.ExecutionReceipt `json:"discovery_receipts,omitempty"`
	RoundsUsed             int                         `json:"rounds_used"`
	RepairRetriesUsed      int                         `json:"repair_retries_used"`
	TokensUsed             int                         `json:"tokens_used"`
	LastAudit              *workflow.RouteAudit        `json:"last_audit,omitempty"`
	ElapsedMS              int64                       `json:"elapsed_ms"`
}

// Config configures DynamicPlanner.
type Config struct {
	Models            workflow.ModelRunner
	Catalog           workflow.CapabilityCatalog
	Capabilities      workflow.CapabilityExecutor
	Store             workflow.RunStore
	SemanticValidator PlanSemanticValidator
	Clock             workflow.Clock
	Limits            PlanLimits
}

// DynamicPlanner generates bounded, validated PlanRevisions from arbitrary
// objectives using a single permitted model (or multiple if routed), with
// read-only progressive discovery and targeted corrective repair.
type DynamicPlanner struct {
	cfg Config
}

// New creates a DynamicPlanner.
func New(cfg Config) (*DynamicPlanner, error) {
	if cfg.Models == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "planner requires a ModelRunner")
	}
	if cfg.Clock == nil {
		cfg.Clock = workflow.RealClock{}
	}
	cfg.Limits = cfg.Limits.withDefaults()
	return &DynamicPlanner{cfg: cfg}, nil
}

// Plan implements workflow.Planner.
func (p *DynamicPlanner) Plan(ctx context.Context, auth reliability.AuthContext, req workflow.PlannerRequest) (workflow.PlannerResult, error) {
	preview, err := p.PreviewPlan(ctx, auth, req, "")
	if err != nil {
		return workflow.PlannerResult{}, err
	}
	switch preview.Outcome {
	case PlanOutcomeReady:
		if preview.Plan == nil {
			return workflow.PlannerResult{}, workflow.NewError(workflow.ErrCodePlanInvalid, "ready outcome missing compiled plan")
		}
		return workflow.PlannerResult{
			Plan:  *preview.Plan,
			Audit: preview.LastAudit,
		}, nil
	case PlanOutcomeNeedsClarification:
		return workflow.PlannerResult{}, workflow.NewError(workflow.ErrCodeApprovalRequired, "clarification required: "+strings.Join(preview.ClarificationQuestions, "; "))
	case PlanOutcomeBlocked:
		return workflow.PlannerResult{}, workflow.NewError(workflow.ErrCodeCapabilityNotFound, "plan blocked: "+preview.BlockedReason)
	default:
		return workflow.PlannerResult{}, workflow.NewError(workflow.ErrCodePlanInvalid, "planning failed")
	}
}

// PreviewPlan runs progressive planning, read-only discovery, deterministic
// validation, and bounded corrective repair without mutating RunStore.
func (p *DynamicPlanner) PreviewPlan(ctx context.Context, auth reliability.AuthContext, req workflow.PlannerRequest, projectContextSummary string) (PlanPreviewResult, error) {
	started := p.cfg.Clock.Now()
	limits := p.cfg.Limits
	result := PlanPreviewResult{
		Outcome: PlanOutcomeFailed,
		ValidationReport: PlanValidationReport{
			SemanticStatus: "skipped",
		},
	}

	nextRevision := 1
	if req.BaseRevision != nil {
		nextRevision = req.BaseRevision.Revision + 1
	}

	var (
		repairFeedback string
		discoveryNotes []map[string]any
		discoveryCount int
		repairRetries  int
		tokensUsed     int
		lastErr        error
	)

	for round := 1; round <= limits.MaxRounds; round++ {
		if err := ctx.Err(); err != nil {
			result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
			return result, err
		}
		if tokensUsed >= limits.MaxTokens {
			result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
			return result, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("planning token budget %d exhausted", limits.MaxTokens))
		}
		result.RoundsUsed = round

		promptPayload, err := buildPlannerInputPayload(req, projectContextSummary, limits, discoveryNotes, repairFeedback)
		if err != nil {
			return result, err
		}

		planTask := workflow.TaskSpec{
			ID:          fmt.Sprintf("plan-round-%d", round),
			Name:        "Dynamic plan generation",
			Description: "Return one JSON object matching the supplied PlanDraft schema. For status ready, include at least one executable task with id, name, kind, and expected_output (output_name and media_type). Include deliverables for requested outputs. Use only listed capabilities; if the work cannot be done with them, return status blocked and explain why. If essential user information is missing, return status needs_clarification with questions. Never wrap the object in a value field or markdown fence. Apply repair_feedback from planner_context when present.",
			Kind:        workflow.TaskKindReason,
			RetryClass:  workflow.RetryNone,
			Model:       &workflow.ModelRequirement{Role: workflow.ModelRolePlanner, RequireStructuredOutput: true},
			ExpectedOutput: workflow.OutputBounds{
				OutputName: "plan_draft",
				MediaType:  "application/json",
				Schema:     PlanDraftSchema,
				MaxBytes:   MaxDraftJSONBytes,
			},
		}

		callRes, err := p.cfg.Models.RunModel(ctx, auth, workflow.ModelCallRequest{
			RunID:       req.Run.ID,
			TaskID:      planTask.ID,
			AttemptID:   "plan-att-" + uuid.NewString(),
			Scope:       req.Run.Scope,
			Task:        planTask,
			Objective:   req.Run.Snapshot.Objective,
			Constraints: req.Run.Snapshot.Constraints,
			ResolvedInputs: map[string][]byte{
				"planner_context": promptPayload,
			},
		})
		if err != nil {
			lastErr = err
			if !workflow.IsRetryable(err) {
				result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
				return result, err
			}
			repairRetries++
			result.RepairRetriesUsed = repairRetries
			if repairRetries > limits.MaxRepairRetries {
				result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
				return result, workflow.WrapError(workflow.ErrCodePlanInvalid, "planner model failed after max retries", err)
			}
			repairFeedback = fmt.Sprintf("Previous planning call failed transiently: %v. Return strict valid JSON PlanDraft.", err)
			continue
		}

		auditCopy := callRes.Audit
		result.LastAudit = &auditCopy
		callTokens := int(callRes.Audit.InputTokens + callRes.Audit.OutputTokens)
		if callTokens <= 0 {
			// Conservative token estimate if runner did not report usage.
			callTokens = (len(promptPayload) + len(callRes.Payload)) / 4
			if callTokens < 1 {
				callTokens = 1
			}
		}
		tokensUsed += callTokens
		result.TokensUsed = tokensUsed
		if tokensUsed > limits.MaxTokens {
			result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
			return result, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("planning token budget %d exceeded (%d used)", limits.MaxTokens, tokensUsed))
		}

		// Parse and validate draft JSON strictly.
		draft, parseErr := ParseDraft(callRes.Payload)
		if parseErr != nil {
			lastErr = parseErr
			repairRetries++
			result.RepairRetriesUsed = repairRetries
			if repairRetries > limits.MaxRepairRetries {
				result.ValidationReport.Errors = append(result.ValidationReport.Errors, parseErr.Error())
				result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
				return result, parseErr
			}
			repairFeedback = fmt.Sprintf("Previous PlanDraft was invalid (%s): %v. Fix the JSON to conform strictly to PlanDraftSchema.", workflow.CodeOf(parseErr), parseErr)
			continue
		}

		result.ObservedFacts = draft.ObservedFacts
		result.UserRequirements = draft.UserRequirements
		result.Assumptions = draft.Assumptions
		result.ProposedChanges = draft.ProposedChanges

		switch draft.Status {
		case DraftStatusNeedsClarification:
			if len(draft.ClarificationQuestions) == 0 {
				draft.ClarificationQuestions = []string{"Clarification required to proceed safely."}
			}
			result.Outcome = PlanOutcomeNeedsClarification
			result.ClarificationQuestions = draft.ClarificationQuestions
			result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
			return result, nil

		case DraftStatusBlocked:
			reason := strings.TrimSpace(draft.BlockedReason)
			if reason == "" {
				reason = "required capability or authority is unavailable"
			}
			result.Outcome = PlanOutcomeBlocked
			result.BlockedReason = reason
			result.MissingCapabilities = draft.MissingCapabilities
			result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
			return result, nil

		case DraftStatusNeedsDiscovery:
			if len(draft.DiscoveryRequests) == 0 {
				repairFeedback = "status was needs_discovery but discovery_requests was empty; either provide read-only discovery_requests or emit a ready/blocked plan."
				repairRetries++
				result.RepairRetriesUsed = repairRetries
				if repairRetries > limits.MaxRepairRetries {
					result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
					return result, workflow.NewError(workflow.ErrCodePlanInvalid, repairFeedback)
				}
				continue
			}
			if p.cfg.Capabilities == nil {
				result.Outcome = PlanOutcomeBlocked
				result.BlockedReason = "read-only discovery requested but no capability executor is configured"
				result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
				return result, nil
			}
			for _, dr := range draft.DiscoveryRequests {
				if discoveryCount >= limits.MaxDiscoveryCalls {
					result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
					return result, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("max discovery calls (%d) exhausted", limits.MaxDiscoveryCalls))
				}
				// Verify capability is strictly read-only or pure before executing.
				if p.cfg.Catalog != nil {
					sum, found, cerr := p.cfg.Catalog.Resolve(ctx, auth, req.Run.Scope, dr.CapabilityID)
					if cerr != nil {
						return result, cerr
					}
					if !found {
						result.Outcome = PlanOutcomeBlocked
						result.BlockedReason = fmt.Sprintf("discovery capability %q is unavailable or unauthorized", dr.CapabilityID)
						result.MissingCapabilities = append(result.MissingCapabilities, dr.CapabilityID)
						result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
						return result, nil
					}
					if sum.EffectClass != workflow.EffectReadOnly && sum.EffectClass != workflow.EffectPure {
						return result, workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("discovery only permits read_only or pure capabilities; %q has effect_class %q", dr.CapabilityID, sum.EffectClass))
					}
				}
				discoveryCount++
				dRes, derr := p.cfg.Capabilities.Execute(ctx, auth, workflow.CapabilityCallRequest{
					RunID:        req.Run.ID,
					TaskID:       fmt.Sprintf("discover-%d", discoveryCount),
					AttemptID:    "disc-att-" + uuid.NewString(),
					Scope:        req.Run.Scope,
					CapabilityID: dr.CapabilityID,
					Version:      dr.Version,
					Arguments:    dr.Arguments,
				})
				if dRes.Receipt.CallID != "" {
					result.DiscoveryReceipts = append(result.DiscoveryReceipts, dRes.Receipt)
				}
				if derr != nil {
					discoveryNotes = append(discoveryNotes, map[string]any{
						"capability_id": dr.CapabilityID,
						"status":        "failed",
						"error":         derr.Error(),
					})
				} else {
					snippet := string(dRes.Payload)
					if len(snippet) > 4096 {
						snippet, _ = reliability.TruncateUTF8(snippet, 4096)
					}
					discoveryNotes = append(discoveryNotes, map[string]any{
						"capability_id": dr.CapabilityID,
						"status":        string(dRes.Receipt.Status),
						"output_hash":   dRes.Receipt.OutputHash,
						"content":       snippet,
					})
				}
			}
			repairFeedback = ""
			continue

		case DraftStatusReady:
			planID := "plan-" + uuid.NewString()
			plan, dag, compErr := CompileDraftToPlan(ctx, auth, req.Run, draft, planID, nextRevision, p.cfg.Catalog, limits.DAGLimits, p.cfg.Clock.Now())
			if compErr != nil {
				lastErr = compErr
				repairRetries++
				result.RepairRetriesUsed = repairRetries
				if repairRetries > limits.MaxRepairRetries {
					result.ValidationReport.Errors = append(result.ValidationReport.Errors, compErr.Error())
					result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
					return result, compErr
				}
				repairFeedback = fmt.Sprintf("Previous PlanDraft failed deterministic validation (%s): %v. Repair the plan without inventing unavailable tools or dropping required deliverables.", workflow.CodeOf(compErr), compErr)
				continue
			}

			valReport := PlanValidationReport{
				DeterministicPassed: true,
				SemanticStatus:      "skipped",
			}
			if p.cfg.SemanticValidator != nil {
				semRep, serr := p.cfg.SemanticValidator.ValidatePlanSemantics(ctx, auth, req.Run, plan, draft)
				if serr != nil {
					lastErr = serr
					repairRetries++
					result.RepairRetriesUsed = repairRetries
					if repairRetries > limits.MaxRepairRetries {
						result.ValidationReport = semRep
						result.ValidationReport.DeterministicPassed = true
						result.ValidationReport.Errors = append(result.ValidationReport.Errors, serr.Error())
						result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
						return result, serr
					}
					repairFeedback = fmt.Sprintf("Semantic plan validation rejected the plan: %v. Address the findings and regenerate.", serr)
					continue
				}
				semRep.DeterministicPassed = true
				valReport = semRep
			}

			result.Outcome = PlanOutcomeReady
			result.Plan = &plan
			result.DAG = dag
			result.ValidationReport = valReport
			result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
			return result, nil
		}
	}

	result.ElapsedMS = p.cfg.Clock.Now().Sub(started).Milliseconds()
	if lastErr != nil {
		return result, workflow.WrapError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("planning exhausted max rounds (%d)", limits.MaxRounds), lastErr)
	}
	return result, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("planning exhausted max rounds (%d)", limits.MaxRounds))
}

// PersistPlan stores a validated PlanPreviewResult's immutable PlanRevision
// in RunStore using optimistic CAS. No execution happens before persistence.
func (p *DynamicPlanner) PersistPlan(ctx context.Context, projectID string, expectedRunVersion int64, preview PlanPreviewResult) (workflow.Run, error) {
	if p.cfg.Store == nil {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeInvalidContract, "planner store is not configured")
	}
	if preview.Outcome != PlanOutcomeReady || preview.Plan == nil || !preview.ValidationReport.DeterministicPassed {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodePlanInvalid, "cannot persist an unvalidated or non-ready plan")
	}
	return p.cfg.Store.SavePlanRevision(ctx, projectID, *preview.Plan, expectedRunVersion)
}

func buildPlannerInputPayload(
	req workflow.PlannerRequest,
	projectContextSummary string,
	limits PlanLimits,
	discoveryNotes []map[string]any,
	repairFeedback string,
) ([]byte, error) {
	payload := map[string]any{
		"objective":               req.Run.Snapshot.Objective,
		"constraints":             req.Run.Snapshot.Constraints,
		"required_deliverables":   req.Run.Snapshot.Deliverables,
		"project_context_summary": projectContextSummary,
		"allowed_capabilities":    req.AllowedCapabilities,
		"limits": map[string]any{
			"max_tasks":   limits.DAGLimits.MaxTasks,
			"max_depth":   limits.DAGLimits.MaxDepth,
			"max_fan_out": limits.DAGLimits.MaxFanOut,
		},
		"reason": req.Reason,
	}
	if len(discoveryNotes) > 0 {
		payload["discovery_observations"] = discoveryNotes
	}
	if repairFeedback != "" {
		payload["repair_feedback"] = repairFeedback
	}
	return json.Marshal(payload)
}
