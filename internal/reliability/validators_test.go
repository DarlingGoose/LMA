package reliability

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type panicExecutor struct{}

func (panicExecutor) Execute(context.Context, AuthContext, ModelRequest) (ModelResponse, error) {
	panic("fast mode deterministic validators must never invoke ModelExecutor")
}

func TestSchemaValidatorDeterministicChecks(t *testing.T) {
	schema := json.RawMessage(`{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type": "object",
		"required": ["status", "count", "tags"],
		"additionalProperties": false,
		"properties": {
			"status": {"type": "string", "enum": ["ok", "warn"]},
			"count": {"type": "integer", "minimum": 1, "maximum": 10},
			"tags": {"type": "array", "minItems": 1, "uniqueItems": true, "items": {"type": "string", "minLength": 2}}
		}
	}`)

	tests := []struct {
		name       string
		response   string
		wantStatus CheckStatus
		wantCode   string
	}{
		{
			name:       "valid structured output passes",
			response:   `{"status":"ok","count":3,"tags":["go","lma"]}`,
			wantStatus: StatusPassed,
		},
		{
			name:       "malformed JSON is not silently repaired",
			response:   `{"status":"ok", "count": 3,}`,
			wantStatus: StatusFailed,
			wantCode:   "invalid_json",
		},
		{
			name:       "trailing garbage rejected",
			response:   `{"status":"ok","count":1,"tags":["go"]} extra`,
			wantStatus: StatusFailed,
			wantCode:   "invalid_json",
		},
		{
			name:       "missing required field",
			response:   `{"status":"ok","tags":["go"]}`,
			wantStatus: StatusFailed,
			wantCode:   "schema_missing_required",
		},
		{
			name:       "invalid enum value",
			response:   `{"status":"unknown","count":2,"tags":["go"]}`,
			wantStatus: StatusFailed,
			wantCode:   "schema_enum_mismatch",
		},
		{
			name:       "float rejected for integer field",
			response:   `{"status":"ok","count":2.5,"tags":["go"]}`,
			wantStatus: StatusFailed,
			wantCode:   "schema_type_mismatch",
		},
		{
			name:       "additional property rejected",
			response:   `{"status":"ok","count":2,"tags":["go"],"extra":true}`,
			wantStatus: StatusFailed,
			wantCode:   "schema_additional_property",
		},
		{
			name:       "duplicate array items rejected",
			response:   `{"status":"ok","count":2,"tags":["go","go"]}`,
			wantStatus: StatusFailed,
			wantCode:   "schema_unique_items",
		},
		{
			name:       "string minLength violated",
			response:   `{"status":"ok","count":2,"tags":["a"]}`,
			wantStatus: StatusFailed,
			wantCode:   "schema_min_length",
		},
	}

	v := NewSchemaValidator(SchemaOptions{})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := v.Validate(context.Background(), ValidatorContext{}, Input{
				Schema:   schema,
				Response: tc.response,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q (issues=%+v)", res.Status, tc.wantStatus, res.Issues)
			}
			if tc.wantCode != "" {
				found := false
				for _, iss := range res.Issues {
					if iss.Code == tc.wantCode {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected issue code %q, got %+v", tc.wantCode, res.Issues)
				}
			}
			// Schema validation must explicitly report that shape != factual accuracy.
			foundUnchecked := false
			for _, u := range res.UncheckedScope {
				if u == "factual_accuracy_not_checked_by_schema" {
					foundUnchecked = true
					break
				}
			}
			if !foundUnchecked {
				t.Fatalf("expected factual_accuracy_not_checked_by_schema in UncheckedScope, got %v", res.UncheckedScope)
			}
		})
	}
}

