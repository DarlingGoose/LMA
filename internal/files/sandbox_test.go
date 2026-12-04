package files

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func newTestSandbox(t *testing.T, maxTotal, maxFile int64) (*Sandbox, string, string) {
	t.Helper()
	base := t.TempDir()
	rootDir := filepath.Join(base, "shared")
	if err := os.MkdirAll(rootDir, 0o750); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(base, "audit.jsonl")
	cfg := DefaultConfig()
	cfg.RootDir = rootDir
	cfg.AuditLogPath = auditPath
	cfg.MaxTotalBytes = maxTotal
	cfg.MaxFileBytes = maxFile
	sb, err := NewSandbox(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sb.Close() })
	return sb, rootDir, auditPath
}

func TestConfigPrecedenceValidationAndUserOnlySave(t *testing.T) {
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	if err := os.MkdirAll(rootDir, 0o750); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(base, "files.yaml")
	auditPath := filepath.Join(base, "outside-audit.jsonl")

	// Audit log inside root_dir MUST be rejected!
	badCfg := DefaultConfig()
	badCfg.RootDir = rootDir
	badCfg.AuditLogPath = filepath.Join(rootDir, "audit.jsonl")
	if err := badCfg.Validate(); err == nil {
		t.Fatal("expected audit_log_path inside root_dir to fail validation")
	}

	// Save valid config atomically with 0600 permissions.
	good := DefaultConfig()
	good.RootDir = rootDir
	good.AuditLogPath = auditPath
	good.MaxTotalBytes = 10 << 20
	good.MaxFileBytes = 2 << 20
	if err := SaveConfig(cfgPath, good); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on files.yaml, got %o", info.Mode().Perm())
	}

	// Precedence: flags > env > file > defaults.
	flagMax := int64(5 << 20)
	env := map[string]string{
		"LMA_FILES_MAX_BYTES": "8388608",
		"LMA_FILES_LABEL":     "env-label",
	}
	loaded, _, err := LoadEffectiveConfig(cfgPath, FlagOverrides{MaxTotalBytes: &flagMax}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if loaded.MaxTotalBytes != flagMax {
		t.Fatalf("flag override did not win: got %d want %d", loaded.MaxTotalBytes, flagMax)
	}
	if loaded.Label != "env-label" {
		t.Fatalf("env override did not win over file: got %q", loaded.Label)
	}

	// Unknown key in files.yaml MUST be rejected.
	unknownPath := filepath.Join(base, "bad.yaml")
	_ = os.WriteFile(unknownPath, []byte("version: 1\nroot_dir: "+rootDir+"\ntoken: should-never-be-here\n"), 0o600)
	if _, _, err := LoadEffectiveConfig(unknownPath, FlagOverrides{}, func(string) string { return "" }); err == nil {
		t.Fatal("expected unknown key 'token' in files.yaml to be rejected")
	}

	// Missing explicitly selected --config MUST be rejected.
	if _, _, err := LoadEffectiveConfig(filepath.Join(base, "missing.yaml"), FlagOverrides{}, func(string) string { return "" }); err == nil {
		t.Fatal("expected missing explicit config file to fail")
	}
}

func TestSandboxTraversalSymlinkHardlinkAndMIMESpoofing(t *testing.T) {
	sb, rootDir, _ := newTestSandbox(t, 1<<20, 256<<10)
	actor := ActorContext{UserID: "u1", ConnectorID: "c1"}

	// 1. Path traversal & absolute path attacks.
	for _, bad := range []string{"../secret.txt", "/etc/passwd", "a/../../etc/passwd", "bad\x00name.txt", `a\b.txt`} {
		if _, _, _, err := sb.ReadBounded(actor, bad, 1024); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("expected ErrPathEscape for %q, got %v", bad, err)
		}
	}

	// 2. Symlink escaping root cannot be listed or read.
	outside := filepath.Join(filepath.Dir(rootDir), "sentinel.txt")
	_ = os.WriteFile(outside, []byte("TOP_SECRET_SENTINEL"), 0o600)
	_ = os.Symlink(outside, filepath.Join(rootDir, "escape.txt"))
	entries, _, err := sb.List(actor, ListOptions{Dir: "."})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == "escape.txt" {
			t.Fatal("symlink escaping root appeared in directory listing")
		}
	}
	if _, _, _, err := sb.ReadBounded(actor, "escape.txt", 1024); err == nil {
		t.Fatal("symlink escaping root was readable")
	}

	// 3. Hard-linked file is rejected.
	_ = os.Link(outside, filepath.Join(rootDir, "hardlink.txt"))
	if _, _, _, err := sb.ReadBounded(actor, "hardlink.txt", 1024); !errors.Is(err, ErrHardLinkRejected) {
		t.Fatalf("expected ErrHardLinkRejected, got %v", err)
	}

	// 4. MIME spoofing: ELF binary disguised as notes.txt or pic.png is rejected.
	elfBytes := []byte{0x7f, 'E', 'L', 'F', 0x02, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00}
	if _, err := sb.Upload(actor, "spoof.txt", int64(len(elfBytes)), bytes.NewReader(elfBytes)); !errors.Is(err, ErrDisallowedType) {
		t.Fatalf("expected ErrDisallowedType for ELF disguised as .txt, got %v", err)
	}
	if _, err := sb.Upload(actor, "spoof.png", int64(len(elfBytes)), bytes.NewReader(elfBytes)); !errors.Is(err, ErrDisallowedType) {
		t.Fatalf("expected ErrDisallowedType for ELF disguised as .png, got %v", err)
	}
}

