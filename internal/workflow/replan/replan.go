package replan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/engine"
	"github.com/google/uuid"
)

// ReplanTrigger classifies why an adaptive plan revision is being requested.
type ReplanTrigger string

const (
	TriggerMissingSource         ReplanTrigger = "missing_source"
	TriggerUnavailableCapability ReplanTrigger = "unavailable_capability"
	TriggerFailedValidation      ReplanTrigger = "failed_validation"
	TriggerDiscoveredDependency  ReplanTrigger = "discovered_dependency"
)

func (t ReplanTrigger) Valid() bool {
	switch t {
	case TriggerMissingSource, TriggerUnavailableCapability, TriggerFailedValidation, TriggerDiscoveredDependency:
		return true
	default:
		return false
	}
}

// RecoveryAction distinguishes local targeted repair from structural replanning
// and fail-closed blocks.
type RecoveryAction string

const (
	ActionTargetedRepair     RecoveryAction = "targeted_repair"
	ActionReplan             RecoveryAction = "replan"
	ActionBlockUnknownEffect RecoveryAction = "block_unknown_effect"
	ActionStopAuthDenied     RecoveryAction = "stop_auth_denied"
)

// DecideRecoveryAction selects whether a task failure/finding should trigger
// local targeted repair, structural replanning, or an immediate fail-closed stop.
func DecideRecoveryAction(task workflow.TaskSpec, state workflow.TaskState, errCode workflow.ErrorCode, relReport *reliability.Report) RecoveryAction {
	// Unknown external effects MUST block dependent work pending reconciliation;
	// never rerun side effects because a reviewer wants a cleaner result.
	if state.Status == workflow.TaskStatusUnknownEffect || errCode == workflow.ErrCodeUnknownEffect {
		return ActionBlockUnknownEffect
	}
	// Permanent authorization denials must NOT trigger repeated replanning.
	if errCode == workflow.ErrCodeUnauthorized || errCode == workflow.ErrCodeForbidden || errCode == workflow.ErrCodeCapabilityDenied {
		return ActionStopAuthDenied
	}
	// Missing prerequisites or unavailable capabilities require structural replanning.
	if errCode == workflow.ErrCodeCapabilityNotFound || errCode == workflow.ErrCodeNotFound || errCode == workflow.ErrCodeMalformedRef {
		return ActionReplan
	}
	// Local output validation failure on a non-external-mutation task -> targeted repair.
	isExternalMut := task.Capability != nil && task.Capability.EffectClass == workflow.EffectExternalMutation
	if !isExternalMut && (errCode == workflow.ErrCodeValidationFailed || (relReport != nil && (relReport.Outcome == reliability.OutcomeNeedsRepair || relReport.Outcome == reliability.OutcomeRejected))) {
		return ActionTargetedRepair
	}
	if isExternalMut {
		return ActionBlockUnknownEffect
	}
	return ActionReplan
}

// RevisionProposal describes a bounded patch against BaseRevision.
type RevisionProposal struct {
	BaseRevision         int                        `json:"base_revision"`
	Trigger              ReplanTrigger              `json:"trigger"`
	TriggerErrorCode     workflow.ErrorCode         `json:"trigger_error_code,omitempty"`
	Reason               string                     `json:"reason"`
	EvidenceRefs         []string                   `json:"evidence_refs,omitempty"`
	AddTasks             []workflow.TaskSpec        `json:"add_tasks,omitempty"`
	ReplacePendingTasks  []workflow.TaskSpec        `json:"replace_pending_tasks,omitempty"`
	SkipOptionalTasks    []string                   `json:"skip_optional_tasks,omitempty"`
	Deliverables         []workflow.DeliverableSpec `json:"deliverables,omitempty"`
	BudgetDeltaTokens    int64                      `json:"budget_delta_tokens,omitempty"`
	RequiresNewAuthority bool                       `json:"requires_new_authority,omitempty"`
	ObjectiveChanged     bool                       `json:"objective_changed,omitempty"`
}

