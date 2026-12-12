package security

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

// ApprovalState tracks the lifecycle of a single-use execution approval.
type ApprovalState string

const (
	ApprovalPending  ApprovalState = "pending"
	ApprovalApproved ApprovalState = "approved"
	ApprovalDenied   ApprovalState = "denied"
	ApprovalConsumed ApprovalState = "consumed"
	ApprovalExpired  ApprovalState = "expired"
)

// ApprovalBinding cryptographically ties an approval to the exact execution
// parameters. Changing ANY bound field invalidates the approval.
type ApprovalBinding struct {
	PrincipalID        string `json:"principal_id"`
	ProjectID          string `json:"project_id"`
	RunID              string `json:"run_id"`
	TaskID             string `json:"task_id"`
	AttemptID          string `json:"attempt_id"`
	CapabilityID       string `json:"capability_id"`
	CapabilityVersion  string `json:"capability_version"`
	NormalizedArgsHash string `json:"normalized_args_hash"`
	Target             string `json:"target,omitempty"`
	PolicyRevision     int    `json:"policy_revision"`
}

// ComputeArgsHash canonicalizes JSON arguments into a deterministic SHA-256 hex digest.
func ComputeArgsHash(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		sum := sha256.Sum256([]byte("{}"))
		return hex.EncodeToString(sum[:]), nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", workflow.WrapError(workflow.ErrCodeInvalidArguments, "arguments must be valid JSON", err)
	}
	canon, err := json.Marshal(v)
	if err != nil {
		return "", workflow.WrapError(workflow.ErrCodeInvalidArguments, "failed to canonicalize arguments", err)
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

// ApprovalRecord is a single-use, expiring, server-owned approval grant.
// Models can NEVER forge or self-approve an ApprovalRecord.
type ApprovalRecord struct {
	ID         string          `json:"id"`
	Binding    ApprovalBinding `json:"binding"`
	Reason     string          `json:"reason"`
	State      ApprovalState   `json:"state"`
	ApprovedBy string          `json:"approved_by,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	ExpiresAt  time.Time       `json:"expires_at"`
	DecidedAt  *time.Time      `json:"decided_at,omitempty"`
	ConsumedAt *time.Time      `json:"consumed_at,omitempty"`
}

// ApprovalStore manages single-use, expiring execution approvals safely across
// concurrent workers/replicas.
type ApprovalStore struct {
	mu      sync.Mutex
	clock   workflow.Clock
	records map[string]ApprovalRecord
	db      *sql.DB
}

// NewApprovalStore creates an ApprovalStore.
func NewApprovalStore(clock workflow.Clock) *ApprovalStore {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &ApprovalStore{
		clock:   clock,
		records: make(map[string]ApprovalRecord),
	}
}

// NewSQLApprovalStore uses the shared database for approval decisions.
func NewSQLApprovalStore(db *sql.DB, clock workflow.Clock) *ApprovalStore {
	s := NewApprovalStore(clock)
	s.db = db
	return s
}

// Request creates a pending approval bound to exact execution parameters.
func (s *ApprovalStore) Request(binding ApprovalBinding, reason string, ttl time.Duration) (ApprovalRecord, error) {
	if s.db != nil {
		return s.requestSQL(context.Background(), binding, reason, ttl)
	}
	if binding.PrincipalID == "" || binding.ProjectID == "" || binding.RunID == "" || binding.TaskID == "" || binding.CapabilityID == "" {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeInvalidContract, "approval binding missing required fields")
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	now := s.clock.Now().UTC()
	rec := ApprovalRecord{
		ID:        "apr-" + uuid.NewString(),
		Binding:   binding,
		Reason:    reason,
		State:     ApprovalPending,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	s.mu.Lock()
	s.records[rec.ID] = rec
	s.mu.Unlock()
	return rec, nil
}

// ListPending returns only unexpired approvals bound to the exact run and
// principal. It does not expose normalized argument hashes or other scopes.
func (s *ApprovalStore) ListPending(projectID, runID, principalID string) []ApprovalRecord {
	if s.db != nil {
		out, _ := s.listPendingSQL(context.Background(), projectID, runID, principalID)
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now().UTC()
	out := make([]ApprovalRecord, 0)
	for _, rec := range s.records {
		if rec.State == ApprovalPending && now.Before(rec.ExpiresAt) && rec.Binding.ProjectID == projectID && rec.Binding.RunID == runID && rec.Binding.PrincipalID == principalID {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// ListPendingContext returns pending approvals and reports storage failures.
func (s *ApprovalStore) ListPendingContext(ctx context.Context, projectID, runID, principalID string) ([]ApprovalRecord, error) {
	if s.db != nil {
		return s.listPendingSQL(ctx, projectID, runID, principalID)
	}
	return s.ListPending(projectID, runID, principalID), nil
}

// ListForRun includes decided and expired approvals for the authenticated
// principal without exposing approvals from other projects or runs.
func (s *ApprovalStore) ListForRun(ctx context.Context, projectID, runID, principalID string) ([]ApprovalRecord, error) {
	if s.db != nil {
		return s.listForRunSQL(ctx, projectID, runID, principalID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ApprovalRecord, 0)
	for _, rec := range s.records {
		if rec.Binding.ProjectID == projectID && rec.Binding.RunID == runID && rec.Binding.PrincipalID == principalID {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// FindForTask returns the approval bound to a task, including decided states.
func (s *ApprovalStore) FindForTask(ctx context.Context, projectID, runID, taskID string) (ApprovalRecord, bool, error) {
	if s.db != nil {
		return s.approvalByTaskSQL(ctx, projectID, runID, taskID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.records {
		if rec.Binding.ProjectID == projectID && rec.Binding.RunID == runID && rec.Binding.TaskID == taskID {
			return rec, true, nil
		}
	}
	return ApprovalRecord{}, false, nil
}

// FindForRun returns an approval only within the caller's project, run and
// principal scope, including records that have already been decided.
func (s *ApprovalStore) FindForRun(ctx context.Context, projectID, runID, principalID, approvalID string) (ApprovalRecord, bool, error) {
	if s.db != nil {
		return s.approvalForRunSQL(ctx, projectID, runID, principalID, approvalID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[approvalID]
	if !ok || rec.Binding.ProjectID != projectID || rec.Binding.RunID != runID || rec.Binding.PrincipalID != principalID {
		return ApprovalRecord{}, false, nil
	}
	return rec, true, nil
}

// Decide records an explicit human/authorized principal approval or denial.
func (s *ApprovalStore) Decide(approvalID, deciderPrincipalID string, approve bool) (ApprovalRecord, error) {
	if s.db != nil {
		return s.decideSQL(context.Background(), approvalID, deciderPrincipalID, approve)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[approvalID]
	if !ok {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeNotFound, "approval record not found")
	}
	now := s.clock.Now().UTC()
	if now.After(rec.ExpiresAt) {
		rec.State = ApprovalExpired
		s.records[approvalID] = rec
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval request has expired")
	}
	if rec.State != ApprovalPending {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("approval is already %q", rec.State))
	}
	if deciderPrincipalID == "" || deciderPrincipalID != rec.Binding.PrincipalID {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeForbidden, "only the authorized principal may decide this approval")
	}
	rec.ApprovedBy = deciderPrincipalID
	rec.DecidedAt = &now
	if approve {
		rec.State = ApprovalApproved
	} else {
		rec.State = ApprovalDenied
	}
	s.records[approvalID] = rec
	return rec, nil
}

// Consume atomically verifies and consumes a single-use approval.
// Any mismatch in binding, expiration, or prior consumption fails closed.
func (s *ApprovalStore) Consume(ctx context.Context, approvalID string, expected ApprovalBinding) (ApprovalRecord, error) {
	if s.db != nil {
		return s.consumeSQL(ctx, approvalID, expected)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[approvalID]
	if !ok {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval not found")
	}
	now := s.clock.Now().UTC()
	if now.After(rec.ExpiresAt) {
		if rec.State == ApprovalPending || rec.State == ApprovalApproved {
			rec.State = ApprovalExpired
			s.records[approvalID] = rec
		}
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval expired")
	}
	if rec.State == ApprovalConsumed {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval has already been consumed (single-use)")
	}
	if rec.State != ApprovalApproved {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeApprovalInvalid, fmt.Sprintf("approval is not approved (state=%s)", rec.State))
	}
	if rec.Binding != expected {
		return ApprovalRecord{}, workflow.NewError(workflow.ErrCodeApprovalInvalid, "approval binding mismatch (arguments, target, version, scope, or policy changed)")
	}
	rec.State = ApprovalConsumed
	rec.ConsumedAt = &now
	s.records[approvalID] = rec
	return rec, nil
}

// ExpireStale marks all expired pending/approved records as expired and returns the count.
func (s *ApprovalStore) ExpireStale() int {
	if s.db != nil {
		count, _ := s.expireStaleSQL(context.Background())
		return count
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now().UTC()
	count := 0
	for id, rec := range s.records {
		if (rec.State == ApprovalPending || rec.State == ApprovalApproved) && now.After(rec.ExpiresAt) {
			rec.State = ApprovalExpired
			s.records[id] = rec
			count++
		}
	}
	return count
}
