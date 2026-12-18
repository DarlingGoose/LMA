package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const musicWidgetYAML = `
version: 1
id: music
kind: http
enabled: true
base_url: http://127.0.0.1:10767/api/v2
tools:
  - name: now_playing
    description: Current song
    method: GET
    path: /playback/now-playing
    read_only: true
  - name: playback
    description: Playback action
    method: POST
    path: /playback/{{action}}
    parameters:
      action:
        type: string
        required: true
        enum: [play, pause]
widgets:
  - id: player
    name: Music player
    revision: 1
    sources:
      - id: current
        tool: now_playing
        decoder: json
        refresh: polling
        interval_seconds: 5
    actions:
      - id: pause
        tool: playback
        confirm: true
        arguments:
          action: pause
        refresh_sources: [current]
    root:
      type: card
      children:
        - type: text
          value: $sources.current.name
        - type: button
          label: Pause
          action_id: pause
`

func TestWidgetIconAndLinkValidation(t *testing.T) {
	p, err := ParseYAML(musicWidgetYAML)
	if err != nil {
		t.Fatal(err)
	}
	p.Widgets[0].Root.Children = append(p.Widgets[0].Root.Children,
		WidgetNode{Type: "icon", Icon: "i-mdi-music-note", Label: "Music"},
		WidgetNode{Type: "link", Icon: "i-lucide-external-link", Label: "Open music", Value: "$sources.current.watch_url"},
	)
	if err := validatePluginWidgets(p); err != nil {
		t.Fatalf("valid icon and link: %v", err)
	}
	p.Widgets[0].Root.Children[2].Icon = "https://example.com/icon.svg"
	if err := validatePluginWidgets(p); err == nil || !strings.Contains(err.Error(), "invalid icon") {
		t.Fatalf("expected actionable icon diagnostic, got %v", err)
	}
	p.Widgets[0].Root.Children[2].Icon = "i-mdi-music-note"
	p.Widgets[0].Root.Children[3].Value = ""
	if err := validatePluginWidgets(p); err == nil || !strings.Contains(err.Error(), "link node requires") {
		t.Fatalf("expected missing URL binding diagnostic, got %v", err)
	}
}

func TestReactiveWidgetSourceValidation(t *testing.T) {
	p, err := ParseYAML(musicWidgetYAML)
	if err != nil {
		t.Fatal(err)
	}
	w := &p.Widgets[0]
	w.Root.Children = append(w.Root.Children, WidgetNode{Type: "input", ID: "query", Label: "Search"})
	w.State = map[string]ParamSpec{"query": {Type: "string", MaxLength: 80}}
	w.Sources[0].Refresh = "manual"
	w.Sources[0].When = "$state.query"
	w.Sources[0].DebounceMS = 300
	if err := validatePluginWidgets(p); err != nil {
		t.Fatalf("valid reactive widget: %v", err)
	}
	if _, err := ValidateWidgetState(*w, map[string]any{"query": "hello"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateWidgetState(*w, map[string]any{"query": strings.Repeat("x", 81)}); err == nil {
		t.Fatal("expected state length error")
	}
	if _, err := ValidateWidgetState(*w, map[string]any{"other": "hello"}); err == nil {
		t.Fatal("expected unknown state error")
	}
	w.Sources = append(w.Sources, WidgetSource{ID: "other", Tool: "now_playing", When: "$sources.current.name"})
	w.Sources[0].When = "$sources.other.name"
	if err := validatePluginWidgets(p); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected dependency cycle, got %v", err)
	}
	w.Sources[0].When = "$state.query"
	if err := validatePluginWidgets(p); err != nil {
		t.Fatalf("valid source dependency: %v", err)
	}
	w.Sources[0].Refresh = "polling"
	if err := validatePluginWidgets(p); err == nil || !strings.Contains(err.Error(), "reactive bindings") {
		t.Fatalf("expected polling rejection, got %v", err)
	}
}

func TestWidgetEventSourceContract(t *testing.T) {
	p, err := ParseYAML(musicWidgetYAML)
	if err != nil {
		t.Fatal(err)
	}
	s := &p.Widgets[0].Sources[0]
	s.Refresh = "event"
	s.IntervalSeconds = 2
	s.Event = &WidgetEvent{Version: 1, Adapter: "http_sse", Path: "/events", Types: []string{"state"}}
	if err := validatePluginWidgets(p); err != nil {
		t.Fatalf("valid SSE source: %v", err)
	}
	s.Event.Path = "/../private"
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("event path traversal accepted")
	}
	s.Event.Path = "/events"
	s.Event.Version = 2
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("unknown event contract accepted")
	}
	s.Event.Version = 1
	s.Refresh = "manual"
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("event adapter on manual source accepted")
	}
}

