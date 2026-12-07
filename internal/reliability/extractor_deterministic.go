package reliability

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// DeterministicClaimExtractor finds bounded, verbatim candidate spans. It is
// intentionally conservative and always reports that recall is incomplete.
type DeterministicClaimExtractor struct{}

var sentenceBoundary = regexp.MustCompile(`[.!?]+(?:\s|$)|[。！？]+|\n+`)
var factualSignal = regexp.MustCompile(`(?i)\b(?:is|are|was|were|has|have|contains|includes|equals|total|supports|removed|added)\b|\d|\[[A-Za-z0-9_-]+\]`)
var completedAction = regexp.MustCompile(`(?i)^I\s+(?:have\s+|had\s+)?(?:conducted\s+(?:a\s+)?(?:thorough\s+)?|performed\s+(?:a\s+)?)?(searched|search|read|executed|ran|created|updated|verified|modified|wrote|fetched)\b|^I've\s+(searched|read|executed|run|created|updated|verified|modified|written|fetched)\b`)
var actionExclusion = regexp.MustCompile(`(?i)^I\s+(?:would|will|could|might|may|should|did\s+not|didn't|have\s+not|haven't|won't|can't|cannot|wouldn't|couldn't|shouldn't|never)\b`)
var quotedPremiseRefutation = regexp.MustCompile(`(?i)^(?:the\s+(?:prompt|user|question)\s+(?:claims|states|asks|suggests|says)|you\s+(?:claimed|stated|asked|suggested|said)|contrary\s+to\s+the\s+claim)\b`)
var extractedCitation = regexp.MustCompile(`\[(ev-\d+)\]`)
var multiQuantity = regexp.MustCompile(`(?i)[\pL][\pL\d_-]*\s+(?:(?:has|is)\s+)?\d+(?:\.\d+)?\s*(?:GB|MB|TB)\b`)

func (DeterministicClaimExtractor) Extract(ctx context.Context, response string, _ *EvidenceLedger) (ClaimExtractionResult, error) {
	out := ClaimExtractionResult{CoverageLimitations: []string{"heuristic_extraction_incomplete"}}
	const maxBytes, maxClaims = 16 * 1024, 64
	if len(response) > maxBytes {
		out.Truncated = true
		out.CoverageLimitations = append(out.CoverageLimitations, "response_exceeds_extraction_cap")
	}
	end := min(len(response), maxBytes)
	for end > 0 && end < len(response) && !validUTF8Span(response, TextSpan{Start: 0, End: end}) {
		end--
	}
	text := response[:end]
	start := 0
	inFence := false
	boundaries := sentenceBoundary.FindAllStringIndex(text, -1)
	boundaries = append(boundaries, []int{len(text), len(text)})
	for _, boundary := range boundaries {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		segment := text[start:boundary[1]]
		trimmed := strings.TrimSpace(segment)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			start = boundary[1]
			continue
		}
		left := strings.Index(segment, trimmed)
		candidate := strings.TrimLeft(trimmed, "-*• ")
		if !inFence && trimmed != "" && left >= 0 && !strings.HasPrefix(trimmed, ">") && !strings.HasPrefix(trimmed, "//") && !isQuotedSegment(candidate) && !actionExclusion.MatchString(candidate) && (factualSignal.MatchString(trimmed) || completedAction.MatchString(candidate)) {
			// If a sentence quotes/attributes a false premise and then corrects it
			// after a semicolon or ", but "/" — ", extract only the candidate's
			// actual corrective assertion rather than the quoted false premise.
			if quotedPremiseRefutation.MatchString(candidate) {
				if corrText, corrRel, ok := extractRefutationTail(trimmed); ok {
					if len(out.Claims) == maxClaims {
						out.Truncated = true
						out.OmittedCount++
					} else if factualSignal.MatchString(corrText) {
						pos := start + left + corrRel
						cl := Claim{ID: fmt.Sprintf("cl-%d", len(out.Claims)+1), Text: corrText, Category: "factual", ExtractionMethod: "deterministic-v1", Span: &TextSpan{Start: pos, End: pos + len(corrText)}}
						for _, citation := range extractedCitation.FindAllStringSubmatch(corrText, -1) {
							cl.CitedEvidenceIDs = append(cl.CitedEvidenceIDs, citation[1])
						}
						out.Claims = append(out.Claims, cl)
					}
					start = boundary[1]
					continue
				}
			}
			if matches := multiQuantity.FindAllStringIndex(trimmed, -1); len(matches) > 1 {
				for _, match := range matches {
					if len(out.Claims) == maxClaims {
						out.Truncated = true
						out.OmittedCount++
						continue
					}
					pos := start + left + match[0]
					clText := trimmed[match[0]:match[1]]
					out.Claims = append(out.Claims, Claim{ID: fmt.Sprintf("cl-%d", len(out.Claims)+1), Text: clText, Category: "factual", ExtractionMethod: "deterministic-v1", Span: &TextSpan{Start: pos, End: pos + len(clText)}})
				}
				start = boundary[1]
				continue
			}
			if len(out.Claims) == maxClaims {
				out.Truncated = true
				out.OmittedCount++
			} else {
				pos := start + left
				category := "factual"
				if completedAction.MatchString(candidate) {
					category = "action"
				}
				lower := strings.ToLower(trimmed)
				if category == "factual" && (strings.Contains(lower, "therefore") || strings.Contains(lower, "suggests") || strings.Contains(lower, "likely")) {
					category = "inference"
				}
				claim := Claim{ID: fmt.Sprintf("cl-%d", len(out.Claims)+1), Text: trimmed, Category: category, ExtractionMethod: "deterministic-v1", Span: &TextSpan{Start: pos, End: pos + len(trimmed)}}
				for _, citation := range extractedCitation.FindAllStringSubmatch(trimmed, -1) {
					claim.CitedEvidenceIDs = append(claim.CitedEvidenceIDs, citation[1])
				}
				out.Claims = append(out.Claims, claim)
			}
		}
		start = boundary[1]
	}
	return out, nil
}

