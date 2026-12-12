package security

import (
	"strings"

	"github.com/DarlingGoose/lma/internal/workflow"
)

// ApprovalTarget identifies the connector that owns a hosted MCP capability.
// Other capabilities use the run's storage connector as their target.
func ApprovalTarget(capabilityID string, scope workflow.Scope) string {
	parts := strings.SplitN(capabilityID, ".", 4)
	if len(parts) == 4 && parts[0] == "mcp" && parts[1] != "" && parts[2] != "" && parts[3] != "" {
		return parts[1]
	}
	return scope.StorageConnectorID
}
