package mcp

import (
	"errors"
	"net/http"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
)

var ErrReadOnlyAuthorization = errors.New(
	"read-only tool authorization denied",
)

// AuthorizeReadOnlyTool checks current execution permissions
// without executing a tool, consuming approval, refreshing
// credentials, or consuming tool-call rate limits.
//
// The caller must establish sensitive execution context
// server-side when authorizing an internal-only tool.
func (s Service) AuthorizeReadOnlyTool(
	r *http.Request,
	connectorID string,
	serverID string,
	toolName string,
	expectedSchemaHash string,
) error {
	if connectorID == "" ||
		serverID == "" ||
		toolName == "" {
		return ErrReadOnlyAuthorization
	}

	principal, err := s.requireMCPConsumer(r)
	if err != nil {
		return ErrReadOnlyAuthorization
	}

	ctx := r.Context()

	srv, tool, err := s.resolveServerAndTool(
		ctx,
		principal,
		connectorID,
		serverID,
		toolName,
		authz.MCPCall,
	)
	if err != nil {
		return ErrReadOnlyAuthorization
	}

	if !srv.Enabled ||
		!srv.Healthy ||
		srv.DeletedAt != nil ||
		!tool.ReadOnlyHint ||
		tool.DestructiveHint ||
		tool.RequireConfirmation {
		return ErrReadOnlyAuthorization
	}

	now := time.Now().UTC()

	conn, err := s.Connectors.GetConnector(
		ctx,
		srv.ConnectorID,
	)

	if err != nil ||
		!conn.IsRoutable(now) ||
		!now.Before(srv.LeaseExpiresAt) {
		return ErrReadOnlyAuthorization
	}

	policy, err := s.Store.GetToolPolicy(
		ctx,
		srv.ConnectorID,
		srv.ServerID,
		tool.Name,
	)
	if err != nil {
		return ErrReadOnlyAuthorization
	}

	if policy != nil &&
		(!policy.Allowed || policy.RequireConfirmation) {
		return ErrReadOnlyAuthorization
	}

	grant, err := s.Store.FindActiveGrant(
		ctx,
		srv.ConnectorID,
		srv.ServerID,
		tool.Name,
		"user:"+principal.UserID,
	)
	if err != nil {
		return ErrReadOnlyAuthorization
	}

	if srv.OwnerUserID != principal.UserID &&
		grant == nil {
		return ErrReadOnlyAuthorization
	}

	if grant != nil {
		if grant.RequireConfirmation {
			return ErrReadOnlyAuthorization
		}

		if grant.SchemaHash != "" &&
			grant.SchemaHash != tool.SchemaHash {
			return ErrReadOnlyAuthorization
		}
	}

	if expectedSchemaHash != "" &&
		expectedSchemaHash != tool.SchemaHash {
		return ErrReadOnlyAuthorization
	}

	return nil
}
