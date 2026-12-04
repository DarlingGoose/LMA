package opencode

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/files"
)

func TestOpenCodeWorkspaceDiffApprovalSandboxAndEscapes(t *testing.T) {
	base := t.TempDir()
	repoDir := filepath.Join(base, "my-repo")
	_ = os.MkdirAll(repoDir, 0o750)
	_ = os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n"), 0o640)

	cfg := DefaultConfig()
	cfg.RepoPath = repoDir
	cfg.AuditLogPath = filepath.Join(base, "opencode-audit.jsonl")
	cfg.ExecuteMode = "docker"

	mgr, err := NewWorkspaceManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	sess, err := mgr.CreateSession("alice", "conn-1")
	if err != nil {
		t.Fatal(err)
	}

	// 1. .git metadata, .env, and traversal paths must be rejected.
	for _, bad := range []string{".git/config", ".gitmodules", ".env", "../outside.txt"} {
		if _, err := mgr.ProposeEdit("alice", sess.ID, bad, "evil"); !errors.Is(err, ErrForbiddenPath) {
			t.Fatalf("expected ErrForbiddenPath for %q, got %v", bad, err)
		}
	}

	// 2. Propose & apply valid diff -> updates repo file cleanly.
	edit, err := mgr.ProposeEdit("alice", sess.ID, "main.go", "package main\nfunc main() {}\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.ApplyEdit("alice", sess.ID, edit.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(repoDir, "main.go"))
	if !strings.Contains(string(got), "func main()") {
		t.Fatalf("applied edit not written: %s", string(got))
	}

	// 3. Git push is denied unconditionally.
	if _, err := mgr.RequestCommand("alice", sess.ID, "git", []string{"push", "origin", "main"}); !errors.Is(err, ErrGitPushDenied) {
		t.Fatalf("expected ErrGitPushDenied, got %v", err)
	}

	// 4. Single-use Allow-once / Reject: allow once builds isolated docker args; replay is rejected!
	cmdReq, err := mgr.RequestCommand("alice", sess.ID, "go", []string{"test", "./..."})
	if err != nil {
		t.Fatal(err)
	}
	_, dockerArgs, err := mgr.ResolveCommandApproval("alice", sess.ID, cmdReq.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(dockerArgs, " ")
	if !strings.Contains(joined, "--network=none") || !strings.Contains(joined, "--cap-drop=ALL") {
		t.Fatalf("expected isolated docker args, got %s", joined)
	}
	if _, _, err := mgr.ResolveCommandApproval("alice", sess.ID, cmdReq.ID, true); !errors.Is(err, ErrApprovalUsed) {
		t.Fatalf("replayed approval expected ErrApprovalUsed, got %v", err)
	}

	// 5. Another user cannot access Alice's session.
	if _, err := mgr.ProposeEdit("bob", sess.ID, "main.go", "hack"); err == nil {
		t.Fatal("other user must not access Alice's coding session")
	}
	_ = files.ErrExecutionDisabled
}
