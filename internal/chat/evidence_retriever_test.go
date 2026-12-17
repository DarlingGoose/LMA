package chat

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/reliability"
)

type evidenceTransport func(*http.Request) (*http.Response, error)

func (f evidenceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type fixtureRetriever struct{ calls int }

func (f *fixtureRetriever) Retrieve(_ context.Context, _ reliability.AuthContext, req reliability.RetrievalRequest) (reliability.RetrievalResult, error) {
	f.calls++
	if req.Scope != "proj-1" || len(req.Queries) == 0 {
		return reliability.RetrievalResult{DeniedReason: "unauthorized"}, nil
	}
	return reliability.RetrievalResult{ToolCallsUsed: 1, Observations: []reliability.RetrievalObservation{{Kind: reliability.EvidenceKindFetchedDocument, SourceURI: "https://go.dev/doc/go1.23", ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch, ToolCallID: "verify-1", Content: "Go 1.23 added range-over-func."}}}, nil
}

func TestCoordinatorRetrievesWithoutGeneratorToolCalling(t *testing.T) {
	mode, profile, retrieval := reliability.ModeBalanced, reliability.ProfileFactual, reliability.RetrievalSelective
	policy, err := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &mode, Profile: &profile, Retrieval: &retrieval}})
	if err != nil {
		t.Fatal(err)
	}
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	exec := &fakeRelExecutor{response: `{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Go 1.23 added range-over-func."}]}]}`, tokens: 20}
	coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "small:latest", ConnectorID: "conn-1"}}, exec, nil)
	retriever := &fixtureRetriever{}
	coord.Retriever = retriever
	res := coord.Finalize(context.Background(), FinalizeTurnInput{TurnID: "t1", ProjectID: "proj-1", Prompt: "What changed in Go 1.23?", DraftContent: "Go 1.23 added range-over-func.", Model: "small:latest", ConnectorID: "conn-1", Policy: policy, Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{}})
	if retriever.calls != 1 || exec.calls == 0 || len(ledger.Items()) != 1 || ledger.Items()[0].Origin != reliability.OriginVerifierRetrieval {
		t.Fatalf("retrieval/critic path: calls=%d critic=%d evidence=%+v report=%+v", retriever.calls, exec.calls, ledger.Items(), res.ReliabilityRecord)
	}
	if visible := ledger.Items()[0].GeneratorVisible; visible == nil || *visible {
		t.Fatal("post-generation evidence incorrectly marked generator-visible")
	}
	if res.ReliabilityRecord == nil || res.ReliabilityRecord.Retrieval == nil || res.ReliabilityRecord.Retrieval.Results != 1 {
		t.Fatalf("retrieval report missing: %+v", res.ReliabilityRecord)
	}
	closed := coord.Finalize(context.Background(), FinalizeTurnInput{TurnID: "t2", ProjectID: "proj-1", Prompt: "Use only the supplied source.", DraftContent: "Go 1.23 added range-over-func.", Model: "small:latest", ConnectorID: "conn-1", Policy: policy, Delivery: DeliveryModeVerifiedOnly, Ledger: reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits()), Auth: testRelAuth{}})
	if retriever.calls != 1 || closed.ReliabilityRecord == nil || closed.ReliabilityRecord.Retrieval.Reason != "closed_source" {
		t.Fatalf("closed-source retrieval bypass: calls=%d report=%+v", retriever.calls, closed.ReliabilityRecord)
	}
}

func TestExplicitReferencesAndBareAssertions(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	recordUserReferenceEvidence(ledger, "Source A: Alpha supports 100 connections.\n\n[E1] Beta supports TLS in transit.\n\nAlpha supports 500 connections.")
	items := ledger.Items()
	if len(items) != 2 || items[0].Alias != "A" || items[1].Alias != "E1" {
		t.Fatalf("explicit labels not ingested: %+v", items)
	}
	if strings.Contains(items[0].Content+items[1].Content, "500") {
		t.Fatal("bare user assertion was promoted to evidence")
	}
	if id, ok := ledger.ResolveAlias("E1"); !ok || id != items[1].ID {
		t.Fatalf("alias resolution = %q, %v", id, ok)
	}
	if items[0].ID == "A" || items[1].ID == "E1" {
		t.Fatal("caller label became trusted ledger ID")
	}
}