func TestWidgetSocketIOAndMetricSamplerContracts(t *testing.T) {
	p, err := ParseYAML(musicWidgetYAML)
	if err != nil {
		t.Fatal(err)
	}
	s := &p.Widgets[0].Sources[0]
	s.Refresh, s.IntervalSeconds = "event", 5
	s.Event = &WidgetEvent{Version: 1, Adapter: "socketio", Path: "/socket.io/", Types: []string{"API:Playback"}, Delivery: "snapshot", ReconnectMinSeconds: 2, ReconnectMaxSeconds: 30}
	if err := validatePluginWidgets(p); err != nil {
		t.Fatalf("Socket.IO source: %v", err)
	}
	s.Event.Path = "/../private"
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("unsafe Socket.IO path accepted")
	}
	s.Event.Path = "/socket.io/"
	s.Event.ReconnectMinSeconds = 31
	if err := validatePluginWidgets(p); err == nil {
		t.Fatal("unbounded reconnect policy accepted")
	}

	data, err := os.ReadFile("../../configs/plugins/system-widgets.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseYAML(string(data)); err != nil {
		t.Fatalf("metric sampler example: %v", err)
	}
}

func TestWidgetSSEExampleManifest(t *testing.T) {
	p, err := LoadFile("../../configs/plugins/widget-sse.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("example manifest invalid: %v", err)
	}
}

func TestCollectionAndFormVocabularyValidation(t *testing.T) {
	sources := map[string]bool{"catalog": true}
	state := map[string]bool{"cursor": true, "day": true}
	actions := map[string]bool{"open": true, "submit": true}
	valid := WidgetNode{Type: "column", Children: []WidgetNode{
		{Type: "list", Label: "Books", Items: "$sources.catalog.rows", ItemKey: "id", PageSize: 25, SortFields: []string{"title"}, FilterFields: []string{"author"}, Selectable: true, ActionID: "open", ID: "cursor", NextCursor: "$sources.catalog.next_cursor", Detail: &WidgetNode{Type: "text", Value: "$item.title"}},
		{Type: "form", ActionID: "submit", Children: []WidgetNode{{Type: "date", ID: "day"}}},
	}}
	count := 0
	if err := validateWidgetNode(valid, sources, nil, state, actions, 0, &count); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []WidgetNode{
		{Type: "list", Items: "$sources.catalog.rows", Selectable: true},
		{Type: "table", Items: "$sources.catalog.rows", PageSize: 101},
		{Type: "list", Items: "$item.rows", ItemKey: "id", ActionID: "open"},
		{Type: "list", Items: "$sources.catalog.rows", SortFields: []string{"bad.field"}},
		{Type: "list", Items: "$sources.catalog.rows", NextCursor: "$sources.catalog.next_cursor"},
		{Type: "text", Detail: &WidgetNode{Type: "text"}},
		{Type: "form"},
		{Type: "date"},
	} {
		count = 0
		if err := validateWidgetNode(tc, sources, nil, state, actions, 0, &count); err == nil {
			t.Errorf("accepted invalid %s node: %+v", tc.Type, tc)
		}
	}
}

