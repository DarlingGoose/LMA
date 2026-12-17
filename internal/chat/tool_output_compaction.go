package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/datastore"
)

type toolResultOrigin struct {
	ConnectorID  string
	ServerID     string
	ToolName     string
	OutputSchema json.RawMessage
}

const (
	defaultToolOutputWindowTokens = 4096
	minInlineToolResultTokens     = 32
)

func toolResultOriginForCall(spec allowedToolSpec, args map[string]any) toolResultOrigin {
	connectorID := spec.ConnectorID
	if len(spec.DeviceTargets) > 0 {
		requested, _ := args["device"].(string)
		if strings.TrimSpace(requested) == "" {
			requested, _ = args["connector_id"].(string)
		}
		if resolved := spec.DeviceTargets[strings.ToLower(strings.TrimSpace(requested))]; resolved != "" {
			connectorID = resolved
		}
	}
	var outputSchema json.RawMessage
	if connectorID == spec.ConnectorID {
		outputSchema = spec.OutputSchema
	}
	return toolResultOrigin{ConnectorID: connectorID, ServerID: spec.ServerID, ToolName: spec.ToolName, OutputSchema: outputSchema}
}

// compactToolOutput stores large, successful tool output before putting a
// bounded receipt in the model prompt. The receipt reflects observed status;
// it does not interpret output as evidence of task completion.
func compactToolOutput(ctx context.Context, backend datastore.Backend, projectID, convID, callID, toolName, status, executionError, raw string, window int, origins ...toolResultOrigin) (string, string, error) {
	if window <= 0 {
		window = defaultToolOutputWindowTokens
	}
	threshold := window / 4
	if threshold < minInlineToolResultTokens {
		threshold = minInlineToolResultTokens
	}
	// The caller bounds window by the selected inline tool budget.
	counter := compaction.ConservativeCounter{}
	// Projected HTTP results carry raw_response for authorized retrieval. Keep
	// that raw payload out of the model request even when it happens to be small.
	var envelope map[string]json.RawMessage
	_ = json.Unmarshal([]byte(raw), &envelope)
	_, hasRawResponse := envelope["raw_response"]
	if !hasRawResponse && counter.Count(raw) <= threshold {
		return raw, "", nil
	}
	store, ok := backend.(datastore.ToolOutputArtifacts)
	if !ok {
		return "", "", fmt.Errorf("large tool output requires artifact storage")
	}
	artifactRecord := datastore.ToolOutputArtifact{
		ProjectID: projectID, ConversationID: convID, CallID: callID,
		Content: raw, Status: status, ExitCode: reportedExitCode(raw), Error: executionError,
	}
	if len(origins) > 0 {
		artifactRecord.ConnectorID = origins[0].ConnectorID
		artifactRecord.ServerID = origins[0].ServerID
		artifactRecord.ToolName = origins[0].ToolName
		artifactRecord.OutputSchema = origins[0].OutputSchema
	}
	artifact, err := store.SaveToolOutput(ctx, artifactRecord)
	if err != nil {
		return "", "", err
	}
	receipt := fmt.Sprintf("Tool status: %s. Tool: %s. Call ID: %s. Artifact: %s (%d bytes). Read with lma_chat__read_tool_result {\"artifact_id\":%q,\"offset\":0}; page size follows the active context; use path for JSON records. Preview: %s", status, toolName, callID, artifact.ID, len(raw), artifact.ID, toolResultPreview(raw))
	if artifact.ExitCode != nil {
		receipt += fmt.Sprintf(" Tool-reported exit code: %d.", *artifact.ExitCode)
	}
	if executionError != "" {
		receipt += " Error: " + executionError
	}
	return receipt, artifact.ID, nil
}

// toolResultPreview keeps the first records and their identifiers visible while
// avoiding a cut through a JSON string or an otherwise invalid JSON fragment.
func toolResultPreview(raw string) string {
	var root any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if !json.Valid([]byte(raw)) || dec.Decode(&root) != nil {
		line := strings.TrimSpace(raw)
		if len(line) > 220 {
			line = string([]rune(line)[:min(220, len([]rune(line)))]) + "…"
		}
		return line
	}
	if outer, ok := root.(map[string]any); ok {
		if result, ok := outer["result"].(map[string]any); ok {
			if structured, ok := result["structuredContent"]; ok {
				root = structured
			} else if content, ok := result["content"].([]any); ok && len(content) > 0 {
				if first, ok := content[0].(map[string]any); ok {
					if body, ok := first["text"].(string); ok {
						var nested any
						decoder := json.NewDecoder(strings.NewReader(body))
						decoder.UseNumber()
						if decoder.Decode(&nested) == nil {
							root = nested
						} else {
							root = body
						}
					}
				}
			}
		}
	}
	for _, maxKeys := range []int{6, 3, 1} {
		preview, _ := json.Marshal(boundedPreview(root, 0, maxKeys))
		if len(preview) <= 1024 {
			return string(preview)
		}
	}
	return `{"preview_truncated":true}`
}

func boundedPreview(value any, depth, maxKeys int) any {
	if depth >= 8 {
		return "…"
	}
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		priority := func(key string) int {
			switch strings.ToLower(key) {
			case "id", "catalog_id":
				return 0
			case "title", "name", "artist", "artistname":
				return 1
			case "results", "songs", "data", "items", "attributes":
				return 2
			default:
				return 3
			}
		}
		sort.Slice(keys, func(i, j int) bool {
			if priority(keys[i]) != priority(keys[j]) {
				return priority(keys[i]) < priority(keys[j])
			}
			return keys[i] < keys[j]
		})
		out := make(map[string]any)
		for _, key := range keys[:min(len(keys), maxKeys)] {
			out[key] = boundedPreview(v[key], depth+1, maxKeys)
		}
		if len(keys) > maxKeys {
			out["_more_fields"] = len(keys) - maxKeys
		}
		return out
	case []any:
		out := make([]any, 0, min(len(v), 2))
		for _, item := range v[:min(len(v), 2)] {
			out = append(out, boundedPreview(item, depth+1, maxKeys))
		}
		return map[string]any{"items": out, "total": len(v)}
	case string:
		runes := []rune(v)
		if len(runes) > 100 {
			return string(runes[:100]) + "…"
		}
		return v
	default:
		return v
	}
}

func reportedExitCode(raw string) *int {
	var value map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &value) != nil {
		return nil
	}
	for _, key := range []string{"exit_code", "exitCode"} {
		if field, ok := value[key]; ok {
			var code int
			if json.Unmarshal(field, &code) == nil {
				return &code
			}
		}
	}
	return nil
}

func toolArtifactReference(id string) string {
	if strings.TrimSpace(id) == "" {
		return ""
	}
	return "tool-output-artifact:" + id
}

// modelOnlyToolResult removes the private raw payload when an unsaved chat has
// no artifact store. The projected result remains available to the model.
func modelOnlyToolResult(raw string) string {
	var envelope map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &envelope) != nil || envelope["raw_response"] == nil {
		return raw
	}
	delete(envelope, "raw_response")
	modelOnly, err := json.Marshal(envelope)
	if err != nil {
		return raw
	}
	return string(modelOnly)
}
