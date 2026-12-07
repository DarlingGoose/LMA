package gitprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
	"github.com/DarlingGoose/lma/internal/workflow/security"
)

// PublishBranchRequest commits and pushes an isolated AGT-21 session snapshot
// to a server-generated run-owned feature branch.
type PublishBranchRequest struct {
	RunID                  string `json:"run_id"`
	TaskID                 string `json:"task_id"`
	AttemptID              string `json:"attempt_id"`
	SessionID              string `json:"session_id"`
	ExpectedRepoID         string `json:"expected_repo_id"`
	ExpectedOrigin         string `json:"expected_origin"`
	ExpectedOwner          string `json:"expected_owner"`
	ExpectedName           string `json:"expected_name"`
	BranchPrefix           string `json:"branch_prefix,omitempty"`
	Slug                   string `json:"slug"`
	TargetRefOverride      string `json:"target_ref_override,omitempty"` // validated strictly by ValidatePushTarget
	Force                  bool   `json:"force,omitempty"`               // always rejected if true
	DeleteRef              bool   `json:"delete_ref,omitempty"`          // always rejected if true
	ExpectedRemoteOldSHA   string `json:"expected_remote_old_sha,omitempty"`
	CommitMessage          string `json:"commit_message"`
	VerifiedTreeHash       string `json:"verified_tree_hash,omitempty"`
	AllowFailedChecksDraft bool   `json:"allow_failed_checks_draft,omitempty"`
	ApprovalID             string `json:"approval_id"`
	PolicyRevision         int    `json:"policy_revision"`
}

// CreateDraftPRRequest opens a draft PR from an already-pushed run-owned branch.
type CreateDraftPRRequest struct {
	RunID          string `json:"run_id"`
	TaskID         string `json:"task_id"`
	AttemptID      string `json:"attempt_id"`
	ExpectedRepoID string `json:"expected_repo_id"`
	HeadRef        string `json:"head_ref"`
	HeadSHA        string `json:"head_sha"`
	Title          string `json:"title"`
	Body           string `json:"body"`
	Draft          bool   `json:"draft"`
	ApprovalID     string `json:"approval_id"`
	PolicyRevision int    `json:"policy_revision"`
}

// GitBrokerService enforces all AGT-24 branch, identity, secret-scan, approval,
// and reconciliation policies before invoking a GitProvider.
type GitBrokerService struct {
	provider  GitProvider
	sessions  *coding.SessionManager
	approvals *security.ApprovalStore
	mutations *security.MutationLedger
	grants    security.GrantAuthorizer
}

// NewGitBrokerService constructs a GitBrokerService.
func NewGitBrokerService(
	provider GitProvider,
	sessions *coding.SessionManager,
	approvals *security.ApprovalStore,
	mutations *security.MutationLedger,
	grants security.GrantAuthorizer,
) *GitBrokerService {
	return &GitBrokerService{
		provider:  provider,
		sessions:  sessions,
		approvals: approvals,
		mutations: mutations,
		grants:    grants,
	}
}

