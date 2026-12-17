package plugins

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/mcp"
)

func TestAuthenticatedHTTPPluginUsesDeclaredHeaderAndRedactsResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Key") != "secret-value-1234" {
			t.Errorf("missing API key")
		}
		_, _ = w.Write([]byte(`{"echo":"secret-value-1234"}`))
	}))
	defer server.Close()
	p := Plugin{Version: 1, ID: "secured", Name: "Secured", Kind: "http", Enabled: true, BaseURL: server.URL,
		Auth:  &mcp.AuthConfig{Type: "api_key", CredentialKey: "account", Inject: "header", Header: "X-Test-Key"},
		Tools: []CommandToolSpec{{Name: "read", Method: "GET", Path: "/read", ReadOnly: true}}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	runner := NewCommandRunner([]Plugin{p}, nil)
	resp, err := runner.CallMCPWithAuth(context.Background(), "secured", "read", nil, &mcp.CallAuth{AccessToken: "secret-value-1234"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprint(resp.Result.Content), "secret-value-1234") {
		t.Fatal("secret leaked to tool result")
	}
	if _, err := runner.CallMCP(context.Background(), "secured", "read", nil); err == nil {
		t.Fatal("missing credential did not fail closed")
	}
	p.Tools[0].BaseURL = "https://other.test"
	if err := p.Validate(); err == nil {
		t.Fatal("authenticated tool changed origin")
	}
}

func TestHTTPPluginLocalSecretReferenceFailsClosed(t *testing.T) {
	t.Setenv("LMA_TEST_LOCAL_PLUGIN_SECRET", "local-secret-1234")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Key") != "local-secret-1234" {
			t.Error("local secret was not injected")
		}
		_, _ = w.Write([]byte("local-secret-1234"))
	}))
	defer server.Close()
	p := Plugin{Version: 1, ID: "local-secret", Name: "Local secret", Kind: "http", Enabled: true, BaseURL: server.URL,
		Auth:  &mcp.AuthConfig{Type: "local_ref", LocalRef: "LMA_TEST_LOCAL_PLUGIN_SECRET", Inject: "header", Header: "X-Test-Key"},
		Tools: []CommandToolSpec{{Name: "read", Method: "GET", Path: "/read", ReadOnly: true}}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	resp, err := callHTTPPlugin(context.Background(), p, p.Tools[0], nil)
	if err != nil || strings.Contains(fmt.Sprint(resp.Result.Content), "local-secret-1234") {
		t.Fatalf("local-ref call: %+v %v", resp.Result, err)
	}
	t.Setenv("LMA_TEST_LOCAL_PLUGIN_SECRET", "")
	if _, err := callHTTPPlugin(context.Background(), p, p.Tools[0], nil); err == nil {
		t.Fatal("missing local reference did not fail closed")
	}
}