func TestCitationValidatorFabricationMismatchAndAbsentEvidence(t *testing.T) {
	ledger := NewEvidenceLedger("proj-1", DefaultEvidenceLimits())
	ev1, _ := ledger.Add(EvidenceInput{
		Kind:             EvidenceKindFetchedDocument,
		Origin:           OriginTool,
		Title:            "Release Notes",
		SourceURI:        "https://example.com/release",
		SourcePath:       "docs/RELEASE.md",
		RetrievedContent: "Version 2.4   was released on   December 6, 2026 with zero breaking changes.",
	})

	v := NewCitationValidator()

	t.Run("valid citation, normalized quote, and matching URL pass", func(t *testing.T) {
		resp := `According to [Release Notes](https://example.com/release) [` + ev1.ID + `], "Version 2.4 was released on December 6, 2026" [` + ev1.ID + `].`
		claimText := "Version 2.4 was released on December 6, 2026"
		claimStart := strings.Index(resp, claimText)
		res, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Response: resp,
			Ledger:   ledger,
			Claims: []Claim{{
				Text:             claimText,
				Span:             &TextSpan{Start: claimStart, End: claimStart + len(claimText)},
				CitedEvidenceIDs: []string{ev1.ID},
				Verdict:          VerdictSupported,
				SupportingExcerpts: []SupportingExcerpt{
					{EvidenceID: ev1.ID, Excerpt: "zero breaking changes"},
				},
			}},
		})
		if err != nil || res.Status != StatusPassed {
			t.Fatalf("expected StatusPassed, got status=%q err=%v issues=%+v", res.Status, err, res.Issues)
		}
	})

	t.Run("bogus citation fails", func(t *testing.T) {
		res, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Response: "This is proven [ev-99].",
			Ledger:   ledger,
		})
		if err != nil || res.Status != StatusFailed || res.Issues[0].Code != "bogus_citation" {
			t.Fatalf("expected bogus_citation failure, got status=%q err=%v issues=%+v", res.Status, err, res.Issues)
		}
	})

	t.Run("fabricated quotation fails", func(t *testing.T) {
		res, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Response: `It states "Version 3.0 breaks everything" [ev-1].`,
			Ledger:   ledger,
		})
		if err != nil || res.Status != StatusFailed || res.Issues[0].Code != "fabricated_quotation" {
			t.Fatalf("expected fabricated_quotation failure, got status=%q err=%v issues=%+v", res.Status, err, res.Issues)
		}
	})

	t.Run("source URL mismatch fails", func(t *testing.T) {
		res, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Response: `See [Docs](https://other.example.com/fake) [ev-1].`,
			Ledger:   ledger,
		})
		if err != nil || res.Status != StatusFailed || res.Issues[0].Code != "source_mismatch" {
			t.Fatalf("expected source_mismatch failure, got status=%q err=%v issues=%+v", res.Status, err, res.Issues)
		}
	})

	t.Run("absent evidence is unverifiable, not contradiction", func(t *testing.T) {
		res, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Response: "The server runs on port 9090.",
			Ledger:   ledger,
			Claims: []Claim{{
				Text:    "The server runs on port 9090.",
				Verdict: VerdictUnsupported,
			}},
		})
		if err != nil || res.Status != StatusUnverifiable {
			t.Fatalf("expected StatusUnverifiable for absent evidence, got status=%q err=%v issues=%+v", res.Status, err, res.Issues)
		}
		if len(res.Issues) == 0 || res.Issues[0].Code != "absent_evidence" {
			t.Fatalf("expected absent_evidence issue, got %+v", res.Issues)
		}
	})
}

type customCountRule struct{}

func (customCountRule) Matches(r ToolReceipt) bool {
	return r.ServerID == "lma_files" && r.ToolName == "stat"
}

func (customCountRule) Validate(r ToolReceipt, _ []ActionClaim, in Input) []Issue {
	if strings.Contains(in.Response, "deleted") && r.ToolName == "stat" {
		return []Issue{{
			Code:     "read_only_tool_claimed_mutation",
			Severity: SeverityError,
			Message:  "stat tool is read-only and cannot delete files",
		}}
	}
	return nil
}

