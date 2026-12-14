package reliability

import (
	"context"
	"fmt"
	"math"
	"strings"
)

const (
	// ValidatorNameToolReceipts is the registry name for the deterministic
	// tool receipt consistency validator.
	ValidatorNameToolReceipts = "tool_receipts"

	// MetadataKeyToolReceipts holds []ToolReceipt in Input.Metadata.
	MetadataKeyToolReceipts = "tool_receipts"

	// MetadataKeyActionClaims holds []ActionClaim in Input.Metadata.
	MetadataKeyActionClaims = "action_claims"
)

// ToolReceipt captures the deterministic execution receipt of a tool call.
type ToolReceipt struct {
	CallID          string         `json:"call_id"`
	ArtifactID      string         `json:"artifact_id,omitempty"`
	ServerID        string         `json:"server_id"`
	ToolName        string         `json:"tool_name"`
	ConnectorID     string         `json:"connector_id,omitempty"`
	Status          string         `json:"status"` // "finished" | "partial" | "failed"
	Error           string         `json:"error,omitempty"`
	StructuredFacts map[string]any `json:"structured_facts,omitempty"`
}

// ActionClaim represents a structured assertion about a tool execution or
// deterministic numeric/identifier fact returned by a tool.
type ActionClaim struct {
	ClaimID         string             `json:"claim_id,omitempty"`
	CallID          string             `json:"call_id,omitempty"`
	ServerID        string             `json:"server_id,omitempty"`
	ToolName        string             `json:"tool_name,omitempty"`
	TargetKind      string             `json:"target_kind,omitempty"`
	ClaimedSuccess  bool               `json:"claimed_success"`
	ExpectedIDs     map[string]string  `json:"expected_ids,omitempty"`
	ExpectedNumbers map[string]float64 `json:"expected_numbers,omitempty"`
}

// ToolReceiptRule is a typed adapter for tool-specific deterministic checks
// without relying on brittle universal regex truth checking.
type ToolReceiptRule interface {
	Matches(receipt ToolReceipt) bool
	Validate(receipt ToolReceipt, claims []ActionClaim, in Input) []Issue
}

// ToolReceiptValidator deterministically verifies action claims and structured
// numeric/identifier facts against actual tool execution receipts with zero LLM calls.
type ToolReceiptValidator struct {
	rules []ToolReceiptRule
}

// NewToolReceiptValidator constructs a ToolReceiptValidator with optional typed rules.
func NewToolReceiptValidator(rules ...ToolReceiptRule) *ToolReceiptValidator {
	return &ToolReceiptValidator{rules: append([]ToolReceiptRule(nil), rules...)}
}

// AddRule registers an additional tool-specific typed rule.
func (v *ToolReceiptValidator) AddRule(rule ToolReceiptRule) {
	if rule != nil {
		v.rules = append(v.rules, rule)
	}
}

func (v *ToolReceiptValidator) Name() string        { return ValidatorNameToolReceipts }
func (v *ToolReceiptValidator) Deterministic() bool { return true }

