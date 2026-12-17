package chat

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/google/uuid"
)

// ParseVerifierMCPReadTools parses a comma-separated server-owned allowlist of
// MCP read-only retrieval tools (e.g. "docs__search=search,docs__fetch=fetch").
// Only "search" and "fetch" actions are accepted; unknown entries are ignored.
func ParseVerifierMCPReadTools(raw string) map[string]reliability.RetrievalAction {
	out := make(map[string]reliability.RetrievalAction)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) != 2 {
			continue
		}
		alias := strings.TrimSpace(parts[0])
		action := reliability.RetrievalAction(strings.ToLower(strings.TrimSpace(parts[1])))
		if alias == "" || !strings.Contains(alias, "__") {
			continue
		}
		if action != reliability.RetrievalActionSearch && action != reliability.RetrievalActionFetch {
			continue
		}
		out[alias] = action
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// TrustedReadOnlyMCPCapability represents a server-verified, explicitly
// authorized read-only MCP retrieval tool. Tool names or untrusted MCP hints
// alone are never sufficient for authorization.
type TrustedReadOnlyMCPCapability struct {
	ServerID    string
	ToolName    string
	ConnectorID string
	Action      reliability.RetrievalAction // RetrievalActionSearch or RetrievalActionFetch
	Invoke      func(ctx context.Context, args map[string]any) (string, error)
}

// chatEvidenceRetriever adapts LMA's existing authorized built-in web tools
// and explicitly trusted read-only MCP capabilities to reliability.EvidenceRetriever.
// Enabled built-in web tools may be used by the verifier with "allow" or "ask"
// policy. MCP retrieval still requires explicit "allow" and server trust.
type chatEvidenceRetriever struct {
	svc                   *Service
	tools                 map[string]allowedToolSpec
	defs                  []map[string]any
	deniedTools           map[string]bool
	projectAllowedServers []string
	activeConnectorID     string
	trustedMCP            []TrustedReadOnlyMCPCapability
	offline               bool
}

func (r chatEvidenceRetriever) Retrieve(ctx context.Context, auth reliability.AuthContext, req reliability.RetrievalRequest) (reliability.RetrievalResult, error) {
	adapter := &ChatEvidenceRetriever{
		Service:         r.svc,
		AllowedSpecs:    r.tools,
		ToolDefinitions: r.defs,
		DeniedTools:     r.deniedTools,
		TrustedMCP:      r.trustedMCP,
		Offline:         r.offline,
		AllowRetrieval:  true,
		RequireAllow:    true,
		AllowAskWeb:     true,
	}
	return adapter.Retrieve(ctx, auth, req)
}

// ChatEvidenceRetriever implements reliability.EvidenceRetriever using LMA's
// existing authorized built-in web_search/web_fetch handlers and explicitly
// trusted read-only MCP capabilities. It operates independently of generator
// native tool-calling support.
type ChatEvidenceRetriever struct {
	Service         *Service
	AllowedSpecs    map[string]allowedToolSpec
	ToolDefinitions []map[string]any
	DeniedTools     map[string]bool
	TrustedMCP      []TrustedReadOnlyMCPCapability
	Offline         bool
	AllowRetrieval  bool
	RequireAllow    bool // When true, only policy=="allow" grants unattended retrieval ("ask" does not).
	AllowAskWeb     bool // Permits enabled built-in web search/fetch with "ask" during verification only.

	inProgress atomic.Bool
}

