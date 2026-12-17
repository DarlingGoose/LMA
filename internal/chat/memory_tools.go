package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/models"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
)

const (
	MemoryExtractorModeLoaded   = "loaded"
	MemoryExtractorLoadedPrefix = "loaded:"
)

// parseMemoryExtractorSetting parses memory_extractor_model values:
//   - ""               -> heuristic only
//   - "loaded"         -> loaded tool-capable model, fallback to heuristic
//   - "loaded:<model>" -> loaded tool-capable model, fallback to <model>
//   - "<model>"        -> always use <model>
func parseMemoryExtractorSetting(raw string) (preferLoaded bool, fallbackModel string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false, ""
	}
	lower := strings.ToLower(s)
	if lower == MemoryExtractorModeLoaded {
		return true, ""
	}
	if strings.HasPrefix(lower, MemoryExtractorLoadedPrefix) {
		return true, strings.TrimSpace(s[len(MemoryExtractorLoadedPrefix):])
	}
	return false, s
}

const (
	ToolSearchHistory    = "lma_chat__search_history"
	ToolReadConversation = "lma_chat__read_conversation"
	ToolReadToolResult   = "lma_chat__read_tool_result"
	ToolMemorySearch     = "lma_memory__search"
	ToolMemorySave       = "lma_memory__remember"
	ToolMemoryForget     = "lma_memory__forget"
)

func boundedUTF8Prefix(content string, limit int) (string, bool) {
	if len(content) <= limit {
		return content, false
	}
	end := limit
	for end > 0 && !utf8.RuneStart(content[end]) {
		end--
	}
	return content[:end], true
}

const (
	defaultHistoryReadContextTokens = 8192
	minHistoryPreviewBytes          = 256
	maxHistoryPreviewBytes          = 8192
	minHistoryPreviewPageBytes      = 512
	maxHistoryPreviewPageBytes      = 16384
	minHistoryPageBytes             = 512
	minHistoryPageMaxBytes          = 1024
)

func historyReadLimits(contextTokens int) (previewDefault, previewMax, pageDefault, pageMax int) {
	if contextTokens <= 0 {
		contextTokens = defaultHistoryReadContextTokens
	}
	return max(minHistoryPreviewBytes, min(maxHistoryPreviewBytes, contextTokens/8)), max(minHistoryPreviewPageBytes, min(maxHistoryPreviewPageBytes, contextTokens/4)),
		max(minHistoryPageBytes, min(maxToolResultPageBytes, contextTokens/4)), max(minHistoryPageMaxBytes, min(maxToolResultPageBytes, contextTokens/2))
}

func conversationMessagePage(message datastore.Message, offset, limit int) (map[string]any, error) {
	content := message.Content
	if offset < 0 || offset > len(content) || limit < 1 || limit > maxToolResultPageBytes {
		return nil, errors.New("offset or byte_limit is outside the message bounds")
	}
	if offset < len(content) && !utf8.RuneStart(content[offset]) {
		return nil, errors.New("offset must start at a UTF-8 character boundary")
	}
	end := min(len(content), offset+limit)
	for end < len(content) && end > offset && !utf8.RuneStart(content[end]) {
		end--
	}
	if end == offset && offset < len(content) {
		return nil, errors.New("byte_limit is too small for the next UTF-8 character")
	}
	artifacts := make([]map[string]string, 0)
	for _, call := range message.ToolCalls {
		if call.ArtifactID != "" {
			artifacts = append(artifacts, map[string]string{"artifact_id": call.ArtifactID, "tool": call.ServerID + "__" + call.ToolName})
		}
	}
	return map[string]any{
		"message_id": message.ID, "role": message.Role, "content": content[offset:end],
		"offset": offset, "next_offset": end, "total_bytes": len(content), "has_more": end < len(content),
		"tool_artifacts": artifacts,
	}, nil
}

