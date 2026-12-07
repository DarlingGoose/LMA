package coding

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/domains/repo"
	"github.com/google/uuid"
)

// AutonomyLevel controls what operations a coding session may perform.
// None of these imply remote Git writes or bypass exact command approvals.
type AutonomyLevel string

const (
	AutonomyReadOnly   AutonomyLevel = "read_only"
	AutonomySuggest    AutonomyLevel = "suggest"    // default: patch artifact only, no isolated tree mutation
	AutonomyImplement  AutonomyLevel = "implement"  // approved edits within isolated session
	AutonomyAutonomous AutonomyLevel = "autonomous" // bounded plan/edit/test/repair within isolated session
)

func (a AutonomyLevel) Valid() bool {
	switch a {
	case AutonomyReadOnly, AutonomySuggest, AutonomyImplement, AutonomyAutonomous:
		return true
	default:
		return false
	}
}

func (a AutonomyLevel) AllowsIsolatedWrite() bool {
	return a == AutonomyImplement || a == AutonomyAutonomous
}

// SessionStatus tracks the lifecycle state of an isolated coding session.
type SessionStatus string

const (
	SessionActive   SessionStatus = "active"
	SessionPaused   SessionStatus = "paused"
	SessionCanceled SessionStatus = "canceled"
	SessionClosed   SessionStatus = "closed"
	SessionExpired  SessionStatus = "expired"
)

// RepoIdentity uniquely identifies a repository snapshot bound to a session.
type RepoIdentity struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Origin     string `json:"origin,omitempty"`
	BaseCommit string `json:"base_commit"`
	DirtyBase  bool   `json:"dirty_base"`
}

// FileChangeOp represents a single staged file operation.
type FileChangeOp string

const (
	OpCreate FileChangeOp = "create"
	OpEdit   FileChangeOp = "edit"
	OpDelete FileChangeOp = "delete"
	OpRename FileChangeOp = "rename"
)

// FileEditRequest describes an atomic file mutation with optimistic preconditions.
type FileEditRequest struct {
	Op                      FileChangeOp `json:"op"`
	Path                    string       `json:"path"`
	NewPath                 string       `json:"new_path,omitempty"` // for OpRename
	ExpectedBaseHash        string       `json:"expected_base_hash,omitempty"`
	ExpectedSessionRevision int          `json:"expected_session_revision"`
	Content                 string       `json:"content,omitempty"`
	WorkerID                string       `json:"worker_id,omitempty"`
}

// FileEditReceipt is the verifiable receipt returned after a staged or applied edit.
type FileEditReceipt struct {
	SessionID       string       `json:"session_id"`
	Op              FileChangeOp `json:"op"`
	Path            string       `json:"path"`
	NewPath         string       `json:"new_path,omitempty"`
	Applied         bool         `json:"applied"` // false in suggest mode (patch-only)
	BaseHash        string       `json:"base_hash,omitempty"`
	NewHash         string       `json:"new_hash,omitempty"`
	SessionRevision int          `json:"session_revision"`
	UnifiedDiff     string       `json:"unified_diff"`
	WorkerID        string       `json:"worker_id,omitempty"`
	Timestamp       time.Time    `json:"timestamp"`
}

// DiffExport captures the complete canonical diff and artifact hash of a session.
type DiffExport struct {
	SessionID       string    `json:"session_id"`
	RepoIdentity    RepoIdentity `json:"repo_identity"`
	SessionRevision int       `json:"session_revision"`
	TreeHash        string    `json:"tree_hash"`
	ChangedFiles    []string  `json:"changed_files"`
	UnifiedDiff     string    `json:"unified_diff"`
	DiffHash        string    `json:"diff_hash"`
	GeneratedAt     time.Time `json:"generated_at"`
}

// AuditRecord records coding session activity without leaking file contents or secrets.
type AuditRecord struct {
	Timestamp   time.Time     `json:"timestamp"`
	SessionID   string        `json:"session_id"`
	RunID       string        `json:"run_id"`
	ProjectID   string        `json:"project_id"`
	PrincipalID string        `json:"principal_id"`
	Action      string        `json:"action"`
	Path        string        `json:"path,omitempty"`
	Revision    int           `json:"revision"`
	Allowed     bool          `json:"allowed"`
	Reason      string        `json:"reason,omitempty"`
}

