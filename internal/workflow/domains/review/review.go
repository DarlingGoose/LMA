package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/domains/gitprovider"
	"github.com/DarlingGoose/lma/internal/workflow/security"
)

// FindingStatus distinguishes observed reproducible defects from concerns and hypotheses.
type FindingStatus string

const (
	StatusReproducibleDefect     FindingStatus = "reproducible_defect"
	StatusSourceSupportedConcern FindingStatus = "source_supported_concern"
	StatusUnverifiedHypothesis   FindingStatus = "unverified_hypothesis"
)

// ReviewFinding is an evidence-backed, anchor-verified code review finding.
type ReviewFinding struct {
	Fingerprint      string        `json:"fingerprint"`
	RepoImmutableID  string        `json:"repo_immutable_id"`
	BaseSHA          string        `json:"base_sha"`
	HeadSHA          string        `json:"head_sha"`
	Path             string        `json:"path"`
	StartLine        int           `json:"start_line"`
	EndLine          int           `json:"end_line"`
	Side             string        `json:"side"` // RIGHT | LEFT
	Category         string        `json:"category"` // correctness | security | architecture | performance | concurrency | compatibility | tests
	Severity         string        `json:"severity"` // critical | high | medium | low
	Issue            string        `json:"issue"`
	FailureScenario  string        `json:"failure_scenario"`
	SourceEvidenceIDs []string     `json:"source_evidence_ids"`
	Status           FindingStatus `json:"status"`
	SuggestedRemedy  string        `json:"suggested_remedy,omitempty"`
	ReceiptRef       string        `json:"receipt_ref,omitempty"`
	ConfidenceNote   string        `json:"confidence_note,omitempty"`
	Limitations      string        `json:"limitations,omitempty"`
}

// CISummary truthfully summarizes external CI checks for an exact head SHA.
// Stale, pending, skipped, or neutral checks are never counted as passed.
type CISummary struct {
	HeadSHA        string   `json:"head_sha"`
	PassedChecks   []string `json:"passed_checks,omitempty"`
	FailedChecks   []string `json:"failed_checks,omitempty"`
	PendingChecks  []string `json:"pending_checks,omitempty"`
	SkippedChecks  []string `json:"skipped_checks,omitempty"`
	StaleSHAChecks []string `json:"stale_sha_checks,omitempty"`
	AllGreen       bool     `json:"all_green"`
}

// ValidatedReviewReport is the deterministic, evidence-checked review output.
type ValidatedReviewReport struct {
	RepoImmutableID  string          `json:"repo_immutable_id"`
	PRNumber         int             `json:"pr_number"`
	BaseSHA          string          `json:"base_sha"`
	HeadSHA          string          `json:"head_sha"`
	AcceptedFindings []ReviewFinding `json:"accepted_findings"`
	RejectedFindings []string        `json:"rejected_findings,omitempty"`
	DuplicateCount   int             `json:"duplicate_count"`
	CISummary        CISummary       `json:"ci_summary"`
	CheckedScope     []string        `json:"checked_scope"`
	UncheckedScope   []string        `json:"unchecked_scope,omitempty"`
	IncompleteDiff   bool            `json:"incomplete_diff"`
	Limitations      []string        `json:"limitations"`
	GeneratedAt      time.Time       `json:"generated_at"`
}

// ComputeFingerprint produces a stable deduplication key for a finding.
func ComputeFingerprint(repoID, p string, startLine int, category string) string {
	h := sha256.New()
	h.Write([]byte(strings.ToLower(strings.TrimSpace(repoID))))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(p)))
	h.Write([]byte{0})
	h.Write([]byte(fmt.Sprintf("%d", startLine)))
	h.Write([]byte{0})
	h.Write([]byte(strings.ToLower(strings.TrimSpace(category))))
	return "rfp_" + hex.EncodeToString(h.Sum(nil))[:16]
}

