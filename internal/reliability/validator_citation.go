package reliability

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

const (
	// ValidatorNameCitation is the registry name for the deterministic
	// citation, quotation, span, and source-record validator.
	ValidatorNameCitation = "citation"
)

var (
	inlineEvRefRe      = regexp.MustCompile(`\[(ev-\d+)\]`)
	quotedCitationRe   = regexp.MustCompile(`(?:"([^"\n]{4,500})"|「([^」\n]{2,500})」)\s*\[(ev-\d+)\]`)
	linkedCitationRe   = regexp.MustCompile(`\[[^\]]+\]\((https?://[^\s)]+)\)\s*\[(ev-\d+)\]|\[(ev-\d+)\]\s*\[[^\]]+\]\((https?://[^\s)]+)\)`)
	pathCitationRe     = regexp.MustCompile("`([^`\n]{2,200})`\\s*\\[(ev-\\d+)\\]|\\[(ev-\\d+)\\]\\s*`([^`\n]{2,200})`")
	whitespaceCollapse = regexp.MustCompile(`\s+`)
)

// CitationValidator deterministically validates evidence reference IDs,
// quoted excerpts, claim spans, and cited URLs/paths against the turn ledger
// with zero LLM calls. It distinguishes absent evidence (StatusUnverifiable)
// from factual/source contradiction or fabrication (StatusFailed).
type CitationValidator struct{}

// NewCitationValidator constructs a deterministic CitationValidator.
func NewCitationValidator() *CitationValidator { return &CitationValidator{} }

func (v *CitationValidator) Name() string        { return ValidatorNameCitation }
func (v *CitationValidator) Deterministic() bool { return true }