// Session is an isolated, connector-side coding workspace bound to a single
// run, project, principal, connector, and pinned repository snapshot.
type Session struct {
	ID            string         `json:"id"`
	RunID         string         `json:"run_id"`
	ProjectID     string         `json:"project_id"`
	PrincipalID   string         `json:"principal_id"`
	ConnectorID   string         `json:"connector_id"`
	StorageMode   workflow.StorageMode `json:"storage_mode"`
	Autonomy      AutonomyLevel  `json:"autonomy"`
	Status        SessionStatus  `json:"status"`
	Repo          RepoIdentity   `json:"repo"`
	Revision      int            `json:"revision"`
	TreeHash      string         `json:"tree_hash"`
	WorkDir       string         `json:"-"` // never exposed to models or API
	BaseFiles     map[string][]byte `json:"-"`
	StagedPatches []FileEditReceipt `json:"staged_patches,omitempty"`
	ExpiresAt     time.Time      `json:"expires_at"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`

	// workerScopes tracks files modified per worker to detect concurrent overlap.
	workerTouched map[string]string // path -> workerID
}

// OpenSessionRequest configures a new isolated coding session.
type OpenSessionRequest struct {
	RunID         string
	Scope         workflow.Scope
	Repo          RepoIdentity
	SourceFS      fs.FS  // read-only source snapshot; original checkout is never mutated
	SourceHostDir string // optional host directory for symlink/hardlink checks; never mutated
	Autonomy      AutonomyLevel
	TTL           time.Duration
}

// SessionManager manages isolated coding sessions in a dedicated temporary root.
type SessionManager struct {
	mu       sync.Mutex
	baseDir  string
	sessions map[string]*Session
	audit    []AuditRecord
	clock    workflow.Clock
}

// NewSessionManager constructs a SessionManager rooted at baseDir (or a fresh temp dir).
func NewSessionManager(baseDir string, clock workflow.Clock) (*SessionManager, error) {
	if clock == nil {
		clock = workflow.RealClock{}
	}
	if strings.TrimSpace(baseDir) == "" {
		dir, err := os.MkdirTemp("", "lma-coding-sessions-*")
		if err != nil {
			return nil, workflow.WrapError(workflow.ErrCodeInternal, "create coding sessions root", err)
		}
		baseDir = dir
	} else {
		if err := os.MkdirAll(baseDir, 0o700); err != nil {
			return nil, workflow.WrapError(workflow.ErrCodeInternal, "ensure coding sessions root", err)
		}
	}
	return &SessionManager{
		baseDir:  baseDir,
		sessions: make(map[string]*Session),
		clock:    clock,
	}, nil
}

// Close removes all isolated session working directories managed by this manager.
func (m *SessionManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.WorkDir != "" {
			_ = os.RemoveAll(s.WorkDir)
			s.WorkDir = ""
		}
	}
	return os.RemoveAll(m.baseDir)
}

