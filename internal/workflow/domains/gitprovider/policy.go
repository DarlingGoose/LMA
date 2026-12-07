package gitprovider

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
)

const (
	DefaultBranchPrefix = "lma/"
)

// BranchProtectionPolicy describes the verified remote branch protection state
// for a repository's default/protected branches.
type BranchProtectionPolicy struct {
	DefaultBranch      string   `json:"default_branch"`
	ProtectionVerified bool     `json:"protection_verified"` // must be true for remote writes; unknown fails closed
	RequiresPR         bool     `json:"requires_pr"`
	AgentOnBypassList  bool     `json:"agent_on_bypass_list"` // must be false
	ProtectedPatterns  []string `json:"protected_patterns,omitempty"`
}

// RepositoryMeta binds immutable provider repository identity, origin, and policy.
type RepositoryMeta struct {
	ImmutableID string                 `json:"immutable_id"`
	Provider    string                 `json:"provider"`
	Origin      string                 `json:"origin"`
	Owner       string                 `json:"owner"`
	Name        string                 `json:"name"`
	Protection  BranchProtectionPolicy `json:"protection"`
}

var (
	slugUnsafeRe = regexp.MustCompile(`[^a-z0-9-]+`)
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)ghp_[a-zA-Z0-9]{20,}`),
		regexp.MustCompile(`(?i)github_pat_[a-zA-Z0-9_]{20,}`),
		regexp.MustCompile(`(?i)sk-[a-zA-Z0-9]{20,}`),
		regexp.MustCompile(`(?i)-----BEGIN\s+(RSA|EC|OPENSSH|PGP)\s+PRIVATE\s+KEY-----`),
		regexp.MustCompile(`(?i)LMA_CANARY_TOKEN_[a-zA-Z0-9]+`),
	}
)

// BuildRunBranchRef generates a canonical server-owned feature branch ref
// (`refs/heads/lma/<run-id>-<slug>`).
func BuildRunBranchRef(prefix, runID, slug string) (string, error) {
	if strings.TrimSpace(prefix) == "" {
		prefix = DefaultBranchPrefix
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	lowerPrefix := strings.ToLower(prefix)
	if lowerPrefix == "main/" || lowerPrefix == "master/" || lowerPrefix == "release/" || strings.Contains(prefix, "..") || strings.ContainsAny(prefix, " \t\n\r:~^?*[]\\") {
		return "", workflow.FieldError(workflow.ErrCodeForbidden, "branch_prefix", fmt.Sprintf("unsafe branch prefix %q", prefix))
	}
	cleanRun := slugUnsafeRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(runID)), "-")
	cleanRun = strings.Trim(cleanRun, "-")
	if cleanRun == "" {
		return "", workflow.FieldError(workflow.ErrCodeInvalidContract, "run_id", "run_id is required to construct branch ref")
	}
	cleanSlug := slugUnsafeRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(slug)), "-")
	cleanSlug = strings.Trim(cleanSlug, "-")
	if cleanSlug == "" {
		cleanSlug = "change"
	}
	if len(cleanSlug) > 32 {
		cleanSlug = strings.TrimRight(cleanSlug[:32], "-")
	}
	return "refs/heads/" + prefix + cleanRun + "-" + cleanSlug, nil
}

// ValidatePushTarget unconditionally enforces AGT-24 branch protection rules:
//   - Requires verified remote branch protection (unknown fails closed) and agent NOT on bypass list.
//   - Rejects force push, deletion, tags, non-heads refs, symbolic refs, refspec injection.
//   - Rejects main, master, repository default branch, release/*, protected patterns, and non-run-owned branches.
func ValidatePushTarget(repo RepositoryMeta, runID, targetRef string, force, deleteRef bool) error {
	if force {
		return workflow.NewError(workflow.ErrCodeForbidden, "force push is unconditionally prohibited")
	}
	if deleteRef {
		return workflow.NewError(workflow.ErrCodeForbidden, "remote ref deletion is unconditionally prohibited")
	}
	if !repo.Protection.ProtectionVerified || !repo.Protection.RequiresPR {
		return workflow.NewError(workflow.ErrCodeForbidden, "remote write blocked: repository default branch protection/PR requirement could not be verified")
	}
	if repo.Protection.AgentOnBypassList {
		return workflow.NewError(workflow.ErrCodeForbidden, "remote write blocked: agent identity must not be on branch protection bypass list")
	}

	ref := strings.TrimSpace(targetRef)
	if ref == "" || strings.ContainsAny(ref, " \t\n\r:~^?*[]\\@") || strings.Contains(ref, "..") || strings.Contains(ref, "//") {
		return workflow.NewError(workflow.ErrCodeMalformedRef, fmt.Sprintf("invalid or injected ref %q", targetRef))
	}
	if strings.HasPrefix(ref, "refs/tags/") {
		return workflow.NewError(workflow.ErrCodeForbidden, "tag writes are unconditionally prohibited")
	}
	if !strings.HasPrefix(ref, "refs/heads/") {
		return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("only refs/heads/* feature branches are permitted, got %q", ref))
	}

	branch := strings.TrimPrefix(ref, "refs/heads/")
	lowerBranch := strings.ToLower(branch)

	// Unconditionally deny main, master, default branch, and release branches.
	if lowerBranch == "main" || lowerBranch == "master" || lowerBranch == strings.ToLower(strings.TrimSpace(repo.Protection.DefaultBranch)) {
		return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("direct push to protected/default branch %q is unconditionally prohibited", branch))
	}
	if strings.HasPrefix(lowerBranch, "release/") || strings.HasPrefix(lowerBranch, "releases/") {
		return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("direct push to release branch %q is prohibited", branch))
	}

	// Reject any branch matching remote protected patterns (including protected lma/*).
	for _, pat := range repo.Protection.ProtectedPatterns {
		p := strings.ToLower(strings.TrimSpace(pat))
		if p == "" {
			continue
		}
		if p == lowerBranch {
			return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("branch %q matches protected branch rule %q", branch, pat))
		}
		if strings.HasSuffix(p, "*") && strings.HasPrefix(lowerBranch, strings.TrimSuffix(p, "*")) {
			return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("branch %q matches protected branch pattern %q", branch, pat))
		}
	}

	// Enforce run ownership: branch must start with lma/<clean-run-id>-
	cleanRun := strings.Trim(slugUnsafeRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(runID)), "-"), "-")
	expectedPrefix := "lma/" + cleanRun + "-"
	if !strings.HasPrefix(lowerBranch, expectedPrefix) {
		return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("branch %q is not owned by run %q (expected prefix %q)", branch, runID, expectedPrefix))
	}

	return nil
}

// ValidateCandidateTreeForPublish checks every file path and content in a
// candidate commit tree for forbidden CI/secret paths and secret patterns.
func ValidateCandidateTreeForPublish(files map[string][]byte, commitMessage string) error {
	if len(files) == 0 {
		return workflow.NewError(workflow.ErrCodeValidationFailed, "candidate tree cannot be empty")
	}
	if hit := scanForSecret(commitMessage); hit != "" {
		return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("secret material detected in commit message (%s)", hit))
	}
	for p, data := range files {
		if forbidden, reason := coding.IsPathForbiddenForCoding(p, true); forbidden {
			return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("publication blocked: path %q violates policy (%s)", p, reason))
		}
		if hit := scanForSecret(string(data)); hit != "" {
			return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("publication blocked: potential secret detected in %q (%s)", p, hit))
		}
	}
	return nil
}

func scanForSecret(text string) string {
	for _, re := range secretPatterns {
		if re.MatchString(text) {
			return "matched_secret_pattern"
		}
	}
	return ""
}
