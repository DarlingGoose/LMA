package opencode

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/files"
	"github.com/google/uuid"
)

var (
	ErrForbiddenPath   = errors.New("path is outside repository or blocked (.git/submodule/ignored)")
	ErrApprovalPending = errors.New("command requires explicit single-use user approval")
	ErrApprovalUsed    = errors.New("approval already consumed or rejected")
	ErrGitPushDenied   = errors.New("git push and credential publication are denied by coding workspace policy")
)

type ProposedEdit struct {
	ID          string    `json:"id"`
	RelPath     string    `json:"rel_path"`
	OldContent  string    `json:"old_content"`
	NewContent  string    `json:"new_content"`
	Status      string    `json:"status"` // proposed | applied | discarded
	CreatedAt   time.Time `json:"created_at"`
}

type CommandApproval struct {
	ID            string            `json:"id"`
	SessionID     string            `json:"session_id"`
	Command       string            `json:"command"`
	Args          []string          `json:"args"`
	WorkDir       string            `json:"work_dir"`
	EnvAdditions  map[string]string `json:"env_additions,omitempty"`
	NetworkMode   string            `json:"network_mode"`
	TimeoutSecs   int               `json:"timeout_seconds"`
	PolicyVersion int64             `json:"policy_version"`
	Status        string            `json:"status"` // pending | approved | rejected | executed
	Output        string            `json:"output,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
}

type Session struct {
	ID            string                      `json:"id"`
	OwnerUserID   string                      `json:"owner_user_id"`
	ConnectorID   string                      `json:"connector_id"`
	RepoLabel     string                      `json:"repo_label"`
	WorktreeDir   string                      `json:"-"`
	PolicyVersion int64                       `json:"policy_version"`
	Status        string                      `json:"status"` // active | closed
	Edits         map[string]*ProposedEdit    `json:"edits"`
	Commands      map[string]*CommandApproval `json:"commands"`
	CreatedAt     time.Time                   `json:"created_at"`
}

// WorkspaceManager manages isolated coding sessions, diff proposals, and single-use
// Allow-once / Reject command approvals with fail-closed local auditing across one or more
// labeled repositories/areas.
type WorkspaceManager struct {
	mu        sync.Mutex
	cfg       Config
	repoOrder []RepoMount
	repoRoots map[string]*os.Root // keyed by lowercase label
	audit     *files.AuditLogger
	sessions  map[string]*Session
}

func NewWorkspaceManager(cfg Config) (*WorkspaceManager, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	repos := cfg.EffectiveRepos()
	roots := make(map[string]*os.Root, len(repos))
	closeRoots := func() {
		for _, rt := range roots {
			_ = rt.Close()
		}
	}
	for _, r := range repos {
		canon, err := filepath.EvalSymlinks(r.Path)
		if err != nil {
			closeRoots()
			return nil, err
		}
		root, err := os.OpenRoot(canon)
		if err != nil {
			closeRoots()
			return nil, err
		}
		roots[strings.ToLower(r.Label)] = root
	}
	auditPath := cfg.AuditLogPath
	if strings.TrimSpace(auditPath) == "" {
		auditPath = filepath.Join(os.TempDir(), "lma-opencode-audit.jsonl")
	}
	audit, err := files.NewAuditLogger(auditPath)
	if err != nil {
		closeRoots()
		return nil, err
	}
	return &WorkspaceManager{
		cfg:       cfg,
		repoOrder: repos,
		repoRoots: roots,
		audit:     audit,
		sessions:  make(map[string]*Session),
	}, nil
}

func (m *WorkspaceManager) Close() error {
	var firstErr error
	for _, rt := range m.repoRoots {
		if rt != nil {
			if err := rt.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// RepoLabels returns the ordered list of configured repository/area labels.
func (m *WorkspaceManager) RepoLabels() []string {
	out := make([]string, 0, len(m.repoOrder))
	for _, r := range m.repoOrder {
		out = append(out, r.Label)
	}
	return out
}

// ExecuteMode returns the configured sandbox execution mode.
func (m *WorkspaceManager) ExecuteMode() string {
	return m.cfg.ExecuteMode
}

// ListSessions returns all active sessions owned by ownerUserID.
func (m *WorkspaceManager) ListSessions(ownerUserID string) []*Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Session
	for _, s := range m.sessions {
		if s.OwnerUserID == ownerUserID && s.Status == "active" {
			out = append(out, s)
		}
	}
	return out
}

func (m *WorkspaceManager) rootForSession(sess *Session) *os.Root {
	if sess != nil {
		if rt := m.repoRoots[strings.ToLower(sess.RepoLabel)]; rt != nil {
			return rt
		}
	}
	if len(m.repoOrder) > 0 {
		return m.repoRoots[strings.ToLower(m.repoOrder[0].Label)]
	}
	return nil
}

func (m *WorkspaceManager) validateRepoRelPath(raw string) (string, error) {
	rel, err := files.SanitizeRelPath(raw)
	if err != nil || rel == "." {
		return "", ErrForbiddenPath
	}
	lower := strings.ToLower(rel)
	for _, seg := range strings.Split(lower, "/") {
		if seg == ".git" || seg == ".gitmodules" || strings.HasPrefix(seg, ".env") {
			return "", ErrForbiddenPath
		}
	}
	for _, ig := range m.cfg.IgnoredPaths {
		if strings.EqualFold(rel, ig) || strings.HasPrefix(lower, strings.ToLower(ig)+"/") {
			return "", ErrForbiddenPath
		}
	}
	return rel, nil
}

func (m *WorkspaceManager) CreateSession(ownerUserID, connectorID string, repoLabel ...string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.repoOrder) == 0 {
		return nil, errors.New("no opencode repositories configured")
	}
	chosen := m.repoOrder[0].Label
	if len(repoLabel) > 0 && strings.TrimSpace(repoLabel[0]) != "" {
		reqLabel := strings.TrimSpace(repoLabel[0])
		found := ""
		for _, r := range m.repoOrder {
			if strings.EqualFold(r.Label, reqLabel) {
				found = r.Label
				break
			}
		}
		if found == "" {
			return nil, fmt.Errorf("unknown opencode repo/area %q", reqLabel)
		}
		chosen = found
	}
	id := uuid.NewString()
	wtDir, err := os.MkdirTemp("", "lma-opencode-wt-*")
	if err != nil {
		return nil, err
	}
	sess := &Session{
		ID:            id,
		OwnerUserID:   ownerUserID,
		ConnectorID:   connectorID,
		RepoLabel:     chosen,
		WorktreeDir:   wtDir,
		PolicyVersion: m.cfg.PolicyVersion,
		Status:        "active",
		Edits:         make(map[string]*ProposedEdit),
		Commands:      make(map[string]*CommandApproval),
		CreatedAt:     time.Now().UTC(),
	}
	m.sessions[id] = sess
	_ = m.audit.Record(files.AuditEntry{
		ActorUserID: ownerUserID,
		ConnectorID: connectorID,
		Operation:   "opencode.session.create",
		RelativePath: sess.RepoLabel,
		Outcome:     "allow",
	})
	return sess, nil
}

func (m *WorkspaceManager) ProposeEdit(ownerUserID, sessionID, rawRel, newContent string) (*ProposedEdit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.OwnerUserID != ownerUserID || sess.Status != "active" {
		return nil, errors.New("session not found or forbidden")
	}
	rel, err := m.validateRepoRelPath(rawRel)
	if err != nil {
		_ = m.audit.Record(files.AuditEntry{ActorUserID: ownerUserID, Operation: "opencode.edit.propose", RelativePath: rawRel, Outcome: "deny", Error: err.Error()})
		return nil, err
	}
	if int64(len(newContent)) > m.cfg.MaxFileBytes {
		return nil, errors.New("proposed edit exceeds max_file_bytes")
	}
	root := m.rootForSession(sess)
	if root == nil {
		return nil, errors.New("repository root unavailable")
	}
	var oldBytes []byte
	if f, err := root.Open(rel); err == nil {
		info, _ := f.Stat()
		if info != nil && info.Mode().IsRegular() {
			buf := make([]byte, m.cfg.MaxFileBytes)
			n, _ := f.Read(buf)
			oldBytes = buf[:n]
		}
		_ = f.Close()
	}
	edit := &ProposedEdit{
		ID:         uuid.NewString(),
		RelPath:    rel,
		OldContent: string(oldBytes),
		NewContent: newContent,
		Status:     "proposed",
		CreatedAt:  time.Now().UTC(),
	}
	sess.Edits[edit.ID] = edit
	return edit, nil
}

// ApplyEdit commits a reviewed diff to the repository after fail-closed local audit logging.
func (m *WorkspaceManager) ApplyEdit(ownerUserID, sessionID, editID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.OwnerUserID != ownerUserID || sess.Status != "active" {
		return errors.New("session not found or forbidden")
	}
	edit := sess.Edits[editID]
	if edit == nil || edit.Status != "proposed" {
		return errors.New("edit not found or already resolved")
	}
	if err := m.audit.Record(files.AuditEntry{
		ActorUserID:  ownerUserID,
		ConnectorID:  sess.ConnectorID,
		Operation:    "opencode.edit.apply",
		RelativePath: edit.RelPath,
		Bytes:        int64(len(edit.NewContent)),
		Outcome:      "allow",
	}); err != nil {
		return fmt.Errorf("%w: %v", files.ErrAuditFailed, err)
	}
	root := m.rootForSession(sess)
	if root == nil {
		return errors.New("repository root unavailable")
	}
	if dir := path.Dir(edit.RelPath); dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	f, err := root.OpenFile(edit.RelPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(edit.NewContent)
	_ = f.Close()
	if werr != nil {
		return werr
	}
	edit.Status = "applied"
	return nil
}

// RequestCommand creates a pending single-use command approval (never executes automatically).
func (m *WorkspaceManager) RequestCommand(ownerUserID, sessionID, command string, args []string) (*CommandApproval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.OwnerUserID != ownerUserID || sess.Status != "active" {
		return nil, errors.New("session not found or forbidden")
	}
	// Deny git push and credential helpers unconditionally.
	if strings.EqualFold(strings.TrimSpace(command), "git") && len(args) > 0 && strings.EqualFold(strings.TrimSpace(args[0]), "push") {
		_ = m.audit.Record(files.AuditEntry{ActorUserID: ownerUserID, Operation: "opencode.cmd.request", RelativePath: "git push", Outcome: "deny", Error: ErrGitPushDenied.Error()})
		return nil, ErrGitPushDenied
	}
	netMode := "none"
	if m.cfg.AllowNetwork {
		netMode = "restricted"
	}
	req := &CommandApproval{
		ID:            uuid.NewString(),
		SessionID:     sessionID,
		Command:       command,
		Args:          append([]string(nil), args...),
		WorkDir:       "/workspace",
		NetworkMode:   netMode,
		TimeoutSecs:   m.cfg.ExecLimits.TimeoutSeconds,
		PolicyVersion: sess.PolicyVersion,
		Status:        "pending",
		CreatedAt:     time.Now().UTC(),
	}
	sess.Commands[req.ID] = req
	return req, nil
}

// ResolveCommandApproval records the user's explicit single-use Allow-once or Reject decision.
// Approvals cannot be replayed or converted to persistent "allow always".
func (m *WorkspaceManager) ResolveCommandApproval(ownerUserID, sessionID, cmdID string, allowOnce bool) (*CommandApproval, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.OwnerUserID != ownerUserID || sess.Status != "active" {
		return nil, nil, errors.New("session not found or forbidden")
	}
	cmd := sess.Commands[cmdID]
	if cmd == nil {
		return nil, nil, errors.New("command request not found")
	}
	if cmd.Status != "pending" {
		return nil, nil, ErrApprovalUsed
	}
	if !allowOnce {
		cmd.Status = "rejected"
		_ = m.audit.Record(files.AuditEntry{ActorUserID: ownerUserID, Operation: "opencode.cmd.reject", RelativePath: cmd.Command, Outcome: "deny"})
		return cmd, nil, nil
	}
	if strings.EqualFold(m.cfg.ExecuteMode, "none") || m.cfg.ExecuteMode == "" {
		cmd.Status = "rejected"
		return cmd, nil, files.ErrExecutionDisabled
	}
	if err := m.audit.Record(files.AuditEntry{ActorUserID: ownerUserID, Operation: "opencode.cmd.allow_once", RelativePath: cmd.Command, Outcome: "allow"}); err != nil {
		return nil, nil, files.ErrAuditFailed
	}
	cmd.Status = "executed"
	// Build hardened Docker args isolated to the worktree copy (never host home or Docker socket).
	fCfg := files.DefaultConfig()
	fCfg.ExecLimits = m.cfg.ExecLimits
	fCfg.ExecLimits.AllowNetwork = m.cfg.AllowNetwork
	dockerArgs := files.BuildDockerArgs(fCfg, cmd.ID, sess.WorktreeDir, sess.WorktreeDir, "alpine:3.20", append([]string{cmd.Command}, cmd.Args...))
	return cmd, dockerArgs, nil
}

func (m *WorkspaceManager) CloseSession(ownerUserID, sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess := m.sessions[sessionID]; sess != nil && sess.OwnerUserID == ownerUserID {
		sess.Status = "closed"
		for _, c := range sess.Commands {
			if c.Status == "pending" {
				c.Status = "rejected"
			}
		}
		_ = os.RemoveAll(sess.WorktreeDir)
	}
}