// OpenSession creates an isolated copy of permitted files from SourceFS (never
// mounting the original checkout writable and never copying .git or secrets).
func (m *SessionManager) OpenSession(req OpenSessionRequest) (*Session, error) {
	if strings.TrimSpace(req.RunID) == "" || strings.TrimSpace(req.Scope.ProjectID) == "" || strings.TrimSpace(req.Scope.PrincipalID) == "" {
		return nil, workflow.FieldError(workflow.ErrCodeInvalidContract, "session", "run_id, project_id, and principal_id are required")
	}
	if req.SourceFS == nil {
		return nil, workflow.FieldError(workflow.ErrCodeInvalidContract, "source_fs", "source filesystem is required")
	}
	autonomy := req.Autonomy
	if autonomy == "" {
		autonomy = AutonomySuggest
	}
	if !autonomy.Valid() {
		return nil, workflow.FieldError(workflow.ErrCodeInvalidContract, "autonomy", fmt.Sprintf("invalid autonomy level %q", autonomy))
	}
	if strings.TrimSpace(req.Repo.ID) == "" {
		return nil, workflow.FieldError(workflow.ErrCodeInvalidContract, "repo.id", "immutable repository id is required")
	}
	if strings.TrimSpace(req.Repo.BaseCommit) == "" {
		return nil, workflow.FieldError(workflow.ErrCodeInvalidContract, "repo.base_commit", "pinned base_commit is required")
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}

	sessionID := "csess_" + uuid.NewString()[:12]
	workDir := filepath.Join(m.baseDir, sessionID)
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return nil, workflow.WrapError(workflow.ErrCodeInternal, "create isolated session workdir", err)
	}

	baseFiles := make(map[string][]byte)
	lowerSeen := make(map[string]string)

	walkErr := fs.WalkDir(req.SourceFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("symlink %q rejected in isolated session", p))
		}
		if excluded, _ := IsPathForbiddenForCoding(p, false); excluded {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		// Reject case/normalization collisions.
		norm := strings.ToLower(p)
		if prev, exists := lowerSeen[norm]; exists && prev != p {
			return workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("case collision between %q and %q", prev, p))
		}
		lowerSeen[norm] = p

		data, rerr := fs.ReadFile(req.SourceFS, p)
		if rerr != nil {
			return rerr
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			// Skip binary files from editable copy; handled explicitly.
			return nil
		}
		dst := filepath.Join(workDir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			return err
		}
		cp := make([]byte, len(data))
		copy(cp, data)
		baseFiles[p] = cp
		return nil
	})
	if walkErr != nil {
		_ = os.RemoveAll(workDir)
		return nil, walkErr
	}

	now := m.clock.Now().UTC()
	treeHash := computeTreeHash(baseFiles)
	sess := &Session{
		ID:            sessionID,
		RunID:         req.RunID,
		ProjectID:     req.Scope.ProjectID,
		PrincipalID:   req.Scope.PrincipalID,
		ConnectorID:   req.Scope.StorageConnectorID,
		StorageMode:   req.Scope.StorageMode,
		Autonomy:      autonomy,
		Status:        SessionActive,
		Repo:          req.Repo,
		Revision:      1,
		TreeHash:      treeHash,
		WorkDir:       workDir,
		BaseFiles:     baseFiles,
		ExpiresAt:     now.Add(ttl),
		CreatedAt:     now,
		UpdatedAt:     now,
		workerTouched: make(map[string]string),
	}

	m.mu.Lock()
	m.sessions[sessionID] = sess
	m.recordAuditLocked(sess, "session.open", "", true, "opened isolated session")
	m.mu.Unlock()

	return cloneSessionMeta(sess), nil
}

// GetSession returns session metadata after verifying project & principal ownership.
func (m *SessionManager) GetSession(scope workflow.Scope, sessionID string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, err := m.lookupAuthorizedLocked(scope, sessionID)
	if err != nil {
		return nil, err
	}
	return cloneSessionMeta(sess), nil
}