// Retrieve executes bounded, authorized read-only retrieval queries.
func (r *ChatEvidenceRetriever) Retrieve(ctx context.Context, auth reliability.AuthContext, req reliability.RetrievalRequest) (reliability.RetrievalResult, error) {
	var out reliability.RetrievalResult
	if r == nil {
		out.DeniedReason = "no_eligible_tool"
		return out, nil
	}
	if err := ctx.Err(); err != nil {
		return out, reliability.WrapError(reliability.ErrCodeCanceled, "retrieval canceled", err)
	}
	// Prevent recursive verification/retrieval loops.
	if !r.inProgress.CompareAndSwap(false, true) {
		out.DeniedReason = "retrieval_denied"
		return out, nil
	}
	defer r.inProgress.Store(false)

	if req.ClosedSource {
		out.DeniedReason = "closed_source"
		return out, nil
	}
	// Enforce project/turn scope boundary: missing or cross-project grants fail closed.
	if auth == nil || strings.TrimSpace(auth.ScopeID()) == "" || strings.TrimSpace(req.Scope) == "" || strings.TrimSpace(auth.ScopeID()) != strings.TrimSpace(req.Scope) {
		out.DeniedReason = "unauthorized"
		return out, nil
	}
	if r.Offline {
		out.DeniedReason = "unavailable_offline"
		return out, nil
	}
	if !r.AllowRetrieval {
		out.DeniedReason = "retrieval_denied"
		return out, nil
	}

	canWebSearch := r.isBuiltinAuthorized(BuiltinToolWebSearch)
	canWebFetch := r.isBuiltinAuthorized(BuiltinToolWebFetch)
	mcpSearch := r.findAuthorizedMCP(reliability.RetrievalActionSearch)
	mcpFetch := r.findAuthorizedMCP(reliability.RetrievalActionFetch)

	if !canWebSearch && !canWebFetch && mcpSearch == nil && mcpFetch == nil {
		if r.anyRetrievalDenied() {
			out.DeniedReason = "retrieval_denied"
		} else {
			out.DeniedReason = "no_eligible_tool"
		}
		return out, nil
	}

	maxCalls := req.MaxToolCalls
	if maxCalls <= 0 {
		out.DeniedReason = "budget_exhausted"
		return out, nil
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 16 * 1024
	}
	usedBytes := 0
	noEligibleAny := false

	for _, q := range req.Queries {
		if out.ToolCallsUsed >= maxCalls || usedBytes >= maxBytes {
			break
		}
		if err := ctx.Err(); err != nil {
			return out, reliability.WrapError(reliability.ErrCodeCanceled, "retrieval canceled", err)
		}

		switch q.Action {
		case reliability.RetrievalActionFetch:
			targetURL := strings.TrimSpace(q.URL)
			if targetURL == "" {
				continue
			}
			mcpFetch = r.selectMCP(reliability.RetrievalActionFetch, targetURL, canWebFetch && r.Service != nil)
			callID := "ret-" + uuid.NewString()
			if canWebFetch && mcpFetch == nil && r.Service != nil {
				out.ToolCallsUsed++
				raw, err := r.Service.runBuiltinWebFetch(ctx, map[string]any{
					"url":       targetURL,
					"max_chars": min(maxBytes-usedBytes, 8000),
				})
				if err != nil {
					out.Failures = append(out.Failures, reliability.RetrievalFailure{
						CallID:       callID,
						ServerID:     BuiltinServerID,
						ToolName:     BuiltinToolWebFetch,
						AttemptedURI: targetURL,
						ReasonCode:   "fetch_failed",
						Error:        err.Error(),
					})
					continue
				}
				bounded, _ := reliability.TruncateUTF8(raw, maxBytes-usedBytes)
				if strings.TrimSpace(bounded) != "" {
					usedBytes += len(bounded)
					out.Observations = append(out.Observations, reliability.RetrievalObservation{
						Kind:       reliability.EvidenceKindFetchedDocument,
						Title:      extractTitleLine(bounded),
						SourceURI:  targetURL,
						ServerID:   BuiltinServerID,
						ToolName:   BuiltinToolWebFetch,
						ToolCallID: callID,
						Content:    bounded,
					})
				}
			} else if mcpFetch != nil {
				if r.Service != nil {
					if _, verr := r.Service.validatePublicWebURL(targetURL); verr != nil {
						out.Failures = append(out.Failures, reliability.RetrievalFailure{
							CallID:       callID,
							ServerID:     mcpFetch.ServerID,
							ToolName:     mcpFetch.ToolName,
							ConnectorID:  mcpFetch.ConnectorID,
							AttemptedURI: targetURL,
							ReasonCode:   "ssrf_blocked",
							Error:        verr.Error(),
						})
						continue
					}
				}
				out.ToolCallsUsed++
				raw, err := mcpFetch.Invoke(ctx, map[string]any{"url": targetURL})
				if err != nil {
					out.Failures = append(out.Failures, reliability.RetrievalFailure{
						CallID:       callID,
						ServerID:     mcpFetch.ServerID,
						ToolName:     mcpFetch.ToolName,
						ConnectorID:  mcpFetch.ConnectorID,
						AttemptedURI: targetURL,
						ReasonCode:   "mcp_fetch_failed",
						Error:        err.Error(),
					})
					continue
				}
				bounded, _ := reliability.TruncateUTF8(raw, maxBytes-usedBytes)
				if strings.TrimSpace(bounded) != "" {
					usedBytes += len(bounded)
					out.Observations = append(out.Observations, reliability.RetrievalObservation{
						Kind:        reliability.EvidenceKindFetchedDocument,
						Title:       extractTitleLine(bounded),
						SourceURI:   targetURL,
						ConnectorID: mcpFetch.ConnectorID,
						ServerID:    mcpFetch.ServerID,
						ToolName:    mcpFetch.ToolName,
						ToolCallID:  callID,
						Content:     bounded,
					})
				}
			} else {
				noEligibleAny = true
			}

		case reliability.RetrievalActionSearch:
			queryStr := reliability.SanitizeSearchQuery(q.Query)
			if queryStr == "" {
				continue
			}
			mcpSearch = r.selectMCP(reliability.RetrievalActionSearch, queryStr, canWebSearch && r.Service != nil)
			callID := "ret-" + uuid.NewString()
			if canWebSearch && mcpSearch == nil && r.Service != nil {
				out.ToolCallsUsed++
				raw, err := r.Service.runBuiltinWebSearch(ctx, map[string]any{
					"query":       queryStr,
					"max_results": 3,
				})
				if err != nil {
					out.Failures = append(out.Failures, reliability.RetrievalFailure{
						CallID:     callID,
						ServerID:   BuiltinServerID,
						ToolName:   BuiltinToolWebSearch,
						ReasonCode: "search_failed",
						Error:      err.Error(),
					})
					continue
				}
				obs := parseSearchObservations(raw, callID, BuiltinServerID, BuiltinToolWebSearch, "", maxBytes-usedBytes)
				for _, o := range obs {
					usedBytes += len(o.Content)
					out.Observations = append(out.Observations, o)
				}
			} else if mcpSearch != nil {
				out.ToolCallsUsed++
				raw, err := mcpSearch.Invoke(ctx, map[string]any{"query": queryStr, "max_results": 3})
				if err != nil {
					out.Failures = append(out.Failures, reliability.RetrievalFailure{
						CallID:      callID,
						ServerID:    mcpSearch.ServerID,
						ToolName:    mcpSearch.ToolName,
						ConnectorID: mcpSearch.ConnectorID,
						ReasonCode:  "mcp_search_failed",
						Error:       err.Error(),
					})
					continue
				}
				obs := parseSearchObservations(raw, callID, mcpSearch.ServerID, mcpSearch.ToolName, mcpSearch.ConnectorID, maxBytes-usedBytes)
				for _, o := range obs {
					usedBytes += len(o.Content)
					out.Observations = append(out.Observations, o)
				}
			} else {
				noEligibleAny = true
			}

		default:
			// Reject any unknown/non-read-only action (fail closed).
			out.Failures = append(out.Failures, reliability.RetrievalFailure{
				ReasonCode: "disallowed_action",
				Error:      fmt.Sprintf("disallowed retrieval action %q", q.Action),
			})
		}
	}

	if out.ToolCallsUsed == 0 && noEligibleAny && out.DeniedReason == "" {
		out.DeniedReason = "no_eligible_tool"
	}
	return out, nil
}