func TestToolReceiptValidatorConsistencyAndNumericalContradictions(t *testing.T) {
	v := NewToolReceiptValidator(customCountRule{})

	t.Run("failed tool cannot be reported as successful", func(t *testing.T) {
		ledger := NewEvidenceLedger("proj-1", DefaultEvidenceLimits())
		ledger.RecordFailedCall(FailedToolCall{
			CallID:   "call-1",
			ServerID: "lma_sandbox",
			ToolName: "run",
			Error:    "exit status 1",
		})
		res, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Ledger: ledger,
			Metadata: map[string]any{
				MetadataKeyActionClaims: []ActionClaim{{
					ClaimID:        "cl-1",
					CallID:         "call-1",
					ServerID:       "lma_sandbox",
					ToolName:       "run",
					ClaimedSuccess: true,
				}},
			},
		})
		if err != nil || res.Status != StatusFailed || res.Issues[0].Code != "failed_tool_reported_success" {
			t.Fatalf("expected failed_tool_reported_success, got status=%q err=%v issues=%+v", res.Status, err, res.Issues)
		}
	})

	t.Run("numerical contradiction fails while missing metric is unverifiable", func(t *testing.T) {
		receipts := []ToolReceipt{{
			CallID:   "call-2",
			ServerID: "lma_files",
			ToolName: "stat",
			Status:   "finished",
			StructuredFacts: map[string]any{
				"file_count": 3,
				"path":       "docs",
			},
		}}

		// Contradiction: claimed 5 vs actual 3.
		resFail, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Metadata: map[string]any{
				MetadataKeyToolReceipts: receipts,
				MetadataKeyActionClaims: []ActionClaim{{
					CallID:          "call-2",
					ClaimedSuccess:  true,
					ExpectedNumbers: map[string]float64{"file_count": 5},
				}},
			},
		})
		if err != nil || resFail.Status != StatusFailed || resFail.Issues[0].Code != "numerical_contradiction" {
			t.Fatalf("expected numerical_contradiction, got status=%q err=%v issues=%+v", resFail.Status, err, resFail.Issues)
		}

		// Unsupported metric: key not present in receipt -> StatusUnverifiable (not contradiction).
		resUnver, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Metadata: map[string]any{
				MetadataKeyToolReceipts: receipts,
				MetadataKeyActionClaims: []ActionClaim{{
					CallID:          "call-2",
					ClaimedSuccess:  true,
					ExpectedNumbers: map[string]float64{"line_count": 42},
				}},
			},
		})
		if err != nil || resUnver.Status != StatusUnverifiable || resUnver.Issues[0].Code != "unsupported_metric" {
			t.Fatalf("expected unsupported_metric unverifiable, got status=%q err=%v issues=%+v", resUnver.Status, err, resUnver.Issues)
		}
	})

	t.Run("typed adapter rule runs deterministically", func(t *testing.T) {
		res, err := v.Validate(context.Background(), ValidatorContext{}, Input{
			Response: "I deleted the file.",
			Metadata: map[string]any{
				MetadataKeyToolReceipts: []ToolReceipt{{
					CallID:   "call-3",
					ServerID: "lma_files",
					ToolName: "stat",
					Status:   "finished",
				}},
			},
		})
		if err != nil || res.Status != StatusFailed || res.Issues[0].Code != "read_only_tool_claimed_mutation" {
			t.Fatalf("expected custom rule failure, got status=%q err=%v issues=%+v", res.Status, err, res.Issues)
		}
	})
}

func TestFastModeZeroModelCallsAndApplicationValidatorRegistration(t *testing.T) {
	reg := NewRegistry()
	if err := reg.RegisterBuiltinDeterministicValidators(SchemaOptions{}); err != nil {
		t.Fatalf("RegisterBuiltinDeterministicValidators error: %v", err)
	}

	appValidator := &mockValidator{
		name:          "kanji_format",
		deterministic: true,
		fn: func(context.Context, ValidatorContext, Input) (CheckResult, error) {
			return CheckResult{Status: StatusPassed, CheckedScope: []string{"app:jpn-learning:kanji_format"}}, nil
		},
	}
	fullName, err := reg.RegisterApplicationValidator("jpn-learning", appValidator)
	if err != nil {
		t.Fatalf("RegisterApplicationValidator error: %v", err)
	}
	if fullName != "app:jpn-learning:kanji_format" {
		t.Fatalf("fullName = %q, want app:jpn-learning:kanji_format", fullName)
	}

	// Invalid namespace fails closed.
	if _, err := reg.RegisterApplicationValidator("Bad Space!", appValidator); CodeOf(err) != ErrCodeInvalidConfig {
		t.Fatalf("expected ErrCodeInvalidConfig for bad namespace, got %v", err)
	}

	engine, _ := NewEngine(reg, WithExecutor(panicExecutor{}))
	policy, _ := PresetPolicy(ModeFast)
	policy.RequiredValidators = []string{ValidatorNameSchema, ValidatorNameCitation, ValidatorNameToolReceipts, fullName}

	report, err := engine.Evaluate(context.Background(), policy, Input{
		TurnID:   "fast-1",
		Schema:   json.RawMessage(`{"type":"object","required":["ok"],"properties":{"ok":{"type":"boolean"}}}`),
		Response: `{"ok":true}`,
	})
	if err != nil {
		t.Fatalf("Evaluate error: %v", err)
	}
	if report.Outcome != OutcomeAccepted {
		t.Fatalf("Outcome = %q, want accepted (checks=%+v)", report.Outcome, report.Checks)
	}
	if report.Usage.ModelCalls != 0 {
		t.Fatalf("fast mode must issue 0 model calls, got %d", report.Usage.ModelCalls)
	}
}
