package reliability

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ClaimVerdict records the verification verdict for an individual claim.
type ClaimVerdict string

const (
	VerdictSupported    ClaimVerdict = "supported"
	VerdictContradicted ClaimVerdict = "contradicted"
	VerdictUnsupported  ClaimVerdict = "unsupported"
	VerdictAmbiguous    ClaimVerdict = "ambiguous"
	VerdictUnverifiable ClaimVerdict = "unverifiable"
	VerdictUnknown      ClaimVerdict = "unknown"
)

// Valid reports whether v is a recognized ClaimVerdict.
func (v ClaimVerdict) Valid() bool {
	switch v {
	case VerdictSupported,
		VerdictContradicted,
		VerdictUnsupported,
		VerdictAmbiguous,
		VerdictUnverifiable,
		VerdictUnknown:
		return true
	default:
		return false
	}
}

// SupportingExcerpt links a claim to a bounded excerpt from a ledger entry.
type SupportingExcerpt struct {
	EvidenceID string    `json:"evidence_id"`
	Excerpt    string    `json:"excerpt"`
	Span       *TextSpan `json:"span,omitempty"`
}

// Claim represents a discrete factual or action assertion extracted from a response.
type Claim struct {
	ID                 string              `json:"id"`
	Text               string              `json:"text"`
	Category           string              `json:"category,omitempty"`
	ExtractionMethod   string              `json:"extraction_method,omitempty"`
	Span               *TextSpan           `json:"span,omitempty"`
	CitedEvidenceIDs   []string            `json:"cited_evidence_ids,omitempty"`
	MissingEvidenceIDs []string            `json:"missing_evidence_ids,omitempty"`
	Verdict            ClaimVerdict        `json:"verdict,omitempty"`
	SupportingExcerpts []SupportingExcerpt `json:"supporting_excerpts,omitempty"`
}

// ClaimExtractionResult is the bounded output of a ClaimExtractor, including
// explicit coverage limitations so callers never assume extractor completeness.
type ClaimExtractionResult struct {
	Claims              []Claim  `json:"claims"`
	Truncated           bool     `json:"truncated,omitempty"`
	OmittedCount        int      `json:"omitted_count,omitempty"`
	CoverageLimitations []string `json:"coverage_limitations,omitempty"`
}

// ClaimExtractor is an injectable interface for extracting claims from response text.
type ClaimExtractor interface {
	Extract(ctx context.Context, response string, ledger *EvidenceLedger) (ClaimExtractionResult, error)
}

