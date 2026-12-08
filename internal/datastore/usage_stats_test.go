package datastore

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestLocalStoreUsageStatsRollupAndFilter(t *testing.T) {
	dir := t.TempDir()
	ls, err := OpenLocalStore(dir, nil)
	if err != nil {
		t.Fatalf("OpenLocalStore: %v", err)
	}
	defer ls.Close()

	ctx := context.Background()
	day1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 3, 14, 30, 0, 0, time.UTC)

	// Record two turns across two projects and two days.
	if err := ls.RecordUsageTurn(ctx, UsageTurnEvent{
		UserID:             "u1",
		ProjectID:          "p1",
		OccurredAt:         day1,
		Model:              "qwen2.5:14b",
		ConnectorID:        "conn-a",
		PromptTokens:       500,
		EvalTokens:         200,
		EvalDurationNS:     4_000_000_000, // 4s -> 50 tok/s
		LoadDurationNS:     1_000_000_000,
		TotalDurationNS:    5_000_000_000,
		CompactionCount:    1,
		ReliabilityChecked: true,
		ReliabilityRepairs: 1,
		ReliabilityIssues:  2,
		ToolCalls: []ToolCallRecord{
			{CallID: "c1", ServerID: "mcp-git", ToolName: "git_status", Status: "finished", DurationMS: 120},
			{CallID: "c2", ServerID: "mcp-git", ToolName: "git_diff", Status: "failed", DurationMS: 80, Error: "exit status 128"},
		},
	}); err != nil {
		t.Fatalf("RecordUsageTurn 1: %v", err)
	}

	if err := ls.RecordUsageTurn(ctx, UsageTurnEvent{
		UserID:          "u1",
		ProjectID:       "p1",
		OccurredAt:      day1.Add(time.Hour),
		Model:           "qwen2.5:14b",
		ConnectorID:     "conn-a",
		Interrupted:     true,
		PromptTokens:    300,
		EvalTokens:      100,
		EvalDurationNS:  2_000_000_000, // 2s -> combined 300/6s = 50 tok/s
		TotalDurationNS: 2_500_000_000,
		ToolCalls: []ToolCallRecord{
			{CallID: "c3", ServerID: "mcp-git", ToolName: "git_status", Status: "finished", DurationMS: 80},
		},
	}); err != nil {
		t.Fatalf("RecordUsageTurn 2: %v", err)
	}

	if err := ls.RecordUsageTurn(ctx, UsageTurnEvent{
		UserID:          "u1",
		ProjectID:       "p2",
		OccurredAt:      day2,
		Model:           "llama3.1:8b",
		ConnectorID:     "conn-b",
		PromptTokens:    1000,
		EvalTokens:      400,
		EvalDurationNS:  4_000_000_000, // 4s -> 100 tok/s
		TotalDurationNS: 4_500_000_000,
		ToolCalls: []ToolCallRecord{
			{CallID: "c4", ServerID: "lma_builtin", ToolName: "web_search", Status: "error", DurationMS: 500, Error: "timeout"},
		},
	}); err != nil {
		t.Fatalf("RecordUsageTurn 3: %v", err)
	}

	// All projects, all time.
	rep, err := ls.GetUsageStats(ctx, UsageStatsQuery{UserID: "u1"})
	if err != nil {
		t.Fatalf("GetUsageStats all: %v", err)
	}
	if rep.Totals.Turns != 3 || rep.Totals.InterruptedTurns != 1 {
		t.Fatalf("unexpected turns: %+v", rep.Totals)
	}
	if rep.Totals.PromptTokens != 1800 || rep.Totals.EvalTokens != 700 || rep.Totals.TotalTokens != 2500 {
		t.Fatalf("unexpected tokens: %+v", rep.Totals)
	}
	if rep.Totals.ToolCalls != 4 || rep.Totals.ToolSuccesses != 2 || rep.Totals.ToolFailures != 2 {
		t.Fatalf("unexpected tool totals: %+v", rep.Totals)
	}
	if rep.Totals.Compactions != 1 || rep.Totals.ReliabilityChecked != 1 || rep.Totals.ReliabilityRepairs != 1 || rep.Totals.ReliabilityIssues != 2 {
		t.Fatalf("unexpected hygiene totals: %+v", rep.Totals)
	}
	if len(rep.Models) != 2 || rep.Models[0].Model != "qwen2.5:14b" {
		t.Fatalf("unexpected models ordering: %+v", rep.Models)
	}
	if len(rep.Daily) != 2 || rep.Daily[0].Day != "2026-12-01" || rep.Daily[1].Day != "2026-12-03" {
		t.Fatalf("unexpected daily points: %+v", rep.Daily)
	}
	if len(rep.Tools) != 3 || rep.Tools[0].ToolName != "git_status" || rep.Tools[0].CallCount != 2 {
		t.Fatalf("unexpected tools ordering: %+v", rep.Tools)
	}

	// Filter by project p2.
	repP2, err := ls.GetUsageStats(ctx, UsageStatsQuery{UserID: "u1", ProjectID: "p2"})
	if err != nil {
		t.Fatalf("GetUsageStats p2: %v", err)
	}
	if repP2.Totals.Turns != 1 || repP2.Totals.ToolFailures != 1 {
		t.Fatalf("unexpected p2 totals: %+v", repP2.Totals)
	}

	// Filter by date window.
	repDay1, err := ls.GetUsageStats(ctx, UsageStatsQuery{UserID: "u1", FromDay: "2026-12-01", ToDay: "2026-12-01"})
	if err != nil {
		t.Fatalf("GetUsageStats day1: %v", err)
	}
	if repDay1.Totals.Turns != 2 || len(repDay1.Models) != 1 {
		t.Fatalf("unexpected day1 report: %+v", repDay1)
	}

	// RPC round-trip via HandleLocalRPC.
	rpcReq, _ := json.Marshal(DataRPCRequest{
		Op:                 "get_usage_stats",
		ExpectedGeneration: ls.WriterGeneration(),
		Payload:            json.RawMessage(`{"user_id":"u1","project_id":"p1"}`),
	})
	rawResp := HandleLocalRPC(ctx, ls, rpcReq)
	var rpcResp DataRPCResponse
	if err := json.Unmarshal(rawResp, &rpcResp); err != nil || !rpcResp.OK {
		t.Fatalf("HandleLocalRPC get_usage_stats failed: %+v err=%v", rpcResp, err)
	}

	// Clear only p1.
	if err := ls.ClearUsageStats(ctx, "u1", "p1"); err != nil {
		t.Fatalf("ClearUsageStats p1: %v", err)
	}
	repAfterP1Clear, err := ls.GetUsageStats(ctx, UsageStatsQuery{UserID: "u1"})
	if err != nil {
		t.Fatalf("GetUsageStats after p1 clear: %v", err)
	}
	if repAfterP1Clear.Totals.Turns != 1 || repAfterP1Clear.Models[0].Model != "llama3.1:8b" {
		t.Fatalf("expected only p2 to remain, got: %+v", repAfterP1Clear)
	}

	// Clear all for u1.
	if err := ls.ClearUsageStats(ctx, "u1", ""); err != nil {
		t.Fatalf("ClearUsageStats all: %v", err)
	}
	repEmpty, err := ls.GetUsageStats(ctx, UsageStatsQuery{UserID: "u1"})
	if err != nil {
		t.Fatalf("GetUsageStats empty: %v", err)
	}
	if repEmpty.Totals.Turns != 0 || len(repEmpty.Models) != 0 || len(repEmpty.Tools) != 0 {
		t.Fatalf("expected empty report after clear, got: %+v", repEmpty)
	}
}
