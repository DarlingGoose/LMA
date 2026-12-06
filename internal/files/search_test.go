package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSandboxSearchContentAndStat(t *testing.T) {
	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "workspace")
	subDir := filepath.Join(rootDir, "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "hello.txt"), []byte("line one\nfindMe here\nline three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "deep.md"), []byte("# Title\nAnother FINDME match\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.RootDir = rootDir
	cfg.AuditLogPath = filepath.Join(tmp, "audit.jsonl")
	sb, err := NewSandbox(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()

	actor := ActorContext{UserID: "u1", ConnectorID: "c1"}

	// 1. Recursive case-insensitive search finds both files.
	res, err := sb.SearchContent(actor, SearchOptions{Query: "findme"})
	if err != nil {
		t.Fatalf("SearchContent recursive failed: %v", err)
	}
	if res.TotalMatches != 2 || res.FilesMatched != 2 {
		t.Fatalf("expected 2 matches across 2 files, got %+v", res)
	}

	// 2. Non-recursive search in root only finds direct file (hello.txt).
	nonRec := false
	res, err = sb.SearchContent(actor, SearchOptions{Dir: ".", Query: "findme", Recursive: &nonRec})
	if err != nil {
		t.Fatalf("SearchContent non-recursive failed: %v", err)
	}
	if res.TotalMatches != 1 || res.Matches[0].Path != "hello.txt" || res.Matches[0].LineNumber != 2 {
		t.Fatalf("expected 1 match in hello.txt:2, got %+v", res)
	}

	// 3. Extension filter (.md) + regex.
	res, err = sb.SearchContent(actor, SearchOptions{Query: `FIND\w+`, Regex: true, CaseSensitive: true, Ext: ".md"})
	if err != nil {
		t.Fatalf("SearchContent regex+ext failed: %v", err)
	}
	if res.TotalMatches != 1 || res.Matches[0].Path != "nested/deep.md" {
		t.Fatalf("expected 1 match in nested/deep.md, got %+v", res)
	}

	// 4. Stat file (includes line count & size).
	fst, err := sb.Stat(actor, "hello.txt")
	if err != nil {
		t.Fatalf("Stat file failed: %v", err)
	}
	if fst.Entry.IsDir || fst.LineCount != 3 || fst.Entry.SizeBytes == 0 {
		t.Fatalf("unexpected file stat: %+v", fst)
	}

	// 5. Stat directory (includes file count, dir count, total bytes).
	dst, err := sb.Stat(actor, ".")
	if err != nil {
		t.Fatalf("Stat dir failed: %v", err)
	}
	if !dst.Entry.IsDir || dst.FileCount != 2 || dst.DirCount != 1 || dst.TotalBytes <= 0 {
		t.Fatalf("unexpected dir stat: %+v", dst)
	}
}

func TestPathWithinPrefix(t *testing.T) {
	if !PathWithinPrefix("family/recipes/pasta.md", "family") {
		t.Fatal("expected family/recipes/pasta.md within family")
	}
	if !PathWithinPrefix("family", "family") {
		t.Fatal("expected exact prefix match")
	}
	if PathWithinPrefix("family-taxes/2025.pdf", "family") {
		t.Fatal("must not match sibling prefix family-taxes")
	}
	if PathWithinPrefix("../etc/passwd", "family") {
		t.Fatal("must reject path traversal")
	}
	if !PathWithinPrefix("anything/here.txt", ".") {
		t.Fatal("root '.' prefix should allow any sanitized relative path")
	}
}
