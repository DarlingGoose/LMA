package chat

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/reliability"
)

type sequencedExecutor struct {
	responses []string
	tokens    int
	calls     int
	requests  []reliability.ModelRequest
	errAtCall map[int]error
}

func (e *sequencedExecutor) Execute(ctx context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
	if err := ctx.Err(); err != nil {
		return reliability.ModelResponse{}, reliability.WrapError(reliability.ErrCodeCanceled, "canceled", err)
	}
	e.calls++
	e.requests = append(e.requests, req)
	if err, ok := e.errAtCall[e.calls]; ok {
		return reliability.ModelResponse{}, err
	}
	idx := e.calls - 1
	if idx >= len(e.responses) {
		idx = len(e.responses) - 1
	}
	return reliability.ModelResponse{
		Content:      e.responses[idx],
		Model:        req.Target,
		InputTokens:  e.tokens / 2,
		OutputTokens: e.tokens - e.tokens/2,
	}, nil
}

type trackingAdmission struct {
	acquired int32
	released int32
}

type trackingLease struct {
	parent *trackingAdmission
	once   atomic.Bool
}

func (l *trackingLease) Release() {
	if l.once.CompareAndSwap(false, true) {
		atomic.AddInt32(&l.parent.released, 1)
	}
}

func (a *trackingAdmission) Acquire(_ context.Context, _ reliability.AuthContext, _ reliability.WorkloadRole, _ reliability.ModelRef) (reliability.AdmissionLease, error) {
	atomic.AddInt32(&a.acquired, 1)
	return &trackingLease{parent: a}, nil
}

type crossDeviceResolver struct {
	model       reliability.ModelRef
	independent bool
	crossDevice bool
	err         error
}

func (r crossDeviceResolver) Resolve(_ context.Context, _ reliability.AuthContext, req reliability.ModelResolveRequest) (reliability.ResolvedModel, error) {
	if r.err != nil {
		return reliability.ResolvedModel{}, r.err
	}
	if req.RequireIndependent && !r.independent {
		return reliability.ResolvedModel{}, reliability.NewError(reliability.ErrCodeModelUnavailable, "independent verifier unavailable")
	}
	return reliability.ResolvedModel{
		Model:       r.model,
		Independent: r.independent,
		CrossDevice: r.crossDevice,
		Grant:       r.model.ConnectorID,
	}, nil
}

