package chat

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
)

// activityEventV1 is a metadata-only companion to the existing chat SSE events.
// It deliberately excludes tool argument values, output, and arbitrary error strings.
type activityEventV1 = datastore.ActivityEvent

const maxPersistedActivityEvents = 512

func activityEventPayload(a activityEventV1) map[string]any {
	p := map[string]any{
		"version": a.Version, "event_id": a.EventID, "turn_id": a.TurnID,
		"activity_seq": a.ActivitySeq, "timestamp": a.Timestamp,
		"operation_id": a.OperationID, "source": a.Source,
		"kind": a.Kind, "state": a.State,
	}
	if a.ParentID != "" {
		p["parent_id"] = a.ParentID
	}
	if a.Payload != nil {
		p["payload"] = a.Payload
	}
	return p
}

func activityTerminal(state string) bool {
	switch state {
	case "succeeded", "failed", "rejected", "cancelled", "interrupted", "budget_exhausted":
		return true
	}
	return false
}

// normalizeActivityEvents makes reload deterministic even if a transport or
// producer delivered duplicates or late updates. First terminal state wins.
func normalizeActivityEvents(in []activityEventV1) []activityEventV1 {
	ordered := append([]activityEventV1(nil), in...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].ActivitySeq < ordered[j].ActivitySeq })
	seen := make(map[string]bool, len(ordered))
	terminal := make(map[string]bool)
	out := make([]activityEventV1, 0, len(ordered))
	for _, ev := range ordered {
		if ev.Version != 1 || ev.EventID == "" || ev.TurnID == "" || ev.OperationID == "" || seen[ev.EventID] || terminal[ev.TurnID] || terminal[ev.OperationID] {
			continue
		}
		seen[ev.EventID] = true
		out = append(out, ev)
		if activityTerminal(ev.State) && ev.Kind != "phase" {
			terminal[ev.OperationID] = true
		}
	}
	if len(out) > maxPersistedActivityEvents {
		out = out[len(out)-maxPersistedActivityEvents:]
	}
	return out
}

func activityBudgetReason(stats datastore.ToolExecutionStats, contextLimited bool) string {
	if contextLimited {
		return "context"
	}
	if stats.Rounds >= stats.Limits.MaxRounds && stats.Limits.MaxRounds > 0 {
		return "rounds"
	}
	if stats.Calls >= stats.Limits.MaxCalls && stats.Limits.MaxCalls > 0 {
		return "calls"
	}
	if stats.RetrievedBytes >= stats.Limits.MaxTransportBytes && stats.Limits.MaxTransportBytes > 0 {
		return "transport_bytes"
	}
	if stats.InlineTokens >= stats.Limits.MaxInlineTokens && stats.Limits.MaxInlineTokens > 0 {
		return "inline_tokens"
	}
	return "unknown"
}

func boundedActivityName(v any) string {
	s, _ := v.(string)
	s = strings.TrimSpace(s)
	if len(s) > 128 {
		s = s[:128]
	}
	return s
}

// activityFailureCode reduces an untrusted tool error to a fixed diagnostic.
// Never persist raw error text: upstream errors can contain credentials or URLs.
func activityFailureCode(v any) string {
	s, _ := v.(string)
	s = strings.ToLower(s)
	switch {
	case strings.Contains(s, "denied"), strings.Contains(s, "not granted"), strings.Contains(s, "forbidden"), strings.Contains(s, "unauthorized"), strings.Contains(s, "oauth"), strings.Contains(s, "credential"), strings.Contains(s, "401"), strings.Contains(s, "403"):
		return "authorization"
	case strings.Contains(s, "invalid"), strings.Contains(s, "required"), strings.Contains(s, "schema"), strings.Contains(s, "argument"), strings.Contains(s, "parameter"), strings.Contains(s, "must be"), strings.Contains(s, "missing"):
		return "invalid_arguments"
	case strings.Contains(s, "timeout"), strings.Contains(s, "deadline"):
		return "timeout"
	case strings.Contains(s, "rate limit"), strings.Contains(s, "429"):
		return "rate_limited"
	case strings.Contains(s, "not found"), strings.Contains(s, "404"):
		return "not_found"
	case strings.Contains(s, "unavailable"), strings.Contains(s, "offline"), strings.Contains(s, "connect"), strings.Contains(s, "bad gateway"), strings.Contains(s, "502"), strings.Contains(s, "503"):
		return "unavailable"
	default:
		return "tool_error"
	}
}

