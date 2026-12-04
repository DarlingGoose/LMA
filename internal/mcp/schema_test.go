package mcp

import (
	"encoding/json"
	"testing"
	"time"
)

func TestValidateArguments(t *testing.T) {
	schema := json.RawMessage(`{
		"type": "object",
		"required": ["name", "count"],
		"additionalProperties": false,
		"properties": {
			"name": {"type": "string", "minLength": 2, "maxLength": 10},
			"count": {"type": "integer", "minimum": 1, "maximum": 5},
			"mode": {"type": "string", "enum": ["fast", "safe"]},
			"tags": {"type": "array", "minItems": 1, "items": {"type": "string"}}
		}
	}`)

	if err := ValidateArguments(schema, map[string]any{
		"name":  "alice",
		"count": float64(3),
		"mode":  "fast",
		"tags":  []any{"a"},
	}); err != nil {
		t.Fatalf("valid args rejected: %v", err)
	}

	cases := []struct {
		name string
		args map[string]any
	}{
		{"missing required", map[string]any{"name": "alice"}},
		{"wrong type", map[string]any{"name": "alice", "count": "three"}},
		{"float for integer", map[string]any{"name": "alice", "count": 2.5}},
		{"below minimum", map[string]any{"name": "alice", "count": float64(0)}},
		{"too short", map[string]any{"name": "a", "count": float64(1)}},
		{"bad enum", map[string]any{"name": "alice", "count": float64(1), "mode": "yolo"}},
		{"additional property", map[string]any{"name": "alice", "count": float64(1), "extra": true}},
		{"bad array item", map[string]any{"name": "alice", "count": float64(1), "tags": []any{123}}},
	}
	for _, tc := range cases {
		if err := ValidateArguments(schema, tc.args); err == nil {
			t.Errorf("%s: expected validation error, got nil", tc.name)
		}
	}
}

func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter(2, time.Minute)
	now := time.Now()
	if ok, _ := rl.Allow("k", now); !ok {
		t.Fatal("1st call should be allowed")
	}
	if ok, _ := rl.Allow("k", now.Add(time.Second)); !ok {
		t.Fatal("2nd call should be allowed")
	}
	if ok, wait := rl.Allow("k", now.Add(2*time.Second)); ok || wait <= 0 {
		t.Fatalf("3rd call should be rate limited (ok=%v wait=%v)", ok, wait)
	}
	if ok, _ := rl.Allow("k", now.Add(61*time.Second)); !ok {
		t.Fatal("call after window expiry should be allowed")
	}
}