func TestGalleryRequiresMatchingApprovedImageResource(t *testing.T) {
	base, err := ParseYAML(musicWidgetYAML)
	if err != nil {
		t.Fatal(err)
	}
	w := &base.Widgets[0]
	w.Root = WidgetNode{Type: "gallery", Items: "$sources.current.pages", ItemKey: "id", CaptionField: "title", ResourceID: "page", Variant: "reader"}
	w.Resources = []WidgetResource{{ID: "page", Origin: "https://images.example.com", Source: "current", Path: "pages", ItemKey: "id", URLField: "image_url", MIMETypes: []string{"image/png", "image/jpeg"}}}
	if err := validatePluginWidgets(base); err != nil {
		t.Fatalf("valid gallery: %v", err)
	}
	for name, change := range map[string]func(*WidgetDefinition){
		"wrong source path":    func(w *WidgetDefinition) { w.Resources[0].Path = "covers" },
		"wrong item key":       func(w *WidgetDefinition) { w.Resources[0].ItemKey = "other" },
		"non-image resource":   func(w *WidgetDefinition) { w.Resources[0].MIMETypes = []string{"application/pdf"} },
		"unbounded page size":  func(w *WidgetDefinition) { w.Root.PageSize = 100 },
		"unsafe caption field": func(w *WidgetDefinition) { w.Root.CaptionField = "title.secret" },
		"invalid layout":       func(w *WidgetDefinition) { w.Root.Variant = "title" },
	} {
		t.Run(name, func(t *testing.T) {
			copy := base
			copy.Widgets = append([]WidgetDefinition(nil), base.Widgets...)
			copy.Widgets[0].Resources = append([]WidgetResource(nil), base.Widgets[0].Resources...)
			change(&copy.Widgets[0])
			if err := validatePluginWidgets(copy); err == nil {
				t.Fatal("invalid gallery accepted")
			}
		})
	}
}

func TestReactiveSearchExampleManifest(t *testing.T) {
	data, err := os.ReadFile("../../configs/plugins/reactive-search-widget.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseYAML(string(data)); err != nil {
		t.Fatalf("reactive example invalid: %v", err)
	}
}

func TestWidgetManifestRoundTripAndRegistry(t *testing.T) {
	p, err := ParseYAML(musicWidgetYAML)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := yaml.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	p, err = ParseYAML(string(encoded))
	if err != nil {
		t.Fatal(err)
	}
	registry := NewWidgetRegistry()
	if err := registry.Register("connector-a", p); err != nil {
		t.Fatal(err)
	}
	if got := registry.Search("music", nil, 10); len(got) != 0 {
		t.Fatal("unauthorized search returned widgets")
	}
	allowA := func(connector, plugin string) bool { return connector == "connector-a" && plugin == "music" }
	if got := registry.Search("music", allowA, 10); len(got) != 1 {
		t.Fatalf("search returned %d widgets", len(got))
	}
	entry, ok := registry.Find("connector-a", "music", "player", 1, allowA)
	if !ok || entry.Definition.Name != "Music player" {
		t.Fatalf("pinned revision missing: %+v, %v", entry, ok)
	}
	entry.Definition.Name = "changed"
	entry.Definition.Sources[0].Tool = "changed"
	entry, _ = registry.Find("connector-a", "music", "player", 1, allowA)
	if entry.Definition.Name != "Music player" || entry.Definition.Sources[0].Tool != "now_playing" {
		t.Fatal("returned widget mutated the registry")
	}
	p.Widgets[0].Name = "changed"
	if err := registry.Register("connector-a", p); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("expected immutable revision error, got %v", err)
	}
	p.Widgets[0].Revision = 2
	if err := registry.Register("connector-a", p); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.Find("connector-b", "music", "player", 1, allowA); ok {
		t.Fatal("widget leaked across connectors")
	}
}

func TestCiderWidgetExampleManifest(t *testing.T) {
	raw, err := os.ReadFile("../../configs/plugins/cider-widget.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseYAML(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "http" || len(p.Widgets) != 1 || len(p.Widgets[0].Sources) != 2 {
		t.Fatalf("unexpected Cider example: %+v", p)
	}
	runner := NewCommandRunner([]Plugin{p}, nil)
	summaries := runner.WidgetSummaries()
	if len(summaries) != 1 || summaries[0].PluginID != "cider" || !strings.Contains(string(summaries[0].Definition), `"id":"player"`) {
		t.Fatalf("widget was not advertised: %+v", summaries)
	}
}

func TestCiderV1WidgetExampleManifest(t *testing.T) {
	raw, err := os.ReadFile("../../configs/plugins/cider-v1-widget.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseYAML(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if p.BaseURL != "http://127.0.0.1:10767/api/v1" || len(p.Widgets) != 1 || p.Widgets[0].Root.Type != "column" {
		t.Fatalf("unexpected Cider v1 example: %+v", p)
	}
}

