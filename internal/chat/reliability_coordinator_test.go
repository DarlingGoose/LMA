package chat

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/reliability"
)

type fakeRelResolver struct {
	model reliability.ModelRef
	err   error
}

func (f fakeRelResolver) Resolve(context.Context, reliability.AuthContext, reliability.ModelResolveRequest) (reliability.ResolvedModel, error) {
	if f.err != nil {
		return reliability.ResolvedModel{}, f.err
	}
	return reliability.ResolvedModel{Model: f.model, Grant: "conn-1"}, nil
}

type fakeRelExecutor struct {
	response string
	tokens   int
	err      error
	calls    int
}

func (f *fakeRelExecutor) Execute(_ context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
	f.calls++
	if f.err != nil {
		return reliability.ModelResponse{}, f.err
	}
	return reliability.ModelResponse{
		Content:      f.response,
		Model:        req.Target,
		InputTokens:  f.tokens / 2,
		OutputTokens: f.tokens - (f.tokens / 2),
	}, nil
}

type testRelAuth struct{}

func (testRelAuth) ActorID() string        { return "user-1" }
func (testRelAuth) ScopeID() string        { return "proj-1" }
func (testRelAuth) AllowCrossDevice() bool { return false }
func (testRelAuth) Opaque() any            { return nil }

func TestVerifierReceiptsRetainArtifactReferences(t *testing.T) {
	receipts := verifierToolReceipts([]datastore.ToolCallRecord{{CallID: "call-1", ArtifactID: "artifact-1", ServerID: "catalog", ToolName: "search", Status: "partial"}})
	if len(receipts) != 1 || receipts[0].ArtifactID != "artifact-1" || receipts[0].Status != "partial" {
		t.Fatalf("verifier receipt lost artifact provenance: %+v", receipts)
	}
}

func TestResolveTurnReliabilityValidationAndDefaults(t *testing.T) {
	pol, del, err := ResolveTurnReliability(nil, nil)
	if err != nil || pol.Mode != reliability.ModeOff || del != DeliveryModeLive {
		t.Fatalf("nil req: mode=%q del=%q err=%v", pol.Mode, del, err)
	}

	badMode := reliability.Mode("unknown")
	if _, _, err := ResolveTurnReliability(&TurnReliabilityRequest{Mode: &badMode}, nil); err == nil {
		t.Fatalf("expected error for unknown mode")
	}

	fast := reliability.ModeFast
	if _, _, err := ResolveTurnReliability(&TurnReliabilityRequest{Mode: &fast, Delivery: StreamDeliveryMode("bogus")}, nil); err == nil {
		t.Fatalf("expected error for unknown delivery mode")
	}

	polFast, delFast, err := ResolveTurnReliability(&TurnReliabilityRequest{Mode: &fast}, nil)
	if err != nil || polFast.Mode != reliability.ModeFast || delFast != DeliveryModeProvisional {
		t.Fatalf("fast default: mode=%q del=%q err=%v", polFast.Mode, delFast, err)
	}

	bal := reliability.ModeBalanced
	polBal, delBal, err := ResolveTurnReliability(&TurnReliabilityRequest{Mode: &bal}, nil)
	if err != nil || polBal.Mode != reliability.ModeBalanced || delBal != DeliveryModeVerifiedOnly {
		t.Fatalf("balanced default: mode=%q del=%q err=%v", polBal.Mode, delBal, err)
	}
	withSchema, _, err := ResolveTurnReliability(&TurnReliabilityRequest{Mode: &fast, Schema: json.RawMessage(`{"type":"object"}`)}, nil)
	if err != nil || len(withSchema.RequiredValidators) == 0 || withSchema.RequiredValidators[0] != reliability.ValidatorNameSchema {
		t.Fatalf("schema validator missing: %+v err=%v", withSchema, err)
	}
}