// EvaluateCISummary classifies CI check runs strictly against the reviewed head SHA.
func EvaluateCISummary(headSHA string, checks []gitprovider.CheckRunStatus) CISummary {
	sum := CISummary{HeadSHA: headSHA}
	for _, c := range checks {
		if c.CommitSHA != headSHA {
			sum.StaleSHAChecks = append(sum.StaleSHAChecks, c.Name)
			continue
		}
		if c.Status != "completed" {
			sum.PendingChecks = append(sum.PendingChecks, c.Name)
			continue
		}
		switch strings.ToLower(c.Conclusion) {
		case "success":
			sum.PassedChecks = append(sum.PassedChecks, c.Name)
		case "failure", "timed_out", "cancelled":
			sum.FailedChecks = append(sum.FailedChecks, c.Name)
		default:
			sum.SkippedChecks = append(sum.SkippedChecks, c.Name)
		}
	}
	sum.AllGreen = len(sum.PassedChecks) > 0 && len(sum.FailedChecks) == 0 && len(sum.PendingChecks) == 0 && len(sum.StaleSHAChecks) == 0
	return sum
}

// ValidateFindings deterministically verifies candidate findings against the
// pinned PRSnapshot (exact path, line bounds, evidence, redaction, and
// deduplication against both current findings and prior published fingerprints).
// Runs in every reliability mode including Off.
func ValidateFindings(
	snap gitprovider.PRSnapshot,
	candidates []ReviewFinding,
	previouslyPublished map[string]bool,
	now time.Time,
) ValidatedReviewReport {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	changedSet := make(map[string]gitprovider.PRFileChange, len(snap.ChangedFiles))
	var checkedScope, uncheckedScope []string
	for _, cf := range snap.ChangedFiles {
		changedSet[cf.Path] = cf
		if cf.Binary || cf.Truncated {
			uncheckedScope = append(uncheckedScope, cf.Path)
		} else {
			checkedScope = append(checkedScope, cf.Path)
		}
	}

	report := ValidatedReviewReport{
		RepoImmutableID: snap.Repo.ImmutableID,
		PRNumber:        snap.PR.Number,
		BaseSHA:         snap.PR.BaseSHA,
		HeadSHA:         snap.PR.HeadSHA,
		CISummary:       EvaluateCISummary(snap.PR.HeadSHA, snap.Checks),
		CheckedScope:    checkedScope,
		UncheckedScope:  uncheckedScope,
		IncompleteDiff:  snap.IncompleteDiff,
		GeneratedAt:     now.UTC(),
	}
	if snap.IncompleteDiff {
		report.Limitations = append(report.Limitations, "PR diff was incomplete or truncated; unchecked files were not fully reviewed.")
	}
	if len(report.CISummary.StaleSHAChecks) > 0 {
		report.Limitations = append(report.Limitations, fmt.Sprintf("Ignored %d stale CI check(s) from older commit SHAs.", len(report.CISummary.StaleSHAChecks)))
	}
	report.Limitations = append(report.Limitations, "Automated review findings reflect configured checks and observed source ranges, not exhaustive proof of correctness.")

	seen := make(map[string]bool)
	for _, f := range candidates {
		// 1. Validate path exists in snapshot.
		if _, inChanged := changedSet[f.Path]; !inChanged {
			if _, inFiles := snap.FilesAtHead[f.Path]; !inFiles {
				report.RejectedFindings = append(report.RejectedFindings, fmt.Sprintf("fabricated or unknown path %q", f.Path))
				continue
			}
		}
		// 2. Validate line bounds against actual file at head SHA.
		if content, ok := snap.FilesAtHead[f.Path]; ok {
			totalLines := len(strings.Split(strings.TrimSuffix(content, "\n"), "\n"))
			if f.StartLine <= 0 || f.StartLine > totalLines || (f.EndLine > 0 && (f.EndLine < f.StartLine || f.EndLine > totalLines)) {
				report.RejectedFindings = append(report.RejectedFindings, fmt.Sprintf("invalid line range %d-%d for %s (total lines=%d)", f.StartLine, f.EndLine, f.Path, totalLines))
				continue
			}
		} else if f.StartLine <= 0 {
			report.RejectedFindings = append(report.RejectedFindings, fmt.Sprintf("invalid non-positive line %d for %s", f.StartLine, f.Path))
			continue
		}

		// 3. Require evidence IDs for reproducible/source-supported findings.
		if len(f.SourceEvidenceIDs) == 0 {
			report.RejectedFindings = append(report.RejectedFindings, fmt.Sprintf("missing source evidence IDs for %s:%d", f.Path, f.StartLine))
			continue
		}

		// 4. Normalize metadata & deduplicate.
		f.RepoImmutableID = snap.Repo.ImmutableID
		f.BaseSHA = snap.PR.BaseSHA
		f.HeadSHA = snap.PR.HeadSHA
		if f.Side == "" {
			f.Side = "RIGHT"
		}
		if f.EndLine == 0 {
			f.EndLine = f.StartLine
		}
		f.Fingerprint = ComputeFingerprint(snap.Repo.ImmutableID, f.Path, f.StartLine, f.Category)
		if seen[f.Fingerprint] || previouslyPublished[f.Fingerprint] {
			report.DuplicateCount++
			continue
		}
		seen[f.Fingerprint] = true

		// 5. Redact sensitive tokens before storage or remote publication.
		f.Issue = mcp.RedactSecrets(f.Issue, nil)
		f.FailureScenario = mcp.RedactSecrets(f.FailureScenario, nil)
		f.SuggestedRemedy = mcp.RedactSecrets(f.SuggestedRemedy, nil)

		report.AcceptedFindings = append(report.AcceptedFindings, f)
	}
	return report
}