func TestStructuredReferencePromptMatchesLedger(t *testing.T) {
	refs, prompt := boundedCallerReferencesForPrompt([]CallerReference{{Label: "E1", Content: strings.Repeat("é", 3000)}})
	if len(refs) != 1 || len(refs[0].Content) > 4096 || !strings.Contains(prompt, refs[0].Content) {
		t.Fatalf("bounded reference missing from generator prompt: refs=%d bytes=%d", len(refs), len(refs[0].Content))
	}
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	recordCallerReferences(ledger, refs)
	items := ledger.Items()
	if len(items) != 1 || items[0].ModelVisibleContent != refs[0].Content || items[0].GeneratorVisible == nil || !*items[0].GeneratorVisible {
		t.Fatalf("ledger visibility differs from prompt: %+v", items)
	}
}

func TestParseVerifierMCPReadTools(t *testing.T) {
	got := ParseVerifierMCPReadTools("docs__search=search,docs__fetch=fetch,docs__delete=write,malformed")
	if len(got) != 2 || got["docs__search"] != reliability.RetrievalActionSearch || got["docs__fetch"] != reliability.RetrievalActionFetch {
		t.Fatalf("unexpected server MCP classification: %+v", got)
	}
}

func TestVerifierRanksOnlyAuthorizedReadOnlyRetrievalTools(t *testing.T) {
	noop := func(context.Context, map[string]any) (string, error) { return "", nil }
	r := &ChatEvidenceRetriever{
		AllowedSpecs: map[string]allowedToolSpec{
			"a_logs__search":  {Policy: "allow"},
			"z_manga__search": {Policy: "allow"},
		},
		TrustedMCP: []TrustedReadOnlyMCPCapability{
			{ServerID: "a_logs", ToolName: "search", Action: reliability.RetrievalActionSearch, Invoke: noop},
			{ServerID: "z_manga", ToolName: "search", Action: reliability.RetrievalActionSearch, Invoke: noop},
		},
		ToolDefinitions: []map[string]any{
			{"function": map[string]any{"name": "a_logs__search", "description": "Search application logs"}},
			{"function": map[string]any{"name": "z_manga__search", "description": "Search manga chapters and pages"}},
		},
		RequireAllow: true,
	}
	if got := r.selectMCP(reliability.RetrievalActionSearch, "manga chapter", true); got == nil || got.ServerID != "z_manga" {
		t.Fatalf("specific authorized MCP tool should win ranking: %+v", got)
	}
	if got := r.selectMCP(reliability.RetrievalActionSearch, "public web", true); got != nil {
		t.Fatalf("generic web request should use built-in fallback: %+v", got)
	}
	r.DeniedTools = map[string]bool{"z_manga__search": true}
	if got := r.selectMCP(reliability.RetrievalActionSearch, "manga chapter", false); got == nil || got.ServerID != "a_logs" {
		t.Fatalf("denied MCP tool must not enter verifier index: %+v", got)
	}
}

