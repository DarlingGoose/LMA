package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
