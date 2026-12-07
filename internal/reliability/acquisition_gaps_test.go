package reliability

import (
	"context"
	"testing"
	"time"
)

type stagedSearchRetriever struct{ actions []RetrievalAction }

func (r *stagedSearchRetriever) Retrieve(_ context.Context, _ AuthContext, req RetrievalRequest) (RetrievalResult, error) {
	q := req.Queries[0]
	r.actions = append(r.actions, q.Action)
	if q.Action == RetrievalActionSearch {
		return RetrievalResult{ToolCallsUsed: 1, Observations: []RetrievalObservation{{Kind: EvidenceKindSearchSnippet, SourceURI: "https://go.dev/doc/go1.23", Content: "Go 1.23 release notes: range-over-func."}}}, nil
	}
	return RetrievalResult{ToolCallsUsed: 1, Observations: []RetrievalObservation{{Kind: EvidenceKindFetchedDocument, SourceURI: "https://go.dev/doc/go1.23", Content: "Go 1.23 added range-over-func."}}}, nil
}

func TestEvidenceGapDifferentReleaseStillRetrieves(t *testing.T) {
	claims := []Claim{{ID: "cl-1", Text: "Go 1.24 introduced range-over-func.", Category: "factual"}}
	evidence := []EvidenceItem{{Kind: EvidenceKindFetchedDocument, ModelVisibleContent: "Go 1.23 introduced range-over-func."}}
	if gaps := AssessEvidenceGaps(claims, evidence, ProfileFactual); len(gaps) != 1 {
		t.Fatalf("different release suppressed retrieval: %+v", gaps)
	}
	evidence[0].ModelVisibleContent = "Go 1.24 introduced range-over-func."
	if gaps := AssessEvidenceGaps(claims, evidence, ProfileFactual); len(gaps) != 0 {
		t.Fatalf("matching release still marked as a gap: %+v", gaps)
	}
}

func TestSearchSnippetFollowedByFetchedDocument(t *testing.T) {
	mode, profile, retrieval := ModeBalanced, ProfileFactual, RetrievalSelective
	policy, err := ResolvePolicy(PolicyLayers{Request: &PolicyOverride{Mode: &mode, Profile: &profile, Retrieval: &retrieval}})
	if err != nil {
		t.Fatal(err)
	}
	ledger := NewEvidenceLedger("proj-1", DefaultEvidenceLimits())
	in := Input{Prompt: "What changed in Go 1.23?", Profile: ProfileFactual, Claims: []Claim{{ID: "cl-1", Text: "Go 1.23 added range-over-func.", Category: "factual"}}, Ledger: ledger}
	tracker := NewBudgetTracker(policy.Budget, time.Now)
	retriever := &stagedSearchRetriever{}
	summary := &RetrievalSummary{Policy: RetrievalSelective}
	NewCorrector(nil, nil, nil, nil).runActiveRetrieval(context.Background(), policy, &in, tracker, retriever, map[string]bool{}, summary)
	if len(retriever.actions) != 2 || retriever.actions[0] != RetrievalActionSearch || retriever.actions[1] != RetrievalActionFetch || summary.ToolCalls != 2 {
		t.Fatalf("expected search then fetch, got actions=%v summary=%+v", retriever.actions, summary)
	}
	items := ledger.Items()
	if len(items) != 2 || items[0].Kind != EvidenceKindSearchSnippet || items[1].Kind != EvidenceKindFetchedDocument {
		t.Fatalf("snippet promoted or fetch omitted: %+v", items)
	}
}