func TestSavedBalancedPreferenceRunsSemanticOnFinalizer(t *testing.T) {
	mode := reliability.ModeBalanced
	store := &ReliabilityPreferencesStore{}
	_, err := store.Save(context.Background(), ScopedReliabilityPreference{ScopeKind: "user", ScopeID: "user-1", Override: &reliability.PolicyOverride{Mode: &mode}}, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{ReliabilityPrefs: store}
	resolved, err := svc.resolveScopedPreferences(context.Background(), "user-1", "proj-1", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(resolved.Effective.RequiredValidators, ","), reliability.ValidatorNameSemantic) {
		t.Fatalf("semantic missing from saved preference: %v", resolved.Effective.RequiredValidators)
	}
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	_, err = ledger.Add(reliability.EvidenceInput{Kind: reliability.EvidenceKindUserReference, Origin: reliability.OriginCallerReference, RetrievedContent: "Alpha has 16 GB.", ModelVisibleContent: "Alpha has 16 GB."})
	if err != nil {
		t.Fatal(err)
	}
	executor := &fakeRelExecutor{response: `{"verdicts":[{"claim_id":"cl-1","verdict":"supported","evidence_ids":["ev-1"],"excerpts":[{"evidence_id":"ev-1","excerpt":"Alpha has 16 GB."}]}]}`, tokens: 30}
	coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "qwen:7b", Family: "qwen", ConnectorID: "conn-1"}}, executor, nil)
	result := coord.Finalize(context.Background(), FinalizeTurnInput{TurnID: "t-saved", Prompt: "Summarize the reference", DraftContent: "Alpha has 16 GB.", Model: "llama:8b", ConnectorID: "conn-1", Policy: resolved.Effective, Delivery: resolved.EffectiveDeliv, Ledger: ledger, Auth: testRelAuth{}})
	if executor.calls == 0 {
		t.Fatal("semantic verifier did not execute")
	}
	if result.ReliabilityRecord == nil || result.ReliabilityRecord.CheckedClaims == nil || *result.ReliabilityRecord.CheckedClaims != 1 {
		t.Fatalf("missing actual claim coverage: %+v", result.ReliabilityRecord)
	}
	if result.ReliabilityRecord.ExtractedClaims == nil || *result.ReliabilityRecord.ExtractedClaims != 1 || result.ReliabilityRecord.ModelCalls == nil || *result.ReliabilityRecord.ModelCalls == 0 {
		t.Fatalf("report lacks extraction/model-call counts: %+v", result.ReliabilityRecord)
	}
}

func TestFastFabricatedActionHasNoExtraModelCalls(t *testing.T) {
	mode := reliability.ModeFast
	policy, err := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &mode}})
	if err != nil {
		t.Fatal(err)
	}
	executor := &fakeRelExecutor{response: "unexpected"}
	coord := NewDefaultFinalizationCoordinator(nil, executor, nil)
	result := coord.Finalize(context.Background(), FinalizeTurnInput{TurnID: "t-action", DraftContent: "I have conducted a thorough search of mathematical literature.", Policy: policy, Delivery: DeliveryModeProvisional, Auth: testRelAuth{}})
	if executor.calls != 0 {
		t.Fatalf("Fast made %d extra model calls", executor.calls)
	}
	if result.ReliabilityRecord == nil || result.ReliabilityRecord.IssueCount == 0 {
		t.Fatalf("fabricated action was missed: %+v", result.ReliabilityRecord)
	}
	foundLimit := false
	for _, s := range result.ReliabilityRecord.UncheckedScope {
		if s == "heuristic_extraction_incomplete" {
			foundLimit = true
			break
		}
	}
	if !foundLimit {
		t.Fatalf("Fast mode did not label deterministic extraction limitation: %v", result.ReliabilityRecord.UncheckedScope)
	}
}

func TestStrictMissingIndependentVerifierWithholdsCandidate(t *testing.T) {
	mode := reliability.ModeStrict
	policy, err := reliability.ResolvePolicy(reliability.PolicyLayers{Request: &reliability.PolicyOverride{Mode: &mode}})
	if err != nil {
		t.Fatal(err)
	}
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	_, _ = ledger.Add(reliability.EvidenceInput{Kind: reliability.EvidenceKindFetchedDocument, Origin: reliability.OriginTool, RetrievedContent: "Alpha has 16 GB."})
	coord := NewDefaultFinalizationCoordinator(fakeRelResolver{err: reliability.NewError(reliability.ErrCodeModelUnavailable, "no independent verifier")}, &fakeRelExecutor{}, nil)
	result := coord.Finalize(context.Background(), FinalizeTurnInput{TurnID: "t-strict", DraftContent: "Alpha has 16 GB.", Model: "llama:8b", ConnectorID: "conn-1", Policy: policy, Delivery: DeliveryModeVerifiedOnly, Ledger: ledger, Auth: testRelAuth{}})
	if !result.TerminalReject || result.AllowAssistantMemory || strings.Contains(result.FinalContent, "Alpha has 16 GB") {
		t.Fatalf("Strict candidate leaked: %+v", result)
	}
}