// ApplyEdit validates preconditions, security boundaries, autonomy level, and
// worker overlap, then stages (in suggest mode) or atomically applies (in
// implement/autonomous mode) the file change inside the isolated session.
func (m *SessionManager) ApplyEdit(scope workflow.Scope, sessionID string, req FileEditRequest) (FileEditReceipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	sess, err := m.lookupAuthorizedLocked(scope, sessionID)
	if err != nil {
		return FileEditReceipt{}, err
	}
	if sess.Status != SessionActive {
		err := workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("session %s is %s", sessionID, sess.Status))
		m.recordAuditLocked(sess, "file."+string(req.Op), req.Path, false, err.Error())
		return FileEditReceipt{}, err
	}
	if m.clock.Now().UTC().After(sess.ExpiresAt) {
		sess.Status = SessionExpired
		err := workflow.NewError(workflow.ErrCodeConflict, "coding session expired")
		m.recordAuditLocked(sess, "file."+string(req.Op), req.Path, false, err.Error())
		return FileEditReceipt{}, err
	}
	if sess.Autonomy == AutonomyReadOnly {
		err := workflow.NewError(workflow.ErrCodeForbidden, "read_only coding session cannot mutate or stage edits")
		m.recordAuditLocked(sess, "file."+string(req.Op), req.Path, false, err.Error())
		return FileEditReceipt{}, err
	}
	if req.ExpectedSessionRevision != sess.Revision {
		err := workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("stale session revision: expected %d, actual %d", req.ExpectedSessionRevision, sess.Revision))
		m.recordAuditLocked(sess, "file."+string(req.Op), req.Path, false, err.Error())
		return FileEditReceipt{}, err
	}

	cleanPath, err := validateCodingPath(req.Path, true)
	if err != nil {
		m.recordAuditLocked(sess, "file."+string(req.Op), req.Path, false, err.Error())
		return FileEditReceipt{}, err
	}
	var cleanNewPath string
	if req.Op == OpRename {
		cleanNewPath, err = validateCodingPath(req.NewPath, true)
		if err != nil {
			m.recordAuditLocked(sess, "file.rename", req.NewPath, false, err.Error())
			return FileEditReceipt{}, err
		}
	}

	// Reject binary payloads explicitly.
	if !utf8.ValidString(req.Content) || strings.ContainsRune(req.Content, 0) {
		err := workflow.FieldError(workflow.ErrCodeInvalidArguments, "content", "binary content is not permitted in text edit capability")
		m.recordAuditLocked(sess, "file."+string(req.Op), cleanPath, false, err.Error())
		return FileEditReceipt{}, err
	}

	// Detect overlapping edits from distinct concurrent workers.
	if req.WorkerID != "" {
		if prevWorker, touched := sess.workerTouched[cleanPath]; touched && prevWorker != req.WorkerID {
			err := workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("overlapping edit conflict on %q between worker %q and %q", cleanPath, prevWorker, req.WorkerID))
			m.recordAuditLocked(sess, "file."+string(req.Op), cleanPath, false, err.Error())
			return FileEditReceipt{}, err
		}
	}

	// Verify symlink escape safety inside isolated workdir before reading/writing.
	fullPath, err := safeJoinWorkDir(sess.WorkDir, cleanPath)
	if err != nil {
		m.recordAuditLocked(sess, "file."+string(req.Op), cleanPath, false, err.Error())
		return FileEditReceipt{}, err
	}

	var oldBytes []byte
	var oldExists bool
	if data, rerr := os.ReadFile(fullPath); rerr == nil {
		oldBytes = data
		oldExists = true
	}

	var baseHash string
	if oldExists {
		baseHash = workflow.ComputeBytesHash(oldBytes)
	}

	// Check optimistic preconditions per operation.
	switch req.Op {
	case OpCreate:
		if oldExists {
			return FileEditReceipt{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("file %q already exists", cleanPath))
		}
	case OpEdit, OpDelete, OpRename:
		if !oldExists {
			return FileEditReceipt{}, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("file %q does not exist in isolated session", cleanPath))
		}
		if req.ExpectedBaseHash != "" && req.ExpectedBaseHash != baseHash {
			return FileEditReceipt{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("stale base hash for %q: expected %s, actual %s", cleanPath, req.ExpectedBaseHash, baseHash))
		}
	default:
		return FileEditReceipt{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "op", fmt.Sprintf("unsupported edit op %q", req.Op))
	}

	var newHash string
	var diff string
	switch req.Op {
	case OpCreate:
		newHash = workflow.ComputeBytesHash([]byte(req.Content))
		diff = formatUnifiedDiff("/dev/null", "b/"+cleanPath, "", req.Content)
	case OpEdit:
		newHash = workflow.ComputeBytesHash([]byte(req.Content))
		diff = formatUnifiedDiff("a/"+cleanPath, "b/"+cleanPath, string(oldBytes), req.Content)
	case OpDelete:
		diff = formatUnifiedDiff("a/"+cleanPath, "/dev/null", string(oldBytes), "")
	case OpRename:
		newFullPath, rerr := safeJoinWorkDir(sess.WorkDir, cleanNewPath)
		if rerr != nil {
			return FileEditReceipt{}, rerr
		}
		if _, serr := os.Stat(newFullPath); serr == nil {
			return FileEditReceipt{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("rename target %q already exists", cleanNewPath))
		}
		newHash = baseHash
		diff = fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ rename %s -> %s @@\n", cleanPath, cleanNewPath, cleanPath, cleanNewPath)
	}

	now := m.clock.Now().UTC()

	// Suggest mode produces a verified patch artifact without mutating the isolated tree.
	if !sess.Autonomy.AllowsIsolatedWrite() {
		receipt := FileEditReceipt{
			SessionID:       sess.ID,
			Op:              req.Op,
			Path:            cleanPath,
			NewPath:         cleanNewPath,
			Applied:         false,
			BaseHash:        baseHash,
			NewHash:         newHash,
			SessionRevision: sess.Revision,
			UnifiedDiff:     diff,
			WorkerID:        req.WorkerID,
			Timestamp:       now,
		}
		sess.StagedPatches = append(sess.StagedPatches, receipt)
		sess.UpdatedAt = now
		m.recordAuditLocked(sess, "file.suggest."+string(req.Op), cleanPath, true, "staged patch only")
		return receipt, nil
	}

	// Apply mutation atomically inside isolated workDir.
	switch req.Op {
	case OpCreate, OpEdit:
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o700); err != nil {
			return FileEditReceipt{}, workflow.WrapError(workflow.ErrCodeInternal, "mkdir parent", err)
		}
		if err := os.WriteFile(fullPath, []byte(req.Content), 0o600); err != nil {
			return FileEditReceipt{}, workflow.WrapError(workflow.ErrCodeInternal, "write isolated file", err)
		}
	case OpDelete:
		if err := os.Remove(fullPath); err != nil {
			return FileEditReceipt{}, workflow.WrapError(workflow.ErrCodeInternal, "delete isolated file", err)
		}
	case OpRename:
		newFullPath, _ := safeJoinWorkDir(sess.WorkDir, cleanNewPath)
		if err := os.MkdirAll(filepath.Dir(newFullPath), 0o700); err != nil {
			return FileEditReceipt{}, workflow.WrapError(workflow.ErrCodeInternal, "mkdir rename parent", err)
		}
		if err := os.Rename(fullPath, newFullPath); err != nil {
			return FileEditReceipt{}, workflow.WrapError(workflow.ErrCodeInternal, "rename isolated file", err)
		}
	}

	sess.Revision++
	curFiles, _ := snapshotWorkDir(sess.WorkDir)
	sess.TreeHash = computeTreeHash(curFiles)
	sess.UpdatedAt = now
	if req.WorkerID != "" {
		sess.workerTouched[cleanPath] = req.WorkerID
		if cleanNewPath != "" {
			sess.workerTouched[cleanNewPath] = req.WorkerID
		}
	}

	receipt := FileEditReceipt{
		SessionID:       sess.ID,
		Op:              req.Op,
		Path:            cleanPath,
		NewPath:         cleanNewPath,
		Applied:         true,
		BaseHash:        baseHash,
		NewHash:         newHash,
		SessionRevision: sess.Revision,
		UnifiedDiff:     diff,
		WorkerID:        req.WorkerID,
		Timestamp:       now,
	}
	m.recordAuditLocked(sess, "file."+string(req.Op), cleanPath, true, fmt.Sprintf("applied rev=%d", sess.Revision))
	return receipt, nil
}

