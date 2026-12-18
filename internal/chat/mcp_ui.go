package chat

import (
	"context"
	"encoding/json"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
)

// MCP UI receipts contain only a format and an authorized artifact pointer.
// The private tool result stays behind the existing tool-output endpoint.
func (s *Service) mcpUIFormat(ctx context.Context, spec allowedToolSpec) string {
	if !s.MCPUIEnabled || spec.ConnectorID == "" || spec.ServerID == "" || spec.ToolName == "" {
		return ""
	}
	connector, err := s.Connectors.GetConnector(ctx, spec.ConnectorID)
	if err != nil || connector.Capabilities.MCP == nil || !connector.IsRoutable(time.Now().UTC()) {
		return ""
	}
	for _, server := range connector.Capabilities.MCP.Servers {
		if server.ID != spec.ServerID || !server.Healthy {
			continue
		}
		for _, tool := range server.Tools {
			if tool.Name != spec.ToolName || tool.InternalOnly || tool.UI == nil {
				continue
			}
			if tool.UI.A2UIResourceURI != "" {
				return "a2ui"
			}
			if tool.UI.AppResourceURI != "" {
				return "app"
			}
		}
	}
	return ""
}

func saveMCPUIResult(ctx context.Context, backend datastore.Backend, projectID, conversationID, callID, status, raw string, origin toolResultOrigin) string {
	store, ok := backend.(datastore.ToolOutputArtifacts)
	if !ok || !json.Valid([]byte(raw)) {
		return ""
	}
	artifact, err := store.SaveToolOutput(ctx, datastore.ToolOutputArtifact{
		ProjectID: projectID, ConversationID: conversationID, CallID: callID,
		Content: raw, Status: status, ConnectorID: origin.ConnectorID,
		ServerID: origin.ServerID, ToolName: origin.ToolName, OutputSchema: origin.OutputSchema,
	})
	if err != nil {
		return ""
	}
	return artifact.ID
}
