package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/datastore"
)

const maxToolResultPageBytes = 32768

func toolResultIntArg(args map[string]any, name string, defaultValue int) (int, error) {
	value, ok := args[name]
	if !ok {
		return defaultValue, nil
	}
	switch n := value.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < -2147483648 || n > 2147483647 {
			return 0, fmt.Errorf("%s must be an integer", name)
		}
		return int(n), nil
	case int:
		return n, nil
	case json.Number:
		parsed, err := strconv.Atoi(string(n))
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer", name)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("%s must be an integer", name)
	}
}

// toolResultPage is the shared bounded projection for model and browser reads.
// Offsets are bytes and must start at UTF-8 boundaries; next_offset is always
// a safe value to pass to the following request.
func toolResultPage(artifact datastore.ToolOutputArtifact, offset, limit int) (map[string]any, error) {
	if offset < 0 || offset > len(artifact.Content) || limit < 1 || limit > maxToolResultPageBytes {
		return nil, errors.New("offset or limit is outside the tool result bounds")
	}
	if offset < len(artifact.Content) && !utf8.RuneStart(artifact.Content[offset]) {
		return nil, errors.New("offset must start at a UTF-8 character boundary")
	}
	end := min(len(artifact.Content), offset+limit)
	for end < len(artifact.Content) && end > offset && !utf8.RuneStart(artifact.Content[end]) {
		end--
	}
	if end == offset && offset < len(artifact.Content) {
		return nil, errors.New("limit is too small for the next UTF-8 character")
	}
	return map[string]any{
		"version":          1,
		"projection":       "page",
		"resource":         toolResultResource(artifact),
		"artifact_id":      artifact.ID,
		"status":           artifact.Status,
		"untrusted":        true,
		"source_truncated": toolResultSourceTruncated(artifact.Content),
		"call_id":          artifact.CallID,
		"connector_id":     artifact.ConnectorID,
		"server_id":        artifact.ServerID,
		"tool_name":        artifact.ToolName,
		"created_at":       artifact.CreatedAt,
		"expires_at":       artifact.ExpiresAt,
		"offset":           offset,
		"next_offset":      end,
		"total_bytes":      len(artifact.Content),
		"has_more":         end < len(artifact.Content),
		"truncated":        end < len(artifact.Content),
		"content":          artifact.Content[offset:end],
	}, nil
}

func toolResultSummary(artifact datastore.ToolOutputArtifact) map[string]any {
	preview := toolResultPreview(artifact.Content)
	errorText := []rune(artifact.Error)
	errorTruncated := len(errorText) > 512
	if errorTruncated {
		errorText = errorText[:512]
	}
	summary := map[string]any{
		"version":             1,
		"projection":          "ui",
		"resource":            toolResultResource(artifact),
		"content_format":      toolResultContentFormat(artifact.Content),
		"result_envelope":     toolResultEnvelope(artifact.Content),
		"untrusted":           true,
		"artifact_id":         artifact.ID,
		"status":              artifact.Status,
		"error":               string(errorText),
		"error_truncated":     errorTruncated,
		"exit_code":           artifact.ExitCode,
		"call_id":             artifact.CallID,
		"connector_id":        artifact.ConnectorID,
		"server_id":           artifact.ServerID,
		"tool_name":           artifact.ToolName,
		"created_at":          artifact.CreatedAt,
		"expires_at":          artifact.ExpiresAt,
		"total_bytes":         len(artifact.Content),
		"preview":             preview,
		"preview_truncated":   preview != artifact.Content,
		"output_schema_bytes": len(artifact.OutputSchema),
	}
	if len(artifact.OutputSchema) > 0 && len(artifact.OutputSchema) <= 2048 {
		summary["output_schema"] = artifact.OutputSchema
	} else if len(artifact.OutputSchema) > 2048 {
		summary["output_schema_truncated"] = true
	}
	return summary
}

// The agent view retains the retrieval handle and status while bounding
// descriptive fields more tightly than the browser inspect view.
func toolResultModelSummary(artifact datastore.ToolOutputArtifact) map[string]any {
	summary := toolResultSummary(artifact)
	summary["projection"] = "model"
	if preview, ok := summary["preview"].(string); ok {
		if runes := []rune(preview); len(runes) > 256 {
			summary["preview"] = string(runes[:256]) + "…"
			summary["preview_truncated"] = true
		}
	}
	if runes := []rune(artifact.Error); len(runes) > 128 {
		summary["error"] = string(runes[:128]) + "…"
		summary["error_truncated"] = true
	}
	if len(artifact.OutputSchema) > 512 {
		delete(summary, "output_schema")
		summary["output_schema_truncated"] = true
	}
	return summary
}

// A reference is scoped to the conversation that created it. Callers must
// still pass through the normal conversation and source-tool authorization.
func toolResultResource(artifact datastore.ToolOutputArtifact) map[string]any {
	return map[string]any{
		"type":            "tool_output",
		"id":              artifact.ID,
		"project_id":      artifact.ProjectID,
		"conversation_id": artifact.ConversationID,
		"uri":             toolArtifactReference(artifact.ID),
	}
}

func toolResultContentFormat(content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return "text"
	}
	if !json.Valid([]byte(trimmed)) {
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			return "malformed_json"
		}
		return "text"
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal([]byte(trimmed), &envelope) == nil {
		var result map[string]json.RawMessage
		if json.Unmarshal(envelope["result"], &result) == nil {
			if result["content"] != nil || result["structuredContent"] != nil || result["isError"] != nil {
				return "mcp_result"
			}
		}
	}
	return "json"
}