// registerBuiltInMemoryAndHistoryTools appends project-scoped history search and
// (when memory_opt_in is true) memory search/remember tools for the current turn.
func registerBuiltInMemoryAndHistoryTools(
	ollamaTools []map[string]any,
	toolMap map[string]allowedToolSpec,
	allowHistory bool,
	memoryOptIn bool,
) ([]map[string]any, map[string]allowedToolSpec) {
	if toolMap == nil {
		toolMap = make(map[string]allowedToolSpec)
	}
	if allowHistory {
		toolMap[ToolReadToolResult] = allowedToolSpec{ServerID: "lma_chat", ToolName: "read_tool_result"}
		ollamaTools = append(ollamaTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ToolReadToolResult,
				"description": "Inspect or read a bounded chunk of an original tool result artifact. For artifacts from a past project conversation, provide its conversation_id as well. Offset and limit are byte counts; page sizes scale with the active context.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"artifact_id":     map[string]any{"type": "string", "description": "Artifact ID from a tool result receipt"},
						"conversation_id": map[string]any{"type": "string", "description": "Conversation containing the artifact; defaults to this conversation"},
						"view":            map[string]any{"type": "string", "enum": []string{"summary"}, "description": "Return compact status, provenance, format and typed resource reference without the full content"},
						"path":            map[string]any{"type": "string", "description": "Optional JSON path, e.g. $.result.content[0].text or $.results.songs.data"},
						"offset":          map[string]any{"type": "integer", "description": "Byte offset for text, record offset for a JSON array; default 0"},
						"limit":           map[string]any{"type": "integer", "description": "Maximum bytes for text (up to the context-scaled page limit), records for JSON arrays (1-100); omit for the context-scaled default or 10 records"},
					},
					"required": []string{"artifact_id"},
				},
			},
		})
		toolMap[ToolSearchHistory] = allowedToolSpec{ServerID: "lma_chat", ToolName: "search_history"}
		ollamaTools = append(ollamaTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ToolSearchHistory,
				"description": "Search the user's past conversations in the current project by keyword or topic to recall earlier discussions. Returns conversation_id and snippets.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "Keywords or topic to search in past chats"},
						"limit": map[string]any{"type": "integer", "description": "Maximum results to return (1-10)"},
					},
					"required": []string{"query"},
				},
			},
		})
		toolMap[ToolReadConversation] = allowedToolSpec{ServerID: "lma_chat", ToolName: "read_conversation"}
		ollamaTools = append(ollamaTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ToolReadConversation,
				"description": "List recent messages in a past project conversation, then page a specific message by message_id. Preview and page byte limits scale with the active context and can be set per call. Tool output artifacts are separate.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"conversation_id": map[string]any{"type": "string", "description": "Conversation ID from lma_chat__search_history"},
						"limit":           map[string]any{"type": "integer", "description": "Maximum recent messages to read (1-20)"},
						"preview_bytes":   map[string]any{"type": "integer", "description": "Maximum bytes shown per listed message, up to the context-scaled limit"},
						"message_id":      map[string]any{"type": "string", "description": "Optional message ID from this conversation to read in full with paging"},
						"offset":          map[string]any{"type": "integer", "description": "Byte offset within message_id content; default 0"},
						"byte_limit":      map[string]any{"type": "integer", "description": "Maximum bytes from message_id, up to the context-scaled page limit"},
					},
					"required": []string{"conversation_id"},
				},
			},
		})
	}
	if memoryOptIn {
		toolMap[ToolMemorySearch] = allowedToolSpec{ServerID: "lma_memory", ToolName: "search"}
		ollamaTools = append(ollamaTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ToolMemorySearch,
				"description": "Search the user's confirmed long-term memories in the current project.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "Topic or keywords to look up"},
					},
					"required": []string{"query"},
				},
			},
		})
		toolMap[ToolMemorySave] = allowedToolSpec{ServerID: "lma_memory", ToolName: "remember"}
		ollamaTools = append(ollamaTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ToolMemorySave,
				"description": "Save a durable fact or preference into the user's opt-in long-term memory. Optionally pass replaces_memory_id to supersede an outdated memory.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"content":            map[string]any{"type": "string", "description": "Concise, self-contained fact or preference to remember"},
						"category":           map[string]any{"type": "string", "enum": []string{"general", "preference", "fact", "project", "workflow"}},
						"replaces_memory_id": map[string]any{"type": "string", "description": "Optional memory_id of an outdated memory to replace"},
					},
					"required": []string{"content"},
				},
			},
		})
		toolMap[ToolMemoryForget] = allowedToolSpec{ServerID: "lma_memory", ToolName: "forget"}
		ollamaTools = append(ollamaTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ToolMemoryForget,
				"description": "Forget (delete) one of the current user's outdated or incorrect memories in this project by memory_id.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"memory_id": map[string]any{"type": "string", "description": "The memory_id returned by lma_memory__search"},
					},
					"required": []string{"memory_id"},
				},
			},
		})
	}
	return ollamaTools, toolMap
}

