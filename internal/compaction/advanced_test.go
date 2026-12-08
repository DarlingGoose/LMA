package compaction

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type testCompressor struct {
	request CompressionRequest
	text    string
	err     error
}

func (c *testCompressor) Compress(_ context.Context, req CompressionRequest) (string, error) {
	c.request = req
	return c.text, c.err
}

func advancedInput() Input {
	return Input{
		Items: []Item{
			{ID: "old-1", Role: "user", Class: Historical, Content: "Project Aurora uses a blue launch button.", ConversationID: "conv", WorkspaceID: "ws", SourceType: "conversation"},
			{ID: "old-2", Role: "assistant", Class: Historical, Content: "The release deadline is Friday.", ConversationID: "conv", WorkspaceID: "ws", SourceType: "conversation"},
			{ID: "recent", Role: "user", Class: Recent, Content: "What is the launch button color?", ConversationID: "conv"},
		},
		TargetTokens: 180, Counter: ConservativeCounter{}, Query: "launch button color",
	}
}

func TestAdvancedStrategiesRegistered(t *testing.T) {
	for _, name := range []string{"sliding_window", "extractive", "structured", "rolling_summary", "retrieval", "adaptive"} {
		if _, ok := DefaultStrategies.Get(name); !ok {
			t.Fatalf("missing %s", name)
		}
	}
}

func TestRollingSummaryRebuildAndFallback(t *testing.T) {
	in := advancedInput()
	in.Sources = []Item{{ID: "origin", Role: "user", Class: Historical, Content: "Original decision from full history."}}
	in.Summary = SummaryOptions{AllowInference: true, Provider: "external", RebuildEvery: 2, CheckpointVersion: 2, MaxTokens: 120}
	compressor := &testCompressor{text: "The launch button is blue."}
	in.Compressor = compressor
	out, err := (RollingSummaryStrategy{}).Compact(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !compressor.request.Rebuild || compressor.request.PriorSummary != "" || len(compressor.request.Sources) != 1 || compressor.request.Sources[0].ID != "origin" {
		t.Fatalf("rebuild did not use originals: %+v", compressor.request)
	}
	if !strings.Contains(out.Summary, "[source_ids=origin]") {
		t.Fatalf("missing source reference: %s", out.Summary)
	}
	if err := ValidateResult(in, out); err != nil {
		t.Fatal(err)
	}

	compressor.err = errors.New("provider unavailable")
	out, err = (RollingSummaryStrategy{}).Compact(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Summary, "[source=old-1") {
		t.Fatalf("did not fall back to verbatim extraction: %s", out.Summary)
	}
	if err := ValidateResult(in, out); err != nil {
		t.Fatal(err)
	}
}

func TestRetrievalFiltersDeduplicatesAndSkipsSuperseded(t *testing.T) {
	in := advancedInput()
	in.Sources = []Item{
		{ID: "wrong-workspace", Content: "The launch button is red.", WorkspaceID: "other", SourceType: "conversation"},
		{ID: "stale", Content: "The launch button is green.", WorkspaceID: "ws", SourceType: "conversation", SupersededBy: "current"},
		{ID: "current", Content: "The launch button is blue.", WorkspaceID: "ws", TaskID: "task", SourceType: "conversation"},
		{ID: "duplicate", Content: "The launch button is blue.", WorkspaceID: "ws", TaskID: "task", SourceType: "conversation"},
	}
	in.Retrieval = RetrievalOptions{Filter: RetrievalFilter{WorkspaceID: "ws", TaskID: "task", SourceType: "conversation"}}
	out, err := (RetrievalStrategy{}).Compact(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !(strings.Contains(out.Summary, "[source=current") || strings.Contains(out.Summary, "[source=duplicate")) || strings.Contains(out.Summary, "stale") || strings.Contains(out.Summary, "wrong-workspace") || (strings.Contains(out.Summary, "[source=current") && strings.Contains(out.Summary, "[source=duplicate")) {
		t.Fatalf("bad retrieval selection: %s", out.Summary)
	}
	if err := ValidateResult(in, out); err != nil {
		t.Fatal(err)
	}
	in.Retrieval.Filter.WorkspaceID = "missing"
	out, err = (RetrievalStrategy{}).Compact(context.Background(), in)
	if err != nil || strings.Contains(out.Summary, "blue") || !strings.Contains(out.Summary, "No original passages matched") {
		t.Fatalf("filter leaked unmatched source: %s %v", out.Summary, err)
	}
}

type testEmbedder []float32

func (e testEmbedder) Embed(context.Context, string) ([]float32, error) { return []float32(e), nil }

func TestVectorAndHybridRetrievalOptional(t *testing.T) {
	idx := NewHistoricalIndex([]Item{
		{ID: "a", Content: "Unrelated text", Vector: []float32{1, 0}},
		{ID: "b", Content: "launch button blue", Vector: []float32{0, 1}},
	})
	hits, err := idx.Search(context.Background(), "launch button", RetrievalOptions{Mode: "vector", Embedder: testEmbedder{1, 0}})
	if err != nil || len(hits) != 1 || hits[0].ID != "a" {
		t.Fatalf("vector results=%+v err=%v", hits, err)
	}
	hits, err = idx.Search(context.Background(), "launch button", RetrievalOptions{Mode: "hybrid", Embedder: testEmbedder{0, 1}})
	if err != nil || len(hits) == 0 || hits[len(hits)-1].ID != "b" {
		t.Fatalf("hybrid results=%+v err=%v", hits, err)
	}
	hits, err = idx.Search(context.Background(), "launch button", RetrievalOptions{})
	if err != nil || len(hits) != 1 || hits[0].ID != "b" {
		t.Fatalf("BM25 results=%+v err=%v", hits, err)
	}
}

func TestAdaptiveWorksWithoutInference(t *testing.T) {
	in := advancedInput()
	in.State = &StructuredState{Goals: []string{"ship the launch"}}
	in.Adaptive = AdaptiveOptions{EffectiveCapacity: 1024, AllowInference: false, Workload: "coding"}
	out, err := (AdaptiveStrategy{}).Compact(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Summary, "ship the launch") {
		t.Fatalf("lost runtime state: %s", out.Summary)
	}
	if err := ValidateResult(in, out); err != nil {
		t.Fatal(err)
	}
	in.State = nil
	out, err = (AdaptiveStrategy{}).Compact(context.Background(), in)
	if err != nil || !strings.Contains(out.Summary, "[source=") {
		t.Fatalf("deterministic fallback: %s %v", out.Summary, err)
	}
}