func activityArgumentFields(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	keys := make([]string, 0, len(args))
	for key := range args {
		lower := strings.ToLower(key)
		if len(key) > 32 || strings.ContainsAny(key, " \t\r\n:/") || strings.Contains(lower, "token") || strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "credential") || strings.Contains(lower, "authorization") || strings.Contains(lower, "cookie") || strings.Contains(lower, "api_key") {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > 8 {
		keys = keys[:8]
	}
	return strings.Join(keys, ", ")
}

// makeActivityEvent translates only known lifecycle metadata. Unknown events,
// including text deltas and plugin payloads, have no activity companion.
func makeActivityEvent(turnID, event string, payload map[string]any, seq int, now time.Time) (activityEventV1, bool) {
	a := activityEventV1{
		Version: 1, EventID: fmt.Sprintf("%s:%d", turnID, seq), TurnID: turnID,
		ActivitySeq: seq, Timestamp: now.UTC(), OperationID: turnID, Source: "chat",
		Kind: "turn", State: "running",
	}
	switch event {
	case "status":
		state := boundedActivityName(payload["state"])
		if state == "" {
			return a, false
		}
		a.Kind, a.Source, a.Payload = "phase", "model", map[string]any{"phase": state}
		switch state {
		case "awaiting_approval":
			a.State = "waiting"
		case "waiting_for_model":
			a.State = "waiting"
		}
	case "tool_approval_required", "tool_started", "tool_finished", "tool_failed":
		callID := boundedActivityName(payload["call_id"])
		if callID == "" {
			return a, false
		}
		a.Kind, a.Source, a.OperationID, a.ParentID = "tool", "tool", callID, turnID
		a.Payload = map[string]any{
			"server_id":    boundedActivityName(payload["server_id"]),
			"tool_name":    boundedActivityName(payload["tool_name"]),
			"connector_id": boundedActivityName(payload["connector_id"]),
		}
		if fields := boundedActivityName(payload["argument_fields"]); fields != "" {
			a.Payload["argument_fields"] = fields
		}
		if status := boundedActivityName(payload["transport_status"]); status == "succeeded" || status == "failed" || status == "not_attempted" || status == "not_applicable" {
			a.Payload["transport_status"] = status
		}
		if event == "tool_finished" {
			a.Payload["application_status"] = "succeeded"
		} else if event == "tool_failed" {
			a.Payload["application_status"] = "failed"
		}
		if duration, ok := payload["duration_ms"].(int64); ok && duration >= 0 {
			a.Payload["duration_ms"] = duration
		}
		if artifactID := boundedActivityName(payload["artifact_id"]); artifactID != "" {
			a.Payload["artifact_id"] = artifactID
		}
		switch event {
		case "tool_approval_required":
			a.State = "approval_required"
		case "tool_finished":
			a.State = "succeeded"
			if payload["application_status"] == "failed" {
				a.State = "failed"
				a.Payload["application_status"] = "failed"
				a.Payload["failure_code"] = "tool_error"
			}
		case "tool_failed":
			a.State = "failed"
			a.Payload["failure_code"] = activityFailureCode(payload["error"])
			if payload["rejected"] == true {
				a.State = "rejected"
			}
		}
	case "verification_started", "verification_check":
		a.Kind, a.Source = "verification", "verification"
		a.OperationID, a.ParentID = turnID+":verification", turnID
		if event == "verification_check" {
			a.OperationID += fmt.Sprintf(":check:%d", seq)
			a.Payload = map[string]any{"validator": boundedActivityName(payload["validator"])}
			a.State = "succeeded"
			if payload["status"] == "failed" || payload["status"] == "error" {
				a.State = "failed"
			}
		}
	case "verification_finished":
		a.Kind, a.Source, a.OperationID, a.ParentID = "verification", "verification", turnID+":verification", turnID
		a.State = "succeeded"
		if boundedActivityName(payload["error_code"]) != "" {
			a.State = "failed"
			a.Payload = map[string]any{"code": boundedActivityName(payload["error_code"])}
		}
	case "retrieval_finished":
		a.Kind, a.Source, a.OperationID, a.ParentID = "retrieval", "verification", turnID+":retrieval", turnID
		a.State = "succeeded"
		a.Payload = map[string]any{
			"policy":   boundedActivityName(payload["policy"]),
			"eligible": payload["eligible"] == true,
		}
		for _, key := range []string{"rounds", "attempts", "tool_calls", "results", "failures", "bytes_acquired"} {
			if count, ok := payload[key].(int); ok && count >= 0 {
				a.Payload[key] = count
			}
		}
		if a.Payload["failures"] != nil && a.Payload["failures"].(int) > 0 && a.Payload["results"] == 0 {
			a.State = "failed"
		}
	case "repair_started":
		a.Kind, a.Source = "repair", "verification"
		a.OperationID, a.ParentID = fmt.Sprintf("%s:repair:%v", turnID, payload["attempt"]), turnID
	case "compaction":
		a.Kind, a.Source = "compaction", "context"
		checkpointID := boundedActivityName(payload["checkpoint_id"])
		if checkpointID == "" {
			checkpointID = fmt.Sprintf("%d", seq)
		}
		a.OperationID, a.ParentID = turnID+":compaction:"+checkpointID, turnID
		switch payload["status"] {
		case "failed":
			a.State = "failed"
		case "applied", "completed":
			a.State = "succeeded"
		}
	case "tool_execution_stats":
		stats, ok := payload["stats"].(datastore.ToolExecutionStats)
		if !ok {
			return a, false
		}
		a.Kind, a.Source, a.OperationID, a.ParentID = "metric", "tool", turnID+":tool_metrics", turnID
		a.Payload = map[string]any{
			"calls": stats.Calls, "calls_unit": "count", "calls_limit": stats.Limits.MaxCalls,
			"rounds": stats.Rounds, "rounds_unit": "count", "rounds_limit": stats.Limits.MaxRounds,
			"retrieved_bytes": stats.RetrievedBytes, "retrieved_bytes_unit": "bytes", "retrieved_bytes_limit": stats.Limits.MaxTransportBytes,
		}
		if stats.ContextLimitTokens > 0 {
			a.Payload["context_used_tokens"] = stats.ContextUsedTokens
			a.Payload["context_limit_tokens"] = stats.ContextLimitTokens
			a.Payload["context_unit"] = "tokens"
		}
	case "sandbox_run":
		callID := boundedActivityName(payload["call_id"])
		if callID == "" {
			return a, false
		}
		a.Kind, a.Source, a.OperationID, a.ParentID = "execution", "sandbox", callID+":sandbox", callID
		a.Payload = map[string]any{}
		if runtime := boundedActivityName(payload["runtime"]); runtime != "" {
			a.Payload["runtime"] = runtime
		}
		switch payload["state"] {
		case "preparing":
			a.State = "queued"
		case "result":
			a.State = "succeeded"
			if exitCode, ok := payload["exit_code"].(int); ok {
				a.Payload["exit_code"] = exitCode
				if exitCode != 0 {
					a.State = "failed"
				}
			}
		case "error":
			a.State = "failed"
		default:
			a.State = "running"
		}
	case "cancelled":
		a.State = "cancelled"
	case "error":
		a.State = "interrupted"
		a.Payload = map[string]any{"code": boundedActivityName(payload["code"])}
	case "final":
		a.State = "succeeded"
		if payload["interrupted"] == true {
			a.State = "interrupted"
		} else if payload["tool_limit_reached"] == true {
			a.State = "budget_exhausted"
			a.Payload = map[string]any{"budget": boundedActivityName(payload["budget_reason"])}
		}
	default:
		return a, false
	}
	return a, true
}
