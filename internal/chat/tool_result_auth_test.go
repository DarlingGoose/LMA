package chat

import (
	"context"
	"errors"
	"testing"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/mcp"
)

type artifactGrantStore struct {
	server *mcp.RegisteredServer
	grant  *mcp.ToolGrant
	policy *mcp.ToolPolicy
	tools  []mcp.RegisteredTool
}

func (s *artifactGrantStore) GetServer(context.Context, string, string) (*mcp.RegisteredServer, error) {
	return s.server, nil
}
func (s *artifactGrantStore) ListServerTools(context.Context, string, string) ([]mcp.RegisteredTool, error) {
	return s.tools, nil
}
func (s *artifactGrantStore) GetToolPolicy(context.Context, string, string, string) (*mcp.ToolPolicy, error) {
	return s.policy, nil
}
func (s *artifactGrantStore) FindActiveGrant(context.Context, string, string, string, ...string) (*mcp.ToolGrant, error) {
	return s.grant, nil
}

type artifactShare struct{ allowed bool }

func (s artifactShare) AllowedShare(context.Context, string, string, string, authz.Action, bool) (bool, error) {
	return s.allowed, nil
}

func TestToolResultAuthorizationFollowsCurrentGrantAndPolicy(t *testing.T) {
	ctx := context.Background()
	artifact := datastore.ToolOutputArtifact{ConnectorID: "device", ServerID: "cider", ToolName: "search_songs"}
	store := &artifactGrantStore{
		server: &mcp.RegisteredServer{OwnerUserID: "owner", Enabled: true},
		tools:  []mcp.RegisteredTool{{Name: "search_songs", SchemaHash: "schema-v1"}},
		grant:  &mcp.ToolGrant{SchemaHash: "schema-v1"},
	}
	policy := authz.Policy{Shares: artifactShare{allowed: true}}
	if err := authorizeRemoteToolResult(ctx, store, policy, "member", artifact); err != nil {
		t.Fatal(err)
	}
	store.grant = nil // revoked or expired grants are absent from FindActiveGrant
	if err := authorizeRemoteToolResult(ctx, store, policy, "member", artifact); !errors.Is(err, authz.ErrForbidden) {
		t.Fatalf("revoked grant allowed: %v", err)
	}
	store.grant = &mcp.ToolGrant{SchemaHash: "old-schema"}
	if err := authorizeRemoteToolResult(ctx, store, policy, "member", artifact); !errors.Is(err, authz.ErrForbidden) {
		t.Fatalf("stale-schema grant allowed: %v", err)
	}
	store.grant = &mcp.ToolGrant{SchemaHash: "schema-v1"}
	store.policy = &mcp.ToolPolicy{Allowed: false}
	if err := authorizeRemoteToolResult(ctx, store, policy, "member", artifact); !errors.Is(err, authz.ErrForbidden) {
		t.Fatalf("disabled tool allowed: %v", err)
	}
	store.policy = nil
	policy.Shares = artifactShare{allowed: false}
	if err := authorizeRemoteToolResult(ctx, store, policy, "member", artifact); !errors.Is(err, authz.ErrForbidden) {
		t.Fatalf("revoked connector share allowed: %v", err)
	}
}
