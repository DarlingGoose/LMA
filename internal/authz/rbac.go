package authz

import (
	"context"
	"fmt"
	"time"

	"github.com/DarlingGoose/rbac"
)

const (
	RoleWorkspaceOwner       = "lma.workspace.owner"
	RoleWorkspaceMember      = "lma.workspace.member"
	RoleWorkspaceViewer      = "lma.workspace.viewer"
	RolePlatformAuditor      = "lma.platform.auditor"
	RolePlatformAppRegistrar = "lma.platform.app_registrar"
	RolePlatformAdmin        = "lma.platform.admin"
)

type rbacManager interface {
	Check(ctx context.Context, req rbac.CheckRequest) (bool, error)
}

// RBACGrantChecker adapts github.com/DarlingGoose/rbac scoped checks to Policy.
type RBACGrantChecker struct {
	Manager rbacManager
}

func (c RBACGrantChecker) Allowed(ctx context.Context, userID string, scopeKind ScopeKind, scopeID string, action Action) (bool, error) {
	if c.Manager == nil {
		return false, nil
	}
	return c.Manager.Check(ctx, rbac.CheckRequest{
		UserID:       userID,
		ResourceType: string(scopeKind),
		ResourceID:   scopeID,
		Action:       rbac.Action(action),
	})
}

type roleSpec struct {
	name        string
	description string
	scope       ScopeKind
	actions     []Action
}

var defaultRoles = []roleSpec{
	{
		name:        RoleWorkspaceOwner,
		description: "Full LMA workspace administration and capability access",
		scope:       WorkspaceScope,
		actions: []Action{
			WorkspaceManage, ConnectorRegister, ConnectorRead, ConnectorRevoke,
			ModelUse, ModelManage, MCPPublish, MCPRead, MCPCall, MCPGrant,
			FilesRead, FilesWrite, FilesDelete, FilesExecute, FilesAudit,
			ChatRead, ChatWrite, AuditRead, ShareRead, ShareManage, AppAuthorize, AppRevoke,
		},
	},
	{
		name:        RoleWorkspaceMember,
		description: "Standard LMA workspace member with model, MCP, file read/write, and chat access",
		scope:       WorkspaceScope,
		actions: []Action{
			ConnectorRead, ModelUse, MCPRead, MCPCall,
			FilesRead, FilesWrite, ChatRead, ChatWrite, ShareRead,
		},
	},
	{
		name:        RoleWorkspaceViewer,
		description: "Read-only LMA workspace member",
		scope:       WorkspaceScope,
		actions:     []Action{ConnectorRead, MCPRead, FilesRead, ChatRead, ShareRead},
	},
	{
		name:        RolePlatformAuditor,
		description: "Read access to platform audit logs",
		scope:       PlatformScope,
		actions:     []Action{AuditRead},
	},
	{
		name:        RolePlatformAppRegistrar,
		description: "Register and manage third-party LMA applications",
		scope:       PlatformScope,
		actions:     []Action{AppRegister},
	},
	{
		name:        RolePlatformAdmin,
		description: "Full LMA platform administration including registration invites, audit logs, and app registration",
		scope:       PlatformScope,
		actions:     []Action{InviteManage, AuditRead, AppRegister},
	},
}

// SeedRBAC idempotently registers LMA-specific roles and permissions in RBAC.
func SeedRBAC(ctx context.Context, manager *rbac.Manager) error {
	if manager == nil {
		return fmt.Errorf("rbac manager is required")
	}
	now := time.Now().Unix()
	for _, spec := range defaultRoles {
		role, err := manager.Roles.GetRoleByName(ctx, spec.name)
		if err != nil || role == nil {
			role = &rbac.Role{
				ID:          spec.name,
				Name:        spec.name,
				Description: spec.description,
				CreatedAt:   now,
			}
			if createErr := manager.CreateRole(ctx, role); createErr != nil {
				role, err = manager.Roles.GetRoleByName(ctx, spec.name)
				if err != nil || role == nil {
					return fmt.Errorf("create role %s: %w", spec.name, createErr)
				}
			}
		}
		for _, act := range spec.actions {
			perm, err := manager.Perms.GetPermissionByResource(ctx, string(spec.scope), rbac.Action(act))
			if err != nil || perm == nil {
				perm = &rbac.Permission{
					ID:        string(spec.scope) + ":" + string(act),
					Resource:  string(spec.scope),
					Action:    rbac.Action(act),
					CreatedAt: now,
				}
				if createErr := manager.CreatePermission(ctx, perm); createErr != nil {
					perm, err = manager.Perms.GetPermissionByResource(ctx, string(spec.scope), rbac.Action(act))
					if err != nil || perm == nil {
						return fmt.Errorf("create permission %s:%s: %w", spec.scope, act, createErr)
					}
				}
			}
			_ = manager.AssignPermissionToRole(ctx, role.ID, perm.ID)
		}
	}
	return nil
}

// GrantRole ensures the user exists in RBAC and assigns the named role in scope.
func GrantRole(ctx context.Context, manager *rbac.Manager, userID, username, roleName string, scope rbac.Scope, assignmentID string) error {
	if manager == nil {
		return fmt.Errorf("rbac manager is required")
	}
	role, err := manager.Roles.GetRoleByName(ctx, roleName)
	if err != nil || role == nil {
		return fmt.Errorf("role %s not found: %w", roleName, err)
	}
	if existing, err := manager.Users.GetUserByID(ctx, userID); err != nil || existing == nil {
		if createErr := manager.CreateUser(ctx, &rbac.User{ID: userID, Username: username, CreatedAt: time.Now().Unix()}); createErr != nil {
			if after, getErr := manager.Users.GetUserByID(ctx, userID); getErr != nil || after == nil {
				return fmt.Errorf("create rbac user %s: %w", userID, createErr)
			}
		}
	}
	return manager.AssignRole(ctx, rbac.RoleAssignment{
		ID:        assignmentID,
		UserID:    userID,
		RoleID:    role.ID,
		Scope:     scope,
		CreatedAt: time.Now().UTC(),
	})
}
