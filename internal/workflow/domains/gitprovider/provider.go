package gitprovider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/broker"
)

// CommitSpec describes a trusted commit reconstructed from an isolated diff.
type CommitSpec struct {
	BaseSHA   string            `json:"base_sha"`
	TreeHash  string            `json:"tree_hash"`
	Message   string            `json:"message"`
	Author    string            `json:"author"`
	Files     map[string][]byte `json:"-"`
}

// PushResult is the confirmed remote receipt returned after a feature-branch push.
type PushResult struct {
	RepoImmutableID string    `json:"repo_immutable_id"`
	RemoteRef       string    `json:"remote_ref"`
	OldSHA          string    `json:"old_sha,omitempty"`
	CommitSHA       string    `json:"commit_sha"`
	RequestID       string    `json:"request_id,omitempty"`
	PushedAt        time.Time `json:"pushed_at"`
}

// PRCreateRequest creates a draft pull request (never merge/auto-merge).
type PRCreateRequest struct {
	RepoImmutableID   string `json:"repo_immutable_id"`
	Title             string `json:"title"`
	Body              string `json:"body"`
	HeadBranch        string `json:"head_branch"`
	BaseBranch        string `json:"base_branch"`
	HeadSHA           string `json:"head_sha"`
	Draft             bool   `json:"draft"`
	CorrelationMarker string `json:"correlation_marker"`
}

// PullRequest represents a remote pull request and its verified metadata.
type PullRequest struct {
	Number            int       `json:"number"`
	RepoImmutableID   string    `json:"repo_immutable_id"`
	Title             string    `json:"title"`
	Body              string    `json:"body"`
	State             string    `json:"state"` // open | closed | merged
	Draft             bool      `json:"draft"`
	HeadBranch        string    `json:"head_branch"`
	BaseBranch        string    `json:"base_branch"`
	HeadSHA           string    `json:"head_sha"`
	BaseSHA           string    `json:"base_sha"`
	MergeBaseSHA      string    `json:"merge_base_sha,omitempty"`
	URL               string    `json:"url"`
	AuthorLogin       string    `json:"author_login"`
	CorrelationMarker string    `json:"correlation_marker,omitempty"`
	IsFork            bool      `json:"is_fork,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// PRFileChange describes one changed file in a PR snapshot.
type PRFileChange struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Status    string `json:"status"` // added | modified | removed | renamed
	Patch     string `json:"patch,omitempty"`
	Binary    bool   `json:"binary,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// CheckRunStatus records an external CI check tied to an exact commit SHA.
type CheckRunStatus struct {
	Name       string    `json:"name"`
	Provider   string    `json:"provider"`
	CommitSHA  string    `json:"commit_sha"`
	Status     string    `json:"status"`     // queued | in_progress | completed
	Conclusion string    `json:"conclusion"` // success | failure | neutral | skipped | cancelled | timed_out
	UpdatedAt  time.Time `json:"updated_at"`
}

// PRSnapshot is an immutable, pinned read-only view of a pull request for review.
type PRSnapshot struct {
	Repo              RepositoryMeta            `json:"repo"`
	PR                PullRequest               `json:"pr"`
	ChangedFiles      []PRFileChange            `json:"changed_files"`
	FilesAtHead       map[string]string         `json:"files_at_head,omitempty"`
	Checks            []CheckRunStatus          `json:"checks,omitempty"`
	IncompleteDiff    bool                      `json:"incomplete_diff,omitempty"`
	TruncatedFiles    []string                  `json:"truncated_files,omitempty"`
	RetrievedAt       time.Time                 `json:"retrieved_at"`
}

// ReviewCommentInput is a single inline comment on a verified diff anchor.
type ReviewCommentInput struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side"` // RIGHT | LEFT
	Body string `json:"body"`
}

// PublishReviewRequest publishes a COMMENT-only review (never APPROVE/merge).
type PublishReviewRequest struct {
	RepoImmutableID   string               `json:"repo_immutable_id"`
	PRNumber          int                  `json:"pr_number"`
	CommitSHA         string               `json:"commit_sha"`
	Event             string               `json:"event"` // must be "COMMENT"
	Summary           string               `json:"summary"`
	Comments          []ReviewCommentInput `json:"comments,omitempty"`
	CorrelationMarker string               `json:"correlation_marker"`
}

// PublishedReviewReceipt is the confirmed remote review receipt.
type PublishedReviewReceipt struct {
	ReviewID          string    `json:"review_id"`
	PRNumber          int       `json:"pr_number"`
	CommitSHA         string    `json:"commit_sha"`
	Event             string    `json:"event"`
	CommentCount      int       `json:"comment_count"`
	CorrelationMarker string    `json:"correlation_marker"`
	PublishedAt       time.Time `json:"published_at"`
}

