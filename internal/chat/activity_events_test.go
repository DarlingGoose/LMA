package chat

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestActivityEventToolLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	base := map[string]any{"call_id": "call-1", "server_id": "fixture", "tool_name": "read", "arguments": map[string]any{"token": "secret"}, "error": "secret"}
	steps := []struct {
		event string
		state string
	}{
		{"tool_approval_required", "approval_required"},
		{"tool_started", "running"},
		{"tool_finished", "succeeded"},
		{"tool_failed", "failed"},
	}
	for i, step := range steps {
		ev, ok := makeActivityEvent("turn-1", step.event, base, i+1, now)
		if !ok || ev.Version != 1 || ev.EventID != fmt.Sprintf("turn-1:%d", i+1) || ev.OperationID != "call-1" || ev.ParentID != "turn-1" || ev.State != step.state {
			t.Fatalf("%s: %+v, ok=%v", step.event, ev, ok)
		}
		if _, has := ev.Payload["arguments"]; has {
			t.Fatal("activity payload included arguments")
		}
		if _, has := ev.Payload["error"]; has {
			t.Fatal("activity payload included raw error")
		}
	}
	base["rejected"] = true
	ev, _ := makeActivityEvent("turn-1", "tool_failed", base, 5, now)
	if ev.State != "rejected" {
		t.Fatalf("rejected approval state = %s", ev.State)
	}
}

func TestActivityEventTerminalAndBounds(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		payload map[string]any
		state   string
	}{
		{map[string]any{}, "succeeded"},
		{map[string]any{"interrupted": true}, "interrupted"},
		{map[string]any{"tool_limit_reached": true}, "budget_exhausted"},
	} {
		ev, ok := makeActivityEvent("turn-1", "final", tc.payload, 4, now)
		if !ok || ev.State != tc.state || ev.OperationID != "turn-1" {
			t.Fatalf("final: %+v, ok=%v", ev, ok)
		}
	}
	secret := strings.Repeat("x", 1000)
	ev, ok := makeActivityEvent("turn-1", "tool_failed", map[string]any{"call_id": "call-1", "tool_name": secret, "error": secret}, 1, now)
	if !ok || len(ev.Payload["tool_name"].(string)) != 128 {
		t.Fatalf("name not bounded: %+v", ev)
	}
	if _, ok := makeActivityEvent("turn-1", "text_delta", map[string]any{"delta": secret}, 2, now); ok {
		t.Fatal("text delta must not have an activity companion")
	}
}
