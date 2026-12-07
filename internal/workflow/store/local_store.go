package store

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/workflow"
)

const (
	localWorkflowEncMagic  = "LMAWFNC1"
	localWorkflowDBFile    = "lma-workflows.db"
	localWorkflowLockFile  = "workflow-writer.lock"
)

type localWorkflowSnapshot struct {
	SchemaVersion    int                                         `json:"schema_version"`
	WriterGeneration int64                                       `json:"writer_generation"`
	UpdatedAt        time.Time                                   `json:"updated_at"`
	NextSequence     int64                                       `json:"next_sequence"`
	Runs             map[string]workflow.Run                     `json:"runs"`
	Idempotency      map[string]string                           `json:"idempotency"`
	Plans            map[string]map[int]workflow.PlanRevision    `json:"plans"`
	Tasks            map[string]map[string]taskRecord            `json:"tasks"`
	Attempts         map[string]map[string]workflow.TaskAttempt  `json:"attempts"`
	Payloads         map[string]storedPayload                    `json:"payloads"`
	Events           map[string][]workflow.OutboxEvent           `json:"events"`
}

// LocalStore is a single-writer, atomic-flush, optionally AES-256-GCM encrypted
// local workflow store residing on the user's device. Private run objectives,
// plans, outputs, payloads, and events remain strictly local and never spill
// into hosted MySQL.
type LocalStore struct {
	mu               sync.Mutex
	storageDir       string
	dbPath           string
	lockPath         string
	encKey           []byte
	writerGeneration int64
	mem              *MemoryStore
	closed           bool
}

// OpenLocalStore opens or creates an encrypted-capable local workflow store.
func OpenLocalStore(storageDir string, encKey []byte) (*LocalStore, error) {
	if storageDir == "" {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "storageDir is required")
	}
	if len(encKey) != 0 && len(encKey) != 32 {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "encryption key must be 32 bytes")
	}
	if err := os.MkdirAll(storageDir, 0700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(storageDir, localWorkflowLockFile)
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		if os.IsExist(err) {
			return nil, workflow.NewError(workflow.ErrCodeConflict, "local workflow store is locked by another writer")
		}
		return nil, err
	}
	_, _ = fmt.Fprintf(lf, "pid=%d\nopened_at=%s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
	_ = lf.Close()

	var keyCopy []byte
	if len(encKey) == 32 {
		keyCopy = append([]byte(nil), encKey...)
	}
	ls := &LocalStore{
		storageDir: storageDir,
		dbPath:     filepath.Join(storageDir, localWorkflowDBFile),
		lockPath:   lockPath,
		encKey:     keyCopy,
		mem:        NewMemoryStore(),
	}
	if err := ls.loadLocked(); err != nil {
		_ = os.Remove(lockPath)
		return nil, err
	}
	ls.writerGeneration++
	if err := ls.flushLocked(); err != nil {
		_ = os.Remove(lockPath)
		return nil, err
	}
	return ls, nil
}

func (ls *LocalStore) Close() error {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return nil
	}
	ls.closed = true
	return os.Remove(ls.lockPath)
}

func (ls *LocalStore) WriterGeneration() int64 {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.writerGeneration
}

func (ls *LocalStore) Encrypted() bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return len(ls.encKey) == 32
}

// NegotiateWorkflowCapability verifies that a remote data connector supports
// workflow persistence at the required schema version. Older connectors fail
// explicitly rather than falling back to hosted storage.
func NegotiateWorkflowCapability(cap *tunnel.DataCapability) error {
	if cap == nil || !cap.Healthy {
		return workflow.NewError(workflow.ErrCodeStorageOffline, "local data connector is offline or unhealthy")
	}
	if cap.WorkflowSchemaVersion < WorkflowStoreSchemaVersion {
		return workflow.NewError(
			workflow.ErrCodeProtocolUnsupported,
			fmt.Sprintf("local data connector does not support workflow schema version %d (advertised %d); upgrade connector before using durable local Work", WorkflowStoreSchemaVersion, cap.WorkflowSchemaVersion),
		)
	}
	if cap.WorkflowSchemaVersion > WorkflowStoreSchemaVersion {
		return workflow.NewError(
			workflow.ErrCodeUnsupportedVersion,
			fmt.Sprintf("local data connector advertises newer workflow schema version %d than server supports (%d)", cap.WorkflowSchemaVersion, WorkflowStoreSchemaVersion),
		)
	}
	return nil
}