// GitProvider is the provider-neutral interface implemented by GitHub, GitLab,
// Forgejo, or Mock adapters. No GitHub-specific branches live in workflow core.
type GitProvider interface {
	Name() string
	GetRepository(ctx context.Context, repoImmutableID string) (RepositoryMeta, error)
	GetRefSHA(ctx context.Context, repoImmutableID, ref string) (string, bool, error)
	PushBranch(ctx context.Context, repoImmutableID, targetRef, expectedOldSHA string, commit CommitSpec) (PushResult, error)
	CreatePullRequest(ctx context.Context, req PRCreateRequest) (PullRequest, error)
	FindPullRequestByMarker(ctx context.Context, repoImmutableID, correlationMarker string) (*PullRequest, error)
	GetPRSnapshot(ctx context.Context, repoImmutableID string, prNumber int) (PRSnapshot, error)
	PublishReview(ctx context.Context, req PublishReviewRequest) (PublishedReviewReceipt, error)
	FindReviewByMarker(ctx context.Context, repoImmutableID string, prNumber int, correlationMarker string) (*PublishedReviewReceipt, error)
}

// MockGitProvider is an in-memory deterministic provider for testing the full
// clone -> branch -> commit -> push -> PR -> review lifecycle, including
// simulated post-acceptance network timeouts for reconciliation tests.
type MockGitProvider struct {
	mu                     sync.Mutex
	ProviderName           string
	Repos                  map[string]RepositoryMeta
	Refs                   map[string]map[string]string // repoID -> ref -> sha
	PRs                    map[string][]*PullRequest    // repoID -> PRs
	Snapshots              map[string]PRSnapshot        // "repoID#num" -> snapshot
	Reviews                map[string][]PublishedReviewReceipt
	SimulatePushTimeout    bool // accepts push remotely, then returns timeout error!
	SimulatePRTimeout      bool // creates PR remotely, then returns timeout error!
	SimulateReviewTimeout  bool
	clock                  workflow.Clock
}

// NewMockGitProvider creates a deterministic MockGitProvider.
func NewMockGitProvider(providerName string, clock workflow.Clock) *MockGitProvider {
	if providerName == "" {
		providerName = "github"
	}
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &MockGitProvider{
		ProviderName: providerName,
		Repos:        make(map[string]RepositoryMeta),
		Refs:         make(map[string]map[string]string),
		PRs:          make(map[string][]*PullRequest),
		Snapshots:    make(map[string]PRSnapshot),
		Reviews:      make(map[string][]PublishedReviewReceipt),
		clock:        clock,
	}
}

func (m *MockGitProvider) Name() string { return m.ProviderName }

func (m *MockGitProvider) SeedRepo(meta RepositoryMeta, defaultBranchSHA string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Repos[meta.ImmutableID] = meta
	if m.Refs[meta.ImmutableID] == nil {
		m.Refs[meta.ImmutableID] = make(map[string]string)
	}
	m.Refs[meta.ImmutableID]["refs/heads/"+meta.Protection.DefaultBranch] = defaultBranchSHA
}

func (m *MockGitProvider) GetRepository(_ context.Context, repoImmutableID string) (RepositoryMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.Repos[repoImmutableID]
	if !ok {
		return RepositoryMeta{}, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("repository %q not found", repoImmutableID))
	}
	return r, nil
}

func (m *MockGitProvider) GetRefSHA(_ context.Context, repoImmutableID, ref string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.Repos[repoImmutableID]; !ok {
		return "", false, workflow.NewError(workflow.ErrCodeNotFound, "repository not found")
	}
	sha, exists := m.Refs[repoImmutableID][ref]
	return sha, exists, nil
}

func (m *MockGitProvider) PushBranch(_ context.Context, repoImmutableID, targetRef, expectedOldSHA string, commit CommitSpec) (PushResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.Repos[repoImmutableID]; !ok {
		return PushResult{}, workflow.NewError(workflow.ErrCodeNotFound, "repository not found")
	}
	if m.Refs[repoImmutableID] == nil {
		m.Refs[repoImmutableID] = make(map[string]string)
	}
	curSHA := m.Refs[repoImmutableID][targetRef]
	if expectedOldSHA != curSHA {
		return PushResult{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("remote ref %s expected old SHA %q, actual %q", targetRef, expectedOldSHA, curSHA))
	}
	newSHA := computeCommitSHA(commit)
	m.Refs[repoImmutableID][targetRef] = newSHA

	res := PushResult{
		RepoImmutableID: repoImmutableID,
		RemoteRef:       targetRef,
		OldSHA:          curSHA,
		CommitSHA:       newSHA,
		RequestID:       "req-" + newSHA[:8],
		PushedAt:        m.clock.Now().UTC(),
	}
	if m.SimulatePushTimeout {
		m.SimulatePushTimeout = false
		return PushResult{}, workflow.NewError(workflow.ErrCodeDeadlineExceeded, "network timeout after provider accepted push")
	}
	return res, nil
}