func TestControlsExampleManifest(t *testing.T) {
	raw, err := os.ReadFile("../../configs/plugins/widget-controls.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseYAML(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Widgets) != 1 || p.Widgets[0].Actions[1].ResultSource != "results" {
		t.Fatalf("bad controls example: %+v", p.Widgets)
	}
	p.Enabled = true
	runner := NewCommandRunner([]Plugin{p}, nil)
	confirmed := false
	for _, tool := range runner.MCPSummaries()[0].Tools {
		if tool.Name == "choose_output" {
			confirmed = tool.RequireConfirmation
		}
	}
	if !confirmed {
		t.Fatal("widget mutation tool did not require server-side confirmation")
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"outputs", nil, "Headphones"},
		{"search_catalog", map[string]any{"query": "blue"}, "Blue Train"},
	} {
		result, err := runner.CallMCP(context.Background(), p.ID, tc.tool, tc.args)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(result.Result.Content[0]["text"].(string)), &payload); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(result.Result.Content[0]["text"].(string), tc.want) {
			t.Fatalf("%s returned %+v", tc.tool, payload)
		}
	}
}

func TestWidgetManifestRejectsUnsafeDefinitions(t *testing.T) {
	tests := []struct{ name, old, replacement string }{
		{"write polling", "tool: now_playing", "tool: playback"},
		{"unknown action", "action_id: pause", "action_id: erase"},
		{"unknown source", "$sources.current.name", "$sources.unknown.name"},
		{"expression", "$sources.current.name", "${process.env.SECRET}"},
		{"source cycle", "tool: now_playing\n        decoder:", "tool: now_playing\n        arguments: {x: '$sources.current.name'}\n        decoder:"},
		{"unsafe refresh", "refresh: polling", "refresh: stream"},
		{"unconfirmed mutation", "confirm: true", "confirm: false"},
		{"unknown tool argument", "action: pause", "unexpected: pause"},
		{"invalid static tool argument", "action: pause", "action: erase"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseYAML(strings.Replace(musicWidgetYAML, tt.old, tt.replacement, 1))
			if err == nil {
				t.Fatal("expected invalid manifest")
			}
		})
	}
}

func TestWidgetDisplayFieldsValidation(t *testing.T) {
	for _, tt := range []struct {
		name  string
		node  WidgetNode
		valid bool
	}{
		{"formatted metric", WidgetNode{Type: "statistic", Format: "bytes", Unit: "VRAM"}, true},
		{"unknown format", WidgetNode{Type: "statistic", Format: "javascript"}, false},
		{"unsafe unit", WidgetNode{Type: "statistic", Unit: "<img>"}, false},
		{"invalid slider range", WidgetNode{Type: "slider", ActionID: "set", Min: floatPtr(101)}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			count := 0
			err := validateWidgetNode(tt.node, nil, nil, nil, map[string]bool{"set": true}, 0, &count)
			if (err == nil) != tt.valid {
				t.Fatalf("valid=%v, error=%v", tt.valid, err)
			}
		})
	}
}

func floatPtr(value float64) *float64 { return &value }

func TestValidateWidgetParameters(t *testing.T) {
	def := WidgetDefinition{Parameters: map[string]ParamSpec{
		"device":   {Type: "string", Required: true, Enum: []string{"gpu0", "gpu1"}},
		"interval": {Type: "integer", Default: "5", Minimum: floatPtr(1)},
		"enabled":  {Type: "boolean", Default: "true"},
	}}
	params, err := ValidateWidgetParameters(def, map[string]any{"device": "gpu0"})
	if err != nil || params["interval"] != int64(5) || params["enabled"] != true {
		t.Fatalf("defaults: %+v, %v", params, err)
	}
	for _, invalid := range []map[string]any{{"device": "gpu2"}, {"device": "gpu0", "interval": 0}, {"device": "gpu0", "unknown": 1}, {"device": true}} {
		if _, err := ValidateWidgetParameters(def, invalid); err == nil {
			t.Fatalf("accepted invalid parameters: %+v", invalid)
		}
	}
}

func TestHTTPWidgetSearchUsesToolConstraintsAndProjection(t *testing.T) {
	var gotQuery, gotNestedPath string
	var gotLimit any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("q")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotNestedPath, _ = body["path"].(string)
		gotLimit = body["limit"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"name":"First","large":"discard"},{"name":"Second"},{"name":"Third"}]}`))
	}))
	defer server.Close()
	p, err := ParseYAML(fmt.Sprintf(`version: 1