// ValidateClaims normalizes claim IDs, checks claim spans against response byte
// and UTF-8 boundaries, and verifies cited evidence IDs against ledger.
// It never assumes extractor completeness and never treats URL presence as entailment.
func ValidateClaims(response string, extracted ClaimExtractionResult, ledger *EvidenceLedger) (ClaimExtractionResult, []Issue) {
	out := ClaimExtractionResult{
		Claims:              make([]Claim, 0, len(extracted.Claims)),
		Truncated:           extracted.Truncated,
		OmittedCount:        extracted.OmittedCount,
		CoverageLimitations: append([]string(nil), extracted.CoverageLimitations...),
	}
	var issues []Issue

	if extracted.Truncated || extracted.OmittedCount > 0 {
		out.CoverageLimitations = appendUniqueString(out.CoverageLimitations, "claim_extraction_truncated")
	}
	if len(extracted.Claims) == 0 && strings.TrimSpace(response) != "" {
		out.CoverageLimitations = appendUniqueString(out.CoverageLimitations, "no_claims_extracted")
	}

	seenIDs := make(map[string]struct{}, len(extracted.Claims))
	for i, cl := range extracted.Claims {
		id := strings.TrimSpace(cl.ID)
		if id == "" {
			for suffix := i + 1; ; suffix++ {
				candidate := fmt.Sprintf("cl-%d", suffix)
				if _, exists := seenIDs[candidate]; !exists { id = candidate; break }
			}
		}
		if _, dup := seenIDs[id]; dup {
			out.CoverageLimitations = appendUniqueString(out.CoverageLimitations, "duplicate_claim_ids")
			issues = append(issues, Issue{Code: "duplicate_claim_id", Severity: SeverityWarning, ClaimID: id, Message: "extractor returned a duplicate claim ID"})
			for suffix := i + 1; ; suffix++ {
				candidate := fmt.Sprintf("cl-%d", suffix)
				if _, exists := seenIDs[candidate]; !exists {
					id = candidate
					break
				}
			}
		}
		seenIDs[id] = struct{}{}
		cl.ID = id

		if cl.Verdict != "" && !cl.Verdict.Valid() {
			issues = append(issues, Issue{
				Code:     "invalid_claim_verdict",
				Severity: SeverityError,
				ClaimID:  cl.ID,
				Message:  fmt.Sprintf("claim %s has unrecognized verdict %q", cl.ID, cl.Verdict),
			})
			cl.Verdict = VerdictUnverifiable
		}

		if cl.Span != nil {
			if !validUTF8Span(response, *cl.Span) || response[cl.Span.Start:cl.Span.End] != cl.Text {
				out.CoverageLimitations = appendUniqueString(out.CoverageLimitations, "invalid_claim_spans")
				issues = append(issues, Issue{
					Code:     "invalid_claim_span",
					Severity: SeverityWarning,
					ClaimID:  cl.ID,
					Span:     cl.Span,
					Message:  fmt.Sprintf("claim %s span [%d,%d) is out of bounds or splits a UTF-8 character", cl.ID, cl.Span.Start, cl.Span.End),
				})
			}
		}

		if len(cl.CitedEvidenceIDs) > 0 {
			if ledger == nil {
				cl.MissingEvidenceIDs = dedupeStrings(cl.CitedEvidenceIDs)
				cl.CitedEvidenceIDs = nil
				issues = append(issues, Issue{
					Code:        "missing_evidence_reference",
					Severity:    SeverityError,
					ClaimID:     cl.ID,
					EvidenceIDs: cl.MissingEvidenceIDs,
					Message:     fmt.Sprintf("claim %s cites evidence IDs without an evidence ledger", cl.ID),
				})
			} else {
				valid, invalid := ledger.ValidateReferenceIDs(cl.CitedEvidenceIDs)
				cl.CitedEvidenceIDs = valid
				cl.MissingEvidenceIDs = invalid
				if len(invalid) > 0 {
					issues = append(issues, Issue{
						Code:        "missing_evidence_reference",
						Severity:    SeverityError,
						ClaimID:     cl.ID,
						EvidenceIDs: invalid,
						Message:     fmt.Sprintf("claim %s cites unknown evidence IDs: %s", cl.ID, strings.Join(invalid, ", ")),
					})
				}
			}
		}

		// Validate supporting excerpt evidence references as well.
		for _, ex := range cl.SupportingExcerpts {
			if ledger == nil {
				issues = append(issues, Issue{
					Code:        "missing_evidence_reference",
					Severity:    SeverityError,
					ClaimID:     cl.ID,
					EvidenceIDs: []string{ex.EvidenceID},
					Message:     fmt.Sprintf("claim %s supporting excerpt references %q without a ledger", cl.ID, ex.EvidenceID),
				})
				continue
			}
			if _, ok := ledger.Get(ex.EvidenceID); !ok {
				issues = append(issues, Issue{
					Code:        "missing_evidence_reference",
					Severity:    SeverityError,
					ClaimID:     cl.ID,
					EvidenceIDs: []string{ex.EvidenceID},
					Message:     fmt.Sprintf("claim %s supporting excerpt references unknown evidence %q", cl.ID, ex.EvidenceID),
				})
			}
		}

		out.Claims = append(out.Claims, cl)
	}

	return out, issues
}

func validUTF8Span(s string, span TextSpan) bool {
	if span.Start < 0 || span.End < span.Start || span.End > len(s) {
		return false
	}
	if span.Start < len(s) && !utf8.RuneStart(s[span.Start]) {
		return false
	}
	if span.End < len(s) && !utf8.RuneStart(s[span.End]) {
		return false
	}
	return true
}

func appendUniqueString(list []string, val string) []string {
	for _, existing := range list {
		if existing == val {
			return list
		}
	}
	return append(list, val)
}