func (s *Service) invokeBuiltInHistoryOrMemoryTool(
	ctx context.Context,
	backend datastore.Backend,
	projID, userID, convID, msgID string,
	memoryOptIn bool,
	memoryAutoConfirm bool,
	spec allowedToolSpec,
	args map[string]any,
	contextWindows ...int,
) (string, bool, error) {
	if backend == nil {
		return "", false, errors.New("storage backend is offline")
	}
	contextTokens := 0
	if len(contextWindows) > 0 {
		contextTokens = contextWindows[0]
	}
	previewDefault, previewMax, pageDefault, pageMax := historyReadLimits(contextTokens)

	switch spec.ServerID + "__" + spec.ToolName {
	case ToolReadToolResult:
		artifactID, _ := args["artifact_id"].(string)
		artifactID = strings.TrimSpace(strings.TrimPrefix(artifactID, "tool-output-artifact:"))
		if artifactID == "" {
			return "", true, errors.New("artifact_id is required")
		}
		artifactConvID, _ := args["conversation_id"].(string)
		artifactConvID = strings.TrimSpace(artifactConvID)
		if artifactConvID == "" {
			artifactConvID = convID
		}
		conversation, err := backend.GetConversation(ctx, projID, artifactConvID)
		if err != nil || (conversation.OwnerUserID != "" && conversation.OwnerUserID != userID) {
			return "", true, datastore.ErrNotFound
		}
		store, ok := backend.(datastore.ToolOutputArtifacts)
		if !ok {
			return "", true, errors.New("tool result artifacts are unavailable for this conversation")
		}
		artifact, err := store.GetToolOutput(ctx, projID, artifactConvID, artifactID)
		if err != nil {
			return "", true, fmt.Errorf("tool result artifact is unavailable in this conversation: %w", err)
		}
		if err := s.authorizeStoredToolResultArtifact(ctx, backend, userID, artifact); err != nil {
			return "", true, artifactAccessError(err)
		}
		if view, _ := args["view"].(string); view != "" {
			if view != "summary" {
				return "", true, errors.New("view must be summary")
			}
			if _, hasPath := args["path"]; hasPath {
				return "", true, errors.New("view=summary cannot be combined with path")
			}
			body, _ := json.Marshal(toolResultModelSummary(artifact))
			return string(body), true, nil
		}
		if path, _ := args["path"].(string); path != "" {
			result, err := selectToolResultJSON(artifact, path, args)
			return result, true, err
		}
		offset, err := toolResultIntArg(args, "offset", 0)
		if err != nil {
			return "", true, err
		}
		limit, err := toolResultIntArg(args, "limit", pageDefault)
		if err != nil {
			return "", true, err
		}
		if limit < 1 || limit > pageMax {
			return "", true, fmt.Errorf("limit must be 1-%d bytes for this context", pageMax)
		}
		page, err := toolResultPage(artifact, offset, limit)
		if err != nil {
			return "", true, err
		}
		body, _ := json.Marshal(page)
		return string(body), true, nil
	case ToolSearchHistory:
		query, _ := args["query"].(string)
		query = strings.TrimSpace(query)
		if query == "" {
			return "", true, errors.New("query is required")
		}
		limit := 6
		if l, ok := args["limit"].(float64); ok && int(l) > 0 && int(l) <= 10 {
			limit = int(l)
		}
		hits, err := backend.SearchMessages(ctx, datastore.SearchQuery{
			ProjectID: projID,
			Query:     query,
			Limit:     limit,
		})
		if err != nil {
			return "", true, err
		}
		if len(hits) == 0 {
			return "No matching past messages found in this project.", true, nil
		}
		var sb strings.Builder
		for i, h := range hits {
			fmt.Fprintf(&sb, "%d. [id=%s | %s] (%s): %s\n",
				i+1, h.ConversationID, h.ConversationTitle, h.CreatedAt.Format("2006-01-02"), h.Snippet)
		}
		return sb.String(), true, nil

	case ToolReadConversation:
		targetConvID, _ := args["conversation_id"].(string)
		targetConvID = strings.TrimSpace(targetConvID)
		if targetConvID == "" {
			return "", true, errors.New("conversation_id is required")
		}
		limit := 6
		if l, ok := args["limit"].(float64); ok && int(l) > 0 && int(l) <= 20 {
			limit = int(l)
		}
		conv, err := backend.GetConversation(ctx, projID, targetConvID)
		if err != nil {
			return "", true, errors.New("conversation not found in this project")
		}
		msgs, err := backend.ListMessages(ctx, projID, targetConvID)
		if err != nil {
			return "", true, err
		}
		if messageID, _ := args["message_id"].(string); messageID != "" {
			offset, err := toolResultIntArg(args, "offset", 0)
			if err != nil {
				return "", true, err
			}
			byteLimit, err := toolResultIntArg(args, "byte_limit", pageDefault)
			if err != nil {
				return "", true, err
			}
			if byteLimit < 1 || byteLimit > pageMax {
				return "", true, fmt.Errorf("byte_limit must be 1-%d bytes for this context", pageMax)
			}
			for _, message := range msgs {
				if message.ID == messageID {
					page, err := conversationMessagePage(message, offset, byteLimit)
					if err != nil {
						return "", true, err
					}
					encoded, _ := json.Marshal(page)
					return string(encoded), true, nil
				}
			}
			return "", true, errors.New("message not found in this conversation")
		}
		if len(msgs) > limit {
			msgs = msgs[len(msgs)-limit:]
		}
		previewBytes, err := toolResultIntArg(args, "preview_bytes", previewDefault)
		if err != nil {
			return "", true, err
		}
		if previewBytes < 1 || previewBytes > previewMax {
			return "", true, fmt.Errorf("preview_bytes must be 1-%d for this context", previewMax)
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Conversation %q (%s):\n", conv.Title, conv.ID)
		for _, m := range msgs {
			text, truncated := boundedUTF8Prefix(strings.TrimSpace(m.Content), previewBytes)
			fmt.Fprintf(&sb, "- [message_id=%s | %s | %d bytes%s]: %s\n", m.ID, m.Role, len(m.Content), map[bool]string{true: " | more available via message_id", false: ""}[truncated], text)
		}
		return sb.String(), true, nil

	case ToolMemorySearch:
		if !memoryOptIn {
			return "", true, errors.New("long-term memory is disabled")
		}
		query, _ := args["query"].(string)
		mems, err := backend.SearchMemories(ctx, projID, strings.TrimSpace(query), 8)
		if err != nil {
			return "", true, err
		}
		if len(mems) == 0 {
			mems, _ = backend.ListMemories(ctx, projID, "confirmed")
			if len(mems) > 5 {
				mems = mems[:5]
			}
		}
		if len(mems) == 0 {
			return "No confirmed memories found in this project.", true, nil
		}
		var sb strings.Builder
		for i, m := range mems {
			cat := m.Category
			if cat == "" {
				cat = "general"
			}
			ownerPart := ""
			if m.OwnerUserID != "" {
				uname := ""
				if s.UsernameLookup != nil {
					uname = strings.TrimSpace(s.UsernameLookup(ctx, m.OwnerUserID))
				}
				if m.OwnerUserID == userID {
					if uname != "" {
						ownerPart = " | owner=current_user (@" + uname + ")"
					} else {
						ownerPart = " | owner=current_user"
					}
				} else if uname != "" {
					ownerPart = " | owner=@" + uname
				} else {
					ownerPart = " | owner=member:" + m.OwnerUserID
				}
			}
			fmt.Fprintf(&sb, "%d. [memory_id=%s | %s%s] %s\n", i+1, m.ID, cat, ownerPart, m.Content)
		}
		return sb.String(), true, nil

	case ToolMemorySave:
		if !memoryOptIn {
			return "", true, errors.New("long-term memory is disabled")
		}
		content, _ := args["content"].(string)
		content = strings.TrimSpace(content)
		if content == "" {
			return "", true, errors.New("content is required")
		}
		if len(content) > 500 {
			content = content[:500]
		}
		category, _ := args["category"].(string)
		category = normalizeMemoryCategory(category)
		if replaceID, _ := args["replaces_memory_id"].(string); strings.TrimSpace(replaceID) != "" {
			// Only allow replacing the caller's own memory in this project.
			if all, lerr := backend.ListMemories(ctx, projID, ""); lerr == nil {
				for _, m := range all {
					if m.ID == strings.TrimSpace(replaceID) && m.OwnerUserID == userID {
						_ = backend.ForgetMemory(ctx, projID, m.ID)
						break
					}
				}
			}
		}
		status := "candidate"
		if memoryAutoConfirm {
			status = "confirmed"
		}
		// Deduplicate against existing memories for this user in the same project:
		// if a near-duplicate already exists, update it in place instead of creating a duplicate row.
		var existingID string
		if existing, lerr := backend.ListMemories(ctx, projID, ""); lerr == nil {
			for _, m := range existing {
				if m.OwnerUserID != userID {
					continue
				}
				if IsNearDuplicateMemory(m.Content, content) {
					existingID = m.ID
					// Keep confirmed status if already confirmed.
					if m.Status == "confirmed" {
						status = "confirmed"
					}
					break
				}
			}
		}
		saved, err := backend.UpsertMemory(ctx, datastore.MemoryRecord{
			ID:                   existingID,
			ProjectID:            projID,
			OwnerUserID:          userID,
			Status:               status,
			Category:             category,
			Content:              content,
			SourceConversationID: convID,
			SourceMessageID:      msgID,
		})
		if err != nil {
			return "", true, err
		}
		if existingID != "" {
			return fmt.Sprintf("Updated existing similar memory (%s, category=%s, status=%s): %s", saved.ID, saved.Category, saved.Status, saved.Content), true, nil
		}
		return fmt.Sprintf("Saved memory (%s, category=%s, status=%s): %s", saved.ID, saved.Category, saved.Status, saved.Content), true, nil

	case ToolMemoryForget:
		if !memoryOptIn {
			return "", true, errors.New("long-term memory is disabled")
		}
		memID, _ := args["memory_id"].(string)
		memID = strings.TrimSpace(memID)
		if memID == "" {
			return "", true, errors.New("memory_id is required")
		}
		all, err := backend.ListMemories(ctx, projID, "")
		if err != nil {
			return "", true, err
		}
		owned := false
		for _, m := range all {
			if m.ID == memID && m.OwnerUserID == userID {
				owned = true
				break
			}
		}
		if !owned {
			return "", true, errors.New("memory not found or belongs to another user")
		}
		if err := backend.ForgetMemory(ctx, projID, memID); err != nil {
			return "", true, err
		}
		return fmt.Sprintf("Forgot memory %s.", memID), true, nil
	}

	return "", false, nil
}

func normalizeMemoryCategory(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "preference", "fact", "project", "workflow":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "general"
	}
}

