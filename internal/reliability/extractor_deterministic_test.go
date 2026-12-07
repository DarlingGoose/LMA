package reliability

import (
	"context"
	"strings"
	"testing"
)

func TestDeterministicExtractorAndActions(t *testing.T) {
	for _, tc := range []struct {
		text    string
		actions int
		claims  int
	}{
		{"Alpha has 16 GB. Beta has 32 GB. Gamma is unknown.", 0, 3},
		{"Alpha has 16 GB and Beta has 32 GB.", 0, 2},
		{"- Alpha has 16 GB\n- Beta has 32 GB", 0, 2},
		{"| Node | RAM |\n| --- | --- |\n| Alpha | 16 GB |\n| Beta | 32 GB |", 0, 2},
		{"日本語ノードは16 GBです。別のノードは32 GBです。", 0, 2},
		{"I have conducted a thorough search of mathematical literature.", 1, 1},
		{"I would search the web.", 0, 0},
		{"I did not search the web.", 0, 0},
		{"I didn't search the web.", 0, 0},
		{"I haven't searched the web.", 0, 0},
		{"I won't execute that command.", 0, 0},
		{"You searched the database.", 0, 0},
		{"\"I searched the web.\"", 0, 0},
		{"\"I have searched the web.\"", 0, 0},
		{"\"Alpha has 16 GB.\"", 0, 0},
		{"```text\nI searched the web.\n```", 0, 0},
	} {
		res, err := (DeterministicClaimExtractor{}).Extract(context.Background(), tc.text, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Claims) != tc.claims {
			t.Errorf("%q: claims = %d, want %d", tc.text, len(res.Claims), tc.claims)
		}
		if got := len(ExtractCompletedActions(res.Claims)); got != tc.actions {
			t.Errorf("%q: actions = %d, want %d", tc.text, got, tc.actions)
		}
		for _, cl := range res.Claims {
			if cl.Span == nil || tc.text[cl.Span.Start:cl.Span.End] != cl.Text {
				t.Fatalf("invalid span: %+v", cl)
			}
		}
	}
}

func TestAcademicSearchClaimDoesNotMatchUnrelatedReceipt(t *testing.T) {
	claims := []Claim{{ID: "cl-1", Text: "I have conducted a thorough search of mathematical literature."}}
	actions := ExtractCompletedActions(claims)
	if len(actions) != 1 || actions[0].TargetKind != "academic" {
		t.Fatalf("actions = %+v", actions)
	}
	if got := findMatchingReceipts([]ToolReceipt{{ServerID: "lma_builtin", ToolName: "web_search", Status: "finished"}}, actions[0]); len(got) != 0 {
		t.Fatalf("unrelated search matched: %+v", got)
	}
}

func TestExtractorLimitAndDuplicateValidationAreVisible(t *testing.T) {
	response := strings.Repeat("Alpha has 16 GB. ", 70)
	result, err := (DeterministicClaimExtractor{}).Extract(context.Background(), response, nil)
	if err != nil || len(result.Claims) != 64 || result.OmittedCount == 0 || !result.Truncated { t.Fatalf("cap not reported: %+v err=%v", result, err) }
	dupe := ClaimExtractionResult{Claims: []Claim{{ID: "cl-1", Text: "Alpha", Span: &TextSpan{Start: 0, End: 5}}, {ID: "cl-1", Text: "has", Span: &TextSpan{Start: 6, End: 9}}}}
	validated, issues := ValidateClaims("Alpha has", dupe, nil)
	if len(issues) == 0 || validated.Claims[0].ID == validated.Claims[1].ID || !containsString(validated.CoverageLimitations, "duplicate_claim_ids") { t.Fatalf("duplicate ID not reported: %+v issues=%+v", validated, issues) }

	badSpan := ClaimExtractionResult{Claims: []Claim{{ID: "cl-1", Text: "Alpha", Span: &TextSpan{Start: 0, End: 99}}}}
	validatedSpan, spanIssues := ValidateClaims("Alpha", badSpan, nil)
	if len(spanIssues) == 0 || !containsString(validatedSpan.CoverageLimitations, "invalid_claim_spans") {
		t.Fatalf("invalid span not reported: %+v issues=%+v", validatedSpan, spanIssues)
	}
}

func TestFailedMatchingReceiptAndUnrelatedSuccessRejectClaimedAction(t *testing.T) {
	v := NewToolReceiptValidator()
	claims, err := (DeterministicClaimExtractor{}).Extract(context.Background(), "I searched the web for Go GC.", nil)
	if err != nil {
		t.Fatal(err)
	}
	actions := ExtractCompletedActions(claims.Claims)
	if len(actions) != 1 {
		t.Fatalf("actions = %+v, want 1", actions)
	}

	// Failed matching call cannot validate claimed success.
	resFailed, err := v.Validate(context.Background(), ValidatorContext{}, Input{
		Metadata: map[string]any{
			MetadataKeyActionClaims: actions,
			MetadataKeyToolReceipts: []ToolReceipt{{ServerID: "lma_builtin", ToolName: "web_search", Status: "failed", Error: "timeout"}},
		},
	})
	if err != nil || resFailed.Status != StatusFailed || len(resFailed.Issues) == 0 || resFailed.Issues[0].Code != "failed_tool_reported_success" {
		t.Fatalf("failed matching receipt = %+v err=%v", resFailed, err)
	}

	// Successful unrelated tool call cannot validate a search claim.
	resUnrelated, err := v.Validate(context.Background(), ValidatorContext{}, Input{
		Metadata: map[string]any{
			MetadataKeyActionClaims: actions,
			MetadataKeyToolReceipts: []ToolReceipt{{ServerID: "remote-calc", ToolName: "sum", Status: "finished"}},
		},
	})
	if err != nil || resUnrelated.Status != StatusFailed || len(resUnrelated.Issues) == 0 || resUnrelated.Issues[0].Code != "unexecuted_action_claim" {
		t.Fatalf("unrelated success receipt = %+v err=%v", resUnrelated, err)
	}
}