func TestRepairReextractsNewFabricatedAction(t *testing.T) {
	policy, _ := reliability.PresetPolicy(reliability.ModeBalanced)
	policy.RequiredValidators = []string{reliability.ValidatorNameCitation, reliability.ValidatorNameToolReceipts}
	policy.OnFailure = reliability.FailureActionRepair
	policy.Budget.MaxRepairs = 1
	exec := &fakeRelExecutor{response: "I have conducted a thorough search of mathematical literature.", tokens: 20}
	coord := NewDefaultFinalizationCoordinator(fakeRelResolver{model: reliability.ModelRef{Model: "llama:8b", ConnectorID: "conn-1"}}, exec, nil)
	result := coord.Finalize(context.Background(), FinalizeTurnInput{TurnID: "t-new-action", DraftContent: "Invalid [ev-999].", Policy: policy, Delivery: DeliveryModeVerifiedOnly, Auth: testRelAuth{}})
	if !result.TerminalReject || result.AllowAssistantMemory || strings.Contains(result.FinalContent, "thorough search") {
		t.Fatalf("newly fabricated repair action accepted: %+v", result)
	}
	if exec.calls != 1 {
		t.Fatalf("repair calls = %d, want 1", exec.calls)
	}
}

func TestFinalizationCoordinatorOffModeCompatibility(t *testing.T) {
	coord := NewDefaultFinalizationCoordinator(nil, nil, nil)
	var events []string
	res := coord.Finalize(context.Background(), FinalizeTurnInput{
		TurnID:       "t-off",
		DraftContent: "Answer text.",
		Policy:       reliability.DefaultPolicy(),
		Delivery:     DeliveryModeLive,
		LegacyRefs:   []sourceRef{{Title: "Example", URL: "https://example.com"}},
		SendEvent: func(ev string, _ map[string]any) {
			events = append(events, ev)
		},
	})
	if res.ReliabilityRecord != nil {
		t.Fatalf("off mode must not attach ReliabilityRecord")
	}
	if !res.AllowAssistantMemory {
		t.Fatalf("off mode completed turn should allow memory")
	}
	if !strings.Contains(res.FinalContent, "https://example.com") {
		t.Fatalf("off mode must preserve legacy appendSources: %q", res.FinalContent)
	}
	for _, ev := range events {
		if strings.HasPrefix(ev, "verification_") || ev == "response_replaced" {
			t.Fatalf("off mode must not emit reliability SSE events, got %v", events)
		}
	}
}

func TestFinalizationCoordinatorVerifiedOnlyNoDraftLeakage(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	_, _ = ledger.Add(reliability.EvidenceInput{
		Kind:             reliability.EvidenceKindFile,
		Origin:           reliability.OriginTool,
		SourcePath:       "docs/guide.md",
		RetrievedContent: "Port is 8080.",
	})

	coord := NewDefaultFinalizationCoordinator(nil, nil, nil)
	pol, _ := reliability.PresetPolicy(reliability.ModeStrict)
	pol.RequiredValidators = []string{reliability.ValidatorNameCitation}
	pol.OnFailure = reliability.FailureActionReject

	var emittedText []string
	var eventNames []string
	res := coord.Finalize(context.Background(), FinalizeTurnInput{
		TurnID:       "t-ver-reject",
		Prompt:       "What port?",
		DraftContent: "SECRET_UNVERIFIED_DRAFT [ev-999]",
		Policy:       pol,
		Delivery:     DeliveryModeVerifiedOnly,
		Ledger:       ledger,
		SendEvent: func(ev string, payload map[string]any) {
			eventNames = append(eventNames, ev)
			if ev == "text_delta" {
				if d, _ := payload["delta"].(string); d != "" {
					emittedText = append(emittedText, d)
				}
			}
		},
	})

	if len(emittedText) != 0 {
		t.Fatalf("verified_only rejected turn must NEVER emit text_delta, got %v", emittedText)
	}
	if strings.Contains(res.FinalContent, "SECRET_UNVERIFIED_DRAFT") {
		t.Fatalf("rejected candidate leaked into FinalContent: %q", res.FinalContent)
	}
	if res.AllowAssistantMemory {
		t.Fatalf("rejected turn must gate assistant-derived memory capture")
	}
	if !res.TerminalReject || res.PauseFollowUpReason == "" {
		t.Fatalf("rejected turn must mark TerminalReject and pause follow-up queue")
	}
	if len(eventNames) < 3 || eventNames[0] != "verification_started" || eventNames[len(eventNames)-1] != "verification_finished" {
		t.Fatalf("unexpected SSE sequence: %v", eventNames)
	}
}

