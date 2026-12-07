package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

// Checkpoint is an immutable, integrity-checked recovery snapshot referencing
// only durable IDs, hashes, task statuses, budget usage, and event cursor.
// It NEVER serializes live goroutines, raw auth credentials, or chat histories.
type Checkpoint struct {
	SchemaVersion       string                         `json:"schema_version"`
	ID                  string                         `json:"id"`
	RunID               string                         `json:"run_id"`
	ProjectID           string                         `json:"project_id"`
	PlanRevision        int                            `json:"plan_revision"`
	RunStatus           workflow.RunStatus             `json:"run_status"`
	StorageMode         workflow.StorageMode           `json:"storage_mode"`
	StorageConnectorID  string                         `json:"storage_connector_id,omitempty"`
	EffectivePolicyHash string                         `json:"effective_policy_hash"`
	AcceptedOutputs     map[string]workflow.OutputRef  `json:"accepted_outputs,omitempty"`
	TaskStatuses        map[string]workflow.TaskStatus `json:"task_statuses,omitempty"`
	BudgetUsage         workflow.BudgetUsage           `json:"budget_usage"`
	EventCursor         int64                          `json:"event_cursor"`
	Reason              string                         `json:"reason"`
	CreatedAt           time.Time                      `json:"created_at"`
	IntegrityHash       string                         `json:"integrity_hash"`
}

// ComputeIntegrityHash hashes the canonical checkpoint body (excluding IntegrityHash).
func (c Checkpoint) ComputeIntegrityHash() (string, error) {
	cp := c
	cp.IntegrityHash = ""
	b, err := json.Marshal(cp)
	if err != nil {
		return "", workflow.WrapError(workflow.ErrCodeInternal, "failed to marshal checkpoint", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Verify checks schema version and SHA-256 integrity hash fail-closed.
func (c Checkpoint) Verify() error {
	if c.SchemaVersion != workflow.SchemaVersion {
		return workflow.NewError(workflow.ErrCodeUnsupportedVersion, fmt.Sprintf("unsupported checkpoint schema version %q", c.SchemaVersion))
	}
	if c.IntegrityHash == "" {
		return workflow.NewError(workflow.ErrCodeValidationFailed, "checkpoint missing integrity_hash")
	}
	expected, err := c.ComputeIntegrityHash()
	if err != nil {
		return err
	}
	if expected != c.IntegrityHash {
		return workflow.NewError(workflow.ErrCodeValidationFailed, "checkpoint integrity hash mismatch (corrupted checkpoint)")
	}
	return nil
}

// CheckpointStore stores project-scoped checkpoints safely across concurrent pods.
type CheckpointStore struct {
	mu      sync.RWMutex
	byRun   map[string][]Checkpoint // key: projectID:runID
}

// NewCheckpointStore creates an in-memory CheckpointStore.
func NewCheckpointStore() *CheckpointStore {
	return &CheckpointStore{
		byRun: make(map[string][]Checkpoint),
	}
}

// Save seals and stores a checkpoint.
func (s *CheckpointStore) Save(cp Checkpoint) (Checkpoint, error) {
	if cp.SchemaVersion == "" {
		cp.SchemaVersion = workflow.SchemaVersion
	}
	if cp.ID == "" {
		cp.ID = "chk-" + uuid.NewString()
	}
	hash, err := cp.ComputeIntegrityHash()
	if err != nil {
		return Checkpoint{}, err
	}
	cp.IntegrityHash = hash

	key := cp.ProjectID + ":" + cp.RunID
	s.mu.Lock()
	s.byRun[key] = append(s.byRun[key], cp)
	s.mu.Unlock()
	return cp, nil
}

// Latest returns the most recent verified checkpoint for (projectID, runID).
func (s *CheckpointStore) Latest(projectID, runID string) (Checkpoint, bool, error) {
	key := projectID + ":" + runID
	s.mu.RLock()
	list := s.byRun[key]
	if len(list) == 0 {
		s.mu.RUnlock()
		return Checkpoint{}, false, nil
	}
	cp := list[len(list)-1]
	s.mu.RUnlock()
	if err := cp.Verify(); err != nil {
		return Checkpoint{}, true, err
	}
	return cp, true, nil
}

// CorruptForTest mutates the latest checkpoint's stored hash to simulate storage corruption.
func (s *CheckpointStore) CorruptForTest(projectID, runID string) {
	key := projectID + ":" + runID
	s.mu.Lock()
	defer s.mu.Unlock()
	if list := s.byRun[key]; len(list) > 0 {
		list[len(list)-1].IntegrityHash = "corrupted-hash"
		s.byRun[key] = list
	}
}