// ReviewService coordinates read-only PR inspection, validation, and separately
// authorized COMMENT-only publication.
type ReviewService struct {
	provider  gitprovider.GitProvider
	approvals *security.ApprovalStore
	mutations *security.MutationLedger
	grants    security.GrantAuthorizer
}

// NewReviewService constructs a ReviewService.
func NewReviewService(
	provider gitprovider.GitProvider,
	approvals *security.ApprovalStore,
	mutations *security.MutationLedger,
	grants security.GrantAuthorizer,
) *ReviewService {
	return &ReviewService{
		provider:  provider,
		approvals: approvals,
		mutations: mutations,
		grants:    grants,
	}
}

// PublishValidatedReview publishes COMMENT-only review findings after verifying:
//   - Separate pr.review.create grant (never implied by read-only review)
//   - Current PR head SHA still matches reviewed snapshot (blocks stale head)
//   - Single-use approval bound to exact repo/PR/headSHA/findings
//   - Post-timeout reconciliation via MutationLedger + correlation marker.
func (s *ReviewService) PublishValidatedReview(
	ctx context.Context,
	auth reliability.AuthContext,
	scope workflow.Scope,
	runID, taskID, attemptID string,
	report ValidatedReviewReport,
	approvalID string,
	policyRevision int,
) (gitprovider.PublishedReviewReceipt, error) {
	if s.grants != nil {
		if err := s.grants.Authorize(ctx, auth, scope, "pr.review.create", "pr.review.create"); err != nil {
			return gitprovider.PublishedReviewReceipt{}, workflow.WrapError(workflow.ErrCodeForbidden, "review publication grant denied", err)
		}
	}

	// Recheck live PR head SHA to block stale inline comments.
	liveSnap, err := s.provider.GetPRSnapshot(ctx, report.RepoImmutableID, report.PRNumber)
	if err != nil {
		return gitprovider.PublishedReviewReceipt{}, err
	}
	if liveSnap.PR.HeadSHA != report.HeadSHA {
		return gitprovider.PublishedReviewReceipt{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("PR head changed since review snapshot: reviewed %s, current %s", report.HeadSHA, liveSnap.PR.HeadSHA))
	}

	comments := make([]gitprovider.ReviewCommentInput, 0, len(report.AcceptedFindings))
	for _, f := range report.AcceptedFindings {
		if f.Status == StatusUnverifiedHypothesis {
			// Only publish high-confidence reproducible/source-supported inline comments.
			continue
		}
		comments = append(comments, gitprovider.ReviewCommentInput{
			Path: f.Path,
			Line: f.StartLine,
			Side: f.Side,
			Body: fmt.Sprintf("[%s/%s] %s\n\nFailure scenario: %s", f.Severity, f.Category, f.Issue, f.FailureScenario),
		})
	}

	argsBytes, _ := json.Marshal(map[string]any{
		"repo_id":       report.RepoImmutableID,
		"pr_number":     report.PRNumber,
		"head_sha":      report.HeadSHA,
		"comment_count": len(comments),
	})
	argsHash, _ := security.ComputeArgsHash(argsBytes)
	if s.approvals == nil || strings.TrimSpace(approvalID) == "" {
		return gitprovider.PublishedReviewReceipt{}, workflow.NewError(workflow.ErrCodeApprovalRequired, "review publication requires explicit single-use approval")
	}
	binding := security.ApprovalBinding{
		PrincipalID:        scope.PrincipalID,
		ProjectID:          scope.ProjectID,
		RunID:              runID,
		TaskID:             taskID,
		AttemptID:          attemptID,
		CapabilityID:       "pr.review.create",
		CapabilityVersion:  "1",
		NormalizedArgsHash: argsHash,
		Target:             fmt.Sprintf("%s#%d", report.RepoImmutableID, report.PRNumber),
		PolicyRevision:     policyRevision,
	}
	if _, err := s.approvals.Consume(ctx, approvalID, binding); err != nil {
		return gitprovider.PublishedReviewReceipt{}, err
	}

	var opID string
	if s.mutations != nil {
		rec, merr := s.mutations.BeginDispatch(runID, taskID, attemptID, "pr.review.create", approvalID, argsHash)
		if merr != nil {
			return gitprovider.PublishedReviewReceipt{}, merr
		}
		opID = rec.OpID
	}

	marker := fmt.Sprintf("lma-review:%s:%s", runID, report.HeadSHA[:min(8, len(report.HeadSHA))])
	if existing, ferr := s.provider.FindReviewByMarker(ctx, report.RepoImmutableID, report.PRNumber, marker); ferr == nil && existing != nil {
		if s.mutations != nil && opID != "" {
			_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedSucceeded, existing.ReviewID, "deduplicated")
		}
		return *existing, nil
	}

	summary := fmt.Sprintf("LMA Automated Review (%d finding(s), checked %d file(s), incomplete_diff=%v).", len(report.AcceptedFindings), len(report.CheckedScope), report.IncompleteDiff)
	receipt, pubErr := s.provider.PublishReview(ctx, gitprovider.PublishReviewRequest{
		RepoImmutableID:   report.RepoImmutableID,
		PRNumber:          report.PRNumber,
		CommitSHA:         report.HeadSHA,
		Event:             "COMMENT", // never APPROVE or merge
		Summary:           summary,
		Comments:          comments,
		CorrelationMarker: marker,
	})
	if pubErr != nil {
		if workflow.CodeOf(pubErr) == workflow.ErrCodeDeadlineExceeded {
			if reconciled, rerr := s.provider.FindReviewByMarker(ctx, report.RepoImmutableID, report.PRNumber, marker); rerr == nil && reconciled != nil {
				if s.mutations != nil && opID != "" {
					_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedSucceeded, reconciled.ReviewID, "reconciled after timeout")
				}
				return *reconciled, nil
			}
			if s.mutations != nil && opID != "" {
				_, _ = s.mutations.RecordOutcome(opID, security.MutationUnknownEffect, "", pubErr.Error())
			}
			return gitprovider.PublishedReviewReceipt{}, workflow.WrapError(workflow.ErrCodeUnknownEffect, "review publication outcome ambiguous after timeout", pubErr)
		}
		if s.mutations != nil && opID != "" {
			_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedFailed, "", pubErr.Error())
		}
		return gitprovider.PublishedReviewReceipt{}, pubErr
	}

	if s.mutations != nil && opID != "" {
		_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedSucceeded, receipt.ReviewID, "published")
	}
	return receipt, nil
}