// recallMemoriesForTurn combines keyword-matched confirmed memories with recent confirmed
// memories so generic prompts like "what do you remember about me?" still receive context.
func recallMemoriesForTurn(ctx context.Context, backend datastore.Backend, projID, prompt string, limit int) []datastore.MemoryRecord {
	if backend == nil || limit <= 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []datastore.MemoryRecord
	if matched, err := backend.SearchMemories(ctx, projID, prompt, limit); err == nil {
		for _, m := range matched {
			if !seen[m.ID] {
				seen[m.ID] = true
				out = append(out, m)
			}
		}
	}
	if len(out) < limit {
		if recent, err := backend.ListMemories(ctx, projID, "confirmed"); err == nil {
			for _, m := range recent {
				if len(out) >= limit {
					break
				}
				if !seen[m.ID] {
					seen[m.ID] = true
					out = append(out, m)
				}
			}
		}
	}
	return out
}

// ExtractHeuristicMemoryCandidates extracts explicit durable user facts/preferences
// without requiring an extra model call.
func ExtractHeuristicMemoryCandidates(userPrompt string) []string {
	text := strings.TrimSpace(userPrompt)
	if len(text) < 8 || len(text) > 1200 {
		return nil
	}
	lower := strings.ToLower(text)
	triggers := []string{
		"remember that ",
		"my name is ",
		"i prefer ",
		"i always ",
		"i work as ",
		"i work on ",
		"i live in ",
		"my favorite ",
		"please remember ",
		"call me ",
	}
	matched := false
	for _, trig := range triggers {
		if strings.Contains(lower, trig) {
			matched = true
			break
		}
	}
	if !matched {
		return nil
	}
	// Keep concise single-fact candidate bounded to 280 chars.
	cleaned := strings.Join(strings.Fields(text), " ")
	if len(cleaned) > 280 {
		cleaned = cleaned[:280]
	}
	return []string{cleaned}
}

