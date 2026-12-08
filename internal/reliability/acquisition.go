package reliability

import (
	"context"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// RetrievalAction restricts verifier-driven acquisition to safe read-only operations.
type RetrievalAction string

const (
	RetrievalActionSearch RetrievalAction = "search"
	RetrievalActionFetch  RetrievalAction = "fetch"
)

// RetrievalQuery is a single bounded, sanitized read-only retrieval request.
type RetrievalQuery struct {
	Action   RetrievalAction `json:"action"`
	Query    string          `json:"query,omitempty"`
	URL      string          `json:"url,omitempty"`
	ClaimIDs []string        `json:"claim_ids,omitempty"`
	Priority int             `json:"priority,omitempty"`
}

// RetrievalRequest passes bounded retrieval queries and remaining budgets to an
// injected authorized EvidenceRetriever.
type RetrievalRequest struct {
	TurnID       string           `json:"turn_id,omitempty"`
	Scope        string           `json:"scope,omitempty"`
	Policy       RetrievalPolicy  `json:"policy"`
	Queries      []RetrievalQuery `json:"queries"`
	MaxToolCalls int              `json:"max_tool_calls"`
	MaxBytes     int              `json:"max_bytes"`
	ClosedSource bool             `json:"closed_source,omitempty"`
	AlreadySeen  map[string]bool  `json:"-"`
}

// RetrievalObservation is one successful read-only observation returned by an
// authorized retriever. It is added to the turn ledger with OriginVerifierRetrieval
// and GeneratorVisible=false.
type RetrievalObservation struct {
	Kind        EvidenceKind `json:"kind"`
	Title       string       `json:"title,omitempty"`
	SourceURI   string       `json:"source_uri,omitempty"`
	SourcePath  string       `json:"source_path,omitempty"`
	ConnectorID string       `json:"connector_id,omitempty"`
	ServerID    string       `json:"server_id,omitempty"`
	ToolName    string       `json:"tool_name,omitempty"`
	ToolCallID  string       `json:"tool_call_id,omitempty"`
	Content     string       `json:"content"`
}

// RetrievalFailure records an unsuccessful or denied retrieval attempt
// separately from evidence.
type RetrievalFailure struct {
	CallID       string `json:"call_id,omitempty"`
	ServerID     string `json:"server_id,omitempty"`
	ToolName     string `json:"tool_name,omitempty"`
	ConnectorID  string `json:"connector_id,omitempty"`
	AttemptedURI string `json:"attempted_uri,omitempty"`
	ReasonCode   string `json:"reason_code,omitempty"`
	Error        string `json:"error"`
}

// RetrievalResult is the bounded outcome of one retrieval round.
type RetrievalResult struct {
	Observations  []RetrievalObservation `json:"observations,omitempty"`
	Failures      []RetrievalFailure     `json:"failures,omitempty"`
	ToolCallsUsed int                    `json:"tool_calls_used"`
	DeniedReason  string                 `json:"denied_reason,omitempty"`
}

// EvidenceRetriever is the dependency-light port injected by managed chat or
// workflow orchestration to execute authorized read-only retrieval.
type EvidenceRetriever interface {
	Retrieve(ctx context.Context, auth AuthContext, req RetrievalRequest) (RetrievalResult, error)
}

var (
	reClosedSourcePrompt = regexp.MustCompile(`(?i)\b(?:use\s+only\s+(?:the\s+)?(?:supplied|provided|given|above|attached)\b|only\s+use\s+(?:the\s+)?(?:supplied|provided|given|attached)\b|based\s+only\s+on\s+(?:the\s+)?(?:supplied|provided|given|above|attached)\b|do\s+not\s+(?:browse|search|use\s+the\s+web|use\s+external|access\s+external)|don'?t\s+(?:browse|search|use\s+the\s+web|use\s+external)|no\s+web\b|without\s+(?:browsing|searching\s+the\s+web|external\s+sources)|offline\s+only\b)`)
	rePublicURL          = regexp.MustCompile(`https?://[^\s<>"'\)\]]+`)
	reVersionOrAPI       = regexp.MustCompile(`(?i)\b(?:v?\d+\.\d+(?:\.\d+)?|go\s+\d+\.\d+|rfc\s*\d+|cve-\d{4}-\d+|\w+\.\w+\(\)|[a-z]+\.[A-Z][A-Za-z0-9_]+)\b`)
	reDateOrNumber       = regexp.MustCompile(`\b(?:19|20)\d{2}\b|\b\d+(?:\.\d+)?\s*(?:%|ms|s|kb|mb|gb|tb|bytes|connections|req/s)\b`)
	reSecretPattern      = regexp.MustCompile(`(?i)(?:bearer\s+[a-z0-9._~+/=-]{8,}|(?:api[_-]?key|token|secret|password|passwd|auth)\s*[:=]\s*\S+|sk-[a-z0-9]{12,}|gh[pousr]_[a-z0-9]{12,}|AKIA[0-9A-Z]{16}|[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}|\b(?:10\.\d+\.\d+\.\d+|127\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+)\b)`)
)

// IsClosedSourcePrompt reports whether the user explicitly constrained the turn
// to supplied references or forbade external browsing/retrieval.
func IsClosedSourcePrompt(prompt string) bool {
	return reClosedSourcePrompt.MatchString(prompt)
}

// AssessEvidenceGaps returns material factual claims that are not topically
// covered by existing ledger evidence. Conservative overlap is used ONLY to
// decide whether retrieval is still needed — never to declare a claim supported.
func AssessEvidenceGaps(claims []Claim, evidence []EvidenceItem, profile Profile) []Claim {
	if profile == ProfileCreative {
		return nil
	}
	evTokenSets := make([]map[string]struct{}, 0, len(evidence))
	for _, ev := range evidence {
		text := ev.ModelVisibleContent
		if text == "" {
			text = ev.Content
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		evTokenSets = append(evTokenSets, significantTokens(text+" "+ev.Title+" "+ev.SourceURI))
	}

	var gaps []Claim
	for _, cl := range claims {
		if cl.Category == "action" || cl.Category == "opinion" || cl.Category == "hypothetical" {
			continue
		}
		clTokens := significantTokens(cl.Text)
		if len(clTokens) == 0 {
			continue
		}
		if len(evTokenSets) == 0 {
			gaps = append(gaps, cl)
			continue
		}
		// Gating must not mistake a different release or API for evidence of
		// the claim. This remains a retrieval heuristic, never a support verdict.
		covered := false
		for _, evSet := range evTokenSets {
			shared := 0
			for tok := range clTokens {
				if _, ok := evSet[tok]; ok {
					shared++
				}
			}
			needed := max(2, (len(clTokens)*3+4)/5) // at least 60% of significant terms
			if len(clTokens) < 2 {
				needed = len(clTokens)
			}
			identifiersMatch := true
			for tok := range clTokens {
				if strings.IndexFunc(tok, func(r rune) bool { return r >= '0' && r <= '9' }) >= 0 {
					if _, ok := evSet[tok]; !ok {
						identifiersMatch = false
						break
					}
				}
			}
			if shared >= needed && identifiersMatch {
				covered = true
				break
			}
		}
		if !covered {
			gaps = append(gaps, cl)
		}
	}
	return gaps
}

// PlanRetrievalQueries builds bounded, sanitized read-only retrieval queries
// from uncovered material claims and any explicit public URLs in the prompt.
func PlanRetrievalQueries(prompt string, gaps []Claim, maxQueries int) []RetrievalQuery {
	if maxQueries <= 0 || len(gaps) == 0 {
		return nil
	}
	var planned []RetrievalQuery
	seenKey := make(map[string]bool)

	// 1. Direct fetch for explicit public http(s) URLs in prompt or gap claims.
	urlSources := make([]string, 0, 1+len(gaps))
	urlSources = append(urlSources, prompt)
	for _, cl := range gaps {
		urlSources = append(urlSources, cl.Text)
	}
	for _, src := range urlSources {
		for _, raw := range rePublicURL.FindAllString(src, 4) {
			cleaned := strings.TrimRight(raw, ".,;:!?)")
			safeURL, ok := SanitizeSourceURL(cleaned)
			if !ok {
				continue
			}
			u, err := url.Parse(safeURL)
			if err != nil || u.Hostname() == "" {
				continue
			}
			key := "fetch:" + safeURL
			if seenKey[key] {
				continue
			}
			seenKey[key] = true
			ids := make([]string, 0, len(gaps))
			for _, g := range gaps {
				ids = append(ids, g.ID)
			}
			planned = append(planned, RetrievalQuery{
				Action:   RetrievalActionFetch,
				URL:      safeURL,
				ClaimIDs: ids,
				Priority: 100,
			})
			if len(planned) >= maxQueries {
				return planned
			}
		}
	}

	// 2. Score and group uncovered claims into concise sanitized search queries,
	// prioritizing version/API/date/numeric assertions.
	type scoredGap struct {
		claim    Claim
		priority int
		query    string
	}
	scored := make([]scoredGap, 0, len(gaps))
	for _, cl := range gaps {
		q := SanitizeSearchQuery(cl.Text)
		if q == "" {
			continue
		}
		prio := 10
		if reVersionOrAPI.MatchString(cl.Text) {
			prio += 30
		}
		if reDateOrNumber.MatchString(cl.Text) {
			prio += 15
		}
		scored = append(scored, scoredGap{claim: cl, priority: prio, query: q})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].priority != scored[j].priority {
			return scored[i].priority > scored[j].priority
		}
		return scored[i].claim.ID < scored[j].claim.ID
	})

	for _, sg := range scored {
		if len(planned) >= maxQueries {
			break
		}
		key := "search:" + strings.ToLower(sg.query)
		if seenKey[key] {
			continue
		}
		seenKey[key] = true
		planned = append(planned, RetrievalQuery{
			Action:   RetrievalActionSearch,
			Query:    sg.query,
			ClaimIDs: []string{sg.claim.ID},
			Priority: sg.priority,
		})
	}
	return planned
}

