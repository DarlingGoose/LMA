package authz

import (
	"context"
	"errors"
)

// Action names are the LMA capabilities used by API handlers and RBAC grants.
type Action string

const (
	ConnectorRegister Action = "connector.register"
	ConnectorConnect  Action = "connector.connect"
	ConnectorRead     Action = "connector.read"
	ConnectorRevoke   Action = "connector.revoke"
	ModelUse          Action = "model.use"
	ModelManage       Action = "model.manage"
	MCPPublish        Action = "mcp.publish"
	MCPRead           Action = "mcp.read"
	MCPCall           Action = "mcp.call"
	MCPGrant          Action = "mcp.grant"
	FilesRead         Action = "files.read"
	FilesWrite        Action = "files.write"
	FilesDelete       Action = "files.delete"
	FilesExecute      Action = "files.execute"
	FilesAudit        Action = "files.audit"
	ChatRead          Action = "chat.read"
	ChatWrite         Action = "chat.write"
	AuditRead         Action = "audit.read"
	WorkspaceManage   Action = "workspace.manage"
	ShareRead         Action = "share.read"
	ShareManage       Action = "share.manage"
	AppRegister       Action = "app.register"
	AppAuthorize      Action = "app.authorize"
	AppRevoke         Action = "app.revoke"
	InviteManage      Action = "invite.manage"
	CodingWorkspace   Action = "coding.workspace"
	SpeechTranscribe  Action = "speech.transcribe"
	SpeechSynthesize  Action = "speech.synthesize"
)

var actions = map[Action]struct{}{
	ConnectorRegister: {}, ConnectorConnect: {}, ConnectorRead: {}, ConnectorRevoke: {},
	ModelUse: {}, ModelManage: {}, MCPPublish: {}, MCPRead: {}, MCPCall: {}, MCPGrant: {},
	FilesRead: {}, FilesWrite: {}, FilesDelete: {}, FilesExecute: {}, FilesAudit: {},
	ChatRead: {}, ChatWrite: {}, AuditRead: {}, WorkspaceManage: {},
	ShareRead: {}, ShareManage: {}, AppRegister: {}, AppAuthorize: {}, AppRevoke: {},
	InviteManage: {}, CodingWorkspace: {}, SpeechTranscribe: {}, SpeechSynthesize: {},
}

// shareableActions are the only capabilities an owner may delegate via a
// recipient share. Connector management, device credentials, shares, apps,
// chats, and audit logs are never delegated by sharing a connector.
var shareableActions = map[Action]struct{}{
	ConnectorRead: {},
	ModelUse:      {},
	ModelManage:   {},
	MCPRead:       {},
	MCPCall:       {},
	FilesRead:     {},
	FilesWrite:    {},
	FilesDelete:   {},
	FilesExecute:  {},
}

// appDelegatableActions are the only capabilities an external app principal
// may exercise with an explicit user grant.
var appDelegatableActions = map[Action]struct{}{
	ConnectorRead: {},
	ModelUse:      {},
	MCPRead:       {},
	MCPCall:       {},
	FilesRead:     {},
	FilesWrite:    {},
	FilesDelete:   {},
	FilesExecute:  {},
	ChatRead:      {},
	ChatWrite:     {},
}

type PrincipalKind string

const (
	BrowserPrincipal   PrincipalKind = "browser"
	ConnectorPrincipal PrincipalKind = "connector"
	AppPrincipal       PrincipalKind = "app"
	GatewayPrincipal   PrincipalKind = "gateway"
)

// Principal is supplied only after session, connector-token, or app-token authentication.
type Principal struct {
	Kind        PrincipalKind
	UserID      string
	ConnectorID string
	AppID       string
}

type ScopeKind string

const (
	UserScope      ScopeKind = "user"
	WorkspaceScope ScopeKind = "workspace"
	PlatformScope  ScopeKind = "platform"
)

const PlatformScopeID = "__platform__"

// Resource identifies the requested object and its effective ownership scope.
// ConnectorID is required for a connector token to connect to its own tunnel,
// and for share/app checks targeting a specific connector.
type Resource struct {
	ScopeKind   ScopeKind
	ScopeID     string
	ConnectorID string
}

var (
	ErrUnauthenticated = errors.New("unauthenticated")
	ErrForbidden       = errors.New("forbidden")
	ErrInvalidResource = errors.New("invalid resource scope or action")
)

// GrantChecker is implemented by the RBAC-backed workspace/platform grant store.
// User-owned resources are private to their owner; workspace and platform access
// are always checked against an explicit action grant.
type GrantChecker interface {
	Allowed(ctx context.Context, userID string, scopeKind ScopeKind, scopeID string, action Action) (bool, error)
}

// ShareChecker checks recipient share grants issued by a connector owner.
// When viaApp is true, the share must also explicitly permit external app use
// for the requested action.
type ShareChecker interface {
	AllowedShare(ctx context.Context, recipientUserID, ownerUserID, connectorID string, action Action, viaApp bool) (bool, error)
}