// autoCaptureMemoryCandidates runs after a completed persisted turn when memory_opt_in=true.
// If extractorModel is "loaded", it uses the currently loaded Ollama model on the connector
// only if that model advertises tool-calling support (avoiding VRAM swaps or weak non-tool models).
// If a dedicated model name is configured, it calls that model; otherwise it falls back to
// ExtractHeuristicMemoryCandidates with zero extra GPU overhead.
// saveHeuristicMemoriesSync saves any explicit heuristic memory candidates
// synchronously (zero GPU latency) so the turn's SSE stream can immediately
// report saved memories to the user.
func (s *Service) saveHeuristicMemoriesSync(
	ctx context.Context,
	backend datastore.Backend,
	projID, userID, convID, msgID, userPrompt string,
	autoConfirm bool,
) ([]string, string) {
	status := "candidate"
	if autoConfirm {
		status = "confirmed"
	}
	if backend == nil {
		return nil, status
	}
	candidates := ExtractHeuristicMemoryCandidates(userPrompt)
	if len(candidates) == 0 {
		return nil, status
	}
	existing, _ := backend.ListMemories(ctx, projID, "")
	seenContents := make([]string, 0, len(existing)+len(candidates))
	for _, m := range existing {
		seenContents = append(seenContents, m.Content)
	}
	var saved []string
	for _, c := range candidates {
		clean := strings.TrimSpace(c)
		if clean == "" || hasNearDuplicateMemory(seenContents, clean) {
			continue
		}
		seenContents = append(seenContents, clean)
		if _, err := backend.UpsertMemory(ctx, datastore.MemoryRecord{
			ProjectID:            projID,
			OwnerUserID:          userID,
			Status:               status,
			Content:              clean,
			SourceConversationID: convID,
			SourceMessageID:      msgID,
		}); err == nil {
			saved = append(saved, clean)
		}
	}
	return saved, status
}

