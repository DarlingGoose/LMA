package coding_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/domains/coding"
)

func TestIsolatedCodingCreateEditRenameDeleteAndOriginalUntouched(t *testing.T) {
	// Create a real host directory with a dirty untracked file to prove original checkout is never mutated.
	origDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(origDir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	origMain := []byte("package pkg\nfunc Hello() string { return \"old\" }\n")
	origDirty := []byte("dirty untracked local work\n")
	if err := os.WriteFile(filepath.Join(origDir, "pkg", "hello.go"), origMain, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origDir, "pkg", "obsolete.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origDir, "pkg", "oldname.go"), []byte("package pkg\nvar X = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origDir, "dirty_notes.txt"), origDirty, 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, err := coding.NewSessionManager("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	scope := workflow.Scope{
		ProjectID:          "proj-1",
		PrincipalID:        "user-1",
		PrincipalKind:      workflow.PrincipalBrowser,
		StorageMode:        workflow.StorageModeLocal,
		StorageConnectorID: "conn-1",
	}

	sess, err := mgr.OpenSession(coding.OpenSessionRequest{
		RunID:    "run-1",
		Scope:    scope,
		Repo:     coding.RepoIdentity{ID: "repo-immutable-1", Label: "demo", BaseCommit: "abc123def", DirtyBase: true},
		SourceFS: os.DirFS(origDir),
		Autonomy: coding.AutonomyImplement,
	})
	if err != nil {
		t.Fatalf("OpenSession failed: %v", err)
	}
	if sess.WorkDir != "" {
		t.Fatalf("WorkDir must never be exposed in Session metadata")
	}

	// 1. Edit existing file with exact base hash & revision.
	r1, err := mgr.ApplyEdit(scope, sess.ID, coding.FileEditRequest{
		Op:                      coding.OpEdit,
		Path:                    "pkg/hello.go",
		ExpectedBaseHash:        workflow.ComputeBytesHash(origMain),
		ExpectedSessionRevision: 1,
		Content:                 "package pkg\nfunc Hello() string { return \"new\" }\n",
	})
	if err != nil || !r1.Applied || r1.SessionRevision != 2 {
		t.Fatalf("edit failed: %v %+v", err, r1)
	}

	// 2. Create new file.
	r2, err := mgr.ApplyEdit(scope, sess.ID, coding.FileEditRequest{
		Op:                      coding.OpCreate,
		Path:                    "pkg/added.go",
		ExpectedSessionRevision: 2,
		Content:                 "package pkg\nfunc Added() int { return 42 }\n",
	})
	if err != nil || !r2.Applied || r2.SessionRevision != 3 {
		t.Fatalf("create failed: %v %+v", err, r2)
	}

	// 3. Rename file.
	r3, err := mgr.ApplyEdit(scope, sess.ID, coding.FileEditRequest{
		Op:                      coding.OpRename,
		Path:                    "pkg/oldname.go",
		NewPath:                 "pkg/newname.go",
		ExpectedSessionRevision: 3,
	})
	if err != nil || !r3.Applied || r3.SessionRevision != 4 {
		t.Fatalf("rename failed: %v %+v", err, r3)
	}

	// 4. Delete file.
	r4, err := mgr.ApplyEdit(scope, sess.ID, coding.FileEditRequest{
		Op:                      coding.OpDelete,
		Path:                    "pkg/obsolete.go",
		ExpectedSessionRevision: 4,
	})
	if err != nil || !r4.Applied || r4.SessionRevision != 5 {
		t.Fatalf("delete failed: %v %+v", err, r4)
	}

	// Export unified diff.
	diff, err := mgr.ExportDiff(scope, sess.ID)
	if err != nil {
		t.Fatalf("ExportDiff failed: %v", err)
	}
	if len(diff.ChangedFiles) != 5 || !strings.Contains(diff.UnifiedDiff, "+func Hello() string { return \"new\" }") {
		t.Fatalf("unexpected diff export: changed=%v diff=%s", diff.ChangedFiles, diff.UnifiedDiff)
	}

	// Verify original repository including dirty files is completely untouched!
	gotMain, _ := os.ReadFile(filepath.Join(origDir, "pkg", "hello.go"))
	if string(gotMain) != string(origMain) {
		t.Fatalf("original repo file was mutated!")
	}
	gotDirty, _ := os.ReadFile(filepath.Join(origDir, "dirty_notes.txt"))
	if string(gotDirty) != string(origDirty) {
		t.Fatalf("original dirty file was mutated!")
	}
	if _, err := os.Stat(filepath.Join(origDir, "pkg", "obsolete.go")); err != nil {
		t.Fatalf("original obsolete.go should still exist: %v", err)
	}
}

func TestAutonomyBoundariesSecurityGuardsAndConcurrentWorkerOverlap(t *testing.T) {
	mgr, err := coding.NewSessionManager("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	src := fstest.MapFS{
		"main.go": &fstest.MapFile{Data: []byte("package main\nfunc main() {}\n")},
		".env":    &fstest.MapFile{Data: []byte("SECRET=do-not-copy\n")},
	}
	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "user-1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted}

	// Read-only cannot mutate or stage.
	roSess, err := mgr.OpenSession(coding.OpenSessionRequest{
		RunID: "r-ro", Scope: scope, Repo: coding.RepoIdentity{ID: "repo-1", BaseCommit: "sha1"}, SourceFS: src, Autonomy: coding.AutonomyReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ApplyEdit(scope, roSess.ID, coding.FileEditRequest{
		Op: coding.OpEdit, Path: "main.go", ExpectedSessionRevision: 1, Content: "mutated",
	}); workflow.CodeOf(err) != workflow.ErrCodeForbidden {
		t.Fatalf("expected forbidden in read_only, got %v", err)
	}

	// Suggest produces patch only without mutating isolated tree.
	sugSess, err := mgr.OpenSession(coding.OpenSessionRequest{
		RunID: "r-sug", Scope: scope, Repo: coding.RepoIdentity{ID: "repo-1", BaseCommit: "sha1"}, SourceFS: src, Autonomy: coding.AutonomySuggest,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := mgr.ApplyEdit(scope, sugSess.ID, coding.FileEditRequest{
		Op: coding.OpEdit, Path: "main.go", ExpectedSessionRevision: 1, Content: "package main\n// suggested\n",
	})
	if err != nil || rec.Applied || !strings.Contains(rec.UnifiedDiff, "+// suggested") {
		t.Fatalf("expected unapplied patch in suggest mode, got err=%v rec=%+v", err, rec)
	}

	// Implement mode security checks: .git, .github/workflows, traversal, cross-project, stale base, concurrent worker overlap.
	impSess, err := mgr.OpenSession(coding.OpenSessionRequest{
		RunID: "r-imp", Scope: scope, Repo: coding.RepoIdentity{ID: "repo-1", BaseCommit: "sha1"}, SourceFS: src, Autonomy: coding.AutonomyImplement,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, badPath := range []string{".git/config", ".github/workflows/ci.yml", "../escape.go", ".env.local"} {
		if _, err := mgr.ApplyEdit(scope, impSess.ID, coding.FileEditRequest{
			Op: coding.OpCreate, Path: badPath, ExpectedSessionRevision: 1, Content: "bad",
		}); err == nil {
			t.Fatalf("expected forbidden/malformed error for path %q", badPath)
		}
	}

	// Cross-project session access denied.
	otherScope := scope
	otherScope.ProjectID = "proj-OTHER"
	if _, err := mgr.GetSession(otherScope, impSess.ID); workflow.CodeOf(err) != workflow.ErrCodeCrossProjectRef {
		t.Fatalf("expected cross_project_ref, got %v", err)
	}

	// Stale base hash denied.
	if _, err := mgr.ApplyEdit(scope, impSess.ID, coding.FileEditRequest{
		Op: coding.OpEdit, Path: "main.go", ExpectedBaseHash: "sha256:wrong", ExpectedSessionRevision: 1, Content: "x",
	}); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("expected conflict on stale base hash, got %v", err)
	}

	// Worker A edits main.go; Worker B attempting overlapping edit on main.go fails closed with conflict.
	if _, err := mgr.ApplyEdit(scope, impSess.ID, coding.FileEditRequest{
		Op: coding.OpEdit, Path: "main.go", ExpectedSessionRevision: 1, Content: "package main\n// worker A\n", WorkerID: "worker-A",
	}); err != nil {
		t.Fatalf("worker A edit failed: %v", err)
	}
	if _, err := mgr.ApplyEdit(scope, impSess.ID, coding.FileEditRequest{
		Op: coding.OpEdit, Path: "main.go", ExpectedSessionRevision: 2, Content: "package main\n// worker B\n", WorkerID: "worker-B",
	}); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("expected conflict on overlapping worker edit, got %v", err)
	}

	// Canceled session rejects further mutations.
	if err := mgr.CancelSession(scope, impSess.ID, "user canceled"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ApplyEdit(scope, impSess.ID, coding.FileEditRequest{
		Op: coding.OpCreate, Path: "after_cancel.go", ExpectedSessionRevision: 2, Content: "x",
	}); workflow.CodeOf(err) != workflow.ErrCodeConflict {
		t.Fatalf("expected conflict after cancel, got %v", err)
	}
}

func TestCodingCapabilitiesRegisteredInGenericRegistry(t *testing.T) {
	mgr, err := coding.NewSessionManager("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	reg := capability.NewRegistry(capability.RegistryOptions{})
	src := fstest.MapFS{"app.go": &fstest.MapFile{Data: []byte("package app\n")}}
	if err := coding.RegisterCapabilities(reg, mgr, "conn-1", "proj-1", func(repoID string) (fs.FS, coding.RepoIdentity, error) {
		return src, coding.RepoIdentity{ID: repoID, BaseCommit: "sha-1"}, nil
	}); err != nil {
		t.Fatalf("RegisterCapabilities failed: %v", err)
	}

	scope := workflow.Scope{ProjectID: "proj-1", PrincipalID: "u1", PrincipalKind: workflow.PrincipalBrowser, StorageMode: workflow.StorageModeHosted, StorageConnectorID: "conn-1"}
	res, err := reg.Execute(context.Background(), nil, workflow.CapabilityCallRequest{
		RunID: "run-1", TaskID: "t1", Scope: scope, CapabilityID: "coding.session.open",
		Arguments: json.RawMessage(`{"repo_id":"repo-1","autonomy":"suggest"}`),
	})
	if err != nil {
		t.Fatalf("coding.session.open invoke failed: %v", err)
	}
	if !strings.Contains(string(res.Payload), `"autonomy":"suggest"`) {
		t.Fatalf("unexpected open response: %s", string(res.Payload))
	}
}