// AppGrantChecker checks whether a user explicitly authorized an external app
// to exercise an action on a connector (or scope).
type AppGrantChecker interface {
	AllowedApp(ctx context.Context, userID, appID, connectorID string, action Action) (bool, error)
}

type Policy struct {
	Grants    GrantChecker
	Shares    ShareChecker
	AppGrants AppGrantChecker
}

// Check denies unrecognized actions and unknown or incomplete scopes.
// Connector ownership, recipient shares, external app grants, and workspace/platform
// RBAC grants are enforced as separate authorization layers.
func (p Policy) Check(ctx context.Context, principal Principal, resource Resource, action Action) error {
	if principal.UserID == "" || principal.Kind == "" {
		return ErrUnauthenticated
	}
	if _, ok := actions[action]; !ok || resource.ScopeID == "" {
		return ErrInvalidResource
	}
	if resource.ScopeKind != UserScope && resource.ScopeKind != WorkspaceScope && resource.ScopeKind != PlatformScope {
		return ErrInvalidResource
	}
	switch principal.Kind {
	case ConnectorPrincipal:
		// A CLI device token can only establish its own tunnel, never act as a user or app.
		if action == ConnectorConnect && principal.ConnectorID != "" && principal.ConnectorID == resource.ConnectorID && resource.ScopeKind == UserScope && principal.UserID == resource.ScopeID {
			return nil
		}
		return ErrForbidden

	case AppPrincipal:
		if principal.AppID == "" {
			return ErrUnauthenticated
		}
		if _, ok := appDelegatableActions[action]; !ok {
			return ErrForbidden
		}
		if p.AppGrants == nil {
			return ErrForbidden
		}
		appAllowed, err := p.AppGrants.AllowedApp(ctx, principal.UserID, principal.AppID, resource.ConnectorID, action)
		if err != nil {
			return err
		}
		if !appAllowed {
			return ErrForbidden
		}
		switch resource.ScopeKind {
		case UserScope:
			if principal.UserID == resource.ScopeID {
				return nil
			}
			// App accessing a connector shared by another owner requires an explicit share with allow_app_use.
			if resource.ConnectorID == "" || p.Shares == nil {
				return ErrForbidden
			}
			if _, ok := shareableActions[action]; !ok {
				return ErrForbidden
			}
			shared, err := p.Shares.AllowedShare(ctx, principal.UserID, resource.ScopeID, resource.ConnectorID, action, true)
			if err != nil {
				return err
			}
			if !shared {
				return ErrForbidden
			}
			return nil
		case WorkspaceScope:
			if p.Grants == nil {
				return ErrForbidden
			}
			allowed, err := p.Grants.Allowed(ctx, principal.UserID, resource.ScopeKind, resource.ScopeID, action)
			if err != nil {
				return err
			}
			if !allowed {
				return ErrForbidden
			}
			return nil
		default:
			return ErrForbidden
		}

	case GatewayPrincipal:
		// A local MCP gateway (lma mcp serve) may only discover and invoke
		// authorized remote MCP tools, never manage grants, connectors, or
		// non-MCP resources.
		if action != MCPRead && action != MCPCall {
			return ErrForbidden
		}
		switch resource.ScopeKind {
		case UserScope:
			if principal.UserID == resource.ScopeID {
				return nil
			}
			if resource.ConnectorID != "" && p.Shares != nil {
				shared, err := p.Shares.AllowedShare(ctx, principal.UserID, resource.ScopeID, resource.ConnectorID, action, false)
				if err != nil {
					return err
				}
				if shared {
					return nil
				}
			}
			return ErrForbidden
		case WorkspaceScope:
			if p.Grants == nil {
				return ErrForbidden
			}
			allowed, err := p.Grants.Allowed(ctx, principal.UserID, resource.ScopeKind, resource.ScopeID, action)
			if err != nil {
				return err
			}
			if !allowed {
				return ErrForbidden
			}
			return nil
		default:
			return ErrForbidden
		}

	case BrowserPrincipal:
		switch resource.ScopeKind {
		case UserScope:
			if principal.UserID == resource.ScopeID {
				return nil
			}
			if resource.ConnectorID != "" && p.Shares != nil {
				if _, ok := shareableActions[action]; ok {
					shared, err := p.Shares.AllowedShare(ctx, principal.UserID, resource.ScopeID, resource.ConnectorID, action, false)
					if err != nil {
						return err
					}
					if shared {
						return nil
					}
				}
			}
			return ErrForbidden
		case WorkspaceScope, PlatformScope:
			if p.Grants == nil {
				return ErrForbidden
			}
			allowed, err := p.Grants.Allowed(ctx, principal.UserID, resource.ScopeKind, resource.ScopeID, action)
			if err != nil {
				return err
			}
			if !allowed {
				return ErrForbidden
			}
			return nil
		default:
			return ErrInvalidResource
		}

	default:
		return ErrForbidden
	}
}