func (v *ToolReceiptValidator) Validate(ctx context.Context, _ ValidatorContext, in Input) (CheckResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckResult{}, err
	}

	res := CheckResult{
		Validator: ValidatorNameToolReceipts,
		UncheckedScope: []string{
			"freeform_unstructured_prose_truth_not_checked",
		},
	}

	receipts := extractToolReceipts(in)
	claims := extractActionClaims(in)

	if len(claims) == 0 && len(receipts) == 0 {
		res.Status = StatusPassed
		res.Summary = "no tool receipts or action claims to verify"
		res.UncheckedScope = append(res.UncheckedScope, "no_tool_receipts_or_action_claims")
		return res, nil
	}
	if len(receipts) > 0 {
		res.CheckedScope = append(res.CheckedScope, "tool_execution_receipts", "failed_tool_reporting")
	}
	if len(claims) > 0 {
		res.CheckedScope = append(res.CheckedScope, "action_claims", "structured_identifiers_and_counts")
	}

	var hardIssues []Issue
	var unsupportedIssues []Issue

	for _, claim := range claims {
		matched := findMatchingReceipts(receipts, claim)
		if len(matched) == 0 {
			if claim.ClaimedSuccess {
				hardIssues = append(hardIssues, Issue{
					Code:      "unexecuted_action_claim",
					Severity:  SeverityError,
					Validator: ValidatorNameToolReceipts,
					ClaimID:   claim.ClaimID,
					Message:   fmt.Sprintf("claimed successful execution of %s.%s with no matching tool call receipt", claim.ServerID, claim.ToolName),
				})
			}
			continue
		}

		var succeeded []ToolReceipt
		var failed []ToolReceipt
		for _, r := range matched {
			if strings.EqualFold(r.Status, "finished") || strings.EqualFold(r.Status, "succeeded") {
				succeeded = append(succeeded, r)
			} else {
				failed = append(failed, r)
			}
		}

		// Failed calls cannot be reported as successful.
		if claim.ClaimedSuccess && len(succeeded) == 0 && len(failed) > 0 {
			hardIssues = append(hardIssues, Issue{
				Code:      "failed_tool_reported_success",
				Severity:  SeverityError,
				Validator: ValidatorNameToolReceipts,
				ClaimID:   claim.ClaimID,
				Message:   fmt.Sprintf("tool %s.%s failed (%s) but was claimed as successful", failed[0].ServerID, failed[0].ToolName, failed[0].Error),
			})
			continue
		}

		if len(succeeded) == 0 {
			continue
		}

		// Verify exact identifiers when deterministic facts are available.
		for key, expected := range claim.ExpectedIDs {
			foundKey := false
			matchedVal := false
			for _, r := range succeeded {
				if raw, ok := r.StructuredFacts[key]; ok {
					foundKey = true
					if fmt.Sprint(raw) == expected {
						matchedVal = true
						break
					}
				}
			}
			if !foundKey {
				unsupportedIssues = append(unsupportedIssues, Issue{
					Code:      "unsupported_identifier",
					Severity:  SeverityWarning,
					Validator: ValidatorNameToolReceipts,
					ClaimID:   claim.ClaimID,
					Path:      key,
					Message:   fmt.Sprintf("identifier %q is absent from tool receipt facts", key),
				})
			} else if !matchedVal {
				hardIssues = append(hardIssues, Issue{
					Code:      "receipt_id_mismatch",
					Severity:  SeverityError,
					Validator: ValidatorNameToolReceipts,
					ClaimID:   claim.ClaimID,
					Path:      key,
					Message:   fmt.Sprintf("claimed identifier %s=%q contradicts tool receipt", key, expected),
				})
			}
		}

		// Verify exact counts/numbers when deterministic facts are available.
		for key, expected := range claim.ExpectedNumbers {
			foundKey := false
			matchedVal := false
			var actual float64
			for _, r := range succeeded {
				if raw, ok := r.StructuredFacts[key]; ok {
					if f, okNum := toFloat(raw); okNum {
						foundKey = true
						actual = f
						if math.Abs(f-expected) <= 1e-9 {
							matchedVal = true
							break
						}
					}
				}
			}
			if !foundKey {
				unsupportedIssues = append(unsupportedIssues, Issue{
					Code:      "unsupported_metric",
					Severity:  SeverityWarning,
					Validator: ValidatorNameToolReceipts,
					ClaimID:   claim.ClaimID,
					Path:      key,
					Message:   fmt.Sprintf("numeric fact %q is absent from tool receipt facts", key),
				})
			} else if !matchedVal {
				hardIssues = append(hardIssues, Issue{
					Code:      "numerical_contradiction",
					Severity:  SeverityError,
					Validator: ValidatorNameToolReceipts,
					ClaimID:   claim.ClaimID,
					Path:      key,
					Message:   fmt.Sprintf("claimed %s=%v contradicts tool receipt value %v", key, expected, actual),
				})
			}
		}
	}

	// Execute registered tool-specific typed rules.
	for _, receipt := range receipts {
		for _, rule := range v.rules {
			if rule.Matches(receipt) {
				for _, iss := range rule.Validate(receipt, claims, in) {
					if iss.Validator == "" {
						iss.Validator = ValidatorNameToolReceipts
					}
					if iss.Severity == SeverityError || iss.Severity == SeverityCritical {
						hardIssues = append(hardIssues, iss)
					} else {
						unsupportedIssues = append(unsupportedIssues, iss)
					}
				}
			}
		}
	}

	res.Issues = append(hardIssues, unsupportedIssues...)
	if len(hardIssues) > 0 {
		res.Status = StatusFailed
		res.Summary = fmt.Sprintf("tool receipt consistency failed with %d contradiction(s)", len(hardIssues))
		return res, nil
	}
	if len(unsupportedIssues) > 0 {
		res.Status = StatusUnverifiable
		res.Summary = fmt.Sprintf("%d claimed fact(s) unsupported by tool receipts", len(unsupportedIssues))
		return res, nil
	}
	res.Status = StatusPassed
	res.Summary = "tool execution receipts and structured facts are consistent"
	return res, nil
}

