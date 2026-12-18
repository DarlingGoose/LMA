package chat

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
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

func TestActivityEventToolArtifactAndApplicationFailure(t *testing.T) {
	ev, ok := makeActivityEvent("turn-1", "tool_finished", map[string]any{
		"call_id": "call-1", "server_id": "fixture", "tool_name": "run",
		"artifact_id": "artifact-1", "application_status": "failed", "duration_ms": int64(1500),
		"summary": "private output", "arguments": map[string]any{"password": "private"},
	}, 1, time.Now())
	if !ok || ev.State != "failed" || ev.Payload["application_status"] != "failed" || ev.Payload["artifact_id"] != "artifact-1" || ev.Payload["duration_ms"] != int64(1500) {
		t.Fatalf("application failure metadata missing: %+v", ev)
	}
	if _, has := ev.Payload["summary"]; has {
		t.Fatal("raw summary leaked to activity event")
	}
	if _, has := ev.Payload["arguments"]; has {
		t.Fatal("arguments leaked to activity event")
	}
}

func TestNormalizeActivityEventsReplayAndTerminalPrecedence(t *testing.T) {
	now := time.Now()
	toolStart, _ := makeActivityEvent("turn-1", "tool_started", map[string]any{"call_id": "call-1"}, 1, now)
	toolEnd, _ := makeActivityEvent("turn-1", "tool_finished", map[string]any{"call_id": "call-1"}, 2, now)
	lateTool, _ := makeActivityEvent("turn-1", "tool_failed", map[string]any{"call_id": "call-1"}, 3, now)
	final, _ := makeActivityEvent("turn-1", "final", nil, 4, now)
	latePhase, _ := makeActivityEvent("turn-1", "status", map[string]any{"state": "generating"}, 5, now)
	got := normalizeActivityEvents([]activityEventV1{latePhase, toolEnd, toolStart, toolEnd, final, lateTool})
	if len(got) != 3 || got[0].EventID != toolStart.EventID || got[1].EventID != toolEnd.EventID || got[2].EventID != final.EventID {
		t.Fatalf("unexpected replay: %+v", got)
	}
	if got[1].State != "succeeded" || got[2].State != "succeeded" {
		t.Fatalf("terminal state changed: %+v", got)
	}
}

func TestNormalizeActivityEventsConcurrentCallsAndCancellation(t *testing.T) {
	now := time.Now()
	makeTool := func(seq int, callID, event string) activityEventV1 {
		result, _ := makeActivityEvent("turn-2", event, map[string]any{"call_id": callID}, seq, now)
		return result
	}
	aStart := makeTool(1, "call-a", "tool_started")
	bStart := makeTool(2, "call-b", "tool_started")
	bEnd := makeTool(3, "call-b", "tool_finished")
	aEnd := makeTool(4, "call-a", "tool_failed")
	cancel, _ := makeActivityEvent("turn-2", "cancelled", nil, 5, now)
	late := makeTool(6, "call-c", "tool_started")
	got := normalizeActivityEvents([]activityEventV1{late, bEnd, aStart, cancel, aEnd, bStart})
	if len(got) != 5 || got[0].OperationID != "call-a" || got[1].OperationID != "call-b" || got[2].State != "succeeded" || got[3].State != "failed" || got[4].State != "cancelled" {
		t.Fatalf("interleaved replay/cancellation wrong: %+v", got)
	}
}

func TestNormalizeActivityEventsBoundsHistoryAndKeepsTerminal(t *testing.T) {
	now := time.Now()
	events := make([]activityEventV1, 0, 601)
	for i := 1; i <= 600; i++ {
		ev, _ := makeActivityEvent("turn-many", "status", map[string]any{"state": "generating"}, i, now)
		events = append(events, ev)
	}
	final, _ := makeActivityEvent("turn-many", "final", nil, 601, now)
	events = append(events, final)
	got := normalizeActivityEvents(events)
	if len(got) != maxPersistedActivityEvents || got[len(got)-1].EventID != final.EventID {
		t.Fatalf("bounded history lost terminal: count=%d last=%+v", len(got), got[len(got)-1])
	}
}

