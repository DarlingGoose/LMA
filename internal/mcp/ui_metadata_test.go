package mcp

import (
	"encoding/json"
	"testing"
)

func TestParseMCPUIReference(t *testing.T) {
	ref := parseMCPUIReference(json.RawMessage(`{"ui":{"resourceUri":"ui://player/index.html"},"org.a2ui/ui":{"resourceUri":"a2ui://player/layout"},"untrusted":{"bearer":"secret"}}`))
	if ref == nil || ref.AppResourceURI != "ui://player/index.html" || ref.A2UIResourceURI != "a2ui://player/layout" {
		t.Fatalf("missing valid UI references: %+v", ref)
	}
	if parseMCPUIReference(json.RawMessage(`{"ui":{"resourceUri":"https://evil.example/app"}}`)) != nil {
		t.Fatal("network URL accepted as UI resource")
	}
	if parseMCPUIReference(json.RawMessage(`{"ui":{"resourceUri":"ui://user:pass@player/app"}}`)) != nil {
		t.Fatal("credential URI accepted")
	}
}

func TestAppOnlyMCPTool(t *testing.T) {
	for _, tc := range []struct {
		name string
		meta string
		want bool
	}{
		{"a2ui_action", "", true},
		{"search", `{"ui":{"visibility":["app"]}}`, true},
		{"search", `{"org.a2ui/ui":{"visibility":["app"]}}`, true},
		{"search", `{"ui":{"visibility":["app","model"]}}`, false},
		{"search", `{"ui":{"visibility":["model"]}}`, false},
	} {
		if got := appOnlyMCPTool(tc.name, json.RawMessage(tc.meta)); got != tc.want {
			t.Errorf("%s %s: app-only = %t, want %t", tc.name, tc.meta, got, tc.want)
		}
	}
}
