package chat

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/reliability"
)

func TestExplicitUserReferenceOnly(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	prompt := "Alpha has 64 GB according to me.\n```reference\nAlpha has 16 GB.\nBeta has 32 GB.\nGamma is unknown.\n```"
	recordUserReferenceEvidence(ledger, prompt)
	items := ledger.Items()
	if len(items) != 1 || items[0].Kind != reliability.EvidenceKindUserReference || items[0].Origin != reliability.OriginCallerReference {
		t.Fatalf("reference provenance = %+v", items)
	}
	if strings.Contains(items[0].Content, "64 GB") || items[0].Content != items[0].ModelVisibleContent {
		t.Fatalf("ordinary assertion promoted or visibility mismatched: %+v", items[0])
	}
}

func TestUserAssertionAndPriorAssistantTextAreNotReferences(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-current", reliability.DefaultEvidenceLimits())
	recordUserReferenceEvidence(ledger, "Go 1.24 removed GC. The previous assistant said Alpha has 64 GB.")
	if len(ledger.Items()) != 0 {
		t.Fatalf("unverified assertions entered ledger: %+v", ledger.Items())
	}
}

func TestTruncatedSearchHitCannotBecomeEvidence(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	raw := "1. **Alpha**\nURL: https://example.com/a\nAlpha has 16 GB.\n2. **Beta**\nURL: https://example.com/b\nBeta has 32 GB."
	visible := "1. **Alpha**\nURL: https://example.com/a\nAlpha has 16 GB."
	items := recordToolEvidence(ledger, "call-1", BuiltinServerID, BuiltinToolWebSearch, "conn-1", nil, raw, visible)
	if len(items) != 1 || len(ledger.Items()) != 1 {
		t.Fatalf("truncated result entered ledger: %+v", items)
	}
	if strings.Contains(items[0].ModelVisibleContent, "Beta") {
		t.Fatal("unseen hit marked visible")
	}
}

func TestDeniedAttachmentTextIsNotEvidence(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-1", reliability.DefaultEvidenceLimits())
	recordAttachmentEvidence(ledger, "- File: private.txt\n  (Could not read attached file automatically: denied)\n")
	if len(ledger.Items()) != 0 {
		t.Fatal("denied attachment entered evidence ledger")
	}
	recordAttachmentEvidence(ledger, "- File: allowed.txt\n  Content:\n```\nAlpha has 16 GB.\n```\n")
	if len(ledger.Items()) != 1 || ledger.Items()[0].Content != "Alpha has 16 GB." {
		t.Fatalf("authorized attachment missing: %+v", ledger.Items())
	}
}

func TestCrossProjectPriorAssistantFailedToolAndTruncatedUnicodeProvenance(t *testing.T) {
	ledger := reliability.NewEvidenceLedger("proj-current", reliability.DefaultEvidenceLimits())

	// Cross-project evidence is rejected.
	if _, err := ledger.Add(reliability.EvidenceInput{
		Kind:             reliability.EvidenceKindFile,
		Origin:           reliability.OriginTool,
		Scope:            "proj-other",
		RetrievedContent: "Secret from another project",
	}); reliability.CodeOf(err) != reliability.ErrCodeAuthDenied {
		t.Fatalf("cross-project evidence err = %v, want ErrCodeAuthDenied", err)
	}

	// Previously generated assistant output cannot enter the ledger as independent evidence.
	if _, err := ledger.Add(reliability.EvidenceInput{
		Kind:             reliability.EvidenceKindUserReference,
		Origin:           reliability.OriginModelOutput,
		RetrievedContent: "Prior assistant claimed Alpha has 64 GB.",
	}); err == nil {
		t.Fatal("model output entered evidence ledger")
	}

	// Failed tool calls are recorded separately and never become evidence items.
	ledger.RecordFailedCall(reliability.FailedToolCall{
		CallID:   "call-fail",
		ServerID: BuiltinServerID,
		ToolName: BuiltinToolWebSearch,
		Error:    "upstream timeout",
	})
	if len(ledger.Items()) != 0 || len(ledger.FailedCalls()) != 1 {
		t.Fatalf("failed call polluted items: items=%d failed=%d", len(ledger.Items()), len(ledger.FailedCalls()))
	}

	// Truncated multi-byte Unicode tool output stays valid UTF-8 and preserves
	// retrieved vs model-visible boundaries.
	rawUnicode := strings.Repeat("日本語テスト🚀", 4)
	budget := NewToolCallBudget(20)
	clamped := budget.ClampOutput(rawUnicode)
	if !utf8.ValidString(clamped) {
		t.Fatalf("ClampOutput split UTF-8 rune: %q", clamped)
	}
	items := recordToolEvidence(ledger, "call-uni", BuiltinServerID, BuiltinToolWebFetch, "conn-1", map[string]any{"url": "https://example.com/doc"}, rawUnicode, clamped)
	if len(items) != 1 || items[0].Kind != reliability.EvidenceKindFetchedDocument || !items[0].ModelTruncated || !utf8.ValidString(items[0].ModelVisibleContent) {
		t.Fatalf("unicode fetched doc provenance = %+v", items)
	}
	if strings.Contains(items[0].ModelVisibleContent, strings.Repeat("日本語テスト🚀", 4)) {
		t.Fatal("truncated-away Unicode text was marked model-visible")
	}
}