// ExportDiff computes a deterministic unified diff between the pinned base
// snapshot and the current isolated session tree (or staged patches in suggest mode).
func (m *SessionManager) ExportDiff(scope workflow.Scope, sessionID string) (DiffExport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	sess, err := m.lookupAuthorizedLocked(scope, sessionID)
	if err != nil {
		return DiffExport{}, err
	}

	var b strings.Builder
	var changed []string

	if !sess.Autonomy.AllowsIsolatedWrite() {
		seen := make(map[string]bool)
		for _, p := range sess.StagedPatches {
			b.WriteString(p.UnifiedDiff)
			if !strings.HasSuffix(p.UnifiedDiff, "\n") {
				b.WriteByte('\n')
			}
			if !seen[p.Path] {
				seen[p.Path] = true
				changed = append(changed, p.Path)
			}
		}
		sort.Strings(changed)
	} else {
		curFiles, rerr := snapshotWorkDir(sess.WorkDir)
		if rerr != nil {
			return DiffExport{}, rerr
		}
		allPaths := make(map[string]bool)
		for k := range sess.BaseFiles {
			allPaths[k] = true
		}
		for k := range curFiles {
			allPaths[k] = true
		}
		keys := make([]string, 0, len(allPaths))
		for k := range allPaths {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, p := range keys {
			oldData, hadOld := sess.BaseFiles[p]
			newData, hasNew := curFiles[p]
			if hadOld && hasNew && bytes.Equal(oldData, newData) {
				continue
			}
			changed = append(changed, p)
			switch {
			case !hadOld && hasNew:
				b.WriteString(formatUnifiedDiff("/dev/null", "b/"+p, "", string(newData)))
			case hadOld && !hasNew:
				b.WriteString(formatUnifiedDiff("a/"+p, "/dev/null", string(oldData), ""))
			default:
				b.WriteString(formatUnifiedDiff("a/"+p, "b/"+p, string(oldData), string(newData)))
			}
		}
	}

	diffText := b.String()
	return DiffExport{
		SessionID:       sess.ID,
		RepoIdentity:    sess.Repo,
		SessionRevision: sess.Revision,
		TreeHash:        sess.TreeHash,
		ChangedFiles:    changed,
		UnifiedDiff:     diffText,
		DiffHash:        workflow.ComputeBytesHash([]byte(diffText)),
		GeneratedAt:     m.clock.Now().UTC(),
	}, nil
}

// SnapshotFiles returns a copy of the current isolated file tree for trusted
// downstream consumers (e.g., AGT-22 verifier or AGT-24 trusted Git broker).
func (m *SessionManager) SnapshotFiles(scope workflow.Scope, sessionID string) (map[string][]byte, int, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, err := m.lookupAuthorizedLocked(scope, sessionID)
	if err != nil {
		return nil, 0, "", err
	}
	files, err := snapshotWorkDir(sess.WorkDir)
	if err != nil {
		return nil, 0, "", err
	}
	return files, sess.Revision, sess.TreeHash, nil
}

// CancelSession transitions a session to canceled and removes its isolated
// workspace so no further writes can occur.
func (m *SessionManager) CancelSession(scope workflow.Scope, sessionID, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, err := m.lookupAuthorizedLocked(scope, sessionID)
	if err != nil {
		return err
	}
	sess.Status = SessionCanceled
	sess.UpdatedAt = m.clock.Now().UTC()
	if sess.WorkDir != "" {
		_ = os.RemoveAll(sess.WorkDir)
		sess.WorkDir = ""
	}
	m.recordAuditLocked(sess, "session.cancel", "", true, reason)
	return nil
}

// CloseSession closes an isolated session and cleans up its temporary workspace.
func (m *SessionManager) CloseSession(scope workflow.Scope, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, err := m.lookupAuthorizedLocked(scope, sessionID)
	if err != nil {
		return err
	}
	sess.Status = SessionClosed
	sess.UpdatedAt = m.clock.Now().UTC()
	if sess.WorkDir != "" {
		_ = os.RemoveAll(sess.WorkDir)
		sess.WorkDir = ""
	}
	m.recordAuditLocked(sess, "session.close", "", true, "closed")
	return nil
}

// AuditRecords returns a copy of the redacted session audit log.
func (m *SessionManager) AuditRecords() []AuditRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditRecord, len(m.audit))
	copy(out, m.audit)
	return out
}