id: search-widget
kind: http
enabled: true
base_url: %s
tools:
  - name: search
    method: POST
    path: /search
    read_only: true
    trusted_read_only_post: true
    query: {q: "{{query}}"}
    body:
      path: "/catalog/search?q={{query|urlquery}}"
      limit: "{{limit}}"
    response:
      path: results
      fields: {title: name}
      limit: 2
    parameters:
      query: {type: string, required: true}
      limit: {type: integer, required: true, minimum: 1, maximum: 2}
widgets:
  - id: finder
    name: Finder
    revision: 1
    parameters:
      limit: {type: integer, default: "2", minimum: 1, maximum: 2}
      initial_query: {type: string, default: jazz}
    sources:
      - id: initial
        tool: search
        arguments: {query: "$params.initial_query", limit: "$params.limit"}
        decoder: json
        refresh: manual
    actions:
      - id: search
        tool: search
        arguments: {query: "$state.query", limit: "$params.limit"}
        result_source: results
    root:
      type: column
      children:
        - {type: input, id: query, label: Search, action_id: search}
        - {type: list, items: "$sources.results.items"}
`, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateWidgetParameters(p.Widgets[0], map[string]any{"limit": 3}); err == nil {
		t.Fatal("widget maximum bypassed")
	}
	params, err := ValidateWidgetParameters(p.Widgets[0], nil)
	if err != nil || params["limit"] != int64(2) {
		t.Fatalf("normalized params = %#v, %v", params, err)
	}
	resp, err := callHTTPPlugin(context.Background(), p, p.Tools[0], map[string]any{"query": "A&B /", "limit": params["limit"]})
	if err != nil {
		t.Fatal(err)
	}
	if gotQuery != "A&B /" || gotNestedPath != "/catalog/search?q=A%26B+%2F" || gotLimit != float64(2) {
		t.Fatalf("request q=%q path=%q limit=%#v", gotQuery, gotNestedPath, gotLimit)
	}
	items, ok := resp.Result.StructuredContent["items"].([]any)
	if !ok || len(items) != 2 || items[0].(map[string]any)["title"] != "First" {
		t.Fatalf("projected result = %#v", resp.Result.StructuredContent)
	}
}

func TestHTTPResponseProjectionMissingOptionalList(t *testing.T) {
	result, err := projectHTTPResponse([]byte(`{"results":{}}`), HTTPResponseSpec{Path: "results.songs.data", EmptyIfMissing: true})
	if err != nil {
		t.Fatal(err)
	}
	items, ok := result["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("empty projection = %#v", result)
	}
	if _, err := projectHTTPResponse([]byte(`{"results":{}}`), HTTPResponseSpec{Path: "results.songs.data"}); err == nil {
		t.Fatal("missing required path was accepted")
	}
}

func TestWidgetCollectionLayouts(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		variant string
		caption string
		valid   bool
	}{
		{"default list", "list", "", "title", true},
		{"explicit default", "list", "default", "title", true},
		{"grid list", "list", "grid", "book_name", true},
		{"carousel list", "list", "carousel", "title", true},
		{"default table", "table", "", "title", true},
		{"grid table", "table", "grid", "title", false},
		{"carousel table", "table", "carousel", "title", false},
		{"reader list", "list", "reader", "title", false},
		{"unknown layout", "list", "unknown", "title", false},
		{"unsafe caption", "list", "grid", "title.secret", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, err := ParseYAML(musicWidgetYAML)
			if err != nil {
				t.Fatal(err)
			}

			base.Widgets[0].Root = WidgetNode{
				Type:         tc.kind,
				Variant:      tc.variant,
				Items:        "$sources.current.items",
				ItemKey:      "id",
				CaptionField: tc.caption,
				PageSize:     12,
				Children: []WidgetNode{
					{
						Type:  "text",
						Value: "$item.title",
					},
				},
			}

			err = validatePluginWidgets(base)

			if tc.valid && err != nil {
				t.Fatalf("valid collection rejected: %v", err)
			}

			if !tc.valid && err == nil {
				t.Fatal("invalid collection accepted")
			}
		})
	}
}