func TestChatEvidenceRetrieverUsesEnabledWebWithoutApproval(t *testing.T) {
	calls := map[string]int{}
	svc := &Service{WebSearchURL: "https://search.example/search", WebLookupIP: func(string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.215.14")}, nil
	}}
	svc.WebHTTPClient = &http.Client{Transport: evidenceTransport(func(req *http.Request) (*http.Response, error) {
		calls[req.URL.Hostname()]++
		if req.URL.Hostname() == "broken.example" {
			return nil, errors.New("provider offline")
		}
		body := "<html><title>Official release</title><body>Go 1.23 added range-over-func.</body></html>"
		if req.URL.Hostname() == "search.example" {
			body = `<html><body><div class="result"><a class="result__a" href="https://go.dev/doc/go1.23">Go 1.23</a><a class="result__snippet">Go 1.23 release notes</a></div></body></html>`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})}
	defs, allowed := svc.resolveBuiltinTools([]allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "allow"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch, Policy: "allow"},
	})
	retriever := chatEvidenceRetriever{svc: svc, tools: allowed, defs: defs}
	req := reliability.RetrievalRequest{Scope: "proj-1", MaxToolCalls: 3, MaxBytes: 4096, Queries: []reliability.RetrievalQuery{
		{Action: reliability.RetrievalActionSearch, Query: "Go 1.23 release notes"},
		{Action: reliability.RetrievalActionFetch, URL: "https://go.dev/doc/go1.23"},
	}}
	result, err := retriever.Retrieve(context.Background(), testRelAuth{}, req)
	if err != nil || result.ToolCallsUsed != 2 || len(result.Observations) != 2 || calls["search.example"] != 1 || calls["go.dev"] != 1 {
		t.Fatalf("dispatch failure: result=%+v calls=%+v err=%v", result, calls, err)
	}
	if result.Observations[0].Kind != reliability.EvidenceKindSearchSnippet || result.Observations[1].Kind != reliability.EvidenceKindFetchedDocument {
		t.Fatalf("source kinds lost: %+v", result.Observations)
	}
	// Verifier retrieval can use an enabled Ask web tool without an approval prompt.
	allowed[BuiltinServerID+"__"+BuiltinToolWebSearch] = allowedToolSpec{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "ask"}
	result, _ = retriever.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{Scope: "proj-1", MaxToolCalls: 1, MaxBytes: 1024, Queries: req.Queries[:1]})
	if result.ToolCallsUsed != 1 || calls["search.example"] != 2 || len(result.Observations) != 1 {
		t.Fatalf("enabled ask web search did not run: %+v calls=%+v", result, calls)
	}
	allowed[BuiltinServerID+"__"+BuiltinToolWebFetch] = allowedToolSpec{ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch, Policy: "ask"}
	result, _ = retriever.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{Scope: "proj-1", MaxToolCalls: 1, MaxBytes: 1024, Queries: req.Queries[1:]})
	if result.ToolCallsUsed != 1 || calls["go.dev"] != 2 || len(result.Observations) != 1 {
		t.Fatalf("enabled ask web fetch did not run: %+v calls=%+v", result, calls)
	}
	allowed[BuiltinServerID+"__"+BuiltinToolWebSearch] = allowedToolSpec{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "off"}
	result, _ = retriever.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{Scope: "proj-1", MaxToolCalls: 1, MaxBytes: 1024, Queries: req.Queries[:1]})
	if result.ToolCallsUsed != 0 || calls["search.example"] != 2 {
		t.Fatalf("disabled web search was used: %+v calls=%+v", result, calls)
	}
	allowed[BuiltinServerID+"__"+BuiltinToolWebSearch] = allowedToolSpec{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "ask"}
	retriever.deniedTools = map[string]bool{BuiltinServerID + "__" + BuiltinToolWebSearch: true}
	result, _ = retriever.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{Scope: "proj-1", MaxToolCalls: 1, MaxBytes: 1024, Queries: req.Queries[:1]})
	if result.ToolCallsUsed != 0 || calls["search.example"] != 2 {
		t.Fatalf("explicit web search denial was bypassed: %+v calls=%+v", result, calls)
	}
	result, _ = retriever.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{Scope: "other", MaxToolCalls: 1, MaxBytes: 1024, Queries: req.Queries[:1]})
	if result.ToolCallsUsed != 0 || result.DeniedReason != "unauthorized" {
		t.Fatalf("cross-project retrieval allowed: %+v", result)
	}
	result, _ = retriever.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{Scope: "proj-1", MaxToolCalls: 1, MaxBytes: 1024, Queries: []reliability.RetrievalQuery{{Action: reliability.RetrievalActionFetch, URL: "https://broken.example/page"}}})
	if len(result.Failures) != 1 || len(result.Observations) != 0 {
		t.Fatalf("fetch failure became evidence: %+v", result)
	}
}