// PushFeatureBranch validates identity, branch protection, candidate tree
// safety, test revision match, grants, single-use approval, and executes a
// reconciled push to a run-owned feature branch.
func (s *GitBrokerService) PushFeatureBranch(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, req PublishBranchRequest) (PushResult, error) {
	// 1. Re-verify current grant before dispatch.
	if s.grants != nil {
		if err := s.grants.Authorize(ctx, auth, scope, "git.branch.push", "git.branch.push"); err != nil {
			return PushResult{}, workflow.WrapError(workflow.ErrCodeForbidden, "git push grant denied or revoked", err)
		}
	}

	// 2. Discover & verify immutable repository identity (reject rename/transfer/deletion).
	repoMeta, err := s.provider.GetRepository(ctx, req.ExpectedRepoID)
	if err != nil {
		return PushResult{}, err
	}
	if repoMeta.ImmutableID != req.ExpectedRepoID ||
		(req.ExpectedOrigin != "" && !strings.EqualFold(repoMeta.Origin, req.ExpectedOrigin)) ||
		(req.ExpectedOwner != "" && !strings.EqualFold(repoMeta.Owner, req.ExpectedOwner)) ||
		(req.ExpectedName != "" && !strings.EqualFold(repoMeta.Name, req.ExpectedName)) {
		return PushResult{}, workflow.NewError(workflow.ErrCodeConflict, "repository identity mismatch (renamed, transferred, or origin changed)")
	}

	// 3. Construct or validate run-owned branch ref and enforce all branch protection denials.
	targetRef := req.TargetRefOverride
	if strings.TrimSpace(targetRef) == "" {
		targetRef, err = BuildRunBranchRef(req.BranchPrefix, req.RunID, req.Slug)
		if err != nil {
			return PushResult{}, err
		}
	}
	if err := ValidatePushTarget(repoMeta, req.RunID, targetRef, req.Force, req.DeleteRef); err != nil {
		return PushResult{}, err
	}

	// 4. Reconstruct candidate tree from AGT-21 isolated session (never trust sandbox .git).
	filesMap, _, treeHash, err := s.sessions.SnapshotFiles(scope, req.SessionID)
	if err != nil {
		return PushResult{}, err
	}
	if req.VerifiedTreeHash != "" && req.VerifiedTreeHash != treeHash && !req.AllowFailedChecksDraft {
		return PushResult{}, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("candidate tree hash %s does not match verified test tree hash %s", treeHash, req.VerifiedTreeHash))
	}
	if err := ValidateCandidateTreeForPublish(filesMap, req.CommitMessage); err != nil {
		return PushResult{}, err
	}

	// 5. Require single-use, argument-bound approval.
	argsBytes, _ := json.Marshal(map[string]any{
		"repo_id":    repoMeta.ImmutableID,
		"target_ref": targetRef,
		"tree_hash":  treeHash,
	})
	argsHash, err := security.ComputeArgsHash(argsBytes)
	if err != nil {
		return PushResult{}, err
	}
	if s.approvals == nil || strings.TrimSpace(req.ApprovalID) == "" {
		return PushResult{}, workflow.NewError(workflow.ErrCodeApprovalRequired, "remote branch push requires explicit single-use approval")
	}
	binding := security.ApprovalBinding{
		PrincipalID:        scope.PrincipalID,
		ProjectID:          scope.ProjectID,
		RunID:              req.RunID,
		TaskID:             req.TaskID,
		AttemptID:          req.AttemptID,
		CapabilityID:       "git.branch.push",
		CapabilityVersion:  "1",
		NormalizedArgsHash: argsHash,
		Target:             repoMeta.ImmutableID,
		PolicyRevision:     req.PolicyRevision,
	}
	if _, err := s.approvals.Consume(ctx, req.ApprovalID, binding); err != nil {
		return PushResult{}, err
	}

	// 6. Register mutation in MutationLedger (blocks blind replay if unknown_effect exists).
	var opID string
	if s.mutations != nil {
		rec, merr := s.mutations.BeginDispatch(req.RunID, req.TaskID, req.AttemptID, "git.branch.push", req.ApprovalID, argsHash)
		if merr != nil {
			return PushResult{}, merr
		}
		opID = rec.OpID
	}

	// 7. Verify remote old SHA and execute push.
	sessMeta, _ := s.sessions.GetSession(scope, req.SessionID)
	baseSHA := ""
	if sessMeta != nil {
		baseSHA = sessMeta.Repo.BaseCommit
	}
	commit := CommitSpec{
		BaseSHA:  baseSHA,
		TreeHash: treeHash,
		Message:  req.CommitMessage,
		Author:   "LMA Workflow <lma-bot@local>",
		Files:    filesMap,
	}
	expectedNewSHA := computeCommitSHA(commit)

	res, pushErr := s.provider.PushBranch(ctx, repoMeta.ImmutableID, targetRef, req.ExpectedRemoteOldSHA, commit)
	if pushErr != nil {
		// Reconcile on timeout/ambiguous failure before recording unknown_effect.
		if workflow.CodeOf(pushErr) == workflow.ErrCodeDeadlineExceeded {
			if remoteSHA, exists, rerr := s.provider.GetRefSHA(ctx, repoMeta.ImmutableID, targetRef); rerr == nil && exists && remoteSHA == expectedNewSHA {
				reconciled := PushResult{
					RepoImmutableID: repoMeta.ImmutableID,
					RemoteRef:       targetRef,
					OldSHA:          req.ExpectedRemoteOldSHA,
					CommitSHA:       remoteSHA,
					RequestID:       "reconciled",
				}
				if s.mutations != nil && opID != "" {
					_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedSucceeded, "reconciled:"+remoteSHA, "reconciled after timeout")
				}
				return reconciled, nil
			}
			if s.mutations != nil && opID != "" {
				_, _ = s.mutations.RecordOutcome(opID, security.MutationUnknownEffect, "", pushErr.Error())
			}
			return PushResult{}, workflow.WrapError(workflow.ErrCodeUnknownEffect, "push outcome ambiguous after timeout; manual reconciliation required", pushErr)
		}
		if s.mutations != nil && opID != "" {
			_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedFailed, "", pushErr.Error())
		}
		return PushResult{}, pushErr
	}

	if s.mutations != nil && opID != "" {
		_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedSucceeded, res.CommitSHA, "pushed")
	}
	return res, nil
}

