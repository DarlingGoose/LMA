package chat

import (
	"context"
	"net"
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

	defsAll, byNameAll := svc.resolveBuiltinTools([]allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolDocsSearch},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolCurrentTime},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolChatSearch},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolMemorySearch},
	})
	if len(defsAll) != 6 || len(byNameAll) != 6 {
		t.Fatalf("expected 6 built-in tools, got defs=%d byName=%d", len(defsAll), len(byNameAll))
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

	out, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolDocsSearch,
	}, map[string]any{"query": "Docker Compose"})
	if err != nil {
		t.Fatalf("docs_search query failed: %v", err)
	}
	if !strings.Contains(out, "README.md") && !strings.Contains(out, "docs/DEPLOYMENT.md") {
		t.Fatalf("expected README.md or docs/DEPLOYMENT.md in results, got:\n%s", out)
	}

	docOut, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolDocsSearch,
	}, map[string]any{"path": "docs/DEPLOYMENT.md"})
	if err != nil {
		t.Fatalf("docs_search path read failed: %v", err)
	}
	if !strings.Contains(docOut, "ghcr.io/darlinggoose/lma-api") {
		t.Fatalf("expected DEPLOYMENT.md content, got:\n%s", docOut)
	}

	if _, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolDocsSearch,
	}, map[string]any{"path": "../../etc/passwd"}); err == nil {
		t.Fatalf("expected path traversal to fail")
	}
	if _, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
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
	out, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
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
	outJSON, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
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

func TestBuiltinWebFetchAndSSRFProtection(t *testing.T) {
	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Example Guide</title><script>evil()</script></head><body><h1>Hello</h1><p>Clean &amp; readable text.</p></body></html>`))
	}))
	defer pageSrv.Close()

	// By default, loopback / private IPs MUST be blocked.
	defaultSvc := &Service{}
	if _, err := defaultSvc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolWebFetch,
	}, map[string]any{"url": "http://127.0.0.1:8079/readyz"}); err == nil {
		t.Fatal("expected loopback URL to be blocked")
	}
	if _, err := defaultSvc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolWebFetch,
	}, map[string]any{"url": "http://169.254.169.254/latest/meta-data/"}); err == nil {
		t.Fatal("expected metadata IP to be blocked")
	}

	// With a public-IP DNS stub + test client routing to pageSrv, HTML is fetched and sanitized.
	pubClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = strings.TrimPrefix(pageSrv.URL, "http://")
			return pageSrv.Client().Transport.RoundTrip(cloned)
		}),
	}
	svc := &Service{
		WebHTTPClient: pubClient,
		WebLookupIP:   func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil },
	}
	out, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolWebFetch,
	}, map[string]any{"url": "https://example.com/guide"})
	if err != nil {
		t.Fatalf("web_fetch failed: %v", err)
	}
	if !strings.Contains(out, "Title: Example Guide") || !strings.Contains(out, "Clean & readable text.") || strings.Contains(out, "evil()") {
		t.Fatalf("unexpected web_fetch output:\n%s", out)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBuiltinCurrentTimeAndOfflineChatMemorySearch(t *testing.T) {
	svc := &Service{}

	nowOut, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolCurrentTime,
	}, map[string]any{"timezone": "UTC"})
	if err != nil {
		t.Fatalf("current_time failed: %v", err)
	}
	if !strings.Contains(nowOut, "ISO-8601:") || !strings.Contains(nowOut, "UTC:") {
		t.Fatalf("unexpected current_time output:\n%s", nowOut)
	}

	chatOut, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{unsaved: true}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolChatSearch,
	}, map[string]any{"query": "hello"})
	if err != nil || !strings.Contains(chatOut, "unavailable") {
		t.Fatalf("expected graceful offline chat_search message, got out=%q err=%v", chatOut, err)
	}

	memOut, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{unsaved: true}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolMemorySearch,
	}, map[string]any{"query": "preferences"})
	if err != nil || !strings.Contains(memOut, "unavailable") {
		t.Fatalf("expected graceful offline memory_search message, got out=%q err=%v", memOut, err)
	}
}

func TestFetchLinkPreviewOpenGraphAndSSRF(t *testing.T) {
	ogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head>
			<meta property="og:title" content="Tokyo Weather Forecast" />
			<meta property="og:description" content="Light rain expected in Tokyo today." />
			<meta property="og:site_name" content="AccuWeather" />
			<meta property="og:image" content="/img/rain.png" />
		</head><body>ok</body></html>`))
	}))
	defer ogSrv.Close()

	// Loopback must be blocked by default.
	defaultSvc := &Service{}
	if _, err := defaultSvc.FetchLinkPreview(context.Background(), "http://127.0.0.1:8080/secret"); err == nil {
		t.Fatal("expected loopback URL to be blocked")
	}

	pubClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = strings.TrimPrefix(ogSrv.URL, "http://")
			resp, err := ogSrv.Client().Transport.RoundTrip(cloned)
			if resp != nil {
				resp.Request = req
			}
			return resp, err
		}),
	}
	svc := &Service{
		WebHTTPClient: pubClient,
		WebLookupIP:   func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil },
	}
	lp, err := svc.FetchLinkPreview(context.Background(), "https://weather.example.com/tokyo")
	if err != nil {
		t.Fatalf("FetchLinkPreview failed: %v", err)
	}
	if lp.Title != "Tokyo Weather Forecast" || lp.SiteName != "AccuWeather" || lp.Image != "https://weather.example.com/img/rain.png" {
		t.Fatalf("unexpected link preview: %+v", lp)
	}
}