func (s *Service) autoCaptureMemoryCandidates(
	actor authz.Principal,
	backend datastore.Backend,
	projID, userID, convID, msgID, userPrompt, assistantReply string,
	connRec *tunnel.ConnectorRecord,
	activeModel string,
	extractorModel string,
	autoConfirm bool,
) {
	if backend == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	fallbackConnectorID := ""
	if connRec != nil {
		fallbackConnectorID = connRec.ID
	}
	rawSetting := strings.TrimSpace(extractorModel)
	if rawSetting == "" {
		rawSetting = strings.TrimSpace(s.MemoryExtractorModel)
	}
	preferLoaded, fallbackModel := parseMemoryExtractorSetting(rawSetting)
	modelToUse := fallbackModel
	if preferLoaded {
		if loaded := s.resolveLoadedToolCapableModel(ctx, actor, connRec, activeModel); loaded != "" {
			modelToUse = loaded
		}
	}
	var candidates []string
	if modelToUse != "" && fallbackConnectorID != "" && s.Hub != nil {
		if extracted := s.extractMemoriesViaModel(ctx, actor, fallbackConnectorID, modelToUse, userPrompt, assistantReply); len(extracted) > 0 {
			candidates = extracted
		}
	}
	if len(candidates) == 0 {
		candidates = ExtractHeuristicMemoryCandidates(userPrompt)
	}
	if len(candidates) == 0 {
		return
	}

	// Deduplicate against existing candidate/confirmed memories in this project.
	existing, _ := backend.ListMemories(ctx, projID, "")
	seenContents := make([]string, 0, len(existing)+len(candidates))
	for _, m := range existing {
		seenContents = append(seenContents, m.Content)
	}

	status := "candidate"
	if autoConfirm {
		status = "confirmed"
	}
	for _, c := range candidates {
		clean := strings.TrimSpace(c)
		if clean == "" || hasNearDuplicateMemory(seenContents, clean) {
			continue
		}
		seenContents = append(seenContents, clean)
		_, _ = backend.UpsertMemory(ctx, datastore.MemoryRecord{
			ProjectID:            projID,
			OwnerUserID:          userID,
			Status:               status,
			Content:              clean,
			SourceConversationID: convID,
			SourceMessageID:      msgID,
		})
	}
}

var memoryStopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true,
	"be": true, "by": true, "for": true, "from": true, "has": true, "have": true,
	"i": true, "in": true, "is": true, "it": true, "me": true, "my": true,
	"of": true, "on": true, "or": true, "that": true, "the": true, "this": true,
	"to": true, "user": true, "using": true, "with": true,
}

func tokenizeMemoryForDedup(s string) []string {
	var cleaned strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cleaned.WriteRune(r)
		} else {
			cleaned.WriteByte(' ')
		}
	}
	raw := strings.Fields(cleaned.String())
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		if len(tok) <= 1 || memoryStopWords[tok] {
			continue
		}
		out = append(out, tok)
	}
	return out
}

// IsNearDuplicateMemory returns true when two memory statements express essentially
// the same fact (exact match, punctuation/prefix variants, or high token overlap).
func IsNearDuplicateMemory(a, b string) bool {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	ta := tokenizeMemoryForDedup(na)
	tb := tokenizeMemoryForDedup(nb)
	if len(ta) == 0 || len(tb) == 0 {
		return false
	}
	ja := strings.Join(ta, " ")
	jb := strings.Join(tb, " ")
	if ja == jb {
		return true
	}
	minLen := len(ta)
	if len(tb) < minLen {
		minLen = len(tb)
	}
	if minLen >= 3 && (strings.Contains(ja, jb) || strings.Contains(jb, ja)) {
		return true
	}
	setA := make(map[string]struct{}, len(ta))
	for _, t := range ta {
		setA[t] = struct{}{}
	}
	setB := make(map[string]struct{}, len(tb))
	for _, t := range tb {
		setB[t] = struct{}{}
	}
	inter := 0
	for t := range setA {
		if _, ok := setB[t]; ok {
			inter++
		}
	}
	if inter == 0 {
		return false
	}
	minSet := len(setA)
	if len(setB) < minSet {
		minSet = len(setB)
	}
	union := len(setA) + len(setB) - inter
	overlap := float64(inter) / float64(minSet)
	jaccard := float64(inter) / float64(union)
	if minSet >= 3 && overlap >= 0.80 && jaccard >= 0.60 {
		return true
	}
	return false
}

func hasNearDuplicateMemory(existing []string, candidate string) bool {
	for _, ex := range existing {
		if IsNearDuplicateMemory(ex, candidate) {
			return true
		}
	}
	return false
}