// Fingerprint computes a canonical hash of the structural proposal so repeated
// identical proposals are detected as no-progress.
func (p RevisionProposal) Fingerprint() string {
	canon := struct {
		Trigger             ReplanTrigger       `json:"trigger"`
		AddTasks            []workflow.TaskSpec `json:"add_tasks"`
		ReplacePendingTasks []workflow.TaskSpec `json:"replace_pending_tasks"`
		SkipOptionalTasks   []string            `json:"skip_optional_tasks"`
	}{
		Trigger:             p.Trigger,
		AddTasks:            p.AddTasks,
		ReplacePendingTasks: p.ReplacePendingTasks,
		SkipOptionalTasks:   p.SkipOptionalTasks,
	}
	b, _ := json.Marshal(canon)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ReplanPolicy bounds adaptive replanning so runs cannot loop or widen authority.
type ReplanPolicy struct {
	MaxRevisions      int
	MaxLoopIterations int
	MaxElapsed        time.Duration
	DAGLimits         engine.DAGLimits
}

// DefaultReplanPolicy returns conservative replanning bounds.
func DefaultReplanPolicy() ReplanPolicy {
	return ReplanPolicy{
		MaxRevisions:      3,
		MaxLoopIterations: 3,
		MaxElapsed:        15 * time.Minute,
		DAGLimits:         engine.DefaultDAGLimits(),
	}
}

// RevisionAuditEntry preserves full history of why a revision was applied or rejected.
type RevisionAuditEntry struct {
	Revision             int           `json:"revision"`
	BaseRevision         int           `json:"base_revision"`
	Trigger              ReplanTrigger `json:"trigger"`
	Reason               string        `json:"reason"`
	EvidenceRefs         []string      `json:"evidence_refs,omitempty"`
	SupersededAttemptIDs []string      `json:"superseded_attempt_ids,omitempty"`
	ProposalFingerprint  string        `json:"proposal_fingerprint"`
	AppliedAt            time.Time     `json:"applied_at"`
}

// History tracks applied revisions and proposal fingerprints for no-progress detection.
type History struct {
	Entries      []RevisionAuditEntry
	Fingerprints map[string]bool
}

// NewHistory initializes an empty replan History.
func NewHistory() *History {
	return &History{
		Fingerprints: make(map[string]bool),
	}
}

// ApplyRevision validates proposal against immutable accepted history, original
// objective/deliverables, current permissions, remaining budget, and DAG limits,
// then commits the new PlanRevision via optimistic CAS on RunStore.
func ApplyRevision(
	ctx context.Context,
	auth reliability.AuthContext,
	store workflow.RunStore,
	catalog workflow.CapabilityCatalog,
	run workflow.Run,
	currentPlan workflow.PlanRevision,
	states map[string]workflow.TaskState,
	proposal RevisionProposal,
	policy ReplanPolicy,
	history *History,
	now time.Time,
) (workflow.Run, workflow.PlanRevision, RevisionAuditEntry, error) {
	if !proposal.Trigger.Valid() {
		return run, currentPlan, RevisionAuditEntry{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "proposal.trigger", fmt.Sprintf("unknown replan trigger %q", proposal.Trigger))
	}
	if strings.TrimSpace(proposal.Reason) == "" {
		return run, currentPlan, RevisionAuditEntry{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "proposal.reason", "replan reason is required")
	}

	// 1. Never repeatedly replan a permanent authorization denial.
	if proposal.TriggerErrorCode == workflow.ErrCodeUnauthorized ||
		proposal.TriggerErrorCode == workflow.ErrCodeForbidden ||
		proposal.TriggerErrorCode == workflow.ErrCodeCapabilityDenied {
		return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeForbidden, "cannot replan around permanent authorization denial")
	}

	// 2. Changes requiring new user authority or changed objective require explicit confirmation.
	if proposal.RequiresNewAuthority || proposal.ObjectiveChanged {
		return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeApprovalRequired, "replan changes objective or requires new user authority")
	}

	// 3. Reject stale base revision (CAS guard).
	if proposal.BaseRevision != currentPlan.Revision {
		return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("stale base revision %d (active is %d)", proposal.BaseRevision, currentPlan.Revision))
	}

	// 4. Enforce revision count and elapsed time bounds.
	maxRev := policy.MaxRevisions
	if maxRev <= 0 {
		maxRev = DefaultReplanPolicy().MaxRevisions
	}
	if run.Snapshot.Budget.MaxRevisions > 0 && run.Snapshot.Budget.MaxRevisions < maxRev {
		maxRev = run.Snapshot.Budget.MaxRevisions
	}
	// Revision 1 is the initial plan; revisions 2..(1+maxRev) are replans.
	revisionsUsed := currentPlan.Revision - 1
	if revisionsUsed >= maxRev {
		return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("revision budget exhausted (%d/%d)", revisionsUsed, maxRev))
	}
	if policy.MaxElapsed > 0 && !run.CreatedAt.IsZero() && now.Sub(run.CreatedAt) > policy.MaxElapsed {
		return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeDeadlineExceeded, "run elapsed time limit exceeded for replanning")
	}

	// 5. No-progress detection: reject repeated identical proposals.
	fp := proposal.Fingerprint()
	if history != nil && history.Fingerprints[fp] {
		return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeConflict, "no_progress: identical revision proposal was already applied")
	}

	// 6. Check budget delta against remaining run budget.
	if proposal.BudgetDeltaTokens > 0 && run.Snapshot.Budget.MaxTokens > 0 {
		if run.BudgetUsage.Tokens+proposal.BudgetDeltaTokens > run.Snapshot.Budget.MaxTokens {
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, "replan budget delta exceeds remaining token budget")
		}
	}

	// 7. Build merged task map while strictly protecting immutable history.
	mergedByID := make(map[string]workflow.TaskSpec, len(currentPlan.Tasks)+len(proposal.AddTasks))
	taskOrder := make([]string, 0, len(currentPlan.Tasks)+len(proposal.AddTasks))
	for _, t := range currentPlan.Tasks {
		mergedByID[t.ID] = t
		taskOrder = append(taskOrder, t.ID)
	}

	var superseded []string

	// Process replacements: ONLY pending/ready/failed/waiting tasks may be replaced.
	// Accepted, running, leased, validating, and unknown_effect tasks are IMMUTABLE.
	for _, repl := range proposal.ReplacePendingTasks {
		if _, exists := mergedByID[repl.ID]; !exists {
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("cannot replace unknown task %q", repl.ID))
		}
		st := states[repl.ID]
		switch st.Status {
		case workflow.TaskStatusAccepted:
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("cannot modify already accepted task %q", repl.ID))
		case workflow.TaskStatusUnknownEffect:
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeUnknownEffect, fmt.Sprintf("cannot replace or rerun task %q with unknown external effect", repl.ID))
		case workflow.TaskStatusLeased, workflow.TaskStatusRunning, workflow.TaskStatusValidating:
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("cannot replace active in-flight task %q without canceling first", repl.ID))
		}
		if st.LatestAttemptID != "" {
			superseded = append(superseded, st.LatestAttemptID)
		}
		mergedByID[repl.ID] = repl
	}

	// Process additions: must have fresh IDs and cannot cross project scope.
	for _, add := range proposal.AddTasks {
		if _, exists := mergedByID[add.ID]; exists {
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("added task %q already exists in plan", add.ID))
		}
		if add.Capability != nil && add.Capability.EffectClass == workflow.EffectExternalMutation {
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeApprovalRequired, fmt.Sprintf("replan cannot add external mutation task %q without explicit approval", add.ID))
		}
		mergedByID[add.ID] = add
		taskOrder = append(taskOrder, add.ID)
	}

	// Process optional branch skips.
	for _, skipID := range proposal.SkipOptionalTasks {
		spec, exists := mergedByID[skipID]
		if !exists {
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("cannot skip unknown task %q", skipID))
		}
		if !spec.Optional {
			return run, currentPlan, RevisionAuditEntry{}, workflow.NewError(workflow.ErrCodeInvalidTransition, fmt.Sprintf("cannot skip required task %q", skipID))
		}
	}

	// 8. Protect required deliverables: replanning MUST NEVER remove or downgrade
	// required deliverables declared in RunSnapshot (don't redefine success!).
	deliverables := currentPlan.Deliverables
	if len(proposal.Deliverables) > 0 {
		deliverables = proposal.Deliverables
	}
	if err := verifyRequiredDeliverablesPreserved(run.Snapshot.Deliverables, deliverables); err != nil {
		return run, currentPlan, RevisionAuditEntry{}, err
	}

	sort.Strings(taskOrder)
	mergedTasks := make([]workflow.TaskSpec, 0, len(taskOrder))
	for _, id := range taskOrder {
		mergedTasks = append(mergedTasks, mergedByID[id])
	}

	nextPlan := workflow.PlanRevision{
		SchemaVersion:  workflow.SchemaVersion,
		ID:             "plan-" + uuid.NewString(),
		RunID:          run.ID,
		Revision:       currentPlan.Revision + 1,
		ParentRevision: currentPlan.Revision,
		Reason:         proposal.Reason,
		Tasks:          mergedTasks,
		Deliverables:   deliverables,
		CreatedAt:      now.UTC(),
	}

	// 9. Fail-closed DAG, scope, cycle, capability, and deliverable reachability validation.
	if _, err := engine.ValidatePlan(ctx, auth, run.Scope, nextPlan, catalog, policy.DAGLimits); err != nil {
		return run, currentPlan, RevisionAuditEntry{}, err
	}

	// 10. Persist via CAS on RunStore.
	updatedRun := run
	if store != nil {
		var err error
		updatedRun, err = store.SavePlanRevision(ctx, run.Scope.ProjectID, nextPlan, run.Version)
		if err != nil {
			return run, currentPlan, RevisionAuditEntry{}, err
		}
	}

	entry := RevisionAuditEntry{
		Revision:             nextPlan.Revision,
		BaseRevision:         proposal.BaseRevision,
		Trigger:              proposal.Trigger,
		Reason:               proposal.Reason,
		EvidenceRefs:         proposal.EvidenceRefs,
		SupersededAttemptIDs: superseded,
		ProposalFingerprint:  fp,
		AppliedAt:            now.UTC(),
	}
	if history != nil {
		history.Entries = append(history.Entries, entry)
		history.Fingerprints[fp] = true
	}
	return updatedRun, nextPlan, entry, nil
}

