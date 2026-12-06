package chat

import (
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/reliability"
)

func TestAppendSourcesFromSuccessfulToolResults(t *testing.T) {
	web := "Web search results:\n\n1. **Example guide**\n   URL: https://example.com/guide\n   Summary\n\n2. **Second**\n   URL: https://example.org/page"
	refs := sourceRefsFromTool(BuiltinServerID, BuiltinToolWebSearch, nil, web)
	refs = append(refs, sourceRefsFromTool(BuiltinServerID, BuiltinToolWebFetch, nil, "Title: Guide\nURL: https://example.com/guide\n\nContent")...)
	refs = append(refs, sourceRefsFromTool(BuiltinServerID, BuiltinToolDocsSearch, nil, "1. **docs/DEPLOYMENT.md — Storage**\nDetails")...)
	refs = append(refs, sourceRefsFromTool("lma_files", "read", map[string]any{"file": "notes/report.pdf"}, "content")...)
	got := appendSources("The answer.", refs)
	if strings.Count(got, "https://example.com/guide") != 1 || !strings.Contains(got, "### Sources\n\n") || !strings.Contains(got, "`docs/DEPLOYMENT.md`") || !strings.Contains(got, "`notes/report.pdf`") {
		t.Fatalf("unexpected sources section: %q", got)
	}
	if got := appendSources("", refs); got != "" {
		t.Fatalf("empty answer should stay empty, got %q", got)
	}
	if got := appendSources("The answer.\n", refs); !strings.HasPrefix(got, "The answer.\n") {
		t.Fatalf("source section must preserve streamed answer prefix, got %q", got)
	}
}

func TestRecordToolEvidenceAndManagedSourceRendering(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())

	web := "Web search results:\n\n1. **Example guide**\n   URL: https://example.com/guide\n   Summary snippet"
	searchItems := recordToolEvidence(ledger, "call-1", BuiltinServerID, BuiltinToolWebSearch, "conn-1", nil, web, web)
	if len(searchItems) != 1 || searchItems[0].Kind != reliability.EvidenceKindSearchSnippet {
		t.Fatalf("expected search snippet evidence, got %+v", searchItems)
	}

	fullDoc := "Title: Guide\nURL: https://example.com/guide\n\n" + strings.Repeat("Full text ", 50)
	boundedDoc := fullDoc[:60]
	fetchItems := recordToolEvidence(ledger, "call-2", BuiltinServerID, BuiltinToolWebFetch, "conn-1", map[string]any{"url": "https://example.com/guide"}, fullDoc, boundedDoc)
	if len(fetchItems) != 1 || fetchItems[0].Kind != reliability.EvidenceKindFetchedDocument {
		t.Fatalf("expected fetched document evidence, got %+v", fetchItems)
	}
	if !fetchItems[0].ModelTruncated || fetchItems[0].ModelVisibleBytes != len(boundedDoc) {
		t.Fatalf("expected retrieved vs model-visible truncation to be tracked, got %+v", fetchItems[0])
	}

	// Failed calls remain separate from evidence.
	ledger.RecordFailedCall(reliability.FailedToolCall{
		CallID:   "call-fail",
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolWebFetch,
		Error:    "502 bad gateway",
	})
	if len(ledger.Items()) != 2 || len(ledger.FailedCalls()) != 1 {
		t.Fatalf("unexpected ledger counts: items=%d failed=%d", len(ledger.Items()), len(ledger.FailedCalls()))
	}

	// Off mode preserves legacy appendSources.
	legacyRefs := sourceRefsFromTool(BuiltinServerID, BuiltinToolWebSearch, nil, web)
	offRendered := renderTurnSources(reliability.ModeOff, "Answer.", legacyRefs, nil, ledger)
	if !strings.Contains(offRendered, "- [Example guide](https://example.com/guide)") {
		t.Fatalf("expected legacy rendering in off mode, got %q", offRendered)
	}

	// Managed mode renders only validated ledger IDs and labels snippets.
	fastRendered := renderTurnSources(reliability.ModeFast, "Answer.", legacyRefs, []string{searchItems[0].ID, "ev-999"}, ledger)
	if strings.Contains(fastRendered, "ev-999") {
		t.Fatalf("invalid ID should not render in managed mode: %q", fastRendered)
	}
	if !strings.Contains(fastRendered, "[ev-1]") || !strings.Contains(fastRendered, "_(search snippet)_") {
		t.Fatalf("expected validated snippet rendering in managed mode, got %q", fastRendered)
	}

	// Default persistence stores minimal metadata without raw evidence content.
	minRec := buildReliabilityRecord(nil, ledger, nil, datastore.ReliabilityPersistencePolicy{StoreContent: false})
	if minRec == nil || len(minRec.Evidence) != 2 || minRec.FailedToolCalls != 1 {
		t.Fatalf("unexpected minimal reliability record: %+v", minRec)
	}
	if minRec.Evidence[0].Content != "" || minRec.Evidence[1].Content != "" {
		t.Fatalf("expected evidence content omitted under default persistence policy")
	}

	// Explicit retention policy retains bounded content.
	fullRec := buildReliabilityRecord(nil, ledger, nil, datastore.ReliabilityPersistencePolicy{StoreContent: true})
	if fullRec.Evidence[1].Content == "" {
		t.Fatalf("expected bounded evidence content when StoreContent=true")
	}
}