// CreateDraftPullRequest opens a draft PR targeting the repository's default
// branch from a verified run-owned head branch, with post-timeout reconciliation
// so duplicate PRs are never created.
func (s *GitBrokerService) CreateDraftPullRequest(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, req CreateDraftPRRequest) (PullRequest, error) {
	if s.grants != nil {
		if err := s.grants.Authorize(ctx, auth, scope, "git.pr.create", "git.pr.create"); err != nil {
			return PullRequest{}, workflow.WrapError(workflow.ErrCodeForbidden, "git pr create grant denied or revoked", err)
		}
	}

	repoMeta, err := s.provider.GetRepository(ctx, req.ExpectedRepoID)
	if err != nil {
		return PullRequest{}, err
	}
	// Verify head ref is still a valid run-owned feature branch.
	if err := ValidatePushTarget(repoMeta, req.RunID, req.HeadRef, false, false); err != nil {
		return PullRequest{}, err
	}
	// Confirm remote head SHA matches before opening PR.
	remoteSHA, exists, err := s.provider.GetRefSHA(ctx, repoMeta.ImmutableID, req.HeadRef)
	if err != nil {
		return PullRequest{}, err
	}
	if !exists || (req.HeadSHA != "" && remoteSHA != req.HeadSHA) {
		return PullRequest{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("remote head SHA mismatch: expected %q, actual %q", req.HeadSHA, remoteSHA))
	}

	// Single-use approval.
	argsBytes, _ := json.Marshal(map[string]any{
		"repo_id":  repoMeta.ImmutableID,
		"head_ref": req.HeadRef,
		"head_sha": remoteSHA,
		"base":     repoMeta.Protection.DefaultBranch,
	})
	argsHash, _ := security.ComputeArgsHash(argsBytes)
	if s.approvals == nil || strings.TrimSpace(req.ApprovalID) == "" {
		return PullRequest{}, workflow.NewError(workflow.ErrCodeApprovalRequired, "PR creation requires explicit single-use approval")
	}
	binding := security.ApprovalBinding{
		PrincipalID:        scope.PrincipalID,
		ProjectID:          scope.ProjectID,
		RunID:              req.RunID,
		TaskID:             req.TaskID,
		AttemptID:          req.AttemptID,
		CapabilityID:       "git.pr.create",
		CapabilityVersion:  "1",
		NormalizedArgsHash: argsHash,
		Target:             repoMeta.ImmutableID,
		PolicyRevision:     req.PolicyRevision,
	}
	if _, err := s.approvals.Consume(ctx, req.ApprovalID, binding); err != nil {
		return PullRequest{}, err
	}

	var opID string
	if s.mutations != nil {
		rec, merr := s.mutations.BeginDispatch(req.RunID, req.TaskID, req.AttemptID, "git.pr.create", req.ApprovalID, argsHash)
		if merr != nil {
			return PullRequest{}, merr
		}
		opID = rec.OpID
	}

	marker := fmt.Sprintf("lma-run:%s:%s", req.RunID, remoteSHA[:8])
	// Deduplicate if PR already exists for this exact correlation marker.
	if existing, ferr := s.provider.FindPullRequestByMarker(ctx, repoMeta.ImmutableID, marker); ferr == nil && existing != nil {
		if s.mutations != nil && opID != "" {
			_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedSucceeded, fmt.Sprintf("pr#%d", existing.Number), "deduplicated")
		}
		return *existing, nil
	}

	// Always include CI & collaborator visibility disclosure in PR body.
	body := req.Body
	if !strings.Contains(body, "collaborators") {
		body += "\n\n---\n_Opened by LMA workflow on a run-owned feature branch. Opening a PR may trigger repository CI and make changes visible to repository collaborators._"
	}

	pr, prErr := s.provider.CreatePullRequest(ctx, PRCreateRequest{
		RepoImmutableID:   repoMeta.ImmutableID,
		Title:             req.Title,
		Body:              body,
		HeadBranch:        strings.TrimPrefix(req.HeadRef, "refs/heads/"),
		BaseBranch:        repoMeta.Protection.DefaultBranch,
		HeadSHA:           remoteSHA,
		Draft:             true, // draft by default
		CorrelationMarker: marker,
	})
	if prErr != nil {
		if workflow.CodeOf(prErr) == workflow.ErrCodeDeadlineExceeded {
			if reconciled, rerr := s.provider.FindPullRequestByMarker(ctx, repoMeta.ImmutableID, marker); rerr == nil && reconciled != nil {
				if s.mutations != nil && opID != "" {
					_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedSucceeded, fmt.Sprintf("reconciled:pr#%d", reconciled.Number), "reconciled after timeout")
				}
				return *reconciled, nil
			}
			if s.mutations != nil && opID != "" {
				_, _ = s.mutations.RecordOutcome(opID, security.MutationUnknownEffect, "", prErr.Error())
			}
			return PullRequest{}, workflow.WrapError(workflow.ErrCodeUnknownEffect, "PR creation outcome ambiguous after timeout; manual reconciliation required", prErr)
		}
		if s.mutations != nil && opID != "" {
			_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedFailed, "", prErr.Error())
		}
		return PullRequest{}, prErr
	}

	if s.mutations != nil && opID != "" {
		_, _ = s.mutations.RecordOutcome(opID, security.MutationConfirmedSucceeded, fmt.Sprintf("pr#%d", pr.Number), "created")
	}
	return pr, nil
}