func (ls *LocalStore) loadLocked() error {
	raw, err := os.ReadFile(ls.dbPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	plain, err := decryptWorkflowBytes(raw, ls.encKey)
	if err != nil {
		return err
	}
	var snap localWorkflowSnapshot
	if err := json.Unmarshal(plain, &snap); err != nil {
		return workflow.WrapError(workflow.ErrCodeInternal, "corrupted local workflow store", err)
	}
	if snap.SchemaVersion > WorkflowStoreSchemaVersion {
		return workflow.NewError(workflow.ErrCodeUnsupportedVersion, fmt.Sprintf("local workflow schema version %d is newer than supported %d", snap.SchemaVersion, WorkflowStoreSchemaVersion))
	}
	ls.writerGeneration = snap.WriterGeneration
	ls.mem = NewMemoryStore()
	if snap.NextSequence > 0 {
		ls.mem.nextSequence = snap.NextSequence
	}
	if snap.Runs != nil {
		ls.mem.runs = snap.Runs
	}
	if snap.Idempotency != nil {
		ls.mem.idempotency = snap.Idempotency
	}
	if snap.Plans != nil {
		ls.mem.plans = snap.Plans
	}
	if snap.Tasks != nil {
		ls.mem.tasks = snap.Tasks
	}
	if snap.Attempts != nil {
		ls.mem.attempts = snap.Attempts
	}
	if snap.Payloads != nil {
		ls.mem.payloads = snap.Payloads
	}
	if snap.Events != nil {
		ls.mem.events = snap.Events
	}
	return nil
}

func (ls *LocalStore) flushLocked() error {
	ls.mem.mu.RLock()
	snap := localWorkflowSnapshot{
		SchemaVersion:    WorkflowStoreSchemaVersion,
		WriterGeneration: ls.writerGeneration,
		UpdatedAt:        time.Now().UTC(),
		NextSequence:     ls.mem.nextSequence,
		Runs:             ls.mem.runs,
		Idempotency:      ls.mem.idempotency,
		Plans:            ls.mem.plans,
		Tasks:            ls.mem.tasks,
		Attempts:         ls.mem.attempts,
		Payloads:         ls.mem.payloads,
		Events:           ls.mem.events,
	}
	raw, err := json.Marshal(snap)
	ls.mem.mu.RUnlock()
	if err != nil {
		return err
	}
	out, err := encryptWorkflowBytes(raw, ls.encKey)
	if err != nil {
		return err
	}
	tmp := ls.dbPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(out); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, ls.dbPath)
}

func encryptWorkflowBytes(plain, key []byte) ([]byte, error) {
	if len(key) == 0 {
		return plain, nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plain, nil)
	buf := make([]byte, 0, len(localWorkflowEncMagic)+len(nonce)+len(ct))
	buf = append(buf, []byte(localWorkflowEncMagic)...)
	buf = append(buf, nonce...)
	buf = append(buf, ct...)
	return buf, nil
}

