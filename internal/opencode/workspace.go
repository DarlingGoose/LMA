package opencode

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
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

func (m *WorkspaceManager) repoPathForSession(sess *Session) string {
	if sess != nil {
		for _, r := range m.repoOrder {
			if strings.EqualFold(r.Label, sess.RepoLabel) {
				return r.Path
			}
		}
	}
	if len(m.repoOrder) > 0 {
		return m.repoOrder[0].Path
	}
	return ""
}

// ListFiles returns up to 250 non-ignored relative file paths inside the session's repository.
func (m *WorkspaceManager) ListFiles(ownerUserID, sessionID, rawSubdir string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.OwnerUserID != ownerUserID || sess.Status != "active" {
		return nil, errors.New("session not found or forbidden")
	}
	root := m.rootForSession(sess)
	if root == nil {
		return nil, errors.New("session repository unavailable")
	}
	startDir := "."
	if strings.TrimSpace(rawSubdir) != "" && strings.TrimSpace(rawSubdir) != "." && strings.TrimSpace(rawSubdir) != "/" {
		clean, err := m.validateRepoRelPath(rawSubdir)
		if err != nil {
			return nil, err
		}
		startDir = clean
	}
	const maxEntries = 5000
	var out []string
	rootFS := root.FS()
	// Breadth-first traversal so root-level files (e.g. update-lma.sh, Makefile, README.md)
	// are always discovered first even in large repositories.
	queue := []string{startDir}
	for len(queue) > 0 && len(out) < maxEntries {
		dir := queue[0]
		queue = queue[1:]
		entries, rerr := fs.ReadDir(rootFS, dir)
		if rerr != nil {
			continue
		}
		var subDirs []string
		for _, d := range entries {
			name := d.Name()
			rel := name
			if dir != "." {
				rel = dir + "/" + name
			}
			norm := filepath.ToSlash(rel)
			if d.IsDir() {
				base := strings.ToLower(name)
				if base == ".git" || base == "node_modules" || base == ".nuxt" || base == ".output" || base == "vendor" {
					continue
				}
				if _, verr := m.validateRepoRelPath(norm); verr != nil {
					continue
				}
				subDirs = append(subDirs, norm)
				continue
			}
			if _, verr := m.validateRepoRelPath(norm); verr != nil {
				continue
			}
			out = append(out, norm)
			if len(out) >= maxEntries {
				break
			}
		}
		queue = append(queue, subDirs...)
	}
	sort.Strings(out)
	return out, nil
}

// ReadFile reads a bounded non-ignored text file from the session's repository.
func (m *WorkspaceManager) ReadFile(ownerUserID, sessionID, rawRel string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.OwnerUserID != ownerUserID || sess.Status != "active" {
		return "", errors.New("session not found or forbidden")
	}
	rel, err := m.validateRepoRelPath(rawRel)
	if err != nil {
		return "", err
	}
	root := m.rootForSession(sess)
	if root == nil {
		return "", errors.New("session repository unavailable")
	}
	raw, err := root.ReadFile(rel)
	if err != nil {
		return "", err
	}
	maxB := m.cfg.MaxFileBytes
	if maxB <= 0 {
		maxB = 512 << 10
	}
	if int64(len(raw)) > maxB {
		return string(raw[:maxB]) + "\n...[truncated]", nil
	}
	return string(raw), nil
}

// SearchFiles performs a bounded case-insensitive substring search across non-ignored text files in the session's repo.
func (m *WorkspaceManager) SearchFiles(ownerUserID, sessionID, query string) ([]string, error) {
	return m.SearchFilesWithOptions(ownerUserID, sessionID, query, "", "", false)
}