// RegisterCapabilities registers typed Git provider capabilities into the
// generic capability.Registry.
func RegisterCapabilities(reg *capability.Registry, svc *GitBrokerService, projectID string) error {
	bindings := capability.ResourceBindings{ProjectID: projectID}

	if err := reg.Register(capability.Descriptor{
		ID:                 "git.repo.inspect",
		Version:            "1",
		Name:               "Inspect Git Repository Identity & Protections",
		Description:        "Read immutable repository identity, default branch, and branch protection policy without write access.",
		InputSchema:        json.RawMessage(`{"type":"object","required":["repo_id"],"properties":{"repo_id":{"type":"string"}}}`),
		EffectClass:        workflow.EffectReadOnly,
		Locality:           capability.LocalityServer,
		IdempotencySupport: capability.IdempotencyKeyed,
		Bindings:           bindings,
	}, capability.HandlerFunc(func(ctx context.Context, _ reliability.AuthContext, _ capability.Descriptor, _ workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		repoID, _ := args["repo_id"].(string)
		meta, err := svc.provider.GetRepository(ctx, repoID)
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(meta)
		return "application/json", b, nil
	})); err != nil {
		return err
	}

	if err := reg.Register(capability.Descriptor{
		ID:                 "git.pr.snapshot",
		Version:            "1",
		Name:               "Read Pinned Pull Request Snapshot",
		Description:        "Read changed files and CI checks for a specific pull request without write access.",
		InputSchema:        json.RawMessage(`{"type":"object","required":["repo_id","pr_number"],"properties":{"repo_id":{"type":"string"},"pr_number":{"type":"integer","minimum":1}}}`),
		EffectClass:        workflow.EffectReadOnly,
		Locality:           capability.LocalityServer,
		IdempotencySupport: capability.IdempotencyKeyed,
		Bindings:           bindings,
	}, capability.HandlerFunc(func(ctx context.Context, _ reliability.AuthContext, _ capability.Descriptor, _ workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		repoID, _ := args["repo_id"].(string)
		prNumber, _ := args["pr_number"].(float64)
		if prNumber < 1 || prNumber != float64(int(prNumber)) {
			return "", nil, workflow.FieldError(workflow.ErrCodeInvalidArguments, "pr_number", "valid PR number required")
		}
		snapshot, err := svc.provider.GetPRSnapshot(ctx, repoID, int(prNumber))
		if err != nil {
			return "", nil, err
		}
		if snapshot.Repo.ImmutableID != repoID || snapshot.PR.RepoImmutableID != repoID || snapshot.PR.Number != int(prNumber) || snapshot.PR.HeadSHA == "" {
			return "", nil, workflow.NewError(workflow.ErrCodeConflict, "PR snapshot identity is incomplete or mismatched")
		}
		b, _ := json.Marshal(snapshot)
		return "application/json", b, nil
	})); err != nil {
		return err
	}

	return reg.Register(capability.Descriptor{
		ID:                 "git.branch.push",
		Version:            "1",
		Name:               "Push Verified Feature Branch",
		Description:        "Commit and push verified isolated changes to a server-generated run-owned feature branch (never main/default/protected).",
		InputSchema:        json.RawMessage(`{"type":"object","required":["session_id","expected_repo_id","slug","commit_message","approval_id"],"properties":{"session_id":{"type":"string"},"expected_repo_id":{"type":"string"},"slug":{"type":"string"},"commit_message":{"type":"string"},"approval_id":{"type":"string"}}}`),
		EffectClass:        workflow.EffectExternalMutation,
		Locality:           capability.LocalityServer,
		IdempotencySupport: capability.IdempotencyReconcilable,
		Permissions:        capability.PermissionNeeds{RequireApproval: true},
		Bindings:           bindings,
	}, capability.HandlerFunc(func(ctx context.Context, auth reliability.AuthContext, _ capability.Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		sessID, _ := args["session_id"].(string)
		repoID, _ := args["expected_repo_id"].(string)
		slug, _ := args["slug"].(string)
		msg, _ := args["commit_message"].(string)
		appID, _ := args["approval_id"].(string)
		res, err := svc.PushFeatureBranch(ctx, auth, req.Scope, PublishBranchRequest{
			RunID:          req.RunID,
			TaskID:         req.TaskID,
			AttemptID:      req.AttemptID,
			SessionID:      sessID,
			ExpectedRepoID: repoID,
			Slug:           slug,
			CommitMessage:  msg,
			ApprovalID:     appID,
			PolicyRevision: 1,
		})
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(res)
		return "application/json", b, nil
	}))
}