func (r *ChatEvidenceRetriever) isBuiltinAuthorized(toolName string) bool {
	alias := BuiltinServerID + "__" + toolName
	if r.DeniedTools[alias] {
		return false
	}
	spec, ok := r.AllowedSpecs[alias]
	if !ok {
		return false
	}
	pol := strings.ToLower(strings.TrimSpace(spec.Policy))
	if r.AllowAskWeb && pol == "ask" && (toolName == BuiltinToolWebSearch || toolName == BuiltinToolWebFetch) {
		return true
	}
	if r.RequireAllow {
		return pol == "allow"
	}
	return pol == "allow" || pol == "ask"
}

func (r *ChatEvidenceRetriever) anyRetrievalDenied() bool {
	if r.DeniedTools[BuiltinServerID+"__"+BuiltinToolWebSearch] || r.DeniedTools[BuiltinServerID+"__"+BuiltinToolWebFetch] {
		return true
	}
	return false
}

func (r *ChatEvidenceRetriever) findAuthorizedMCP(action reliability.RetrievalAction) *TrustedReadOnlyMCPCapability {
	caps := r.authorizedMCPs(action)
	if len(caps) == 0 {
		return nil
	}
	return caps[0]
}

func (r *ChatEvidenceRetriever) authorizedMCPs(action reliability.RetrievalAction) []*TrustedReadOnlyMCPCapability {
	var caps []*TrustedReadOnlyMCPCapability
	for i := range r.TrustedMCP {
		cap := &r.TrustedMCP[i]
		if cap.Action != action || cap.Invoke == nil {
			continue
		}
		alias := cap.ServerID + "__" + cap.ToolName
		if r.DeniedTools[alias] {
			continue
		}
		spec, ok := r.AllowedSpecs[alias]
		if !ok {
			continue
		}
		pol := strings.ToLower(strings.TrimSpace(spec.Policy))
		if r.RequireAllow {
			if pol != "allow" {
				continue
			}
		} else if pol != "allow" && pol != "ask" {
			continue
		}
		caps = append(caps, cap)
	}
	sort.Slice(caps, func(i, j int) bool {
		return caps[i].ServerID+"__"+caps[i].ToolName < caps[j].ServerID+"__"+caps[j].ToolName
	})
	return caps
}