func (m *SessionManager) lookupAuthorizedLocked(scope workflow.Scope, sessionID string) (*Session, error) {
	sess, ok := m.sessions[sessionID]
	if !ok {
		return nil, workflow.NewError(workflow.ErrCodeNotFound, fmt.Sprintf("coding session %q not found", sessionID))
	}
	if sess.ProjectID != scope.ProjectID {
		return nil, workflow.NewError(workflow.ErrCodeCrossProjectRef, "cross-project coding session access forbidden")
	}
	if sess.PrincipalID != scope.PrincipalID {
		return nil, workflow.NewError(workflow.ErrCodeForbidden, "coding session belongs to another principal")
	}
	return sess, nil
}

func (m *SessionManager) recordAuditLocked(sess *Session, action, p string, allowed bool, reason string) {
	m.audit = append(m.audit, AuditRecord{
		Timestamp:   m.clock.Now().UTC(),
		SessionID:   sess.ID,
		RunID:       sess.RunID,
		ProjectID:   sess.ProjectID,
		PrincipalID: sess.PrincipalID,
		Action:      action,
		Path:        p,
		Revision:    sess.Revision,
		Allowed:     allowed,
		Reason:      reason,
	})
}

// IsPathForbiddenForCoding enforces AGT-17 exclusions plus AGT-21 coding
// restrictions (e.g. .github/workflows/ and CI workflow edits blocked).
func IsPathForbiddenForCoding(relPath string, forWrite bool) (bool, string) {
	if excluded, reason := repo.IsExcludedPath(relPath); excluded {
		return true, reason
	}
	clean := strings.ToLower(path.Clean(relPath))
	if forWrite {
		if strings.HasPrefix(clean, ".github/workflows/") || clean == ".github/workflows" {
			return true, "ci_workflow_prohibited"
		}
		if clean == ".gitlab-ci.yml" || strings.HasPrefix(clean, ".circleci/") {
			return true, "ci_config_prohibited"
		}
	}
	return false, ""
}