func TestFinalizationCoordinatorProvisionalReplacementReconnectAndUsageAggregation(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	_, _ = ledger.Add(reliability.EvidenceInput{
		Kind:             reliability.EvidenceKindFetchedDocument,
		Origin:           reliability.OriginTool,
		SourceURI:        "https://example.com/spec",
		RetrievedContent: "Maximum timeout is 30 seconds.",
	})

	exec := &fakeRelExecutor{
		response: `According to the spec, "Maximum timeout is 30 seconds." [ev-1].`,
		tokens:   100,
	}
	coord := NewDefaultFinalizationCoordinator(
		fakeRelResolver{model: reliability.ModelRef{Model: "llama3.1:8b", ConnectorID: "conn-1"}},
		exec,
		nil,
	)

	pol, _ := reliability.PresetPolicy(reliability.ModeBalanced)
	pol.RequiredValidators = []string{reliability.ValidatorNameCitation}
	pol.OnFailure = reliability.FailureActionRepair
	pol.Budget.MaxRepairs = 1
	pol.Budget.MaxModelCalls = 3

	activeStream := &ActiveTurnStream{TurnID: "t-prov", Running: true}
	// Simulate provisional draft delta already published before finalization.
	activeStream.Publish("text_delta", map[string]any{"delta": "Timeout is 99s [ev-999].", "provisional": true})

	var sawReplaced bool
	res := coord.Finalize(context.Background(), FinalizeTurnInput{
		TurnID:          "t-prov",
		Prompt:          "What is the timeout?",
		DraftContent:    "Timeout is 99s [ev-999].",
		Model:           "llama3.1:8b",
		ConnectorID:     "conn-1",
		Policy:          pol,
		Delivery:        DeliveryModeProvisional,
		Ledger:          ledger,
		GenerationUsage: &datastore.TurnUsage{PromptTokens: 200, EvalCount: 50},
		Auth:            testRelAuth{},
		ActiveStream:    activeStream,
		SendEvent: func(ev string, payload map[string]any) {
			activeStream.Publish(ev, payload)
			if ev == "response_replaced" {
				sawReplaced = true
			}
		},
	})

	if !sawReplaced {
		t.Fatalf("expected atomic response_replaced event in provisional mode")
	}
	if res.Action != reliability.ResolutionRepaired {
		extracted, _ := (reliability.DeterministicClaimExtractor{}).Extract(context.Background(), exec.response, ledger)
		check, _ := reliability.NewCitationValidator().Validate(context.Background(), reliability.ValidatorContext{}, reliability.Input{Response: exec.response, Claims: extracted.Claims, Ledger: ledger})
		t.Fatalf("Action = %q, want repaired; report=%+v citation=%+v", res.Action, res.ReliabilityRecord, check)
	}
	if !res.AllowAssistantMemory {
		t.Fatalf("repaired accepted turn should allow memory")
	}
	if res.FinalUsage == nil || res.FinalUsage.EvalCount != 150 {
		t.Fatalf("expected aggregated usage EvalCount=150 (50 gen + 100 repair), got %+v", res.FinalUsage)
	}

	// Reconnecting client subscribes to activeStream: stale provisional text_delta must be gone!
	snapshot, ch, _ := activeStream.Subscribe()
	activeStream.Unsubscribe(ch)
	for _, ev := range snapshot {
		if ev.Event == "text_delta" {
			t.Fatalf("stale provisional text_delta remained in replay buffer after replacement")
		}
	}
}

