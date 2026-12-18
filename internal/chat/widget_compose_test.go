package chat

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestComposeUIUsesAuthorizedWidgetsAndRejectsUnsafeShapes(t *testing.T) {
	candidate := widgetCandidate{ConnectorID: "device-a", PluginID: "library", Definition: plugins.WidgetDefinition{ID: "video", Name: "Video", Revision: 4, Parameters: map[string]plugins.ParamSpec{"id": {Type: "string", Required: true}}}}
	svc := &Service{}
	valid := map[string]any{"title": "Watch next", "components": []any{
		map[string]any{"type": "text", "text": "Resume this video"},
		map[string]any{"type": "widget", "widget_ref": candidate.ref(), "parameters": map[string]any{"id": "video-123"}},
	}}
	definitions, _ := registerWidgetTools(nil, nil, nil)
	if err := ValidateToolArguments(findToolDefinition(definitions, ToolComposeUI), valid); err != nil {
		t.Fatalf("compose tool schema rejected valid arguments: %v", err)
	}
	out, block, err := svc.runComposeUIWithCandidates(context.Background(), httptest.NewRequest("POST", "/", nil), []widgetCandidate{candidate}, valid)
	if err != nil || block == nil || block.Components[1].Widget == nil || block.Components[1].Widget.Parameters["id"] != "video-123" || !strings.Contains(out, `"displayed":true`) {
		t.Fatalf("valid composition: %s %+v %v", out, block, err)
	}
	valid["components"].([]any)[1].(map[string]any)["parameters"] = `{"id":"video-123"}`
	normalized, err := normalizeComposeUIArguments(valid)
	if err != nil || ValidateToolArguments(findToolDefinition(definitions, ToolComposeUI), normalized) != nil {
		t.Fatalf("JSON string parameters were not normalized before schema validation: %v", err)
	}
	if _, _, err := svc.runComposeUIWithCandidates(context.Background(), httptest.NewRequest("POST", "/", nil), []widgetCandidate{candidate}, valid); err != nil {
		t.Fatalf("JSON string parameters rejected: %v", err)
	}
	encodedComponents, err := json.Marshal(valid["components"])
	if err != nil {
		t.Fatal(err)
	}
	stringComponents := map[string]any{"title": "Watch next", "components": string(encodedComponents)}
	normalized, err = normalizeComposeUIArguments(stringComponents)
	if err != nil {
		t.Fatalf("JSON string components rejected: %v", err)
	}
	if err := ValidateToolArguments(findToolDefinition(definitions, ToolComposeUI), normalized); err != nil {
		t.Fatalf("normalized components rejected by schema: %v", err)
	}
	if out, block, err := svc.runComposeUIWithCandidates(context.Background(), httptest.NewRequest("POST", "/", nil), []widgetCandidate{candidate}, normalized); err != nil || block == nil || !strings.Contains(out, `"displayed":true`) {
		t.Fatalf("normalized composition did not display: %s %+v %v", out, block, err)
	}
	if _, err := normalizeComposeUIArguments(map[string]any{"title": "Watch", "components": "Card text"}); err == nil || !strings.Contains(err.Error(), "JSON array") {
		t.Fatalf("malformed components did not return actionable error: %v", err)
	}
	for _, bad := range []map[string]any{
		{"title": "Watch", "components": []any{map[string]any{"type": "widget", "widget_ref": "other/library/video@4", "parameters": map[string]any{"id": "video-123"}}}},
		{"title": "Watch", "components": []any{map[string]any{"type": "widget", "widget_ref": candidate.ref(), "parameters": map[string]any{"id": "video-123", "extra": "secret"}}}},
		{"title": "Watch", "components": []any{map[string]any{"type": "html", "text": "<script>bad()</script>"}}},
		{"title": "Watch", "components": []any{map[string]any{"type": "text", "text": "hello", "url": "https://example.com"}}},
	} {
		if _, _, err := svc.runComposeUIWithCandidates(context.Background(), httptest.NewRequest("POST", "/", nil), []widgetCandidate{candidate}, bad); err == nil {
			t.Fatalf("invalid composition accepted: %+v", bad)
		}
	}
}
