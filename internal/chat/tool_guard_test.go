package chat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/mcp"
)

func TestDiscoveredMCPPolicy(t *testing.T) {
	tests := []struct {
		name         string
		follow       bool
		saved        *mcp.ToolPolicy
		tool         mcp.RegisteredTool
		grantConfirm bool
		wantPolicy   string
		wantAlways   bool
		wantInclude  bool
	}{
		{"legacy defaults to ask", false, nil, mcp.RegisteredTool{}, false, "ask", false, true},
		{"saved default allows", true, nil, mcp.RegisteredTool{}, false, "allow", false, true},
		{"saved allow", true, &mcp.ToolPolicy{Allowed: true}, mcp.RegisteredTool{}, false, "allow", false, true},
		{"saved ask", true, &mcp.ToolPolicy{Allowed: true, RequireConfirmation: true}, mcp.RegisteredTool{}, false, "ask", true, true},
		{"saved deny", true, &mcp.ToolPolicy{Allowed: false}, mcp.RegisteredTool{}, false, "", false, false},
		{"legacy still denies", false, &mcp.ToolPolicy{Allowed: false}, mcp.RegisteredTool{}, false, "", false, false},
		{"server confirms", true, &mcp.ToolPolicy{Allowed: true}, mcp.RegisteredTool{RequireConfirmation: true}, false, "ask", true, true},
		{"destructive confirms", true, nil, mcp.RegisteredTool{DestructiveHint: true}, false, "ask", true, true},
		{"grant confirms", true, nil, mcp.RegisteredTool{}, true, "ask", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy, _, always, include := discoveredMCPPolicy(tt.follow, tt.saved, tt.tool, tt.grantConfirm)
			if policy != tt.wantPolicy || always != tt.wantAlways || include != tt.wantInclude {
				t.Fatalf("got policy=%q always=%v include=%v", policy, always, include)
			}
		})
	}
}

func TestServerConfirmationCannotBeSuppressedForChat(t *testing.T) {
	if !requiresToolApproval(allowedToolSpec{Policy: "ask", AlwaysConfirm: true}, true, false) {
		t.Fatal("server confirmation must require approval on every call")
	}
	if requiresToolApproval(allowedToolSpec{Policy: "ask"}, true, false) {
		t.Fatal("ordinary ask tool should use the chat approval")
	}
	if requiresToolApproval(allowedToolSpec{Policy: "allow"}, false, false) {
		t.Fatal("allowed tool should not prompt")
	}
}

func TestToolCallBudgetRepeatAndClamp(t *testing.T) {
	b := NewToolCallBudget(20)
	if b.CheckRepeat("search", map[string]any{"q": "go"}) {
		t.Fatal("first call must not be flagged as repeat")
	}
	if !b.CheckRepeat("search", map[string]any{"q": "go"}) {
		t.Fatal("identical second call must be flagged as repeat")
	}
	if b.CheckRepeat("search", map[string]any{"q": "rust"}) {
		t.Fatal("different args must not be flagged as repeat")
	}

	c1 := b.ClampOutput("1234567890")
	if c1 != "1234567890" {
		t.Fatalf("unexpected first clamp: %q", c1)
	}
	c2 := b.ClampOutput("abcdefghijklmnop")
	if !strings.Contains(c2, "truncated") {
		t.Fatalf("expected second output to be truncated at budget, got %q", c2)
	}
	c3 := b.ClampOutput("more")
	if !strings.Contains(c3, "omitted") {
		t.Fatalf("expected third output to be omitted when budget exhausted, got %q", c3)
	}
}

func TestResolveToolCallWebAliasPreservesAuthorizationAndApproval(t *testing.T) {
	const requested = "lma_web__search"
	if _, _, _, ok := resolveToolCall(requested, nil, nil); ok {
		t.Fatal("ungranted web alias must not resolve")
	}
	builtin := BuiltinServerID + "__" + BuiltinToolWebSearch
	allowed := map[string]allowedToolSpec{builtin: {ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "ask"}}
	alias, spec, _, ok := resolveToolCall(requested, allowed, nil)
	if !ok || alias != builtin || spec.Policy != "ask" {
		t.Fatalf("expected built-in Ask policy, got alias=%q spec=%+v ok=%v", alias, spec, ok)
	}
	allowed[requested] = allowedToolSpec{ServerID: "lma_web", ToolName: "search", Policy: "ask"}
	alias, spec, _, ok = resolveToolCall(requested, allowed, nil)
	if !ok || alias != requested || spec.ServerID != "lma_web" {
		t.Fatalf("exact authorized MCP tool must take precedence, got alias=%q spec=%+v", alias, spec)
	}
}