func validateCodingPath(p string, forWrite bool) (string, error) {
	if strings.TrimSpace(p) == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", "relative repository path required")
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", "path traversal forbidden")
	}
	if forbidden, reason := IsPathForbiddenForCoding(clean, forWrite); forbidden {
		return "", workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("path %q denied by coding policy (%s)", clean, reason))
	}
	return clean, nil
}

func safeJoinWorkDir(workDir, cleanRel string) (string, error) {
	if workDir == "" {
		return "", workflow.NewError(workflow.ErrCodeConflict, "isolated workspace is closed")
	}
	full := filepath.Join(workDir, filepath.FromSlash(cleanRel))
	absRoot, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absTarget, absRoot+string(filepath.Separator)) {
		return "", workflow.NewError(workflow.ErrCodeForbidden, "target escapes isolated workspace")
	}
	// Check every existing path component for symlinks.
	cur := absRoot
	for _, seg := range strings.Split(cleanRel, "/") {
		cur = filepath.Join(cur, seg)
		if info, err := os.Lstat(cur); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", workflow.NewError(workflow.ErrCodeForbidden, "symlink escape rejected")
			}
		}
	}
	return absTarget, nil
}

func snapshotWorkDir(workDir string) (map[string][]byte, error) {
	out := make(map[string][]byte)
	if workDir == "" {
		return out, nil
	}
	err := filepath.WalkDir(workDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return workflow.NewError(workflow.ErrCodeForbidden, "symlink detected inside isolated workspace")
		}
		rel, err := filepath.Rel(workDir, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = data
		return nil
	})
	return out, err
}

func computeTreeHash(files map[string][]byte) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write(files[k])
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func formatUnifiedDiff(oldLabel, newLabel, oldText, newText string) string {
	var b strings.Builder
	b.WriteString("--- " + oldLabel + "\n")
	b.WriteString("+++ " + newLabel + "\n")
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)
	b.WriteString(fmt.Sprintf("@@ -1,%d +1,%d @@\n", len(oldLines), len(newLines)))
	for _, l := range oldLines {
		b.WriteString("-" + l + "\n")
	}
	for _, l := range newLines {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

func cloneSessionMeta(s *Session) *Session {
	cp := *s
	cp.WorkDir = ""
	cp.BaseFiles = nil
	cp.workerTouched = nil
	return &cp
}