func (v *CitationValidator) Validate(ctx context.Context, _ ValidatorContext, in Input) (CheckResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckResult{}, err
	}

	res := CheckResult{
		Validator: ValidatorNameCitation,
		UncheckedScope: []string{
			"semantic_entailment_not_checked_deterministically",
		},
	}

	itemsByID := buildEvidenceIndex(in)
	var hardIssues []Issue
	var absentIssues []Issue

	// 1. Validate inline [ev-N] references in response text against the ledger.
	inlineMatches := inlineEvRefRe.FindAllStringSubmatch(in.Response, -1)
	if len(inlineMatches) > 0 {
		res.CheckedScope = append(res.CheckedScope, "evidence_reference_ids")
	}
	if len(in.Claims) > 0 {
		res.CheckedScope = append(res.CheckedScope, "claim_spans")
	}
	if len(linkedCitationRe.FindAllStringSubmatch(in.Response, -1)) > 0 || len(pathCitationRe.FindAllStringSubmatch(in.Response, -1)) > 0 {
		res.CheckedScope = append(res.CheckedScope, "source_uri_path_match")
	}
	if len(quotedCitationRe.FindAllStringSubmatch(in.Response, -1)) > 0 {
		res.CheckedScope = append(res.CheckedScope, "quoted_excerpts")
	}
	if len(res.CheckedScope) == 0 {
		res.UncheckedScope = append(res.UncheckedScope, "no_citations_or_claims_to_check")
	}
	seenBadInline := make(map[string]bool)
	for _, m := range inlineMatches {
		id := m[1]
		if _, ok := itemsByID[id]; !ok && !seenBadInline[id] {
			seenBadInline[id] = true
			hardIssues = append(hardIssues, Issue{
				Code:        "bogus_citation",
				Severity:    SeverityError,
				Validator:   ValidatorNameCitation,
				EvidenceIDs: []string{id},
				Message:     fmt.Sprintf("response cites unknown evidence ID [%s]", id),
			})
		}
	}

	// 2. Validate inline quoted excerpts tied to [ev-N] against exact normalized evidence.
	for _, m := range quotedCitationRe.FindAllStringSubmatch(in.Response, -1) {
		quote := m[1]
		if quote == "" {
			quote = m[2]
		}
		evID := m[3]
		item, ok := itemsByID[evID]
		if !ok {
			continue // already flagged as bogus_citation
		}
		if !quoteMatchesEvidence(quote, item) {
			hardIssues = append(hardIssues, Issue{
				Code:        "fabricated_quotation",
				Severity:    SeverityError,
				Validator:   ValidatorNameCitation,
				EvidenceIDs: []string{evID},
				Message:     fmt.Sprintf("quoted text attributed to [%s] does not match recorded evidence", evID),
			})
		}
	}

	// 3. Validate cited URLs paired with [ev-N] against the ledger's actual SourceURI.
	for _, m := range linkedCitationRe.FindAllStringSubmatch(in.Response, -1) {
		citedURL, evID := m[1], m[2]
		if evID == "" {
			evID, citedURL = m[3], m[4]
		}
		item, ok := itemsByID[evID]
		if !ok {
			continue
		}
		normCited, validURL := SanitizeSourceURL(citedURL)
		if !validURL || item.SourceURI == "" || !strings.EqualFold(normCited, item.SourceURI) {
			hardIssues = append(hardIssues, Issue{
				Code:        "source_mismatch",
				Severity:    SeverityError,
				Validator:   ValidatorNameCitation,
				EvidenceIDs: []string{evID},
				Message:     fmt.Sprintf("URL %q does not match recorded source URI for [%s]", citedURL, evID),
			})
		}
	}

	// 4. Validate cited backtick paths paired with [ev-N] against the ledger's actual SourcePath.
	for _, m := range pathCitationRe.FindAllStringSubmatch(in.Response, -1) {
		citedPath, evID := m[1], m[2]
		if evID == "" {
			evID, citedPath = m[3], m[4]
		}
		item, ok := itemsByID[evID]
		if !ok {
			continue
		}
		normPath := SanitizeSourcePath(citedPath)
		if item.SourcePath != "" && normPath != item.SourcePath {
			hardIssues = append(hardIssues, Issue{
				Code:        "source_mismatch",
				Severity:    SeverityError,
				Validator:   ValidatorNameCitation,
				EvidenceIDs: []string{evID},
				Message:     fmt.Sprintf("path %q does not match recorded source path for [%s]", citedPath, evID),
			})
		}
	}

	// 5. Validate structured claims: spans, evidence IDs, excerpts, and verdicts.
	if len(in.Claims) > 0 {
		ledger := in.Ledger
		if ledger == nil && len(in.Evidence) > 0 {
			ledger = ledgerFromItems(in.Evidence)
		}
		validated, claimIssues := ValidateClaims(in.Response, ClaimExtractionResult{Claims: in.Claims}, ledger)
		for _, iss := range claimIssues {
			iss.Validator = ValidatorNameCitation
			hardIssues = append(hardIssues, iss)
		}

		for _, cl := range validated.Claims {
			if cl.Verdict == VerdictContradicted {
				hardIssues = append(hardIssues, Issue{
					Code:        "claim_contradicted",
					Severity:    SeverityError,
					Validator:   ValidatorNameCitation,
					ClaimID:     cl.ID,
					EvidenceIDs: cl.CitedEvidenceIDs,
					Message:     fmt.Sprintf("claim %s is contradicted by evidence", cl.ID),
				})
			}

			for _, ex := range cl.SupportingExcerpts {
				item, ok := itemsByID[ex.EvidenceID]
				if !ok {
					continue // already flagged by ValidateClaims
				}
				if strings.TrimSpace(ex.Excerpt) != "" && !quoteMatchesEvidence(ex.Excerpt, item) {
					hardIssues = append(hardIssues, Issue{
						Code:        "fabricated_quotation",
						Severity:    SeverityError,
						Validator:   ValidatorNameCitation,
						ClaimID:     cl.ID,
						EvidenceIDs: []string{ex.EvidenceID},
						Message:     fmt.Sprintf("claim %s supporting excerpt not found in [%s]", cl.ID, ex.EvidenceID),
					})
				}
			}

			// Absent evidence is distinct from contradiction.
			if len(cl.CitedEvidenceIDs) == 0 && len(cl.MissingEvidenceIDs) == 0 && cl.Verdict != VerdictContradicted {
				absentIssues = append(absentIssues, Issue{
					Code:      "absent_evidence",
					Severity:  SeverityWarning,
					Validator: ValidatorNameCitation,
					ClaimID:   cl.ID,
					Message:   fmt.Sprintf("claim %s has no supporting evidence in the ledger", cl.ID),
				})
			} else if cl.Verdict == VerdictUnsupported || cl.Verdict == VerdictUnverifiable || cl.Verdict == VerdictUnknown {
				absentIssues = append(absentIssues, Issue{
					Code:        "absent_evidence",
					Severity:    SeverityWarning,
					Validator:   ValidatorNameCitation,
					ClaimID:     cl.ID,
					EvidenceIDs: cl.CitedEvidenceIDs,
					Message:     fmt.Sprintf("claim %s is %s by available evidence", cl.ID, cl.Verdict),
				})
			}
		}
	}

	res.Issues = append(hardIssues, absentIssues...)
	if len(hardIssues) > 0 {
		res.Status = StatusFailed
		res.Summary = fmt.Sprintf("citation/source validation failed with %d error(s)", len(hardIssues))
		return res, nil
	}
	if len(absentIssues) > 0 {
		res.Status = StatusUnverifiable
		res.Summary = fmt.Sprintf("%d claim(s) lack supporting evidence (absent evidence, not contradiction)", len(absentIssues))
		return res, nil
	}

	res.Status = StatusPassed
	res.Summary = "citations, quotations, spans, and source records match ledger"
	return res, nil
}

func buildEvidenceIndex(in Input) map[string]EvidenceItem {
	idx := make(map[string]EvidenceItem)
	if in.Ledger != nil {
		for _, item := range in.Ledger.Items() {
			idx[item.ID] = item
		}
		return idx
	}
	for _, item := range in.Evidence {
		if item.ID != "" {
			idx[item.ID] = item
		}
	}
	return idx
}

func ledgerFromItems(items []EvidenceItem) *EvidenceLedger {
	l := NewEvidenceLedger("", DefaultEvidenceLimits())
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, item := range items {
		if item.ID == "" {
			continue
		}
		l.byID[item.ID] = len(l.items)
		l.items = append(l.items, item)
	}
	return l
}

func quoteMatchesEvidence(quote string, item EvidenceItem) bool {
	normQuote := normalizeForQuoteMatch(quote)
	if normQuote == "" {
		return false
	}
	if item.Content != "" && strings.Contains(normalizeForQuoteMatch(item.Content), normQuote) {
		return true
	}
	if item.ModelVisibleContent != "" && strings.Contains(normalizeForQuoteMatch(item.ModelVisibleContent), normQuote) {
		return true
	}
	return false
}

func normalizeForQuoteMatch(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	return whitespaceCollapse.ReplaceAllString(trimmed, " ")
}