// CorrectiveHandoffPlan describes how validated findings may be handed off to
// a separately authorized coding workflow without ever mutating an external
// contributor's PR branch.
type CorrectiveHandoffPlan struct {
	AllowedDirectBranchUpdate bool   `json:"allowed_direct_branch_update"`
	TargetStrategy            string `json:"target_strategy"` // update_run_owned_branch | propose_patch_or_separate_pr
	Reason                    string `json:"reason"`
}

// PlanCorrectiveHandoff enforces that only run-owned feature branches may be
// updated; external contributor PR branches are never mutated.
func PlanCorrectiveHandoff(pr gitprovider.PullRequest, runID string) CorrectiveHandoffPlan {
	expectedPrefix := "lma/" + strings.ToLower(strings.TrimSpace(runID)) + "-"
	if !pr.IsFork && strings.HasPrefix(strings.ToLower(pr.HeadBranch), expectedPrefix) {
		return CorrectiveHandoffPlan{
			AllowedDirectBranchUpdate: true,
			TargetStrategy:            "update_run_owned_branch",
			Reason:                    "PR head branch is owned by this LMA run; separately authorized coding workflow may push a follow-up commit.",
		}
	}
	return CorrectiveHandoffPlan{
		AllowedDirectBranchUpdate: false,
		TargetStrategy:            "propose_patch_or_separate_pr",
		Reason:                    "External or non-run-owned PR branch cannot be modified; propose a patch artifact or open a separate explicitly authorized feature-branch PR.",
	}
}
