package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
)

func TestToolSearchTelemetryMissAndSelectedOutcomes(t *testing.T) {
	ledger := newToolExecutionLedger(ToolExecutionLimits{})
	query := "private search words"
	catalog := NewLazyToolCatalog(nil, nil)
	summary, missing := catalog.SearchAndActivate(query, 2)
	if !strings.Contains(summary, query) {
		t.Fatal("model-facing miss should identify the query")
	}
	ledger.recordToolSearch(missing)
	ledger.recordToolSearch([]LazyToolEntry{
		{Alias: "example__success"},
		{Alias: "example__failure"},
		{Alias: "example__attempt"},
		{Alias: "example__unused"},
	})
	ledger.markSelectedToolAttempt("example__success")
	ledger.markSelectedToolAttempt("example__failure")
	ledger.markSelectedToolAttempt("example__attempt")
	ledger.finalizeSelectedToolOutcomes([]datastore.ToolCallRecord{
		{ServerID: "example", ToolName: "success", Status: "finished"},
		{ServerID: "example", ToolName: "failure", Status: "failed"},
	})
	got := ledger.ToolSearch
	if got.Searches != 2 || got.Misses != 1 || got.SelectedCount != 4 {
		t.Fatalf("unexpected tool search counts: %+v", got)
	}
	want := []string{"succeeded", "failed", "attempted", "unused"}
	for i, selection := range got.Selections {
		if selection.Outcome != want[i] {
			t.Errorf("selection %q outcome = %q, want %q", selection.Alias, selection.Outcome, want[i])
		}
	}
	encoded, err := json.Marshal(ledger.ToolExecutionStats)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), query) {
		t.Fatal("tool search telemetry contains query text")
	}
	if strings.Contains(toolSearchRecordSummary(0), query) || strings.Contains(toolSearchRecordSummary(4), query) {
		t.Fatal("persisted search summary contains query text")
	}
}

func TestToolSearchTelemetryCapsSelections(t *testing.T) {
	ledger := newToolExecutionLedger(ToolExecutionLimits{})
	entries := make([]LazyToolEntry, maxRecordedToolSearchSelections+5)
	for i := range entries {
		entries[i].Alias = fmt.Sprintf("example__tool_%d", i)
	}
	ledger.recordToolSearch(entries)
	if ledger.ToolSearch.SelectedCount != len(entries) || len(ledger.ToolSearch.Selections) != maxRecordedToolSearchSelections {
		t.Fatalf("unexpected bounded telemetry: %+v", ledger.ToolSearch)
	}
}