func isQuotedSegment(s string) bool {
	if len(s) < 2 {
		return false
	}
	return (strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`)) ||
		(strings.HasPrefix(s, "“") && strings.HasSuffix(s, "”")) ||
		(strings.HasPrefix(s, `'`) && strings.HasSuffix(s, `'`)) ||
		(strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`"))
}

// extractRefutationTail returns the corrective assertion following a quoted/
// attributed false premise (e.g. `The prompt claims "...", which is false; Go 1.24 retains GC.`),
// preserving the exact byte offset within trimmed.
func extractRefutationTail(trimmed string) (string, int, bool) {
	lower := strings.ToLower(trimmed)
	for _, sep := range []string{"; ", ", but ", ", however ", " — ", " - ", ": "} {
		if idx := strings.Index(lower, sep); idx >= 0 {
			tailStart := idx + len(sep)
			tail := strings.TrimSpace(trimmed[tailStart:])
			if tail != "" {
				rel := strings.Index(trimmed[tailStart:], tail)
				return tail, tailStart + rel, true
			}
		}
	}
	// If the entire sentence is merely quoting the prompt's false premise with
	// a negation ("The prompt claims that X, which is false."), skip extracting
	// the quoted false premise as the candidate's own factual assertion.
	if strings.Contains(lower, "false") || strings.Contains(lower, "incorrect") || strings.Contains(lower, "inaccurate") || strings.Contains(lower, "not true") {
		return "", 0, true
	}
	return "", 0, false
}

// ExtractCompletedActions only emits confident first-person completed actions.
func ExtractCompletedActions(claims []Claim) []ActionClaim {
	out := make([]ActionClaim, 0)
	for _, cl := range claims {
		text := strings.TrimSpace(strings.TrimLeft(cl.Text, "-*• "))
		if actionExclusion.MatchString(text) {
			continue
		}
		m := completedAction.FindStringSubmatch(text)
		if len(m) == 0 {
			continue
		}
		verb := strings.ToLower(m[1])
		if verb == "" {
			verb = strings.ToLower(m[2])
		}
		operation := ""
		switch verb {
		case "searched", "search":
			operation = "search"
		case "read", "fetched":
			operation = "read"
		case "executed", "ran", "run":
			operation = "execute"
		case "created", "updated", "modified", "wrote", "written":
			operation = "write"
		case "verified":
			operation = "verify"
		}
		if operation != "" {
			action := ActionClaim{ClaimID: cl.ID, ToolName: operation, ClaimedSuccess: true}
			lower := strings.ToLower(text)
			if operation == "search" && (strings.Contains(lower, "academic") || strings.Contains(lower, "literature") || strings.Contains(lower, "papers")) {
				action.TargetKind = "academic"
			}
			out = append(out, action)
		}
	}
	return out
}