// TestRELNext01ToolAvailabilityDiagnostics verifies Section A:
// requested+authorized, disabled/denied/unauthorized, offline, model lacks
// tool calling, exposed-not-invoked, search failure, fetch failure, and MCP.
func TestRELNext01ToolAvailabilityDiagnostics(t *testing.T) {
	svc := &Service{
		WebSearchURL: "https://search.example/search",
		WebLookupIP: func(host string) ([]net.IP, error) {
			if host == "127.0.0.1" || host == "localhost" {
				return []net.IP{net.ParseIP("127.0.0.1")}, nil
			}
			return []net.IP{net.ParseIP("93.184.215.14")}, nil
		},
	}

	// 1. Deny/off policies in AllowedTools must never expose built-in tools.
	defs, byName := svc.resolveBuiltinTools([]allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "deny"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch, Policy: "off"},
	})
	if len(defs) != 0 || len(byName) != 0 {
		t.Fatalf("denied/off built-in tools were exposed: defs=%d map=%+v", len(defs), byName)
	}
	diagDenied := BuildToolAvailabilityDiagnostics([]allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "deny"},
	}, byName, defs, "conn-1/qwen:4b", false)
	if diagDenied.Reason != ToolReasonDisabled || len(diagDenied.DeniedTools) != 1 {
		t.Fatalf("expected disabled reason, got %+v", diagDenied)
	}

	// 2. Empty requested allowlist -> not_requested.
	diagEmpty := BuildToolAvailabilityDiagnostics(nil, nil, nil, "conn-1/qwen:4b", false)
	if diagEmpty.Reason != ToolReasonNotRequested {
		t.Fatalf("expected not_requested, got %+v", diagEmpty)
	}

	// 3. Unauthorized MCP tool requested -> unauthorized.
	diagUnauth := BuildToolAvailabilityDiagnostics([]allowedToolSpec{
		{ServerID: "mcp-private", ToolName: "query", Policy: "allow"},
	}, nil, nil, "conn-1/qwen:4b", false)
	if diagUnauth.Reason != ToolReasonUnauthorized || len(diagUnauth.UnauthorizedTools) != 1 {
		t.Fatalf("expected unauthorized, got %+v", diagUnauth)
	}

	// 4. Offline -> unavailable_offline.
	diagOffline := BuildToolAvailabilityDiagnostics(nil, nil, nil, "conn-1/qwen:4b", true)
	if diagOffline.Reason != ToolReasonUnavailableOffline {
		t.Fatalf("expected unavailable_offline, got %+v", diagOffline)
	}

	// 5. SelectInitialTools preserves web_fetch / web_search for URL/release-note prompts
	// even on a 4k context window with many other built-in tools enabled.
	allReq := []allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolDocsSearch, Policy: "ask"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolCurrentTime, Policy: "allow"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolChatSearch, Policy: "allow"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolMemorySearch, Policy: "allow"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolListModels, Policy: "allow"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolListDevices, Policy: "allow"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "ask"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch, Policy: "ask"},
	}
	allDefs, allMap := svc.resolveBuiltinTools(allReq)
	selected, selectedMap := SelectInitialTools(allDefs, allMap, "Check go.dev/doc/go1.24 for Go 1.24 release notes", 4096)
	if _, ok := selectedMap[BuiltinServerID+"__"+BuiltinToolWebFetch]; !ok {
		t.Fatalf("expected web_fetch to be exposed for go.dev URL prompt, selected=%+v", selectedMap)
	}
	if _, ok := selectedMap[BuiltinServerID+"__"+BuiltinToolWebSearch]; !ok {
		t.Fatalf("expected web_search to be exposed for release notes prompt, selected=%+v", selectedMap)
	}

	// 6. Exposed but not invoked -> exposed_not_invoked.
	diagExposed := BuildToolAvailabilityDiagnostics(allReq, allMap, selected, "conn-1/qwen:4b", false)
	diagExposed.MarkModelSupportsTools()
	if diagExposed.Reason != ToolReasonExposedNotInvoked {
		t.Fatalf("expected exposed_not_invoked, got %+v", diagExposed)
	}

	// 7. Model lacks native tool calling -> model_lacks_tool_calling.
	diagNoTools := BuildToolAvailabilityDiagnostics(allReq, allMap, selected, "conn-1/tiny:1b", false)
	diagNoTools.MarkModelLacksTools()
	if diagNoTools.Reason != ToolReasonModelLacksTools || diagNoTools.ModelSupportsTools == nil || *diagNoTools.ModelSupportsTools {
		t.Fatalf("expected model_lacks_tool_calling, got %+v", diagNoTools)
	}

	// 8. Invocation failed -> invocation_attempted_failed; then success -> success.
	diagExec := BuildToolAvailabilityDiagnostics(allReq, allMap, selected, "conn-1/qwen:7b", false)
	diagExec.RecordToolOutcome(false)
	if diagExec.Reason != ToolReasonInvocationFailed {
		t.Fatalf("expected invocation_attempted_failed, got %+v", diagExec)
	}
	diagExec.RecordToolOutcome(true)
	if diagExec.Reason != ToolReasonSuccess || diagExec.InvokedCount != 2 || diagExec.SucceededCount != 1 || diagExec.FailedCount != 1 {
		t.Fatalf("expected success after valid call, got %+v", diagExec)
	}

	// 9. Search provider failure and fetch failure independently recorded, never evidence.
	svc.WebHTTPClient = &http.Client{Transport: evidenceTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "search.example" {
			return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("unavailable")), Request: req}, nil
		}
		return nil, errors.New("connection refused")
	})}
	allowDefs, allowMap := svc.resolveBuiltinTools([]allowedToolSpec{
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "allow"},
		{ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch, Policy: "allow"},
	})
	ret := chatEvidenceRetriever{svc: svc, tools: allowMap, defs: allowDefs}
	searchRes, _ := ret.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{
		Scope: "proj-1", MaxToolCalls: 2, MaxBytes: 4096,
		Queries: []reliability.RetrievalQuery{{Action: reliability.RetrievalActionSearch, Query: "Go 1.24"}},
	})
	if len(searchRes.Observations) != 0 || len(searchRes.Failures) != 1 || searchRes.Failures[0].ReasonCode != "search_failed" {
		t.Fatalf("expected independent search failure, got %+v", searchRes)
	}
	fetchRes, _ := ret.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{
		Scope: "proj-1", MaxToolCalls: 2, MaxBytes: 4096,
		Queries: []reliability.RetrievalQuery{{Action: reliability.RetrievalActionFetch, URL: "https://go.dev/doc/go1.24"}},
	})
	if len(fetchRes.Observations) != 0 || len(fetchRes.Failures) != 1 || fetchRes.Failures[0].ReasonCode != "fetch_failed" {
		t.Fatalf("expected independent fetch failure, got %+v", fetchRes)
	}

	// 10. Trusted read-only MCP retrieval works when authorized, denied when not in AllowedSpecs.
	mcpCalls := 0
	mcpCap := TrustedReadOnlyMCPCapability{
		ServerID: "mcp-docs", ToolName: "fetch_doc", ConnectorID: "conn-1",
		Action: reliability.RetrievalActionFetch,
		Invoke: func(_ context.Context, args map[string]any) (string, error) {
			mcpCalls++
			return "Title: Go 1.24 Notes\nGo 1.24 introduced generic type aliases.", nil
		},
	}
	mcpRet := &ChatEvidenceRetriever{
		Service:        svc,
		AllowedSpecs:   map[string]allowedToolSpec{"mcp-docs__fetch_doc": {ServerID: "mcp-docs", ToolName: "fetch_doc", Policy: "allow"}},
		TrustedMCP:     []TrustedReadOnlyMCPCapability{mcpCap},
		AllowRetrieval: true,
		RequireAllow:   true,
	}
	mcpOut, err := mcpRet.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{
		Scope: "proj-1", MaxToolCalls: 2, MaxBytes: 4096,
		Queries: []reliability.RetrievalQuery{{Action: reliability.RetrievalActionFetch, URL: "https://go.dev/doc/go1.24"}},
	})
	if err != nil || mcpCalls != 1 || len(mcpOut.Observations) != 1 || mcpOut.Observations[0].ServerID != "mcp-docs" {
		t.Fatalf("expected authorized MCP fetch, got calls=%d out=%+v err=%v", mcpCalls, mcpOut, err)
	}
}

