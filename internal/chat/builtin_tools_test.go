package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveBuiltinToolsOnlyEnablesRequested(t *testing.T) {
	svc := &Service{}

	defs, byName := svc.resolveBuiltinTools([]allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolDocsSearch},
		{ServerID: "other_mcp", ToolName: "foo"},
	})
	if len(defs) != 1 || len(byName) != 1 {
		t.Fatalf("expected 1 built-in tool, got defs=%d byName=%d", len(defs), len(byName))
	}
	if _, ok := byName["lma_builtin__docs_search"]; !ok {
		t.Fatalf("expected lma_builtin__docs_search in map, got %+v", byName)
	}

	defs2, byName2 := svc.resolveBuiltinTools([]allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolDocsSearch},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch},
	})
	if len(defs2) != 2 || len(byName2) != 2 {
		t.Fatalf("expected 2 built-in tools, got defs=%d byName=%d", len(defs2), len(byName2))
	}
}

func TestBuiltinDocsSearchAndRead(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "README.md"), []byte("# Local Model Anywhere\n\nRun with Docker Compose on port 8080.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".env.compose"), []byte("SUPER_SECRET=12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := &Service{RepoRoot: tmp}

	// Search across embedded docs + repo README.
	out, err := svc.invokeBuiltinTool(context.Background(), allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolDocsSearch,
	}, map[string]any{"query": "Docker Compose"})
	if err != nil {
		t.Fatalf("docs_search query failed: %v", err)
	}
	if !strings.Contains(out, "README.md") && !strings.Contains(out, "docs/DEPLOYMENT.md") {
		t.Fatalf("expected README.md or docs/DEPLOYMENT.md in results, got:\n%s", out)
	}

	// Read embedded doc by exact path.
	docOut, err := svc.invokeBuiltinTool(context.Background(), allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolDocsSearch,
	}, map[string]any{"path": "docs/DEPLOYMENT.md"})
	if err != nil {
		t.Fatalf("docs_search path read failed: %v", err)
	}
	if !strings.Contains(docOut, "ghcr.io/darlinggoose/lma-api") {
		t.Fatalf("expected DEPLOYMENT.md content, got:\n%s", docOut)
	}

	// Reject path traversal and non-indexed secret files.
	if _, err := svc.invokeBuiltinTool(context.Background(), allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolDocsSearch,
	}, map[string]any{"path": "../../etc/passwd"}); err == nil {
		t.Fatalf("expected path traversal to fail")
	}
	if _, err := svc.invokeBuiltinTool(context.Background(), allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolDocsSearch,
	}, map[string]any{"path": ".env.compose"}); err == nil {
		t.Fatalf("expected .env.compose read to be rejected")
	}
}

func TestBuiltinWebSearchHTMLAndJSON(t *testing.T) {
	htmlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "" {
			http.Error(w, "missing q", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`
			<div class="result">
				<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Follama.com%2Flibrary">Ollama <b>Library</b></a>
				<a class="result__snippet">Run open-weight models &amp; tools locally.</a>
			</div>
		`))
	}))
	defer htmlSrv.Close()

	svc := &Service{
		WebSearchURL:  htmlSrv.URL,
		WebHTTPClient: htmlSrv.Client(),
	}
	out, err := svc.invokeBuiltinTool(context.Background(), allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolWebSearch,
	}, map[string]any{"query": "ollama models"})
	if err != nil {
		t.Fatalf("web_search html failed: %v", err)
	}
	if !strings.Contains(out, "Ollama Library") || !strings.Contains(out, "https://ollama.com/library") || !strings.Contains(out, "Run open-weight models & tools locally.") {
		t.Fatalf("unexpected web_search html output:\n%s", out)
	}

	jsonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"LMA Docs","url":"https://lma.darlinggoose.com/doc","content":"Self-hosted local model chat."}]}`))
	}))
	defer jsonSrv.Close()

	svc.WebSearchURL = jsonSrv.URL
	svc.WebHTTPClient = jsonSrv.Client()
	outJSON, err := svc.invokeBuiltinTool(context.Background(), allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolWebSearch,
	}, map[string]any{"query": "local model anywhere"})
	if err != nil {
		t.Fatalf("web_search json failed: %v", err)
	}
	if !strings.Contains(outJSON, "LMA Docs") || !strings.Contains(outJSON, "https://lma.darlinggoose.com/doc") {
		t.Fatalf("unexpected web_search json output:\n%s", outJSON)
	}
}