func extractToolReceipts(in Input) []ToolReceipt {
	var receipts []ToolReceipt
	seenCallIDs := make(map[string]bool)
	if in.Metadata != nil {
		if raw, ok := in.Metadata[MetadataKeyToolReceipts]; ok {
			if list, ok := raw.([]ToolReceipt); ok {
				for _, r := range list {
					receipts = append(receipts, r)
					if r.CallID != "" {
						seenCallIDs[r.CallID] = true
					}
				}
			}
		}
	}
	// Include failed tool calls recorded in the EvidenceLedger as failed receipts.
	if in.Ledger != nil {
		for _, fc := range in.Ledger.FailedCalls() {
			if fc.CallID != "" && seenCallIDs[fc.CallID] {
				continue
			}
			receipts = append(receipts, ToolReceipt{
				CallID:      fc.CallID,
				ServerID:    fc.ServerID,
				ToolName:    fc.ToolName,
				ConnectorID: fc.ConnectorID,
				Status:      "failed",
				Error:       fc.Error,
			})
		}
	}
	return receipts
}

func extractActionClaims(in Input) []ActionClaim {
	if in.Metadata == nil {
		return nil
	}
	raw, ok := in.Metadata[MetadataKeyActionClaims]
	if !ok {
		return nil
	}
	claims, _ := raw.([]ActionClaim)
	return claims
}

func findMatchingReceipts(receipts []ToolReceipt, claim ActionClaim) []ToolReceipt {
	var matched []ToolReceipt
	for _, r := range receipts {
		if claim.CallID != "" {
			if r.CallID == claim.CallID {
				matched = append(matched, r)
			}
			continue
		}
		if claim.ServerID != "" && r.ServerID != claim.ServerID {
			continue
		}
		if claim.ToolName != "" && !receiptOperationMatches(claim.ToolName, r.ToolName) {
			continue
		}
		if claim.TargetKind == "academic" && !academicReceipt(r) {
			continue
		}
		matched = append(matched, r)
	}
	return matched
}

func academicReceipt(r ToolReceipt) bool {
	name := strings.ToLower(r.ServerID + "." + r.ToolName)
	for _, marker := range []string{"arxiv", "pubmed", "crossref", "scholar", "academic", "openalex", "semantic_scholar"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}

func receiptOperationMatches(operation, tool string) bool {
	tool = strings.ToLower(tool)
	switch operation {
	case "search":
		return strings.Contains(tool, "search")
	case "read":
		return strings.Contains(tool, "read") || strings.Contains(tool, "fetch")
	case "execute":
		return strings.Contains(tool, "exec") || strings.Contains(tool, "run")
	case "write":
		return strings.Contains(tool, "write") || strings.Contains(tool, "create") || strings.Contains(tool, "update") || strings.Contains(tool, "edit")
	case "verify":
		return strings.Contains(tool, "verify")
	default:
		return tool == strings.ToLower(operation)
	}
}