func TestBuiltinPullModelPolicyAndValidation(t *testing.T) {
	svc := &Service{}
	defs, byName := svc.resolveBuiltinTools([]allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolPullModel, Policy: "allow"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolSearchOllama, Policy: "ask"},
	})
	if len(defs) != 2 {
		t.Fatalf("expected 2 tool defs, got %d", len(defs))
	}
	pullSpec, ok := byName[BuiltinServerID+"__"+BuiltinToolPullModel]
	if !ok {
		t.Fatalf("expected %s in map", BuiltinServerID+"__"+BuiltinToolPullModel)
	}
	if pullSpec.Policy != "ask" {
		t.Fatalf("expected pull_model to enforce policy=ask even when allow is requested, got %q", pullSpec.Policy)
	}
	if _, err := validatePullModelName("qwen4:35b-a3b"); err != nil {
		t.Fatalf("expected valid model name, got %v", err)
	}
	for _, bad := range []string{"", "qwen4; rm -rf /", "../etc/passwd", "model?x=1"} {
		if _, err := validatePullModelName(bad); err == nil {
			t.Fatalf("expected invalid model name %q to be rejected", bad)
		}
	}
}

func TestBuiltinSearchOllamaModelsHTMLParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/search":
			if got := r.URL.Query()["c"]; len(got) == 0 || got[0] != "local" {
				t.Errorf("expected c=local query param, got %v", got)
			}
			_, _ = w.Write([]byte(`<html><body><ul role="list">
<li class="border-t">
  <a href="/library/qwen4">
    <div><h2 title="qwen4"><span>qwen4</span></h2><span title="Updated December 3, 2026">2d</span></div>
    <div><span class="bg-indigo-50 text-indigo-600">vision</span><span class="bg-indigo-50 text-indigo-600">tools</span><span class="bg-indigo-50 text-indigo-600">thinking</span></div>
    <p class="mt-1 line-clamp-2">Qwen 4 is Alibaba&#39;s newest open model for coding and agents.</p>
    <div>
      <span title="464,841 downloads"><span>464.8K</span></span>
      <span><span>7 tags</span></span>
      <span class="bg-[#ddf4ff] text-blue-600">35b</span>
    </div>
  </a>
</li>
</ul></body></html>`))
		case "/library/qwen4/tags":
			_, _ = w.Write([]byte(`<html><body>
<span id="summary-content">Qwen 4 is Alibaba&#39;s newest open model.</span>
<span class="bg-indigo-50 text-indigo-600">tools</span>
<div class="group px-4 py-3">
  <div class="hidden md:flex flex-col">
    <div class="grid grid-cols-12">
      <span><a href="/library/qwen4:35b-a3b">qwen4:35b-a3b</a></span>
      <p class="col-span-2 text-neutral-500">36GB - 37GB</p>
      <p class="col-span-2 text-neutral-500">1M</p>
      <div class="col-span-2 text-neutral-500">Text, Image</div>
    </div>
    <div class="flex"><span class="font-mono">459a8d86cc84</span>&nbsp;·&nbsp;3 days ago</div>
  </div>
</div>
</body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := &Service{
		OllamaCatalogURL: srv.URL,
		WebHTTPClient:    srv.Client(),
	}

	searchOut, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolSearchOllama,
	}, map[string]any{"query": "qwen4", "capability": "tools", "sort": "newest"})
	if err != nil {
		t.Fatalf("search_ollama_models failed: %v", err)
	}
	for _, want := range []string{"**qwen4**", "vision, tools, thinking", "35b", "464.8K pulls", "7 tags", "Alibaba's newest open model"} {
		if !strings.Contains(searchOut, want) {
			t.Fatalf("expected search output to contain %q, got:\n%s", want, searchOut)
		}
	}

	tagsOut, err := svc.invokeBuiltinTool(context.Background(), builtinToolContext{}, allowedToolSpec{
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolSearchOllama,
	}, map[string]any{"model": "qwen4"})
	if err != nil {
		t.Fatalf("search_ollama_models (tags mode) failed: %v", err)
	}
	for _, want := range []string{"`qwen4:35b-a3b`", "size=36GB - 37GB", "context=1M", "input=Text, Image", "3 days ago"} {
		if !strings.Contains(tagsOut, want) {
			t.Fatalf("expected tags output to contain %q, got:\n%s", want, tagsOut)
		}
	}
}