func TestHTTPPluginBasicAuthorization(t *testing.T) {
	expected := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:password-1234"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != expected {
			t.Errorf("incorrect basic Authorization header")
		}
		_, _ = w.Write([]byte("password-1234"))
	}))
	defer server.Close()
	p := Plugin{Version: 1, ID: "basic", Name: "Basic", Kind: "http", Enabled: true, BaseURL: server.URL,
		Auth:  &mcp.AuthConfig{Type: "basic", CredentialKey: "account"},
		Tools: []CommandToolSpec{{Name: "read", Method: "GET", Path: "/read", ReadOnly: true}}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	runner := NewCommandRunner([]Plugin{p}, nil)
	resp, err := runner.CallMCPWithAuth(context.Background(), "basic", "read", nil, &mcp.CallAuth{AccessToken: strings.TrimPrefix(expected, "Basic "), TokenType: "Basic"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprint(resp.Result.Content), "password-1234") {
		t.Fatal("basic password leaked to result")
	}
}

func TestCiderStyleHTTPPluginExecutesThroughLocalRunner(t *testing.T) {
	t.Setenv("CIDER_TOKEN", "local-test-secret")
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("apptoken") != "local-test-secret" {
			t.Errorf("missing local app token")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/playback/now-playing":
			if r.Method != http.MethodGet {
				t.Errorf("method = %s", r.Method)
			}
			_, _ = w.Write([]byte(`{"song":"Example"}`))
		case "/api/v2/playback/play":
			if r.Method != http.MethodPost {
				t.Errorf("method = %s", r.Method)
			}
			_, _ = w.Write([]byte(`{"playing":true}`))
		case "/api/v2/playback/seek":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["position"] != float64(12.5) {
				t.Errorf("seek body = %+v", body)
			}
			_, _ = w.Write([]byte(`{"position":12.5}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	manifest := fmt.Sprintf(`version: 1
id: cider
name: Cider Music
kind: http
enabled: true
base_url: %s/api/v2
headers:
  apptoken: "${CIDER_TOKEN}"
tools:
  - name: now_playing
    description: Current song
    method: GET
    path: /playback/now-playing
    read_only: true
  - name: playback
    description: Control playback
    method: POST
    path: /playback/{{action}}
    parameters:
      action:
        type: string
        required: true
        enum: [play, pause]
  - name: seek
    description: Seek
    method: POST
    path: /playback/seek
    body:
      position: "{{position}}"
    parameters:
      position:
        type: number
        required: true
        minimum: 0
`, server.URL)
	p, err := ParseYAML(manifest)
	if err != nil {
		t.Fatal(err)
	}
	runner := NewCommandRunner([]Plugin{p}, nil)
	if runner.Count() != 1 || !runner.Handles("cider") {
		t.Fatal("HTTP plugin was not registered")
	}
	summaries := runner.MCPSummaries()
	if len(summaries) != 1 || summaries[0].Transport != "plugin-http" || len(summaries[0].Tools) != 3 {
		t.Fatalf("summaries = %+v", summaries)
	}
	for _, tool := range summaries[0].Tools {
		if tool.Name == "playback" && !tool.RequireConfirmation {
			t.Fatal("mutation tool lacks confirmation")
		}
	}
	read, err := runner.CallMCP(context.Background(), "cider", "now_playing", map[string]any{})
	if err != nil || read.Result.StructuredContent["song"] != "Example" {
		t.Fatalf("read = %+v err=%v", read, err)
	}
	if _, err := runner.CallMCP(context.Background(), "cider", "playback", map[string]any{"action": "delete"}); err == nil {
		t.Fatal("enum bypassed")
	}
	if _, err := runner.CallMCP(context.Background(), "cider", "playback", map[string]any{"action": "play"}); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.CallMCP(context.Background(), "cider", "seek", map[string]any{"position": 12.5}); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.CallMCP(context.Background(), "cider", "seek", map[string]any{"position": -1}); err == nil {
		t.Fatal("minimum bypassed")
	}
	if calls != 3 {
		t.Fatalf("HTTP calls = %d, want 3", calls)
	}
}

func TestHTTPProjectionFailureKeepsBoundedDiagnosticAndOriginal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"00123"}]}`))
	}))
	defer server.Close()
	p, err := ParseYAML(fmt.Sprintf(`version: 1
id: projection_failure
kind: http
enabled: true
base_url: %s
tools:
  - name: search
    method: GET
    path: /search
    read_only: true
    response:
      path: missing
      fields: {id: id}
`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	call, err := callHTTPPlugin(context.Background(), p, p.Tools[0], nil)
	if err != nil || !call.Result.IsError {
		t.Fatalf("projection failure should be a failed result: %+v, %v", call, err)
	}
	if !strings.Contains(call.RawResponse, `"00123"`) || !strings.Contains(fmt.Sprint(call.Result.Content), "projection_failed") {
		t.Fatalf("diagnostic or original response lost: %+v", call)
	}
}

func TestHTTPPluginAcceptsStructuredResponseAboveCommandLimit(t *testing.T) {
	large := `{"results":[{"id":"catalog-123","description":"` + strings.Repeat("x", 40<<10) + `"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(large))
	}))
	defer server.Close()
	p, err := ParseYAML(fmt.Sprintf(`version: 1
id: catalog
name: Catalog
kind: http
enabled: true
base_url: %s
tools:
  - name: search
    method: GET
    path: /search
    read_only: true
`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	response, err := callHTTPPlugin(context.Background(), p, p.Tools[0], map[string]any{})
	if err != nil || len(response.Result.Content) == 0 || response.Result.Content[0]["text"] != large {
		t.Fatalf("large JSON response should be delivered for later compaction: %v", err)
	}
}

func TestHTTPPluginRejectsDynamicOriginAndUndeclaredBindings(t *testing.T) {
	base := `version: 1
id: test-http
kind: http
enabled: true
base_url: http://localhost:10767/api/v2
tools:
  - name: read
    description: Read
    method: GET
    path: /{{path}}
    read_only: true
`
	if _, err := ParseYAML(base); err == nil || !strings.Contains(err.Error(), "undeclared parameter") {
		t.Fatalf("expected undeclared parameter rejection, got %v", err)
	}
	if _, err := ParseYAML(strings.Replace(base, "http://localhost:10767/api/v2", "file:///tmp/data", 1)); err == nil {
		t.Fatal("non-HTTP origin accepted")
	}
}

func TestTrustedReadOnlyPostAndHTTPFeatures(t *testing.T) {
	var query, proxyPath string
	override := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("term")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		proxyPath, _ = body["path"].(string)
		if body["limit"] != float64(5) {
			t.Errorf("numeric body = %#v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"a","name":"First","extra":"`))
		_, _ = w.Write([]byte(strings.Repeat("x", 40<<10)))
		_, _ = w.Write([]byte(`"},{"id":"b","name":"Second"}]}`))
	}))
	defer override.Close()
	manifest := fmt.Sprintf(`version: 1
id: discovery
kind: http
enabled: true
base_url: http://localhost:1
tools:
  - name: search
    method: POST
    base_url: %s
    path: /amapi/run-v3
    read_only: true
    trusted_read_only_post: true
    query:
      term: "{{query}}"
    body:
      path: "/v1/search?term={{query|urlquery}}"
      limit: "{{limit}}"
    response:
      path: data
      fields: {id: id, title: name}
      limit: 1
    parameters:
      query: {type: string, required: true}
      limit: {type: integer, required: true, minimum: 1, maximum: 10}
`, override.URL)
	p, err := ParseYAML(manifest)
	if err != nil {
		t.Fatal(err)
	}
	summary := NewCommandRunner([]Plugin{p}, nil).MCPSummaries()[0].Tools[0]
	if !summary.ReadOnlyHint || summary.RequireConfirmation {
		t.Fatalf("read-only POST summary = %+v", summary)
	}
	resp, err := callHTTPPlugin(context.Background(), p, p.Tools[0], map[string]any{"query": "A&B /", "limit": 5})
	if err != nil {
		t.Fatal(err)
	}
	if query != "A&B /" || proxyPath != "/v1/search?term=A%26B+%2F" {
		t.Fatalf("query=%q proxy=%q", query, proxyPath)
	}
	items, ok := resp.Result.StructuredContent["items"].([]any)
	if !ok || len(items) != 1 || items[0].(map[string]any)["title"] != "First" {
		t.Fatalf("projection = %#v", resp.Result.StructuredContent)
	}
	if !strings.Contains(resp.RawResponse, `"id":"b"`) || strings.Contains(fmt.Sprint(resp.Result.Content), `"id":"b"`) {
		t.Fatalf("projection did not keep raw response separate from model output")
	}
	if _, err := callHTTPPlugin(context.Background(), p, p.Tools[0], map[string]any{"query": "ok", "limit": 11}); err == nil {
		t.Fatal("maximum bypassed")
	}
	if _, err := ParseYAML(strings.Replace(manifest, "    trusted_read_only_post: true\n", "", 1)); err == nil {
		t.Fatal("untrusted POST marked read-only")
	}
}