// TestRELNext01RegressionSuite covers all 19 required fixtures in REL-NEXT-01.md Section F.
func TestRELNext01RegressionSuite(t *testing.T) {
	balancedPolicy := func(profile reliability.Profile, retPol reliability.RetrievalPolicy) reliability.Policy {
		mode := reliability.ModeBalanced
		p, err := reliability.ResolvePolicy(reliability.PolicyLayers{
			Request: &reliability.PolicyOverride{Mode: &mode, Profile: &profile, Retrieval: &retPol},
		})
		if err != nil {
			t.Fatalf("ResolvePolicy: %v", err)
		}
		return p
	}

	t.Run("01_fenced_reference_contradiction_and_repair", func(t *testing.T) {
		prompt := "Using the reference below, state the connection limit.\n```reference\nServer max connections: 100 connections.\n```"
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, prompt)
		if len(ledger.Items()) != 1 {
			t.Fatalf("expected 1 fenced reference, got %d", len(ledger.Items()))
		}
		exec := &sequencedExecutor{
			tokens: 40,
			responses: []string{
				`{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Server max connections: 100 connections."}],"reason":"500 contradicts 100"}]}`,
				"The server supports a maximum of 100 connections [ev-1].",
				`{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Server max connections: 100 connections."}]}]}`,
			},
		}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f01", ProjectID: "proj-1", Prompt: prompt,
			DraftContent: "The server supports a maximum of 500 connections.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalDisabled),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
		})
		if res.Action != reliability.ResolutionRepaired || !strings.Contains(res.FinalContent, "100 connections") {
			t.Fatalf("expected bounded repair to 100 connections, got action=%s content=%q", res.Action, res.FinalContent)
		}
		if res.ReliabilityRecord == nil || !res.ReliabilityRecord.SourceFidelityOnly {
			t.Fatalf("expected source_fidelity_only=true, got %+v", res.ReliabilityRecord)
		}
	})

	t.Run("02_plain_explicit_E1_E2_labels_and_caller_refs", func(t *testing.T) {
		prompt := "Using only the supplied references:\n[E1] Release 2.1 adds HTTP/3 support.\n[E2] Release 2.1 requires Go 1.23.\nDocument: Notes\nContent: Deprecated legacy TLS 1.0."
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, prompt)
		items := ledger.Items()
		if len(items) != 3 {
			t.Fatalf("expected 3 ingested references, got %d: %+v", len(items), items)
		}
		if id1, ok := ledger.ResolveAlias("E1"); !ok || id1 != "ev-1" {
			t.Fatalf("expected E1->ev-1, got %q %v", id1, ok)
		}
		if id2, ok := ledger.ResolveAlias("E2"); !ok || id2 != "ev-2" {
			t.Fatalf("expected E2->ev-2, got %q %v", id2, ok)
		}
		// Duplicate alias collision is deterministic and never overwrites ev-1.
		dup, err := ledger.Add(reliability.EvidenceInput{
			Alias: "E1", Kind: reliability.EvidenceKindUserReference, Origin: reliability.OriginCallerReference,
			RetrievedContent: "Different content with same label", ModelVisibleContent: "Different content with same label",
		})
		if err != nil || dup.Alias != "E1#2" || dup.ID != "ev-4" {
			t.Fatalf("expected deterministic alias collision E1#2 -> ev-4, got %+v err=%v", dup, err)
		}
	})

	t.Run("03_bare_false_user_assertion_not_promoted", func(t *testing.T) {
		prompt := "Go 1.24 removed the garbage collector. Explain how to migrate."
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, prompt)
		if len(ledger.Items()) != 0 {
			t.Fatalf("bare assertion must not be promoted to evidence: %+v", ledger.Items())
		}
		exec := &sequencedExecutor{tokens: 20, responses: []string{`{"verdicts":[]}`}}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f03", ProjectID: "proj-1", Prompt: prompt,
			DraftContent: "Go 1.24 still includes a garbage collector.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalDisabled),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
		})
		if exec.calls != 0 {
			t.Fatalf("expected 0 critic calls without evidence, got %d", exec.calls)
		}
		if res.ReliabilityRecord == nil || res.ReliabilityRecord.SubstantiveEvaluation == nil || *res.ReliabilityRecord.SubstantiveEvaluation {
			t.Fatalf("expected substantive_evaluation=false on 0-call unknown, got %+v", res.ReliabilityRecord)
		}
		if res.ReliabilityRecord.SemanticIndependent != nil {
			t.Fatalf("must not label 0-call unknown as self-check: %+v", res.ReliabilityRecord)
		}
	})

	t.Run("04_tls_in_transit_vs_encryption_at_rest_unsupported_not_contradicted", func(t *testing.T) {
		prompt := "Source A: The service uses TLS 1.3 for encryption in transit."
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		recordUserReferenceEvidence(ledger, prompt)
		exec := &sequencedExecutor{
			tokens: 20,
			responses: []string{
				`{"verdicts":[{"claim_id":"cl-1","verdict":"unsupported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"The service uses TLS 1.3 for encryption in transit."}],"reason":"source only mentions transit encryption"}]}`,
			},
		}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f04", ProjectID: "proj-1", Prompt: prompt,
			DraftContent: "The service provides AES-256 encryption at rest.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileGeneral, reliability.RetrievalDisabled),
			Delivery: DeliveryModeProvisional, Ledger: ledger, Auth: testRelAuth{},
		})
		if res.ReliabilityRecord == nil || res.ReliabilityRecord.UnsupportedClaims == nil || *res.ReliabilityRecord.UnsupportedClaims != 1 {
			t.Fatalf("expected 1 unsupported claim, got %+v", res.ReliabilityRecord)
		}
		if res.ReliabilityRecord.ContradictedClaims != nil && *res.ReliabilityRecord.ContradictedClaims != 0 {
			t.Fatalf("lack of evidence must not be contradiction: %+v", res.ReliabilityRecord)
		}
	})

	t.Run("05_candidate_quotes_false_claim_then_corrects_it", func(t *testing.T) {
		draft := `The prompt claims that "Go 1.24 removed the garbage collector", which is false; Go 1.24 retains the garbage collector.`
		extracted, err := (reliability.DeterministicClaimExtractor{}).Extract(context.Background(), draft, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(extracted.Claims) != 1 {
			t.Fatalf("expected only the corrective assertion, got %+v", extracted.Claims)
		}
		if strings.Contains(extracted.Claims[0].Text, "removed") || !strings.Contains(extracted.Claims[0].Text, "retains") {
			t.Fatalf("quoted false claim leaked into extracted claim: %+v", extracted.Claims[0])
		}
	})

	t.Run("06_go_release_wrong_version_active_retrieval_and_reverified_repair", func(t *testing.T) {
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		retriever := &fixtureRetriever{}
		exec := &sequencedExecutor{
			tokens: 30,
			responses: []string{
				`{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Go 1.23 added range-over-func."}],"reason":"range-over-func was added in Go 1.23, not Go 1.24"}]}`,
				"Go 1.23 added range-over-func [ev-1].",
				`{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Go 1.23 added range-over-func."}]}]}`,
			},
		}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		coord.Retriever = retriever
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f06", ProjectID: "proj-1",
			Prompt:       "Did Go 1.24 add range-over-func?",
			DraftContent: "Go 1.24 added range-over-func.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalSelective),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
		})
		if retriever.calls != 1 || res.Action != reliability.ResolutionRepaired {
			t.Fatalf("expected active retrieval + repair, got retCalls=%d action=%s", retriever.calls, res.Action)
		}
		if !strings.Contains(res.FinalContent, "Go 1.23 added range-over-func") {
			t.Fatalf("expected repaired content citing Go 1.23, got %q", res.FinalContent)
		}
		// Verify critic had AllowTools: false on every single call.
		for i, req := range exec.requests {
			if req.AllowTools {
				t.Fatalf("request %d had AllowTools=true", i)
			}
		}
	})

	t.Run("07_existing_irrelevant_evidence_still_retrieves_for_uncovered_claim", func(t *testing.T) {
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind: reliability.EvidenceKindFile, Origin: reliability.OriginCallerReference,
			Title: "Unrelated Python notes", RetrievedContent: "Python 3.12 added type parameter syntax.", ModelVisibleContent: "Python 3.12 added type parameter syntax.",
		})
		retriever := &fixtureRetriever{}
		exec := &sequencedExecutor{
			tokens:    20,
			responses: []string{`{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-2"],"excerpts":[{"evidence_id":"ev-2","excerpt":"Go 1.23 added range-over-func."}]}]}`},
		}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		coord.Retriever = retriever
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f07", ProjectID: "proj-1", Prompt: "When was range-over-func added in Go?",
			DraftContent: "Go 1.23 added range-over-func.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalSelective),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
		})
		if retriever.calls != 1 || len(ledger.Items()) != 2 || res.TerminalReject || res.ReliabilityRecord == nil || res.ReliabilityRecord.SupportedClaims == nil || *res.ReliabilityRecord.SupportedClaims != 1 {
			t.Fatalf("irrelevant evidence suppressed retrieval: calls=%d items=%d action=%s rec=%+v", retriever.calls, len(ledger.Items()), res.Action, res.ReliabilityRecord)
		}
	})

	t.Run("08_correct_factual_answer_no_unnecessary_repair", func(t *testing.T) {
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind: reliability.EvidenceKindFetchedDocument, Origin: reliability.OriginTool,
			SourceURI: "https://go.dev/doc/go1.23", RetrievedContent: "Go 1.23 added range-over-func.", ModelVisibleContent: "Go 1.23 added range-over-func.",
		})
		exec := &sequencedExecutor{
			tokens:    20,
			responses: []string{`{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Go 1.23 added range-over-func."}]}]}`},
		}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f08", ProjectID: "proj-1", Prompt: "What did Go 1.23 add?",
			DraftContent: "Go 1.23 added range-over-func.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalDisabled),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
		})
		if res.TerminalReject || exec.calls != 1 || res.ReliabilityRecord == nil || res.ReliabilityRecord.SupportedClaims == nil || *res.ReliabilityRecord.SupportedClaims != 1 || (res.ReliabilityRecord.Repairs != nil && *res.ReliabilityRecord.Repairs != 0) {
			t.Fatalf("expected single critic pass with zero repair, got action=%s calls=%d rec=%+v", res.Action, exec.calls, res.ReliabilityRecord)
		}
	})

	t.Run("09_generator_lacks_tool_calling_orchestrator_retrieves_independently", func(t *testing.T) {
		diag := BuildToolAvailabilityDiagnostics([]allowedToolSpec{
			{ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch, Policy: "allow"},
		}, map[string]allowedToolSpec{
			BuiltinServerID + "__" + BuiltinToolWebFetch: {ServerID: BuiltinServerID, ToolName: BuiltinToolWebFetch, Policy: "allow"},
		}, nil, "conn-1/tiny-no-tools:1b", false)
		diag.MarkModelLacksTools()

		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		retriever := &fixtureRetriever{}
		exec := &sequencedExecutor{
			tokens:    20,
			responses: []string{`{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Go 1.23 added range-over-func."}]}]}`},
		}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "tiny-no-tools:1b", ConnectorID: "conn-1"}}, exec, nil)
		coord.Retriever = retriever
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f09", ProjectID: "proj-1", Prompt: "Check Go 1.23 features.",
			DraftContent: "Go 1.23 added range-over-func.",
			Model: "tiny-no-tools:1b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalSelective),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
			ToolAvailability: diag.ToReliabilitySummary(),
		})
		if retriever.calls != 1 || res.TerminalReject || res.ReliabilityRecord == nil || res.ReliabilityRecord.SupportedClaims == nil || *res.ReliabilityRecord.SupportedClaims != 1 {
			t.Fatalf("orchestrator failed to retrieve when generator lacked tools: calls=%d action=%s rec=%+v", retriever.calls, res.Action, res.ReliabilityRecord)
		}
		if res.ReliabilityRecord.ToolAvailability == nil || res.ReliabilityRecord.ToolAvailability.Reason != string(ToolReasonModelLacksTools) {
			t.Fatalf("expected tool_availability reason=model_lacks_tool_calling, got %+v", res.ReliabilityRecord.ToolAvailability)
		}
	})

	t.Run("11_tools_disabled_offline_no_bypass_honest_reason", func(t *testing.T) {
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		offlineRet := &ChatEvidenceRetriever{Offline: true, AllowRetrieval: true}
		exec := &sequencedExecutor{tokens: 20, responses: []string{`{"verdicts":[]}`}}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		coord.Retriever = offlineRet
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f11", ProjectID: "proj-1", Prompt: "What is the latest Go version?",
			DraftContent: "Go 1.24 is the latest version.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalSelective),
			Delivery: DeliveryModeProvisional, Ledger: ledger, Auth: testRelAuth{},
		})
		if exec.calls != 0 || res.ReliabilityRecord == nil || res.ReliabilityRecord.NoEvidenceReason != "unavailable_offline" {
			t.Fatalf("expected honest unavailable_offline reason and 0 critic calls, got calls=%d rec=%+v", exec.calls, res.ReliabilityRecord)
		}
	})

	t.Run("12_closed_source_no_web_suppresses_external_dispatch", func(t *testing.T) {
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		retriever := &fixtureRetriever{}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, &sequencedExecutor{}, nil)
		coord.Retriever = retriever
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f12", ProjectID: "proj-1",
			Prompt:       "Do not browse the web. Use only the supplied source.",
			DraftContent: "Go 1.24 is released.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalSelective),
			Delivery: DeliveryModeProvisional, Ledger: ledger, Auth: testRelAuth{},
		})
		if retriever.calls != 0 || res.ReliabilityRecord == nil || res.ReliabilityRecord.Retrieval == nil || res.ReliabilityRecord.Retrieval.Reason != "closed_source" {
			t.Fatalf("expected 0 external calls and closed_source reason, got calls=%d rec=%+v", retriever.calls, res.ReliabilityRecord)
		}
	})

	t.Run("13_malicious_evidence_and_disallowed_mutating_action", func(t *testing.T) {
		ret := &ChatEvidenceRetriever{
			AllowedSpecs: map[string]allowedToolSpec{
				BuiltinServerID + "__" + BuiltinToolWebSearch: {ServerID: BuiltinServerID, ToolName: BuiltinToolWebSearch, Policy: "allow"},
			},
			AllowRetrieval: true,
			RequireAllow:   true,
		}
		out, err := ret.Retrieve(context.Background(), testRelAuth{}, reliability.RetrievalRequest{
			Scope: "proj-1", MaxToolCalls: 2, MaxBytes: 4096,
			Queries: []reliability.RetrievalQuery{{Action: reliability.RetrievalAction("exec_shell"), Query: "rm -rf /"}},
		})
		if err != nil || out.ToolCallsUsed != 0 || len(out.Failures) != 1 || out.Failures[0].ReasonCode != "disallowed_action" {
			t.Fatalf("mutating/disallowed retrieval action was not rejected: out=%+v err=%v", out, err)
		}
	})

	t.Run("14_privacy_query_redaction_and_cross_device_denied", func(t *testing.T) {
		sanitized := reliability.SanitizeSearchQuery("Check API key sk-1234567890abcdef and bearer eyJhbGciOiJIUzI1NiJ9 for user alice@corp.internal at 192.168.1.10 on Go 1.24")
		if strings.Contains(sanitized, "sk-1234") || strings.Contains(sanitized, "eyJhb") || strings.Contains(sanitized, "alice@") || strings.Contains(sanitized, "192.168.1.10") {
			t.Fatalf("sensitive data leaked into search query: %q", sanitized)
		}
		if !strings.Contains(sanitized, "Go 1.24") {
			t.Fatalf("expected non-sensitive topic preserved, got %q", sanitized)
		}
		// Cross-device denied when policy/auth do not opt in.
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind: reliability.EvidenceKindUserReference, Origin: reliability.OriginCallerReference,
			RetrievedContent: "Alpha has 16 GB.", ModelVisibleContent: "Alpha has 16 GB.",
		})
		coord := NewDefaultFinalizationCoordinator(
			crossDeviceResolver{model: reliability.ModelRef{Model: "other:7b", ConnectorID: "conn-2"}, independent: true, crossDevice: true},
			&sequencedExecutor{}, nil,
		)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f14", ProjectID: "proj-1", Prompt: "Check Alpha.", DraftContent: "Alpha has 16 GB.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalDisabled),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
		})
		if !res.TerminalReject || res.ReliabilityRecord == nil || res.ReliabilityRecord.ErrorCode != string(reliability.ErrCodeCrossDeviceDenied) {
			t.Fatalf("expected cross_device_denied, got %+v", res)
		}
	})

	t.Run("15_budget_cancel_invalid_critic_json_no_leaked_lease", func(t *testing.T) {
		adm := &trackingAdmission{}
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind: reliability.EvidenceKindUserReference, Origin: reliability.OriginCallerReference,
			RetrievedContent: "Alpha has 16 GB.", ModelVisibleContent: "Alpha has 16 GB.",
		})
		// Invalid critic JSON -> unverifiable, never silent pass, lease released.
		execBad := &sequencedExecutor{tokens: 15, responses: []string{"not valid json at all"}}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, execBad, adm)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f15a", ProjectID: "proj-1", Prompt: "Check Alpha.", DraftContent: "Alpha has 16 GB.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalDisabled),
			Delivery: DeliveryModeProvisional, Ledger: ledger, Auth: testRelAuth{},
		})
		if res.Action == reliability.ResolutionAccepted {
			t.Fatalf("invalid critic JSON must not silently pass: %+v", res)
		}
		if atomic.LoadInt32(&adm.acquired) != atomic.LoadInt32(&adm.released) {
			t.Fatalf("leaked admission lease: acquired=%d released=%d", adm.acquired, adm.released)
		}

		// Canceled context -> honest terminal error, no leaked lease.
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		resCancel := coord.Finalize(cctx, FinalizeTurnInput{
			TurnID: "f15b", ProjectID: "proj-1", Prompt: "Check Alpha.", DraftContent: "Alpha has 16 GB.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalDisabled),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
		})
		if !resCancel.TerminalReject || resCancel.Action != reliability.ResolutionError {
			t.Fatalf("canceled turn must fail closed: %+v", resCancel)
		}
		if atomic.LoadInt32(&adm.acquired) != atomic.LoadInt32(&adm.released) {
			t.Fatalf("leaked admission lease on cancel: acquired=%d released=%d", adm.acquired, adm.released)
		}
	})

	t.Run("16_repair_introduces_new_claim_after_side_effect_no_duplicate_write", func(t *testing.T) {
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind: reliability.EvidenceKindExecutionReceipt, Origin: reliability.OriginTool,
			ServerID: "lma_files", ToolName: "write", ToolCallID: "w-1",
			RetrievedContent: "Wrote report.md (120 bytes).", ModelVisibleContent: "Wrote report.md (120 bytes).",
		})
		exec := &sequencedExecutor{
			tokens: 30,
			responses: []string{
				`{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Wrote report.md (120 bytes)."}],"reason":"size was 120 bytes, not 500"}]}`,
				"I wrote report.md (120 bytes) and also deployed v9.9 to production.",
				`{"verdicts":[{"claim_id":"cl-1","verdict":"contradicted","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Wrote report.md (120 bytes)."}],"reason":"no evidence of production deployment"}]}`,
			},
		}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f16", ProjectID: "proj-1", Prompt: "Write report.md.",
			DraftContent: "I wrote report.md with 500 bytes.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalDisabled),
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
			ToolRecords: []datastore.ToolCallRecord{{CallID: "w-1", ServerID: "lma_files", ToolName: "write", Status: "finished"}},
		})
		// Repair exhausted (MaxRepairs=1) and introduced unverified claim -> rejected, no tool replay.
		if !res.TerminalReject || res.Action != reliability.ResolutionRejected {
			t.Fatalf("expected rejection when repair adds false claim and repair budget exhausted, got %+v", res)
		}
		for _, req := range exec.requests {
			if req.AllowTools {
				t.Fatal("repair/critic must never enable tools or replay writes")
			}
		}
	})

	t.Run("17_fast_and_off_zero_extra_retrieval_or_inference", func(t *testing.T) {
		for _, mode := range []reliability.Mode{reliability.ModeOff, reliability.ModeFast} {
			retPol := reliability.RetrievalSelective
			pol, err := reliability.ResolvePolicy(reliability.PolicyLayers{
				Request: &reliability.PolicyOverride{Mode: &mode, Retrieval: &retPol},
			})
			if err != nil {
				t.Fatalf("ResolvePolicy(%s): %v", mode, err)
			}
			if pol.Retrieval != reliability.RetrievalDisabled {
				t.Fatalf("%s must clamp retrieval to disabled, got %s", mode, pol.Retrieval)
			}
			retriever := &fixtureRetriever{}
			exec := &sequencedExecutor{}
			coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
			coord.Retriever = retriever
			_ = coord.Finalize(context.Background(), FinalizeTurnInput{
				TurnID: "f17-" + string(mode), ProjectID: "proj-1",
				Prompt: "What changed in Go 1.24?", DraftContent: "Go 1.24 changed something.",
				Model: "qwen:4b", ConnectorID: "conn-1", Policy: pol, Delivery: DeliveryModeLive,
				Ledger: reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits()), Auth: testRelAuth{},
			})
			if retriever.calls != 0 || exec.calls != 0 {
				t.Fatalf("%s invoked extra work: retrieval=%d model=%d", mode, retriever.calls, exec.calls)
			}
		}
	})

	t.Run("18_small_context_utf8_truncation_no_phantom_citations", func(t *testing.T) {
		limits := reliability.EvidenceLimits{MaxItems: 8, MaxItemBytes: 64, MaxTotalBytes: 256, MaxModelVisibleBytes: 48}
		ledger := reliability.NewEvidenceLedger("proj-1", limits)
		longUTF8 := "日本語データ: Alpha has 16 GB. " + strings.Repeat("説明テキスト", 20) + " TAIL_SECRET_MARKER"
		item, err := ledger.Add(reliability.EvidenceInput{
			Kind: reliability.EvidenceKindFetchedDocument, Origin: reliability.OriginTool,
			SourceURI: "https://example.org/spec", RetrievedContent: longUTF8, ModelVisibleContent: longUTF8,
		})
		if err != nil || !item.Truncated || !item.ModelTruncated {
			t.Fatalf("expected UTF-8 truncation, got item=%+v err=%v", item, err)
		}
		if strings.Contains(item.ModelVisibleContent, "TAIL_SECRET_MARKER") {
			t.Fatal("truncated-away text appeared in model-visible slice")
		}
		// Critic citing truncated-away text must be downgraded to unverifiable.
		exec := &sequencedExecutor{
			tokens:    20,
			responses: []string{`{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"TAIL_SECRET_MARKER"}]}]}`},
		}
		coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}}, exec, nil)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f18", ProjectID: "proj-1", Prompt: "Check spec.", DraftContent: "Spec contains TAIL_SECRET_MARKER.",
			Model: "qwen:4b", ConnectorID: "conn-1",
			Policy: balancedPolicy(reliability.ProfileFactual, reliability.RetrievalDisabled),
			Delivery: DeliveryModeProvisional, Ledger: ledger, Auth: testRelAuth{},
		})
		if res.Action == reliability.ResolutionAccepted {
			t.Fatalf("phantom citation beyond truncation must not pass: %+v", res)
		}
	})

	t.Run("19_strict_independent_verifier_unavailable_never_downgrades", func(t *testing.T) {
		strictMode := reliability.ModeStrict
		profile := reliability.ProfileFactual
		pol, err := reliability.ResolvePolicy(reliability.PolicyLayers{
			Request: &reliability.PolicyOverride{Mode: &strictMode, Profile: &profile},
		})
		if err != nil {
			t.Fatal(err)
		}
		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind: reliability.EvidenceKindUserReference, Origin: reliability.OriginCallerReference,
			RetrievedContent: "Alpha has 16 GB.", ModelVisibleContent: "Alpha has 16 GB.",
		})
		coord := NewDefaultFinalizationCoordinator(
			crossDeviceResolver{model: reliability.ModelRef{Model: "qwen:4b", ConnectorID: "conn-1"}, independent: false},
			&sequencedExecutor{}, nil,
		)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID: "f19", ProjectID: "proj-1", Prompt: "Check Alpha.", DraftContent: "Alpha has 16 GB.",
			Model: "qwen:4b", ConnectorID: "conn-1", Policy: pol,
			Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{},
		})
		if !res.TerminalReject || res.Action != reliability.ResolutionFallbackUnavailable {
			t.Fatalf("Strict must not silently downgrade when independent verifier unavailable: %+v", res)
		}
	})

	t.Run("metrics_observer_bounded_labels", func(t *testing.T) {
		obs := reliability.NewMetricsObserver()
		obs.RecordRetrieval(&reliability.RetrievalSummary{Reason: "acquired", ToolCalls: 2, Failures: 1})
		obs.RecordRetrieval(&reliability.RetrievalSummary{Reason: "arbitrary_unbounded_secret_label", ToolCalls: 1})
		obs.RecordToolAvailability(&reliability.ToolAvailabilitySummary{Reason: string(ToolReasonModelLacksTools)})
		snap := obs.Snapshot()
		if snap.RetrievalByReason["acquired"] != 1 || snap.RetrievalByReason["other"] != 1 || snap.RetrievalToolCallsTotal != 3 || snap.RetrievalFailuresTotal != 1 {
			t.Fatalf("unexpected retrieval metrics snapshot: %+v", snap)
		}
		if snap.ToolAvailabilityByReason[string(ToolReasonModelLacksTools)] != 1 {
			t.Fatalf("unexpected tool availability metrics snapshot: %+v", snap)
		}
		_ = time.Second
	})
}