func TestReadFileAliasRequiresGrantedReadTool(t *testing.T) {
	if _, _, _, ok := resolveToolCall("lma_files__read_file", nil, nil); ok {
		t.Fatal("read_file alias must not grant file access")
	}
	allowed := map[string]allowedToolSpec{"lma_files__read": {ServerID: "lma_files", ToolName: "read"}}
	alias, spec, _, ok := resolveToolCall("lma_files__read_file", allowed, nil)
	if !ok || alias != "lma_files__read" || spec.ToolName != "read" {
		t.Fatalf("expected authorized read alias, got %q %+v %v", alias, spec, ok)
	}
}

func TestArtifactReaderAlwaysExposedInToolCatalog(t *testing.T) {
	defs, specs := registerBuiltInMemoryAndHistoryTools(nil, nil, true, false)
	selected, selectedSpecs, _ := PrepareToolCatalog(defs, specs, nil, nil, "hello", 4096)
	if selectedSpecs[ToolReadToolResult].ToolName != "read_tool_result" || findToolDefinition(selected, ToolReadToolResult) == nil {
		t.Fatal("tool result reader must be available before an artifact is emitted")
	}
}

func TestLazyToolCatalogSearchAndActivate(t *testing.T) {
	var defs []map[string]any
	tmap := map[string]allowedToolSpec{}
	for i := 0; i < 15; i++ {
		alias := fmt.Sprintf("srv%d__tool_%d", i%3, i)
		desc := "general helper"
		if i == 7 {
			alias = "git__list_commits"
			desc = "List recent git commits in repository"
		}
		defs = append(defs, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        alias,
				"description": desc,
			},
		})
		tmap[alias] = allowedToolSpec{ServerID: "git", ToolName: alias}
	}

	cat := NewLazyToolCatalog(defs, tmap)
	summary, loaded := cat.SearchAndActivate("git commits", 3)
	if !strings.Contains(summary, "git__list_commits") || len(loaded) == 0 || loaded[0].Alias != "git__list_commits" {
		t.Fatalf("expected git__list_commits top match, got summary=%q loaded=%d", summary, len(loaded))
	}
	// A second search may find other matches, but never reloads the same schema.
	_, loadedAgain := cat.SearchAndActivate("git commits", 1)
	for _, entry := range loadedAgain {
		if entry.Alias == "git__list_commits" {
			t.Fatalf("already-loaded tool returned twice: %+v", loadedAgain)
		}
	}
}

func TestLazyToolCatalogRanksSpecificTermsAndSchemaFields(t *testing.T) {
	defs := []map[string]any{
		{"function": map[string]any{"name": "git__list_branches", "description": "List repository branches and refs"}},
		{"function": map[string]any{"name": "git__list_commits", "description": "List repository commit history"}},
		{"function": map[string]any{"name": "library__find_video", "description": "Find a library video", "parameters": map[string]any{"properties": map[string]any{"watch_url": map[string]any{"description": "Playback URL for the selected video"}}}}},
		{"function": map[string]any{"name": "library__find_book", "description": "Find a library book"}},
	}
	specs := map[string]allowedToolSpec{}
	for _, def := range defs {
		fn := def["function"].(map[string]any)
		alias := fn["name"].(string)
		specs[alias] = allowedToolSpec{ServerID: strings.Split(alias, "__")[0], ToolName: alias, Policy: "ask"}
	}
	cat := NewLazyToolCatalog(defs, specs)
	_, loaded := cat.SearchAndActivate("recent commits", 1)
	if len(loaded) != 1 || loaded[0].Alias != "git__list_commits" {
		t.Fatalf("specific commit tool should rank first: %+v", loaded)
	}
	_, loaded = cat.SearchAndActivate("watch url", 1)
	if len(loaded) != 1 || loaded[0].Alias != "library__find_video" {
		t.Fatalf("schema field should make video tool discoverable: %+v", loaded)
	}
	if loaded[0].Spec.Policy != "ask" {
		t.Fatalf("search must preserve approval policy: %+v", loaded[0].Spec)
	}
}

func TestLazyToolCatalogIndexesOnlyAuthorizedDefinitions(t *testing.T) {
	defs := []map[string]any{
		{"function": map[string]any{"name": "public__search", "description": "Search public records"}},
		{"function": map[string]any{"name": "private__delete", "description": "Delete private records"}},
	}
	specs := map[string]allowedToolSpec{"public__search": {ServerID: "public", ToolName: "search"}}
	cat := NewLazyToolCatalog(defs, specs)
	_, loaded := cat.SearchAndActivate("delete private", 3)
	if len(loaded) != 0 {
		t.Fatalf("unauthorized tool entered search index: %+v", loaded)
	}
}

func TestLazyToolCatalogPreservesAskApprovalPolicy(t *testing.T) {
	defs := []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "gpu-monitor__gpu_vram",
				"description": "Check NVIDIA GPU VRAM usage",
			},
		},
	}
	tmap := map[string]allowedToolSpec{
		"gpu-monitor__gpu_vram": {
			ServerID: "gpu-monitor",
			ToolName: "gpu_vram",
			Policy:   "ask",
		},
	}
	cat := NewLazyToolCatalog(defs, tmap)
	_, loaded := cat.SearchAndActivate("gpu vram", 3)
	if len(loaded) != 1 {
		t.Fatalf("expected 1 loaded tool, got %d", len(loaded))
	}
	if loaded[0].Spec.Policy != "ask" {
		t.Fatalf("expected Policy=ask on discovered tool, got %q", loaded[0].Spec.Policy)
	}
}

