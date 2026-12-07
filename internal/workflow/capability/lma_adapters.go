package capability

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
)

// NewPureDescriptor constructs a server-owned Descriptor for a pure deterministic capability.
func NewPureDescriptor(id, version, name, description string, inputSchema, outputSchema json.RawMessage) Descriptor {
	return Descriptor{
		ID:                 id,
		Version:            version,
		Name:               name,
		Description:        description,
		InputSchema:        inputSchema,
		OutputSchema:       outputSchema,
		EffectClass:        workflow.EffectPure,
		DefaultTimeout:     DefaultTimeout,
		MaxTimeout:         DefaultMaxTimeout,
		MaxOutputBytes:     DefaultMaxOutputBytes,
		CostHint:           "low",
		Locality:           LocalityServer,
		IdempotencySupport: IdempotencyKeyed,
		Permissions: PermissionNeeds{
			AllowExternal: true,
		},
	}
}

// NewReadOnlyDescriptor constructs a server-owned Descriptor for a read-only capability
// bound to a specific connector or project resource.
func NewReadOnlyDescriptor(id, version, name, description string, locality Locality, bindings ResourceBindings, ownerOnly bool, inputSchema, outputSchema json.RawMessage) Descriptor {
	return Descriptor{
		ID:                 id,
		Version:            version,
		Name:               name,
		Description:        description,
		InputSchema:        inputSchema,
		OutputSchema:       outputSchema,
		Bindings:           bindings,
		EffectClass:        workflow.EffectReadOnly,
		DefaultTimeout:     DefaultTimeout,
		MaxTimeout:         DefaultMaxTimeout,
		MaxOutputBytes:     DefaultMaxOutputBytes,
		CostHint:           "low",
		Locality:           locality,
		IdempotencySupport: IdempotencyKeyed,
		Permissions: PermissionNeeds{
			OwnerOnly:     ownerOnly,
			AllowExternal: !ownerOnly,
		},
	}
}

// NewFilesReadDescriptor builds a bounded read-only descriptor for LMA's
// sandboxed files connector (`internal/files`). Path traversal and host path
// exposure remain enforced by the files connector sandbox.
func NewFilesReadDescriptor(connectorID, projectID string) Descriptor {
	inputSchema := json.RawMessage(`{
		"type": "object",
		"required": ["path"],
		"additionalProperties": false,
		"properties": {
			"path": {"type": "string", "minLength": 1, "maxLength": 512},
			"offset": {"type": "integer", "minimum": 0},
			"limit": {"type": "integer", "minimum": 1, "maximum": 65536}
		}
	}`)
	return NewReadOnlyDescriptor(
		fmt.Sprintf("lma.files.read.%s", connectorID),
		"1",
		"Read Sandboxed File",
		"Reads bounded text or bytes from an explicitly granted local files connector directory.",
		LocalityConnector,
		ResourceBindings{
			ConnectorID: connectorID,
			ServerID:    "lma_files",
			ToolName:    "read",
			ProjectID:   projectID,
		},
		false,
		inputSchema,
		nil,
	)
}

// NewOpenCodeReadDescriptor builds an owner-only read-only descriptor for LMA's
// OpenCode coding workspace (`internal/opencode`). Command execution is NOT
// exposed here and remains gated by single-use owner approval.
func NewOpenCodeReadDescriptor(connectorID, projectID string) Descriptor {
	inputSchema := json.RawMessage(`{
		"type": "object",
		"required": ["path"],
		"additionalProperties": false,
		"properties": {
			"path": {"type": "string", "minLength": 1, "maxLength": 512}
		}
	}`)
	return NewReadOnlyDescriptor(
		fmt.Sprintf("lma.opencode.read.%s", connectorID),
		"1",
		"Read OpenCode Repository File",
		"Reads a file within an owner-approved OpenCode repository workspace.",
		LocalityConnector,
		ResourceBindings{
			ConnectorID: connectorID,
			ServerID:    "lma_opencode",
			ToolName:    "read_file",
			ProjectID:   projectID,
		},
		true, // owner-only per LMA OpenCode security contract
		inputSchema,
		nil,
	)
}

// NewWebMCPFetchDescriptor builds a bounded read-only descriptor for LMA's
// opt-in web research MCP server (`internal/webmcp`).
func NewWebMCPFetchDescriptor(connectorID string) Descriptor {
	inputSchema := json.RawMessage(`{
		"type": "object",
		"required": ["url"],
		"additionalProperties": false,
		"properties": {
			"url": {"type": "string", "minLength": 1, "maxLength": 2048}
		}
	}`)
	return NewReadOnlyDescriptor(
		fmt.Sprintf("lma.webmcp.fetch.%s", connectorID),
		"1",
		"Fetch Authorized Web Page",
		"Fetches a web page through the connector's configured web research MCP allowlist.",
		LocalityConnector,
		ResourceBindings{
			ConnectorID: connectorID,
			ServerID:    "lma_webmcp",
			ToolName:    "fetch_page",
		},
		false,
		inputSchema,
		nil,
	)
}

// RegisterPureFunc registers a pure deterministic Go function as a capability.
func RegisterPureFunc(
	reg *Registry,
	desc Descriptor,
	fn func(ctx context.Context, args map[string]any, inputs map[string][]byte) (string, []byte, error),
) error {
	desc.EffectClass = workflow.EffectPure
	if desc.Locality == "" {
		desc.Locality = LocalityServer
	}
	if desc.IdempotencySupport == "" {
		desc.IdempotencySupport = IdempotencyKeyed
	}
	return reg.Register(desc, HandlerFunc(func(ctx context.Context, _ reliability.AuthContext, _ Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
		return fn(ctx, args, req.Inputs)
	}))
}
