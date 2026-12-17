package chat

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestToolResultPageAndSummaryPreserveProvenance(t *testing.T) {
	artifact := datastore.ToolOutputArtifact{ID: "artifact-123", CallID: "call-456", ConnectorID: "device-1", ServerID: "catalog", ToolName: "search", Status: "partial", Error: "upstream timeout", CreatedAt: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), Content: "A界B" + strings.Repeat("x", 20000), OutputSchema: []byte(`{"type":"object"}`)}
	page, err := toolResultPage(artifact, 0, 4)
	if err != nil {
		t.Fatal(err)
	}
	if page["content"] != "A界" || page["next_offset"] != 4 || page["artifact_id"] != artifact.ID || page["truncated"] != true {
		t.Fatalf("first page: %+v", page)
	}
	if resource := page["resource"].(map[string]any); resource["type"] != "tool_output" || resource["uri"] != "tool-output-artifact:"+artifact.ID {
		t.Fatalf("missing typed reference: %+v", resource)
	}
	if _, err := toolResultPage(artifact, 2, 10); err == nil {
		t.Fatal("accepted split UTF-8 offset")
	}
	if _, err := toolResultPage(artifact, 0, maxToolResultPageBytes+1); err == nil {
		t.Fatal("accepted over-limit page")
	}
	last, err := toolResultPage(artifact, len(artifact.Content)-1, 8192)
	if err != nil || last["has_more"] != false {
		t.Fatalf("last page: %+v %v", last, err)
	}
	summary := toolResultSummary(artifact)
	if summary["artifact_id"] != artifact.ID || summary["call_id"] != artifact.CallID || summary["status"] != "partial" || summary["error"] != "upstream timeout" || summary["preview_truncated"] != true {
		t.Fatalf("summary: %+v", summary)
	}
	if _, ok := summary["content"]; ok {
		t.Fatal("summary included full content")
	}
	if summary["content_format"] != "text" || summary["untrusted"] != true {
		t.Fatalf("summary lost content classification: %+v", summary)
	}
	if schema, ok := summary["output_schema"].(json.RawMessage); !ok || string(schema) != `{"type":"object"}` {
		t.Fatalf("summary lost output schema: %+v", summary)
	}
	artifact.Error = strings.Repeat("e", 1000)
	bounded := toolResultSummary(artifact)
	if len(bounded["error"].(string)) != 512 || bounded["error_truncated"] != true {
		t.Fatal("summary error was not bounded")
	}
	if _, err := toolResultIntArg(map[string]any{"offset": 1.5}, "offset", 0); err == nil {
		t.Fatal("fractional offset accepted")
	}
}

func TestToolResultContentFormat(t *testing.T) {
	for input, want := range map[string]string{
		`{"result":{"structuredContent":{"id":"001"}}}`: "mcp_result",
		`{"id":"001"}`: "json",
		`{"id":`:       "malformed_json",
		`plain output`: "text",
	} {
		if got := toolResultContentFormat(input); got != want {
			t.Errorf("format %q: got %q, want %q", input, got, want)
		}
	}
}