// SanitizeSearchQuery strips secrets, credentials, emails, private IPs, and
// excessive text so external search queries remain concise and privacy-safe.
func SanitizeSearchQuery(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reSecretPattern.ReplaceAllString(s, " ")
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", `"`, " ", "`", " ").Replace(s)
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	// Keep at most 18 words and 160 bytes for concise, privacy-bounded search.
	if len(fields) > 18 {
		fields = fields[:18]
	}
	q := strings.Join(fields, " ")
	if len(q) > 160 {
		q, _ = TruncateUTF8(q, 160)
		q = strings.TrimSpace(q)
	}
	if len(significantTokens(q)) == 0 {
		return ""
	}
	return q
}

var tokenStopWords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "that": {}, "this": {}, "from": {},
	"have": {}, "has": {}, "had": {}, "are": {}, "was": {}, "were": {}, "been": {},
	"being": {}, "will": {}, "would": {}, "could": {}, "should": {}, "about": {},
	"into": {}, "than": {}, "then": {}, "them": {}, "they": {}, "their": {}, "there": {},
	"these": {}, "those": {}, "what": {}, "when": {}, "where": {}, "which": {}, "while": {},
	"does": {}, "did": {}, "not": {}, "but": {}, "also": {}, "only": {}, "just": {},
	"more": {}, "most": {}, "some": {}, "such": {}, "very": {}, "can": {}, "may": {},
}

func significantTokens(text string) map[string]struct{} {
	raw := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-')
	})
	out := make(map[string]struct{}, len(raw))
	for _, tok := range raw {
		tok = strings.Trim(tok, "._-")
		if strings.HasPrefix(tok, "ev-") || strings.HasPrefix(tok, "cl-") {
			continue // citation/claim IDs are bookkeeping, not factual terms
		}
		if len(tok) < 3 {
			// Keep short version/language tokens like "go" if paired with digits or "1.24"
			if tok != "go" {
				continue
			}
		}
		if _, stop := tokenStopWords[tok]; stop {
			continue
		}
		out[tok] = struct{}{}
	}
	return out
}