func decryptWorkflowBytes(raw, key []byte) ([]byte, error) {
	if bytes.HasPrefix(raw, []byte(localWorkflowEncMagic)) {
		if len(key) != 32 {
			return nil, workflow.NewError(workflow.ErrCodeUnauthorized, "encrypted local workflow store requires 32-byte key")
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		payload := raw[len(localWorkflowEncMagic):]
		if len(payload) < gcm.NonceSize() {
			return nil, workflow.NewError(workflow.ErrCodeInternal, "corrupted encrypted local workflow store")
		}
		nonce := payload[:gcm.NonceSize()]
		ct := payload[gcm.NonceSize():]
		plain, err := gcm.Open(nil, nonce, ct, nil)
		if err != nil {
			return nil, workflow.WrapError(workflow.ErrCodeUnauthorized, "failed to decrypt local workflow store", err)
		}
		return plain, nil
	}
	return raw, nil
}

// RunStore methods delegating to mem and atomically flushing on every mutation.

func (ls *LocalStore) CreateRun(ctx context.Context, run workflow.Run, initialPlan *workflow.PlanRevision) (workflow.Run, bool, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.Run{}, false, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	res, created, err := ls.mem.CreateRun(ctx, run, initialPlan)
	if err != nil || !created {
		return res, created, err
	}
	if err := ls.flushLocked(); err != nil {
		return workflow.Run{}, false, err
	}
	return res, created, nil
}

func (ls *LocalStore) GetRun(ctx context.Context, projectID, runID string) (workflow.Run, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	return ls.mem.GetRun(ctx, projectID, runID)
}

func (ls *LocalStore) ListRuns(ctx context.Context, filter workflow.ListRunsFilter) ([]workflow.Run, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return nil, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	return ls.mem.ListRuns(ctx, filter)
}

func (ls *LocalStore) TransitionRun(ctx context.Context, projectID, runID string, expectedVersion int64, next workflow.Run, event *workflow.OutboxEvent) (workflow.Run, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	res, err := ls.mem.TransitionRun(ctx, projectID, runID, expectedVersion, next, event)
	if err != nil {
		return workflow.Run{}, err
	}
	if err := ls.flushLocked(); err != nil {
		return workflow.Run{}, err
	}
	return res, nil
}

func (ls *LocalStore) SavePlanRevision(ctx context.Context, projectID string, plan workflow.PlanRevision, expectedRunVersion int64) (workflow.Run, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.Run{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	res, err := ls.mem.SavePlanRevision(ctx, projectID, plan, expectedRunVersion)
	if err != nil {
		return workflow.Run{}, err
	}
	if err := ls.flushLocked(); err != nil {
		return workflow.Run{}, err
	}
	return res, nil
}

func (ls *LocalStore) GetPlanRevision(ctx context.Context, projectID, runID string, revision int) (workflow.PlanRevision, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.PlanRevision{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	return ls.mem.GetPlanRevision(ctx, projectID, runID, revision)
}

func (ls *LocalStore) ListTaskStates(ctx context.Context, projectID, runID string) ([]workflow.TaskState, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return nil, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	return ls.mem.ListTaskStates(ctx, projectID, runID)
}

func (ls *LocalStore) LeaseTaskAttempt(ctx context.Context, projectID, runID, taskID string, planRevision int, workerID string, attemptID string, now time.Time) (workflow.TaskAttempt, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	res, err := ls.mem.LeaseTaskAttempt(ctx, projectID, runID, taskID, planRevision, workerID, attemptID, now)
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	if err := ls.flushLocked(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	return res, nil
}

func (ls *LocalStore) UpdateAttemptStatus(ctx context.Context, projectID, runID, attemptID string, leaseEpoch int64, nextStatus workflow.AttemptStatus, taskStatus workflow.TaskStatus, errCode workflow.ErrorCode, errMsg string, now time.Time) (workflow.TaskAttempt, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	res, err := ls.mem.UpdateAttemptStatus(ctx, projectID, runID, attemptID, leaseEpoch, nextStatus, taskStatus, errCode, errMsg, now)
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	if err := ls.flushLocked(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	return res, nil
}

func (ls *LocalStore) StagePayload(ctx context.Context, rec workflow.PayloadRecord, data []byte) (workflow.PayloadRecord, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.PayloadRecord{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	res, err := ls.mem.StagePayload(ctx, rec, data)
	if err != nil {
		return workflow.PayloadRecord{}, err
	}
	if err := ls.flushLocked(); err != nil {
		return workflow.PayloadRecord{}, err
	}
	return res, nil
}

func (ls *LocalStore) ReadPayload(ctx context.Context, projectID, payloadID string, allowStaged bool) (workflow.PayloadRecord, []byte, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.PayloadRecord{}, nil, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	return ls.mem.ReadPayload(ctx, projectID, payloadID, allowStaged)
}

func (ls *LocalStore) CommitAttemptAcceptance(ctx context.Context, projectID string, attempt workflow.TaskAttempt, event *workflow.OutboxEvent) (workflow.TaskAttempt, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.TaskAttempt{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	res, err := ls.mem.CommitAttemptAcceptance(ctx, projectID, attempt, event)
	if err != nil {
		return workflow.TaskAttempt{}, err
	}
	if err := ls.flushLocked(); err != nil {
		return workflow.TaskAttempt{}, err
	}
	return res, nil
}

func (ls *LocalStore) SkipTask(ctx context.Context, projectID, runID, taskID string, reason string, now time.Time) (workflow.TaskState, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.TaskState{}, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	res, err := ls.mem.SkipTask(ctx, projectID, runID, taskID, reason, now)
	if err != nil {
		return workflow.TaskState{}, err
	}
	if err := ls.flushLocked(); err != nil {
		return workflow.TaskState{}, err
	}
	return res, nil
}

func (ls *LocalStore) ListAttempts(ctx context.Context, projectID, runID, taskID string) ([]workflow.TaskAttempt, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return nil, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	return ls.mem.ListAttempts(ctx, projectID, runID, taskID)
}

func (ls *LocalStore) ListEvents(ctx context.Context, projectID, runID string, afterSequence int64, limit int) ([]workflow.OutboxEvent, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return nil, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	return ls.mem.ListEvents(ctx, projectID, runID, afterSequence, limit)
}

func (ls *LocalStore) DeleteRun(ctx context.Context, projectID, runID string) error {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	if err := ls.mem.DeleteRun(ctx, projectID, runID); err != nil {
		return err
	}
	return ls.flushLocked()
}

func (ls *LocalStore) CleanupStagedOrphans(ctx context.Context, projectID string, olderThan time.Time) (int, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.closed {
		return 0, workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow store is closed")
	}
	n, err := ls.mem.CleanupStagedOrphans(ctx, projectID, olderThan)
	if err != nil || n == 0 {
		return n, err
	}
	if err := ls.flushLocked(); err != nil {
		return 0, err
	}
	return n, nil
}
