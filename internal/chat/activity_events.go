package chat

import (
	"fmt"
	"strings"
	"time"
)

// activityEventV1 is a metadata-only companion to the existing chat SSE events.
// It deliberately excludes tool arguments, output, and arbitrary error strings.
type activityEventV1 struct {
	Version     int            `json:"version"`
	EventID     string         `json:"event_id"`
	TurnID      string         `json:"turn_id"`
	Seq         int            `json:"seq"`
	Timestamp   time.Time      `json:"timestamp"`
	OperationID string         `json:"operation_id"`
	ParentID    string         `json:"parent_id,omitempty"`
	Source      string         `json:"source"`
	Kind        string         `json:"kind"`
	State       string         `json:"state"`
	Payload     map[string]any `json:"payload,omitempty"`
}

func boundedActivityName(v any) string {
	s, _ := v.(string)
	s = strings.TrimSpace(s)
	if len(s) > 128 {
		s = s[:128]
	}
	return s
}

// makeActivityEvent translates only known lifecycle metadata. Unknown events,
// including text deltas and plugin payloads, have no activity companion.
func makeActivityEvent(turnID, event string, payload map[string]any, seq int, now time.Time) (activityEventV1, bool) {
	a := activityEventV1{
		Version: 1, EventID: fmt.Sprintf("%s:%d", turnID, seq), TurnID: turnID,
		Seq: seq, Timestamp: now.UTC(), OperationID: turnID, Source: "chat",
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
		if duration, ok := payload["duration_ms"].(int64); ok && duration >= 0 {
			a.Payload["duration_ms"] = duration
		}
		switch event {
		case "tool_approval_required":
			a.State = "approval_required"
		case "tool_finished":
			a.State = "succeeded"
		case "tool_failed":
			a.State = "failed"
			if payload["rejected"] == true {
				a.State = "rejected"
			}
		}
	case "verification_started", "verification_check":
		a.Kind, a.Source = "verification", "verification"
		if event == "verification_check" {
			a.State = "succeeded"
			if payload["status"] == "failed" || payload["status"] == "error" {
				a.State = "failed"
			}
		}
	case "repair_started":
		a.Kind, a.Source = "repair", "verification"
	case "compaction":
		a.Kind, a.Source = "compaction", "context"
		switch payload["status"] {
		case "failed":
			a.State = "failed"
		case "applied", "completed":
			a.State = "succeeded"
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
			a.Payload = map[string]any{"budget": "tool"}
		}
	default:
		return a, false
	}
	return a, true
}
