package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/datastore"
)

// compactToolOutput stores large, successful tool output before putting a
// bounded receipt in the model prompt. The receipt reflects observed status;
// it does not interpret output as evidence of task completion.
func compactToolOutput(ctx context.Context, backend datastore.Backend, projectID, convID, callID, toolName, status, executionError, raw string, window int) (string, string, error) {
	if window <= 0 {
		window = 4096
	}
	threshold := window / 4
	if threshold < 128 {
		threshold = 128
	}
	if threshold > 1024 {
		threshold = 1024
	}
	counter := compaction.ConservativeCounter{}
	if counter.Count(raw) <= threshold {
		return raw, "", nil
	}
	store, ok := backend.(datastore.ToolOutputArtifacts)
	if !ok {
		return "", "", fmt.Errorf("large tool output requires artifact storage")
	}
	artifact, err := store.SaveToolOutput(ctx, datastore.ToolOutputArtifact{
		ProjectID: projectID, ConversationID: convID, CallID: callID,
		Content: raw, Status: status, ExitCode: reportedExitCode(raw), Error: executionError,
	})
	if err != nil {
		return "", "", err
	}
	receipt := fmt.Sprintf("Tool execution status: %s. Tool: %s. Call ID: %s. Original output: artifact %s (%d bytes). Retrieve it before making claims based on omitted lines.", status, toolName, callID, artifact.ID, len(raw))
	if artifact.ExitCode != nil {
		receipt += fmt.Sprintf(" Tool-reported exit code: %d.", *artifact.ExitCode)
	}
	if executionError != "" {
		receipt += " Error: " + executionError
	}
	return receipt, artifact.ID, nil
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