// SearchFilesWithOptions performs a bounded grep/regex search across non-ignored text files in the session's repo,
// optionally restricted to a relative subdirectory (relPath) and/or filename glob (fileGlob, e.g. "*.go", "*.yaml").
func (m *WorkspaceManager) SearchFilesWithOptions(ownerUserID, sessionID, query, relPath, fileGlob string, isRegex bool) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.OwnerUserID != ownerUserID || sess.Status != "active" {
		return nil, errors.New("session not found or forbidden")
	}
	rawQuery := strings.TrimSpace(query)
	if rawQuery == "" {
		return nil, errors.New("search query is required")
	}
	var re *regexp.Regexp
	var qLower string
	if isRegex {
		compiled, err := regexp.Compile("(?i)" + rawQuery)
		if err != nil {
			return nil, fmt.Errorf("invalid regex %q: %w", rawQuery, err)
		}
		re = compiled
	} else {
		qLower = strings.ToLower(rawQuery)
	}

	startDir := "."
	if trimmed := strings.TrimSpace(relPath); trimmed != "" && trimmed != "." {
		clean, err := m.validateRepoRelPath(trimmed)
		if err != nil {
			return nil, err
		}
		startDir = clean
	}
	globPattern := strings.TrimSpace(fileGlob)

	root := m.rootForSession(sess)
	if root == nil {
		return nil, errors.New("session repository unavailable")
	}
	const maxMatches = 60
	var matches []string
	rootFS := root.FS()
	_ = fs.WalkDir(rootFS, startDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return nil
		}
		norm := filepath.ToSlash(p)
		if d.IsDir() {
			base := strings.ToLower(d.Name())
			if base == ".git" || base == "node_modules" || base == ".nuxt" || base == ".output" || base == "vendor" {
				return fs.SkipDir
			}
			if _, verr := m.validateRepoRelPath(norm); verr != nil {
				return fs.SkipDir
			}
			return nil
		}
		if _, verr := m.validateRepoRelPath(norm); verr != nil {
			return nil
		}
		if globPattern != "" {
			baseMatch, _ := path.Match(globPattern, path.Base(norm))
			fullMatch, _ := path.Match(globPattern, norm)
			if !baseMatch && !fullMatch {
				return nil
			}
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() > 256<<10 {
			return nil
		}
		pathMatched := false
		if re != nil {
			pathMatched = re.MatchString(norm)
		} else {
			pathMatched = strings.Contains(strings.ToLower(norm), qLower)
		}
		if pathMatched {
			matches = append(matches, fmt.Sprintf("%s:0: [filename match]", norm))
			if len(matches) >= maxMatches {
				return fs.SkipAll
			}
		}
		raw, rerr := root.ReadFile(norm)
		if rerr != nil || strings.ContainsRune(string(raw), 0) {
			return nil
		}
		for idx, line := range strings.Split(string(raw), "\n") {
			matched := false
			if re != nil {
				matched = re.MatchString(line)
			} else {
				matched = strings.Contains(strings.ToLower(line), qLower)
			}
			if matched {
				trimmed := strings.TrimSpace(line)
				if len(trimmed) > 180 {
					trimmed = trimmed[:180] + "…"
				}
				matches = append(matches, fmt.Sprintf("%s:%d: %s", norm, idx+1, trimmed))
				if len(matches) >= maxMatches {
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	return matches, nil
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
	// Sync a fresh copy of non-ignored repo files into the isolated worktree so the sandbox container
	// can build/test the real code without ever mounting the live repository or .git directory.
	_ = os.Chmod(sess.WorktreeDir, 0o777)
	if root := m.rootForSession(sess); root != nil {
		m.syncRootToWorktree(root, sess.WorktreeDir)
	}
	// Build hardened Docker args isolated to the worktree copy (never host home or Docker socket).
	fCfg := files.DefaultConfig()
	fCfg.ExecLimits = m.cfg.ExecLimits
	fCfg.ExecLimits.AllowNetwork = m.cfg.AllowNetwork
	rtSpec := selectSandboxRuntime(cmd.Command, cmd.Args)
	dockerArgs := files.BuildDockerArgsWithOptions(fCfg, cmd.ID, sess.WorktreeDir, sess.WorktreeDir, rtSpec, m.cfg.AllowNetwork)
	return cmd, dockerArgs, nil
}

func selectSandboxRuntime(command string, args []string) files.RuntimeSpec {
	fullCmd := append([]string{command}, args...)
	base := strings.ToLower(filepath.Base(strings.TrimSpace(command)))
	switch base {
	case "go", "gofmt", "make", "bash", "git":
		return files.RuntimeSpec{
			Image: files.DefaultGoSandboxImage,
			Env: map[string]string{
				"HOME":        "/tmp",
				"GOTMPDIR":    "/tmp",
				"GOCACHE":     "/tmp/go-build",
				"GOPATH":      "/tmp/gopath",
				"GOMODCACHE":  "/tmp/gopath/pkg/mod",
				"CGO_ENABLED": "0",
			},
			Command:      fullCmd,
			TmpfsOptions: "/tmp:rw,exec,nosuid,nodev,size=256m",
		}
	case "python", "python3", "pytest", "uv", "pip":
		return files.RuntimeSpec{
			Image: files.DefaultPythonUVImage,
			Env: map[string]string{
				"HOME":                 "/tmp",
				"UV_CACHE_DIR":         "/tmp/uv-cache",
				"UV_PYTHON_PREFERENCE": "only-system",
			},
			Command:      fullCmd,
			TmpfsOptions: "/tmp:rw,exec,nosuid,nodev,size=256m",
		}
	case "node", "npm", "npx", "pnpm", "yarn":
		return files.RuntimeSpec{
			Image: "node:22-bookworm-slim",
			Env: map[string]string{
				"HOME":             "/tmp",
				"npm_config_cache": "/tmp/npm-cache",
			},
			Command:      fullCmd,
			TmpfsOptions: "/tmp:rw,exec,nosuid,nodev,size=256m",
		}
	case "cargo", "rustc":
		return files.RuntimeSpec{
			Image: "rust:1-slim-bookworm",
			Env: map[string]string{
				"HOME":       "/tmp",
				"CARGO_HOME": "/tmp/cargo",
			},
			Command:      fullCmd,
			TmpfsOptions: "/tmp:rw,exec,nosuid,nodev,size=256m",
		}
	default:
		return files.RuntimeSpec{
			Image:        "alpine:3.20",
			Env:          map[string]string{"HOME": "/tmp"},
			Command:      fullCmd,
			TmpfsOptions: "/tmp:rw,exec,nosuid,nodev,size=64m",
		}
	}
}

func (m *WorkspaceManager) syncRootToWorktree(root *os.Root, wtDir string) {
	if root == nil || strings.TrimSpace(wtDir) == "" {
		return
	}
	const maxCopyBytes = 50 << 20 // 50 MiB total cap per isolated worktree sync
	var copied int64
	_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return nil
		}
		norm := filepath.ToSlash(p)
		if d.IsDir() {
			base := strings.ToLower(d.Name())
			if base == ".git" || base == "node_modules" || base == ".nuxt" || base == ".output" {
				return fs.SkipDir
			}
			if _, verr := m.validateRepoRelPath(norm); verr != nil {
				return fs.SkipDir
			}
			dstDir := filepath.Join(wtDir, filepath.FromSlash(norm))
			_ = os.MkdirAll(dstDir, 0o777)
			_ = os.Chmod(dstDir, 0o777)
			return nil
		}
		if _, verr := m.validateRepoRelPath(norm); verr != nil {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() > 4<<20 || copied+info.Size() > maxCopyBytes {
			return nil
		}
		data, rerr := root.ReadFile(norm)
		if rerr != nil {
			return nil
		}
		dst := filepath.Join(wtDir, filepath.FromSlash(norm))
		_ = os.MkdirAll(filepath.Dir(dst), 0o777)
		if werr := os.WriteFile(dst, data, 0o666); werr == nil {
			copied += int64(len(data))
		}
		return nil
	})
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