// selectMCP applies the chat tool index to the verifier's trusted read-only
// subset. A generic built-in web tool remains the fallback when no metadata
// matches; the semantic critic never receives callable tool definitions.
func (r *ChatEvidenceRetriever) selectMCP(action reliability.RetrievalAction, query string, builtinAllowed bool) *TrustedReadOnlyMCPCapability {
	caps := r.authorizedMCPs(action)
	if len(caps) == 0 {
		return nil
	}
	definitions := make(map[string]map[string]any, len(r.ToolDefinitions))
	for _, def := range r.ToolDefinitions {
		fn, _ := def["function"].(map[string]any)
		if alias, _ := fn["name"].(string); alias != "" {
			definitions[alias] = def
		}
	}
	entries := make([]LazyToolEntry, 0, len(caps)+1)
	byAlias := make(map[string]*TrustedReadOnlyMCPCapability, len(caps))
	for _, cap := range caps {
		alias := cap.ServerID + "__" + cap.ToolName
		desc := cap.ToolName
		if fn, ok := definitions[alias]["function"].(map[string]any); ok {
			if value, ok := fn["description"].(string); ok {
				desc = value
			}
		}
		entries = append(entries, LazyToolEntry{Alias: alias, ServerID: cap.ServerID, ToolName: cap.ToolName, Description: desc, Definition: definitions[alias]})
		byAlias[alias] = cap
	}
	if builtinAllowed {
		name := BuiltinToolWebSearch
		desc := "Search the public web"
		if action == reliability.RetrievalActionFetch {
			name = BuiltinToolWebFetch
			desc = "Fetch a public web URL"
		}
		alias := BuiltinServerID + "__" + name
		if fn, ok := definitions[alias]["function"].(map[string]any); ok {
			if value, ok := fn["description"].(string); ok {
				desc = value
			}
		}
		entries = append(entries, LazyToolEntry{Alias: alias, ServerID: BuiltinServerID, ToolName: name, Description: desc, Definition: definitions[alias]})
	}
	hits := newToolSearchIndex(entries).search(query, nil)
	if len(hits) == 0 {
		if builtinAllowed {
			return nil
		}
		return caps[0]
	}
	return byAlias[hits[0].alias]
}

func parseSearchObservations(raw, callID, serverID, toolName, connectorID string, maxBytes int) []reliability.RetrievalObservation {
	if maxBytes <= 0 || strings.TrimSpace(raw) == "" {
		return nil
	}
	// Preserve search results as EvidenceKindSearchSnippet (never promoted to full documents).
	matches := searchResultRef.FindAllStringSubmatchIndex(raw, 5)
	if len(matches) == 0 {
		if strings.HasPrefix(strings.TrimSpace(raw), "No web search results found") {
			return nil
		}
		bounded, _ := reliability.TruncateUTF8(strings.TrimSpace(raw), maxBytes)
		if bounded == "" {
			return nil
		}
		return []reliability.RetrievalObservation{{
			Kind:        reliability.EvidenceKindSearchSnippet,
			Title:       "Web search snippet",
			ConnectorID: connectorID,
			ServerID:    serverID,
			ToolName:    toolName,
			ToolCallID:  callID,
			Content:     bounded,
		}}
	}

	var out []reliability.RetrievalObservation
	used := 0
	for i, idx := range matches {
		if used >= maxBytes {
			break
		}
		start := idx[0]
		end := len(raw)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		block := strings.TrimSpace(raw[start:end])
		title := strings.TrimSpace(raw[idx[2]:idx[3]])
		uri := strings.TrimSpace(raw[idx[4]:idx[5]])
		bounded, _ := reliability.TruncateUTF8(block, maxBytes-used)
		if strings.TrimSpace(bounded) == "" {
			continue
		}
		used += len(bounded)
		out = append(out, reliability.RetrievalObservation{
			Kind:        reliability.EvidenceKindSearchSnippet,
			Title:       title,
			SourceURI:   uri,
			ConnectorID: connectorID,
			ServerID:    serverID,
			ToolName:    toolName,
			ToolCallID:  callID,
			Content:     bounded,
		})
	}
	return out
}