func TestHTTPVolumeGuardPreflight(t *testing.T) {
	volume := 0.8
	var plays, pauses, sets int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/playback/volume":
			if r.Method == "GET" {
				_, _ = fmt.Fprintf(w, `{"volume":%v}`, volume)
			} else {
				var body struct {
					Volume float64 `json:"volume"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				volume = body.Volume
				sets++
				_, _ = w.Write([]byte(`{}`))
			}
		case "/playback/play":
			plays++
			_, _ = w.Write([]byte(`{}`))
		case "/playback/pause":
			pauses++
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	p, err := ParseYAML(fmt.Sprintf(`version: 1
id: player
kind: http
enabled: true
base_url: %s
tools:
  - name: volume
    method: GET
    path: /playback/volume
    read_only: true
  - name: set_volume
    method: POST
    path: /playback/volume
    body: {volume: "{{volume}}"}
    parameters:
      volume: {type: number, required: true, minimum: 0, maximum: 0.2}
  - name: play
    method: POST
    path: /playback/play
    safeguards:
      volume_guard:
        read_tool: volume
        set_tool: set_volume
        value_path: volume
        set_parameter: volume
        maximum: 0.15
`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	_, err = callHTTPPlugin(context.Background(), p, p.Tools[2], nil)
	if err != nil || volume != 0.15 || plays != 1 || sets != 1 {
		t.Fatalf("guard: volume=%v plays=%d sets=%d err=%v", volume, plays, sets, err)
	}
	volume = 0.1
	_, err = callHTTPPlugin(context.Background(), p, p.Tools[2], nil)
	if err != nil || volume != 0.1 || sets != 1 {
		t.Fatalf("low volume changed: volume=%v sets=%d err=%v", volume, sets, err)
	}
	volume = 0.8
	p.Tools[0].Path = "/missing"
	if _, err := callHTTPPlugin(context.Background(), p, p.Tools[2], nil); err == nil || plays != 2 {
		t.Fatalf("guard did not abort: err=%v plays=%d", err, plays)
	}
	p.Tools[0].Path = "/playback/volume"
	p.Tools[2].Path = "/playback/{{action}}"
	p.Tools[2].Parameters = map[string]ParamSpec{"action": {Type: "string", Required: true, Enum: []string{"play", "pause"}}}
	p.Tools[2].Safeguards.VolumeGuard.WhenParameter = "action"
	p.Tools[2].Safeguards.VolumeGuard.WhenValues = []string{"play"}
	if _, err := callHTTPPlugin(context.Background(), p, p.Tools[2], map[string]any{"action": "pause"}); err != nil || sets != 1 || pauses != 1 {
		t.Fatalf("pause changed volume: err=%v sets=%d pauses=%d", err, sets, pauses)
	}
}

func TestHTTPPluginBodylessPOSTOmitsGlobalContentType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/playback/play" {
			if r.Header.Get("Content-Type") != "" || r.ContentLength > 0 {
				http.Error(w, "empty JSON body", http.StatusBadRequest)
				return
			}
		} else if r.URL.Path == "/playback/volume" {
			if r.Header.Get("Content-Type") != "application/json" {
				http.Error(w, "missing JSON content type", http.StatusBadRequest)
				return
			}
		} else {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	p, err := ParseYAML(fmt.Sprintf(`version: 1
id: cider
kind: http
enabled: true
base_url: %s
headers:
  Content-Type: application/json
tools:
  - name: play
    method: POST
    path: /playback/play
  - name: volume
    method: POST
    path: /playback/volume
    body: {volume: 0.15}
`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range p.Tools {
		if _, err := callHTTPPlugin(context.Background(), p, tool, nil); err != nil {
			t.Fatalf("%s: %v", tool.Name, err)
		}
	}
}