type failingReader struct {
	data []byte
	sent bool
}

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.sent {
		f.sent = true
		n := copy(p, f.data)
		return n, nil
	}
	return 0, errors.New("connection reset mid-upload")
}

func TestSandboxConcurrentQuotasDisconnectedUploadAndAuditFailClosed(t *testing.T) {
	// Quota allows at most 2 files of 400 bytes each (total 900 bytes).
	sb, rootDir, auditPath := newTestSandbox(t, 900, 450)
	actor := ActorContext{UserID: "u1", ConnectorID: "c1"}

	// 1. Concurrent quota race: 10 goroutines try to upload 400-byte text files simultaneously.
	var succeeded atomic.Int32
	var wg sync.WaitGroup
	payload := bytes.Repeat([]byte("A"), 400)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			name := "file-" + string(rune('a'+idx)) + ".txt"
			if _, err := sb.Upload(actor, name, int64(len(payload)), bytes.NewReader(payload)); err == nil {
				succeeded.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if succeeded.Load() > 2 {
		t.Fatalf("concurrent quota race allowed %d uploads (max 2)", succeeded.Load())
	}

	// 2. Disconnected upload leaves ZERO partial final file.
	if _, err := sb.Upload(actor, "partial.txt", 100, &failingReader{data: []byte("hello")}); err == nil {
		t.Fatal("expected disconnected upload to fail")
	}
	if _, err := os.Stat(filepath.Join(rootDir, "partial.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disconnected upload left partial file behind: %v", err)
	}

	// 3. Audit log integrity verification passes.
	count, err := sb.Audit().VerifyIntegrity()
	if err != nil || count == 0 {
		t.Fatalf("audit integrity check failed: count=%d err=%v", count, err)
	}

	// 4. Fail-closed audit: make audit path unwritable (replace with directory) -> upload MUST fail!
	_ = os.Remove(auditPath)
	_ = os.Mkdir(auditPath, 0o700)
	if _, err := sb.Upload(actor, "unaudited.txt", 5, strings.NewReader("hello")); !errors.Is(err, ErrAuditFailed) {
		t.Fatalf("expected ErrAuditFailed when audit log cannot be written, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, "unaudited.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file was committed despite audit write failure!")
	}
}

func TestExecutionDisabledByDefaultAndHardenedSpecs(t *testing.T) {
	sb, _, _ := newTestSandbox(t, 1<<20, 256<<10)
	actor := ActorContext{UserID: "u1", ConnectorID: "c1"}

	// Disabled by default (execute_mode=none).
	if _, err := sb.Execute(context.Background(), ExecuteRequest{
		ApprovalToken: "approved-1",
		Image:         "alpine:3.20",
		Command:       []string{"echo", "hi"},
		Actor:         actor,
	}); !errors.Is(err, ErrExecutionDisabled) {
		t.Fatalf("expected ErrExecutionDisabled by default, got %v", err)
	}

	// Verify hardened Docker args contain all required isolation flags.
	args := BuildDockerArgs(sb.Config(), "1234567890abcdef", "/tmp/in", "/tmp/scratch", "alpine:3.20", []string{"echo", "ok"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges:true", "--user=65534:65534", "--pids-limit", "--memory", "--cpus", "/tmp/in:/inputs:ro"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("hardened docker args missing %q: %s", want, joined)
		}
	}

	// Verify Restricted Pod Security Standard K8s Job spec.
	spec := BuildKubernetesJobSpec(sb.Config(), "1234567890abcdef", "alpine:3.20", []string{"echo", "ok"})
	if spec["kind"] != "Job" {
		t.Fatalf("expected Job kind, got %v", spec["kind"])
	}
}

func TestMultiDirectoryLabeledSandbox(t *testing.T) {
	base := t.TempDir()
	notesDir := filepath.Join(base, "notes-real")
	workDir := filepath.Join(base, "work-real")
	auditPath := filepath.Join(base, "audit.jsonl")
	if err := os.MkdirAll(notesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "todo.md"), []byte("# Todo\nBuy milk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "spec.txt"), []byte("Project spec v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Duplicate label must be rejected.
	dupCfg := DefaultConfig()
	dupCfg.Dirs = []DirMount{
		{Label: "notes", Path: notesDir},
		{Label: "Notes", Path: workDir},
	}
	dupCfg.AuditLogPath = auditPath
	if err := dupCfg.Validate(); err == nil {
		t.Fatal("expected duplicate case-insensitive label to fail validation")
	}

	// Audit log inside any mounted directory must be rejected.
	badAuditCfg := DefaultConfig()
	badAuditCfg.Dirs = []DirMount{
		{Label: "notes", Path: notesDir},
		{Label: "work", Path: workDir},
	}
	badAuditCfg.AuditLogPath = filepath.Join(workDir, "audit.jsonl")
	if err := badAuditCfg.Validate(); err == nil {
		t.Fatal("expected audit log inside second mount to fail validation")
	}

	cfg := DefaultConfig()
	cfg.Dirs = []DirMount{
		{Label: "notes", Path: notesDir},
		{Label: "work", Path: workDir},
	}
	cfg.AuditLogPath = auditPath

	sb, err := NewSandbox(cfg, nil)
	if err != nil {
		t.Fatalf("NewSandbox multi-dir failed: %v", err)
	}
	defer sb.Close()

	if sb.FriendlyName() != "notes, work" {
		t.Fatalf("unexpected FriendlyName: %q", sb.FriendlyName())
	}

	actor := ActorContext{UserID: "u1", ConnectorID: "c1"}

	// Root list returns the two labeled directories.
	rootEntries, total, err := sb.List(actor, ListOptions{})
	if err != nil {
		t.Fatalf("root List failed: %v", err)
	}
	if total != 2 || len(rootEntries) != 2 || !rootEntries[0].IsDir || rootEntries[0].Path != "notes" || rootEntries[1].Path != "work" {
		t.Fatalf("unexpected root entries: total=%d entries=%+v", total, rootEntries)
	}

	// List inside "notes" returns prefixed path "notes/todo.md".
	notesEntries, _, err := sb.List(actor, ListOptions{Dir: "notes"})
	if err != nil {
		t.Fatalf("notes List failed: %v", err)
	}
	if len(notesEntries) != 1 || notesEntries[0].Path != "notes/todo.md" {
		t.Fatalf("unexpected notes entries: %+v", notesEntries)
	}

	// Cross-mount search at root finds files across both mounts.
	searchEntries, _, err := sb.List(actor, ListOptions{Search: "spec"})
	if err != nil {
		t.Fatalf("cross-mount search failed: %v", err)
	}
	if len(searchEntries) != 1 || searchEntries[0].Path != "work/spec.txt" {
		t.Fatalf("unexpected cross-mount search entries: %+v", searchEntries)
	}

	// Read from second mount.
	data, entry, _, err := sb.ReadBounded(actor, "work/spec.txt", 4096)
	if err != nil {
		t.Fatalf("ReadBounded failed: %v", err)
	}
	if string(data) != "Project spec v1\n" || entry.Path != "work/spec.txt" {
		t.Fatalf("unexpected read result: data=%q entry=%+v", string(data), entry)
	}

	// Upload into "notes", rename within "notes", reject cross-mount rename, then delete.
	upEntry, err := sb.Upload(actor, "notes/new.txt", 5, strings.NewReader("hello"))
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}
	if upEntry.Path != "notes/new.txt" {
		t.Fatalf("unexpected upload path: %q", upEntry.Path)
	}
	if _, err := sb.Rename(actor, "notes/new.txt", "work/new.txt"); err == nil {
		t.Fatal("expected cross-mount rename to be rejected")
	}
	renEntry, err := sb.Rename(actor, "notes/new.txt", "notes/renamed.txt")
	if err != nil {
		t.Fatalf("same-mount rename failed: %v", err)
	}
	if renEntry.Path != "notes/renamed.txt" {
		t.Fatalf("unexpected renamed path: %q", renEntry.Path)
	}
	if err := sb.Delete(actor, "notes/renamed.txt"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	// Quota aggregates across both mounts (todo.md + spec.txt = 2 files).
	q, err := sb.QuotaStatus()
	if err != nil {
		t.Fatalf("QuotaStatus failed: %v", err)
	}
	if q.FileCount != 2 || q.UsedBytes == 0 {
		t.Fatalf("unexpected aggregated quota: %+v", q)
	}

	// Path traversal across mounts is still rejected.
	if _, _, _, err := sb.ReadBounded(actor, "notes/../work/spec.txt", 4096); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape on cross-mount traversal, got %v", err)
	}
}