func TestFinalizationCoordinatorInterruptedCanceledAndLocalStorePersistence(t *testing.T) {
	t.Run("interrupted turn never silently becomes verified", func(t *testing.T) {
		coord := NewDefaultFinalizationCoordinator(nil, nil, nil)
		pol, _ := reliability.PresetPolicy(reliability.ModeFast)
		res := coord.Finalize(context.Background(), FinalizeTurnInput{
			TurnID:          "t-int",
			DraftContent:    "partial unverified text",
			Policy:          pol,
			Delivery:        DeliveryModeVerifiedOnly,
			Interrupted:     true,
			InterruptReason: "cancelled",
		})
		if res.FinalContent != "" || res.AllowAssistantMemory || !res.TerminalReject {
			t.Fatalf("interrupted verified_only turn leaked or allowed memory: %+v", res)
		}
		if res.ReliabilityRecord == nil || res.ReliabilityRecord.Outcome != string(reliability.OutcomeError) {
			t.Fatalf("expected interrupted reliability record with outcome=error, got %+v", res.ReliabilityRecord)
		}
	})

	t.Run("cancellation during validation stops responsively", func(t *testing.T) {
		coord := NewDefaultFinalizationCoordinator(nil, nil, nil)
		pol, _ := reliability.PresetPolicy(reliability.ModeFast)
		pol.RequiredValidators = []string{reliability.ValidatorNameCitation}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		res := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID:       "t-cancel",
			DraftContent: "candidate text",
			Policy:       pol,
			Delivery:     DeliveryModeVerifiedOnly,
		})
		if res.Action != reliability.ResolutionError || res.AllowAssistantMemory || strings.Contains(res.FinalContent, "candidate text") {
			t.Fatalf("unexpected canceled result: %+v", res)
		}
	})

	t.Run("local datastore persists reliability summary separately from drafts", func(t *testing.T) {
		dir := t.TempDir()
		key, err := datastore.GenerateKeyFile(filepath.Join(t.TempDir(), "data.key"))
		if err != nil {
			t.Fatal(err)
		}
		store, err := datastore.OpenLocalStore(dir, key)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		ctx := context.Background()
		conv, err := store.CreateConversation(ctx, datastore.Conversation{
			ProjectID:   "proj-1",
			OwnerUserID: "user-1",
			Title:       "Rel Chat",
		})
		if err != nil {
			t.Fatal(err)
		}

		ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind:             reliability.EvidenceKindFile,
			Origin:           reliability.OriginTool,
			SourcePath:       "README.md",
			RetrievedContent: "Sensitive local file content",
		})

		coord := NewDefaultFinalizationCoordinator(nil, nil, nil)
		pol, _ := reliability.PresetPolicy(reliability.ModeFast)
		pol.RequiredValidators = []string{reliability.ValidatorNameSchema}
		fin := coord.Finalize(ctx, FinalizeTurnInput{
			TurnID:        "t-save",
			DraftContent:  `{"ok":true}`,
			Schema:        json.RawMessage(`{"type":"object","required":["ok"],"properties":{"ok":{"type":"boolean"}}}`),
			Policy:        pol,
			Delivery:      DeliveryModeVerifiedOnly,
			Ledger:        ledger,
			PersistPolicy: datastore.ReliabilityPersistencePolicy{StoreContent: false},
		})

		_, err = store.AppendMessage(ctx, datastore.Message{
			ConversationID: conv.ID,
			ProjectID:      "proj-1",
			TurnID:         "t-save",
			Role:           "assistant",
			Content:        fin.FinalContent,
			Reliability:    fin.ReliabilityRecord,
		})
		if err != nil {
			t.Fatal(err)
		}

		msgs, err := store.ListMessages(ctx, "proj-1", conv.ID)
		if err != nil || len(msgs) != 1 || msgs[0].Reliability == nil {
			t.Fatalf("expected persisted reliability record, got msgs=%+v err=%v", msgs, err)
		}
		if msgs[0].Reliability.Outcome != string(reliability.OutcomeAccepted) {
			t.Fatalf("persisted outcome = %q, want accepted", msgs[0].Reliability.Outcome)
		}
		if len(msgs[0].Reliability.Evidence) != 1 || msgs[0].Reliability.Evidence[0].Content != "" {
			t.Fatalf("expected minimal evidence metadata without raw content, got %+v", msgs[0].Reliability.Evidence)
		}
	})
}
