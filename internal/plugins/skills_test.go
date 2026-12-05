package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSkillMarkdownAndLoadDir(t *testing.T) {
	raw := `---
name: Go Reviewer
description: Reviews Go pull requests for concurrency and error-handling bugs.
allowed_tools:
  - docs_search
---
# Go Reviewer

Always check goroutine leaks, context cancellation, and wrapped errors.
`
	p, err := ParseSkillMarkdown(raw, "fallback")
	if err != nil {
		t.Fatalf("ParseSkillMarkdown failed: %v", err)
	}
	if p.Kind != "skill" {
		t.Fatalf("expected kind skill, got %q", p.Kind)
	}
	if p.ID != "go-reviewer" {
		t.Fatalf("expected id go-reviewer, got %q", p.ID)
	}
	if !strings.Contains(p.Instructions, "goroutine leaks") {
		t.Fatalf("unexpected instructions: %q", p.Instructions)
	}
	if len(p.AllowedTools) != 1 || p.AllowedTools[0] != "docs_search" {
		t.Fatalf("unexpected allowed_tools: %+v", p.AllowedTools)
	}

	// Test directory discovery for both <name>/SKILL.md and top-level *.md
	tmp := t.TempDir()
	subDir := filepath.Join(tmp, "k8s-debug")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "SKILL.md"), []byte("---\ndescription: Debug Kubernetes pods\n---\nCheck describe pod and logs.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "sql-helper.md"), []byte("# SQL Helper\n\nAlways use LIMIT on exploratory SELECT queries.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded := LoadSkillsDir(tmp, nil)
	if len(loaded) != 2 {
		t.Fatalf("expected 2 skills, got %d: %+v", len(loaded), loaded)
	}
	summaries := CollectLocalSkills("", tmp, nil)
	if len(summaries) != 2 {
		t.Fatalf("expected 2 collected summaries, got %d", len(summaries))
	}
}
