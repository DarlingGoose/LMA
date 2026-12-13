package chat

import (
	"context"
	"errors"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/mcp"
)

type toolResultAuthorizationStore interface {
	GetServer(context.Context, string, string) (*mcp.RegisteredServer, error)
	ListServerTools(context.Context, string, string) ([]mcp.RegisteredTool, error)
	GetToolPolicy(context.Context, string, string, string) (*mcp.ToolPolicy, error)
	FindActiveGrant(context.Context, string, string, string, ...string) (*mcp.ToolGrant, error)
}

// Legacy artifacts predate source columns. Recover provenance from the saved
// tool receipt when possible so revocation also applies to those responses.
func (s *Service) authorizeStoredToolResultArtifact(ctx context.Context, backend datastore.Backend, userID string, artifact datastore.ToolOutputArtifact) error {
	if artifact.ConnectorID == "" && artifact.CallID != "" {
		messages, err := backend.ListMessages(ctx, artifact.ProjectID, artifact.ConversationID)
		if err != nil {
			return err
		}
		for _, message := range messages {
			for _, call := range message.ToolCalls {
				if call.CallID != artifact.CallID || call.ConnectorID == "" {
					continue
				}
				if artifact.ConnectorID != "" && (artifact.ConnectorID != call.ConnectorID || artifact.ServerID != call.ServerID || artifact.ToolName != call.ToolName) {
					return authz.ErrForbidden
				}
				artifact.ConnectorID, artifact.ServerID, artifact.ToolName = call.ConnectorID, call.ServerID, call.ToolName
			}
		}
	}
	return s.authorizeToolResultArtifact(ctx, userID, artifact)
}

// authorizeToolResultArtifact repeats the source connector and tool checks
// before exposing a stored response. Older artifacts without source metadata
// remain limited to their conversation owner by the caller.
func (s *Service) authorizeToolResultArtifact(ctx context.Context, userID string, artifact datastore.ToolOutputArtifact) error {
	if artifact.ConnectorID == "" {
		return nil
	}
	if artifact.ServerID == "" || artifact.ToolName == "" || s.MCPStore.DB == nil {
		return authz.ErrForbidden
	}
	access, err := s.Workspaces.CheckProjectAccess(ctx, userID, artifact.ProjectID)
	if err != nil {
		return err
	}
	if !access.Project.IsMCPServerAllowed(artifact.ServerID) {
		return authz.ErrForbidden
	}
	return authorizeRemoteToolResult(ctx, s.MCPStore, s.Policy, userID, artifact)
}

func authorizeRemoteToolResult(ctx context.Context, store toolResultAuthorizationStore, policy authz.Policy, userID string, artifact datastore.ToolOutputArtifact) error {
	srv, err := store.GetServer(ctx, artifact.ConnectorID, artifact.ServerID)
	if err != nil {
		return err
	}
	if srv == nil || !srv.Enabled {
		return authz.ErrForbidden
	}
	if err := policy.Check(ctx, authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID},
		authz.Resource{ScopeKind: authz.UserScope, ScopeID: srv.OwnerUserID, ConnectorID: artifact.ConnectorID}, authz.MCPCall); err != nil {
		return err
	}
	tools, err := store.ListServerTools(ctx, artifact.ConnectorID, artifact.ServerID)
	if err != nil {
		return err
	}
	var schemaHash string
	found := false
	for _, tool := range tools {
		if tool.Name == artifact.ToolName {
			found = true
			schemaHash = tool.SchemaHash
			break
		}
	}
	if !found {
		return authz.ErrForbidden
	}
	toolPolicy, err := store.GetToolPolicy(ctx, artifact.ConnectorID, artifact.ServerID, artifact.ToolName)
	if err != nil {
		return err
	}
	if toolPolicy != nil && !toolPolicy.Allowed {
		return authz.ErrForbidden
	}
	if srv.OwnerUserID != userID {
		grant, err := store.FindActiveGrant(ctx, artifact.ConnectorID, artifact.ServerID, artifact.ToolName, "user:"+userID)
		if err != nil {
			return err
		}
		if grant == nil || (grant.SchemaHash != "" && grant.SchemaHash != schemaHash) {
			return authz.ErrForbidden
		}
	}
	return nil
}

func artifactAccessError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, authz.ErrForbidden) {
		return datastore.ErrNotFound
	}
	return err
}