func TestActiveTurnReplayKeepsActivityMetadata(t *testing.T) {
	stream := &ActiveTurnStream{TurnID: "turn-3", Running: true}
	ev, _ := makeActivityEvent("turn-3", "tool_started", map[string]any{"call_id": "call-a", "tool_name": "read"}, 1, time.Now())
	stream.Publish("activity_event", activityEventPayload(ev))
	stream.Publish("text_delta", map[string]any{"delta": "provisional"})
	stream.ReplaceProvisionalText("turn-3")
	stream.Publish("activity_event", activityEventPayload(ev))
	snapshot, ch, alive := stream.Subscribe()
	if !alive || len(snapshot) != 2 || snapshot[0].Seq != 1 || snapshot[1].Seq != 3 || snapshot[0].Event != "activity_event" || !strings.Contains(string(snapshot[0].Payload), `"operation_id":"call-a"`) {
		t.Fatalf("activity event missing from reconnect snapshot: %+v", snapshot)
	}
	stream.Unsubscribe(ch)
	stream.Finish()
}

func TestActivityBudgetReasons(t *testing.T) {
	stats := datastore.ToolExecutionStats{Limits: datastore.ToolExecutionLimits{MaxRounds: 2, MaxCalls: 10, MaxTransportBytes: 100, MaxInlineTokens: 50}, Rounds: 2}
	if got := activityBudgetReason(stats, false); got != "rounds" {
		t.Fatalf("round reason = %s", got)
	}
	if got := activityBudgetReason(stats, true); got != "context" {
		t.Fatalf("context reason = %s", got)
	}
	stats.Rounds, stats.Calls = 1, 10
	if got := activityBudgetReason(stats, false); got != "calls" {
		t.Fatalf("call reason = %s", got)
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

func TestActivityEventSandboxAndMetricsOmitOutput(t *testing.T) {
	now := time.Now()
	ev, ok := makeActivityEvent("turn-1", "sandbox_run", map[string]any{
		"call_id": "call-1", "state": "stdout", "data": "secret output", "code": "secret code", "source_file": "/private/file.go",
	}, 1, now)
	if !ok || ev.State != "running" || ev.OperationID != "call-1:sandbox" || len(ev.Payload) != 0 {
		t.Fatalf("sandbox output leaked or lifecycle wrong: %+v", ev)
	}
	stats := datastore.ToolExecutionStats{Limits: datastore.ToolExecutionLimits{MaxRounds: 3, MaxCalls: 12, MaxTransportBytes: 1024}, Rounds: 2, Calls: 4, RetrievedBytes: 40}
	ev, ok = makeActivityEvent("turn-1", "tool_execution_stats", map[string]any{"stats": stats}, 2, now)
	if !ok || ev.Payload["calls"] != 4 || ev.Payload["calls_limit"] != 12 || ev.Payload["retrieved_bytes_unit"] != "bytes" {
		t.Fatalf("metric missing value/limit/unit: %+v", ev)
	}
	if _, has := ev.Payload["context_used_tokens"]; has {
		t.Fatal("unknown context usage was invented")
	}
}

func TestToolActivityKeepsSafeFieldsAndFailureCategory(t *testing.T) {
	fields := activityArgumentFields(map[string]any{"video_id": "abc", "password": "secret", "count": 2})
	if fields != "count, video_id" {
		t.Fatalf("unexpected argument fields: %q", fields)
	}
	ev, ok := makeActivityEvent("turn-1", "tool_failed", map[string]any{
		"call_id": "call-1", "server_id": "library", "tool_name": "playback",
		"argument_fields": fields, "error": "502 bad gateway https://private.example?token=secret",
		"transport_status": "failed",
	}, 1, time.Now())
	if !ok || ev.Payload["failure_code"] != "unavailable" || ev.Payload["argument_fields"] != fields || ev.Payload["transport_status"] != "failed" {
		t.Fatalf("missing safe diagnostics: %+v", ev)
	}
	encoded := fmt.Sprint(ev.Payload)
	if strings.Contains(encoded, "secret") || strings.Contains(encoded, "private.example") {
		t.Fatalf("private error leaked into activity: %s", encoded)
	}
}
