package verify

import (
	"context"
	"fmt"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
)

// RepairProposer proposes a bounded candidate file edit from observed failure diagnostics.
// It never directly mutates files or replays external actions.
type RepairProposer interface {
	ProposeRepair(ctx context.Context, attempt int, lastReceipt CheckReceipt) (coding.FileEditRequest, error)
}

// CorrectiveConfig configures a bounded diagnose -> edit -> check coding loop.
type CorrectiveConfig struct {
	MaxIterations             int
	ProfileID                 string
	Policy                    reliability.Policy
	IndependentVerifierAvail  bool // required when Policy.Mode == ModeStrict
	Budget                    wscheduler.BudgetAccountant
	ApprovalProvider          func(attempt int, rev int) string // optional single-use approval provider
}

// CorrectiveResult reports the truthful outcome, receipts, diffs, and any
// limitations or test-weakening warnings of the corrective loop.
type CorrectiveResult struct {
	Passed                 bool               `json:"passed"`
	Iterations             int                `json:"iterations"`
	FinalRevision          int                `json:"final_revision"`
	FinalTreeHash          string             `json:"final_tree_hash"`
	Receipts               []CheckReceipt     `json:"receipts"`
	DiffExport             coding.DiffExport  `json:"diff_export"`
	TestWeakeningWarnings  []string           `json:"test_weakening_warnings,omitempty"`
	Stagnated              bool               `json:"stagnated,omitempty"`
	BudgetExhausted        bool               `json:"budget_exhausted,omitempty"`
	VerifierCallsUsed      int                `json:"verifier_calls_used"`
	StopReason             string             `json:"stop_reason"`
}

// RunCorrectiveLoop executes a bounded diagnose -> edit -> check loop using
// AGT-21 isolated sessions, AGT-22 VerificationService, shared run budgets,
// and LMA reliability mode semantics:
//   - Mandatory checks (revision match, sandbox isolation, test-weakening) run even in Off.
//   - Fast adds 0 extra verifier model calls.
//   - Balanced performs bounded repair iterations within budget.
//   - Strict requires an independent permitted verifier (no silent downgrade).
func RunCorrectiveLoop(
	ctx context.Context,
	scope workflow.Scope,
	runID, sessionID string,
	sessions *coding.SessionManager,
	verifier *VerificationService,
	proposer RepairProposer,
	cfg CorrectiveConfig,
) (CorrectiveResult, error) {
	if cfg.MaxIterations <= 0 {
		cfg.MaxIterations = 3
	}

	// Strict mode must fail closed if independent verifier is unavailable (no silent downgrade).
	if cfg.Policy.Mode == reliability.ModeStrict && !cfg.IndependentVerifierAvail {
		return CorrectiveResult{
			Passed:     false,
			StopReason: "strict_independent_verifier_unavailable",
		}, workflow.NewError(workflow.ErrCodeValidationFailed, "strict mode requires an independent verifier; silent downgrade is forbidden")
	}

	var result CorrectiveResult
	seenFingerprints := make(map[string]bool)

	for iter := 1; iter <= cfg.MaxIterations; iter++ {
		if err := ctx.Err(); err != nil {
			result.StopReason = "canceled"
			return result, err
		}

		// Charge shared workflow budget for each verification/repair cycle.
		if cfg.Budget != nil {
			res, err := cfg.Budget.Reserve(ctx, runID, fmt.Sprintf("verify-iter-%d", iter), 256, 1, 1)
			if err != nil {
				result.BudgetExhausted = true
				result.StopReason = "budget_exhausted"
				diff, _ := sessions.ExportDiff(scope, sessionID)
				result.DiffExport = diff
				return result, nil
			}
			_ = cfg.Budget.Reconcile(ctx, res, wscheduler.ActualUsage{
				Tokens:    256,
				ModelCall: 1,
				ToolCall:  1,
			})
		}

		sess, err := sessions.GetSession(scope, sessionID)
		if err != nil {
			return result, err
		}

		approvalID := ""
		if cfg.ApprovalProvider != nil {
			approvalID = cfg.ApprovalProvider(iter, sess.Revision)
		}

		receipt, err := verifier.RunCheck(ctx, scope, CheckRequest{
			RunID:                   runID,
			TaskID:                  fmt.Sprintf("check-%d", iter),
			AttemptID:               fmt.Sprintf("att-%d", iter),
			SessionID:               sessionID,
			ProfileID:               cfg.ProfileID,
			ExpectedSessionRevision: sess.Revision,
			ApprovalID:              approvalID,
			PolicyRevision:          1,
		})
		result.Iterations = iter
		result.FinalRevision = sess.Revision
		result.FinalTreeHash = sess.TreeHash
		if err != nil {
			result.Receipts = append(result.Receipts, receipt)
			result.StopReason = "check_blocked_or_error"
			return result, err
		}
		result.Receipts = append(result.Receipts, receipt)

		// Export diff on the exact verified revision and run mandatory test-weakening check (even in Off).
		diff, derr := sessions.ExportDiff(scope, sessionID)
		if derr == nil {
			result.DiffExport = diff
			result.TestWeakeningWarnings = DetectTestWeakening(diff.UnifiedDiff)
		}

		// Fast mode never invokes extra model verification calls.
		if cfg.Policy.Mode == reliability.ModeBalanced || cfg.Policy.Mode == reliability.ModeStrict {
			result.VerifierCallsUsed++
		}

		if receipt.Outcome == CheckPassed {
			if len(result.TestWeakeningWarnings) > 0 {
				result.Passed = false
				result.StopReason = "test_weakening_detected"
				return result, nil
			}
			result.Passed = true
			result.StopReason = "checks_passed"
			return result, nil
		}

		if receipt.Outcome == CheckUnavailable || receipt.Outcome == CheckBlocked {
			result.Passed = false
			result.StopReason = string(receipt.Outcome)
			return result, nil
		}

		// Stagnation detection: identical diff + error fingerprint stops loop immediately.
		fp := diff.DiffHash + "|" + receipt.ErrorFingerprint
		if seenFingerprints[fp] {
			result.Stagnated = true
			result.StopReason = "stagnation_detected"
			return result, nil
		}
		seenFingerprints[fp] = true

		if iter == cfg.MaxIterations || proposer == nil {
			result.StopReason = "max_iterations_exhausted"
			return result, nil
		}

		// Propose a bounded repair edit and apply it to the isolated session.
		editReq, perr := proposer.ProposeRepair(ctx, iter, receipt)
		if perr != nil {
			result.StopReason = "repair_proposal_failed"
			return result, perr
		}
		editReq.ExpectedSessionRevision = sess.Revision
		if _, aerr := sessions.ApplyEdit(scope, sessionID, editReq); aerr != nil {
			result.StopReason = "repair_edit_rejected"
			return result, aerr
		}
	}

	result.StopReason = "max_iterations_exhausted"
	return result, nil
}
