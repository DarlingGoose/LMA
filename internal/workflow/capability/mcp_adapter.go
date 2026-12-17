package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// MCPDispatcher invokes an authorized MCP tool call through the host's
// existing tunnel/MCP gateway without calling HTTP handlers internally.
type MCPDispatcher func(ctx context.Context, auth reliability.AuthContext, bindings ResourceBindings, args map[string]any) (json.RawMessage, error)

// MCPGrantValidator checks whether a connector/server/tool grant is currently
// active, non-expired, non-revoked, and matches the expected schema hash.
type MCPGrantValidator func(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, server mcp.RegisteredServer, tool mcp.RegisteredTool) error

// DescriptorFromMCPTool builds a server-owned capability Descriptor from an
// existing mcp.RegisteredServer, mcp.RegisteredTool, and optional mcp.ToolPolicy.
func DescriptorFromMCPTool(server mcp.RegisteredServer, tool mcp.RegisteredTool, policy *mcp.ToolPolicy) Descriptor {
	effect := workflow.EffectExternalMutation
	requireApproval := tool.RequireConfirmation || tool.DestructiveHint
	if tool.ReadOnlyHint && !tool.DestructiveHint {
		effect = workflow.EffectReadOnly
	}
	maxTimeout := DefaultMaxTimeout
	maxOutput := DefaultMaxOutputBytes
	if policy != nil {
		if policy.RequireConfirmation {
			requireApproval = true
		}
		if policy.MaxTimeoutMS > 0 {
			maxTimeout = time.Duration(policy.MaxTimeoutMS) * time.Millisecond
		}
		if policy.MaxOutputBytes > 0 {
			maxOutput = policy.MaxOutputBytes
		}
	}
	schemaHash := tool.SchemaHash
	if schemaHash == "" {
		schemaHash = mcp.ComputeSchemaHash(tool.InputSchema, tool.OutputSchema)
	}
	version := fmt.Sprintf("v%d", tool.SchemaVersion)
	if tool.SchemaVersion <= 0 {
		version = "v1"
	}

	return Descriptor{
		ID:           fmt.Sprintf("mcp.%s.%s", server.ServerID, tool.Name),
		Version:      version,
		Name:         tool.Name,
		Description:  tool.Description,
		InputSchema:  tool.InputSchema,
		OutputSchema: tool.OutputSchema,
		SchemaHash:   schemaHash,
		Bindings: ResourceBindings{
			ConnectorID: server.ConnectorID,
			ServerID:    server.ServerID,
			ToolName:    tool.Name,
			SchemaHash:  schemaHash,
		},
		EffectClass:    effect,
		DefaultTimeout: minDuration(DefaultTimeout, maxTimeout),
		MaxTimeout:     maxTimeout,
		MaxOutputBytes: maxOutput,
		Locality:       LocalityConnector,
		Permissions: PermissionNeeds{
			RequiredScopes:  []string{"mcp:call"},
			RequireApproval: requireApproval,
			AllowExternal:   false,
		},
		IdempotencySupport: IdempotencyNone,
	}
}

// ValidateMCPGrant enforces existing mcp.ToolGrant expiry, revocation, and schema hash pinning.
func ValidateMCPGrant(grant mcp.ToolGrant, expectedSchemaHash string, now time.Time) error {
	if grant.RevokedAt != nil && !grant.RevokedAt.IsZero() {
		return workflow.NewError(workflow.ErrCodeCapabilityDenied, "MCP tool grant has been revoked")
	}
	if grant.ExpiresAt != nil && !grant.ExpiresAt.IsZero() && now.After(*grant.ExpiresAt) {
		return workflow.NewError(workflow.ErrCodeCapabilityDenied, "MCP tool grant has expired")
	}
	if grant.SchemaHash != "" && expectedSchemaHash != "" && grant.SchemaHash != expectedSchemaHash {
		return workflow.NewError(workflow.ErrCodeCapabilityDenied, "MCP tool schema hash has drifted since grant issuance")
	}
	return nil
}

// RegisterMCPTool registers an MCP tool into a capability Registry using
// server-owned resource bindings and dispatch-time grant validation.
func RegisterMCPTool(
	reg *Registry,
	server mcp.RegisteredServer,
	tool mcp.RegisteredTool,
	policy *mcp.ToolPolicy,
	validateGrant MCPGrantValidator,
	dispatch MCPDispatcher,
) error {
	if tool.InternalOnly {
		return workflow.NewError(
			workflow.ErrCodeCapabilityDenied,
			"internal-only MCP tool cannot be registered",
		)
	}
	if dispatch == nil {
		return workflow.NewError(workflow.ErrCodeInvalidContract, "MCP dispatcher is required")
	}
	if !server.Enabled || !server.Healthy {
		return workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("MCP server %q is not enabled and healthy", server.ServerID))
	}
	if policy != nil && !policy.Allowed {
		return workflow.NewError(workflow.ErrCodeCapabilityDenied, fmt.Sprintf("MCP tool %q is disallowed by policy", tool.Name))
	}
	desc := DescriptorFromMCPTool(server, tool, policy)
	return reg.Register(desc, HandlerFunc(func(ctx context.Context, auth reliability.AuthContext, d Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		if validateGrant != nil {
			if err := validateGrant(ctx, auth, req.Scope, server, tool); err != nil {
				return "", nil, err
			}
		}
		raw, err := dispatch(ctx, auth, d.Bindings, args)
		if err != nil {
			return "", nil, err
		}
		return "application/json", raw, nil
	}))
}

func minDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 || a < b {
		return a
	}
	return b
}
