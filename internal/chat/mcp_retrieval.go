package chat

import (
	"context"
	"strings"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/reliability"
)

// trustedVerifierMCPCapabilities builds dispatch closures only for capabilities
// classified by the server operator and explicitly allowed in this turn. Each
// closure rechecks the live grant, server, tool metadata and policy before use.
func (s *Service) trustedVerifierMCPCapabilities(ctx context.Context, actor authz.Principal, activeConnectorID string, projectAllowedServers []string, selected map[string]allowedToolSpec) []TrustedReadOnlyMCPCapability {
	if s == nil || s.MCPStore.DB == nil || len(s.VerifierMCPReadTools) == 0 {
		return nil
	}
	var caps []TrustedReadOnlyMCPCapability
	for alias, action := range s.VerifierMCPReadTools {
		initial, ok := selected[alias]
		if !ok || initial.ServerID == BuiltinServerID || !strings.EqualFold(initial.Policy, "allow") {
			continue
		}
		fresh, ok := s.authorizedVerifierMCP(ctx, actor, activeConnectorID, projectAllowedServers, alias, initial)
		if !ok {
			continue
		}
		aliasCopy, selectedCopy := alias, initial
		caps = append(caps, TrustedReadOnlyMCPCapability{
			ServerID: fresh.ServerID, ToolName: fresh.ToolName,
			ConnectorID: fresh.ConnectorID, Action: action,
			Invoke: func(ctx context.Context, args map[string]any) (string, error) {
				current, allowed := s.authorizedVerifierMCP(ctx, actor, activeConnectorID, projectAllowedServers, aliasCopy, selectedCopy)
				if !allowed {
					return "", reliability.NewError(reliability.ErrCodeAuthDenied, "verifier MCP grant no longer permits retrieval")
				}
				return s.invokeMCPTool(ctx, actor, current, args)
			},
		})
	}
	return caps
}

func (s *Service) authorizedVerifierMCP(ctx context.Context, actor authz.Principal, activeConnectorID string, projectAllowedServers []string, alias string, selected allowedToolSpec) (allowedToolSpec, bool) {
	if s.MCPStore.DB == nil || !strings.EqualFold(selected.Policy, "allow") || selected.ServerID == BuiltinServerID {
		return allowedToolSpec{}, false
	}
	_, current := s.resolveAllowedMCPTools(ctx, actor.UserID, activeConnectorID, []allowedToolSpec{selected}, projectAllowedServers)
	fresh, ok := current[alias]
	if !ok || !strings.EqualFold(fresh.Policy, "allow") {
		return allowedToolSpec{}, false
	}
	tool, toolErr := s.MCPStore.GetTool(ctx, fresh.ConnectorID, fresh.ServerID, fresh.ToolName)
	policy, policyErr := s.MCPStore.GetToolPolicy(ctx, fresh.ConnectorID, fresh.ServerID, fresh.ToolName)
	if toolErr != nil || policyErr != nil || tool == nil || policy == nil || !policy.Allowed || policy.RequireConfirmation || !tool.ReadOnlyHint || tool.RequireConfirmation || tool.DestructiveHint {
		return allowedToolSpec{}, false
	}
	return fresh, true
}