func (s *Service) modelSupportsTools(ctx context.Context, actor authz.Principal, connID, modelName string) bool {
	if s.Hub == nil || connID == "" || strings.TrimSpace(modelName) == "" {
		return false
	}
	body, _ := json.Marshal(map[string]string{"name": strings.TrimSpace(modelName)})
	var out bytes.Buffer
	err := s.Hub.RouteStream(ctx, tunnel.RouteRequest{
		ConnectorID: connID,
		StreamType:  tunnel.StreamModel,
		Actor:       actor,
		Action:      authz.ModelUse,
		Envelope: tunnel.StreamEnvelope{
			RequestID:   uuid.NewString(),
			Service:     "ollama",
			TargetID:    "/api/show",
			Method:      "POST",
			ContentType: "application/json",
		},
		Body: body,
	}, nil, func(chunk []byte) error {
		if out.Len() < 256<<10 {
			out.Write(chunk)
		}
		return nil
	})
	if err != nil || out.Len() == 0 {
		return false
	}
	caps, _ := models.ParseShowCapabilities(out.Bytes())
	for _, capName := range caps {
		if strings.EqualFold(capName, "tools") {
			return true
		}
	}
	return false
}

func (s *Service) resolveLoadedToolCapableModel(ctx context.Context, actor authz.Principal, connRec *tunnel.ConnectorRecord, activeModel string) string {
	if connRec == nil || connRec.ID == "" {
		return ""
	}
	seen := make(map[string]bool)
	candidates := make([]string, 0, 4)
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		candidates = append(candidates, name)
	}
	// Prefer the active turn's model first if it is currently loaded (or if running_models is empty,
	// since the active model was just used for this turn and is warm in VRAM).
	if connRec.Capabilities.Ollama != nil && len(connRec.Capabilities.Ollama.RunningModels) > 0 {
		for _, rm := range connRec.Capabilities.Ollama.RunningModels {
			if strings.EqualFold(rm.Name, activeModel) {
				add(rm.Name)
			}
		}
		for _, rm := range connRec.Capabilities.Ollama.RunningModels {
			add(rm.Name)
		}
	} else {
		add(activeModel)
	}
	for _, cand := range candidates {
		if s.modelSupportsTools(ctx, actor, connRec.ID, cand) {
			return cand
		}
	}
	return ""
}

func (s *Service) extractMemoriesViaModel(ctx context.Context, actor authz.Principal, connID, model, userPrompt, assistantReply string) []string {
	payload, _ := json.Marshal(map[string]any{
		"model":  model,
		"stream": false,
		"messages": []map[string]string{
			{
				"role":    "system",
				"content": `Extract 0 to 3 durable user facts or preferences from this exchange. Return ONLY a JSON array of short strings, e.g. ["Prefers Go and MariaDB"]. Return [] if nothing durable was shared.`,
			},
			{
				"role":    "user",
				"content": "User: " + userPrompt + "\nAssistant: " + assistantReply,
			},
		},
	})
	var out strings.Builder
	err := s.Hub.RouteStream(ctx, tunnel.RouteRequest{
		ConnectorID: connID,
		StreamType:  tunnel.StreamModel,
		Actor:       actor,
		Action:      authz.ModelUse,
		Envelope: tunnel.StreamEnvelope{
			RequestID:   uuid.NewString(),
			Service:     "ollama",
			TargetID:    "/api/chat",
			Method:      "POST",
			ContentType: "application/json",
		},
		Body: payload,
	}, nil, func(chunk []byte) error {
		out.Write(chunk)
		return nil
	})
	if err != nil {
		return nil
	}
	var resp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(out.String()), &resp) != nil {
		return nil
	}
	raw := strings.TrimSpace(resp.Message.Content)
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start < 0 || end <= start {
		return nil
	}
	var list []string
	if json.Unmarshal([]byte(raw[start:end+1]), &list) != nil {
		return nil
	}
	var clean []string
	for _, item := range list {
		if s := strings.TrimSpace(item); s != "" && len(s) <= 280 {
			clean = append(clean, s)
		}
	}
	return clean
}