func TestSelectInitialToolsKeepsDiscoveryPath(t *testing.T) {
	var defs []map[string]any
	specs := map[string]allowedToolSpec{}
	for _, name := range []string{"web__search", "git__commits", "files__read", "calendar__events"} {
		defs = append(defs, map[string]any{"function": map[string]any{"name": name, "description": name}})
		specs[name] = allowedToolSpec{ServerID: strings.Split(name, "__")[0], Policy: "ask"}
	}
	selected, selectedSpecs := SelectInitialTools(defs, specs, "Search the web and read files", 4096)
	if len(selected) != 2 || len(selectedSpecs) != 2 {
		t.Fatalf("4k window should expose at most two direct tools, got %d", len(selected))
	}
	cat := NewLazyToolCatalog(defs, specs)
	for alias := range selectedSpecs {
		cat.MarkLoaded(alias)
	}
	_, loaded := cat.SearchAndActivate("calendar events", 2)
	if len(loaded) != 1 || loaded[0].Alias != "calendar__events" || loaded[0].Spec.Policy != "ask" {
		t.Fatalf("hidden authorized tool should remain discoverable with ask policy: %+v", loaded)
	}
}

func TestPrepareToolCatalogAlwaysExposesDiscovery(t *testing.T) {
	directDefs := []map[string]any{{"function": map[string]any{"name": "web__search", "description": "Search web pages"}}}
	directSpecs := map[string]allowedToolSpec{"web__search": {ServerID: "web", ToolName: "search"}}
	discoverableDefs := []map[string]any{{"function": map[string]any{"name": "calendar__events", "description": "Read calendar events"}}}
	discoverableSpecs := map[string]allowedToolSpec{"calendar__events": {ServerID: "calendar", ToolName: "events", Policy: "ask"}}
	selected, specs, catalog := PrepareToolCatalog(directDefs, directSpecs, discoverableDefs, discoverableSpecs, "Hello", 4096)
	if catalog == nil || len(selected) != 1 || len(specs) != 1 {
		t.Fatalf("expected discovery-only prompt for unmatched task, got %d definitions and %d specs", len(selected), len(specs))
	}
	if _, ok := specs[ToolFindMCPTools]; !ok {
		t.Fatal("discovery tool missing from initial prompt")
	}
	_, loaded := catalog.SearchAndActivate("calendar events", 2)
	if len(loaded) != 1 || loaded[0].Spec.Policy != "ask" {
		t.Fatalf("discoverable MCP tool lost approval policy: %+v", loaded)
	}
	entry, ok := catalog.Lookup("calendar__events")
	if !ok || entry.Spec.ServerID != "calendar" || entry.Spec.Policy != "ask" {
		t.Fatalf("direct Lookup should find deferred MCP tool with ask policy: ok=%v entry=%+v", ok, entry)
	}
}

func TestValidateToolArgumentsPreDispatchHook(t *testing.T) {
	def := map[string]any{
		"type": "function",
		"function": map[string]any{
			"name": "lma_files__read",
			"parameters": map[string]any{
				"type":                 "object",
				"required":             []string{"file"},
				"additionalProperties": false,
				"properties": map[string]any{
					"file":         map[string]any{"type": "string", "minLength": 1},
					"max_bytes":    map[string]any{"type": "integer", "minimum": 1, "maximum": 10000},
					"connector_id": map[string]any{"type": "string"},
				},
			},
		},
	}

	if err := ValidateToolArguments(def, map[string]any{"file": "notes.txt", "max_bytes": 512}); err != nil {
		t.Fatalf("valid arguments rejected: %v", err)
	}
	if err := ValidateToolArguments(def, map[string]any{}); err == nil || !strings.Contains(err.Error(), "missing required field") {
		t.Fatalf("expected missing required field error, got %v", err)
	}
	quoted := map[string]any{"file": "notes.txt", "max_bytes": "512"}
	if err := ValidateToolArguments(def, quoted); err != nil || quoted["max_bytes"] != float64(512) {
		t.Fatalf("quoted integer should normalize, got args=%v err=%v", quoted, err)
	}
	if err := ValidateToolArguments(def, map[string]any{"file": "notes.txt", "max_bytes": "512.5"}); err == nil || !strings.Contains(err.Error(), "expected type") {
		t.Fatalf("expected type mismatch error, got %v", err)
	}
	if err := ValidateToolArguments(def, map[string]any{"file": "notes.txt", "unexpected": true}); err == nil || !strings.Contains(err.Error(), "additional property") {
		t.Fatalf("expected additional property error, got %v", err)
	}
}