func (m *MockGitProvider) CreatePullRequest(_ context.Context, req PRCreateRequest) (PullRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	repo, ok := m.Repos[req.RepoImmutableID]
	if !ok {
		return PullRequest{}, workflow.NewError(workflow.ErrCodeNotFound, "repository not found")
	}
	num := len(m.PRs[req.RepoImmutableID]) + 1
	now := m.clock.Now().UTC()
	pr := &PullRequest{
		Number:            num,
		RepoImmutableID:   req.RepoImmutableID,
		Title:             req.Title,
		Body:              req.Body,
		State:             "open",
		Draft:             req.Draft,
		HeadBranch:        req.HeadBranch,
		BaseBranch:        req.BaseBranch,
		HeadSHA:           req.HeadSHA,
		BaseSHA:           m.Refs[req.RepoImmutableID]["refs/heads/"+req.BaseBranch],
		URL:               fmt.Sprintf("%s/%s/%s/pull/%d", strings.TrimRight(repo.Origin, "/"), repo.Owner, repo.Name, num),
		AuthorLogin:       "lma-bot",
		CorrelationMarker: req.CorrelationMarker,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	m.PRs[req.RepoImmutableID] = append(m.PRs[req.RepoImmutableID], pr)
	if m.SimulatePRTimeout {
		m.SimulatePRTimeout = false
		return PullRequest{}, workflow.NewError(workflow.ErrCodeDeadlineExceeded, "network timeout after provider created PR")
	}
	return *pr, nil
}

func (m *MockGitProvider) FindPullRequestByMarker(_ context.Context, repoImmutableID, correlationMarker string) (*PullRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, pr := range m.PRs[repoImmutableID] {
		if pr.CorrelationMarker == correlationMarker {
			cp := *pr
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *MockGitProvider) SeedPRSnapshot(snap PRSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := fmt.Sprintf("%s#%d", snap.Repo.ImmutableID, snap.PR.Number)
	m.Snapshots[key] = snap
}

func (m *MockGitProvider) GetPRSnapshot(_ context.Context, repoImmutableID string, prNumber int) (PRSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := fmt.Sprintf("%s#%d", repoImmutableID, prNumber)
	snap, ok := m.Snapshots[key]
	if !ok {
		return PRSnapshot{}, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("PR snapshot %s not found", key))
	}
	return snap, nil
}

func (m *MockGitProvider) PublishReview(_ context.Context, req PublishReviewRequest) (PublishedReviewReceipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.ToUpper(strings.TrimSpace(req.Event)) != "COMMENT" {
		return PublishedReviewReceipt{}, workflow.NewError(workflow.ErrCodeForbidden, "only COMMENT review publication is permitted")
	}
	key := fmt.Sprintf("%s#%d", req.RepoImmutableID, req.PRNumber)
	rec := PublishedReviewReceipt{
		ReviewID:          fmt.Sprintf("rev-%d", len(m.Reviews[key])+1),
		PRNumber:          req.PRNumber,
		CommitSHA:         req.CommitSHA,
		Event:             "COMMENT",
		CommentCount:      len(req.Comments),
		CorrelationMarker: req.CorrelationMarker,
		PublishedAt:       m.clock.Now().UTC(),
	}
	m.Reviews[key] = append(m.Reviews[key], rec)
	if m.SimulateReviewTimeout {
		m.SimulateReviewTimeout = false
		return PublishedReviewReceipt{}, workflow.NewError(workflow.ErrCodeDeadlineExceeded, "timeout after provider accepted review")
	}
	return rec, nil
}

func (m *MockGitProvider) FindReviewByMarker(_ context.Context, repoImmutableID string, prNumber int, correlationMarker string) (*PublishedReviewReceipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := fmt.Sprintf("%s#%d", repoImmutableID, prNumber)
	for _, r := range m.Reviews[key] {
		if r.CorrelationMarker == correlationMarker {
			cp := r
			return &cp, nil
		}
	}
	return nil, nil
}

// BrokerAdapter bridges a GitProvider to broker.CredentialBroker so raw
// credentials are never passed to workflow stages or sandboxes.
type BrokerAdapter struct {
	Provider GitProvider
}

func (a BrokerAdapter) ProviderName() string { return a.Provider.Name() }

func (a BrokerAdapter) Execute(ctx context.Context, req broker.BrokerUseRequest, _ []byte) (json.RawMessage, error) {
	switch req.Operation {
	case "git.repo.inspect":
		meta, err := a.Provider.GetRepository(ctx, req.TargetID)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(meta)
		return b, nil
	default:
		return nil, workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("unsupported broker git operation %q", req.Operation))
	}
}

func computeCommitSHA(c CommitSpec) string {
	h := sha256.New()
	h.Write([]byte(c.BaseSHA))
	h.Write([]byte{0})
	h.Write([]byte(c.TreeHash))
	h.Write([]byte{0})
	h.Write([]byte(c.Message))
	keys := make([]string, 0, len(c.Files))
	for k := range c.Files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write(c.Files[k])
	}
	return hex.EncodeToString(h.Sum(nil))[:40]
}