// ExpandBoundedLoop materializes a bounded iteration step as a brand-new acyclic
// DAG node depending on previousTaskID, never introducing graph cycles.
func ExpandBoundedLoop(template workflow.TaskSpec, iteration, maxIterations int, previousTaskID string) (workflow.TaskSpec, error) {
	if maxIterations <= 0 {
		maxIterations = DefaultReplanPolicy().MaxLoopIterations
	}
	if iteration < 1 || iteration > maxIterations {
		return workflow.TaskSpec{}, workflow.NewError(workflow.ErrCodeBudgetExhausted, fmt.Sprintf("loop iteration %d exceeds max_iterations %d", iteration, maxIterations))
	}
	expanded := template
	expanded.ID = fmt.Sprintf("%s_iter_%d", template.ID, iteration)
	expanded.Name = fmt.Sprintf("%s (iteration %d)", template.Name, iteration)
	if previousTaskID != "" {
		expanded.Dependencies = append([]string(nil), template.Dependencies...)
		expanded.Dependencies = append(expanded.Dependencies, previousTaskID)
	}
	return expanded, nil
}

func verifyRequiredDeliverablesPreserved(snapshotReq, proposed []workflow.DeliverableSpec) error {
	byName := make(map[string]workflow.DeliverableSpec, len(proposed))
	for _, d := range proposed {
		byName[d.Name] = d
	}
	for _, req := range snapshotReq {
		if !req.Required {
			continue
		}
		got, ok := byName[req.Name]
		if !ok {
			return workflow.NewError(workflow.ErrCodeDeliverableMissing, fmt.Sprintf("replan cannot drop required deliverable %q", req.Name))
		}
		if !got.Required {
			return workflow.NewError(workflow.ErrCodePlanInvalid, fmt.Sprintf("replan cannot downgrade required deliverable %q to optional", req.Name))
		}
		if req.MediaType != "" && got.MediaType != req.MediaType {
			return workflow.NewError(workflow.ErrCodePlanInvalid, fmt.Sprintf("replan cannot alter required deliverable %q media_type", req.Name))
		}
	}
	return nil
}
