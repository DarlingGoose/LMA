package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/DarlingGoose/rbac"
)

type fakeGrants struct {
	allowed map[Action]bool
}

func (f fakeGrants) Allowed(_ context.Context, _ string, _ ScopeKind, _ string, action Action) (bool, error) {
	return f.allowed[action], nil
}

type fakeShares struct {
	allowed    map[Action]bool
	allowAppOK map[Action]bool
}

func (f fakeShares) AllowedShare(_ context.Context, _, _, _ string, action Action, viaApp bool) (bool, error) {
	if viaApp {
		return f.allowed[action] && f.allowAppOK[action], nil
	}
	return f.allowed[action], nil
}

type fakeAppGrants struct {
	allowed map[Action]bool
}

func (f fakeAppGrants) AllowedApp(_ context.Context, _, _, _ string, action Action) (bool, error) {
	return f.allowed[action], nil
}

func TestUserScopeIsolation(t *testing.T) {
	p := Policy{}
	self := Principal{Kind: BrowserPrincipal, UserID: "alice"}
	if err := p.Check(context.Background(), self, Resource{ScopeKind: UserScope, ScopeID: "alice"}, ChatRead); err != nil {
		t.Fatalf("owner denied: %v", err)
	}
	for _, action := range []Action{ChatRead, ChatWrite, ModelUse, MCPCall, FilesRead, FilesWrite, FilesExecute, FilesAudit, ConnectorRevoke, ShareManage, AppAuthorize} {
		if err := p.Check(context.Background(), self, Resource{ScopeKind: UserScope, ScopeID: "bob"}, action); !errors.Is(err, ErrForbidden) {
			t.Errorf("cross-user %s: got %v, want forbidden", action, err)
		}
	}
}

func TestWorkspaceAndPlatformRequireExplicitActionGrant(t *testing.T) {
	p := Policy{Grants: fakeGrants{allowed: map[Action]bool{ChatRead: true, AuditRead: true}}}
	alice := Principal{Kind: BrowserPrincipal, UserID: "alice"}
	workspace := Resource{ScopeKind: WorkspaceScope, ScopeID: "team"}
	if err := p.Check(context.Background(), alice, workspace, ChatRead); err != nil {
		t.Fatalf("granted read denied: %v", err)
	}
	for _, action := range []Action{ChatWrite, MCPCall, FilesExecute, WorkspaceManage} {
		if err := p.Check(context.Background(), alice, workspace, action); !errors.Is(err, ErrForbidden) {
			t.Errorf("ungranted %s: got %v, want forbidden", action, err)
		}
	}
	platform := Resource{ScopeKind: PlatformScope, ScopeID: PlatformScopeID}
	if err := p.Check(context.Background(), alice, platform, AuditRead); err != nil {
		t.Fatalf("granted platform audit read denied: %v", err)
	}
	if err := p.Check(context.Background(), alice, platform, AppRegister); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ungranted platform app.register: got %v, want forbidden", err)
	}
}

func TestConnectorTokenCannotActAsUserOrApp(t *testing.T) {
	p := Policy{
		Grants:    fakeGrants{allowed: map[Action]bool{ChatRead: true, ModelUse: true}},
		Shares:    fakeShares{allowed: map[Action]bool{ModelUse: true}, allowAppOK: map[Action]bool{ModelUse: true}},
		AppGrants: fakeAppGrants{allowed: map[Action]bool{ModelUse: true}},
	}
	device := Principal{Kind: ConnectorPrincipal, UserID: "alice", ConnectorID: "device-a"}
	self := Resource{ScopeKind: UserScope, ScopeID: "alice", ConnectorID: "device-a"}
	if err := p.Check(context.Background(), device, self, ConnectorConnect); err != nil {
		t.Fatalf("own connector denied: %v", err)
	}
	for _, tc := range []struct {
		resource Resource
		action   Action
	}{
		{self, ChatRead},
		{self, ModelUse},
		{self, ConnectorRevoke},
		{self, ShareManage},
		{Resource{ScopeKind: UserScope, ScopeID: "bob", ConnectorID: "device-a"}, ConnectorConnect},
		{Resource{ScopeKind: UserScope, ScopeID: "alice", ConnectorID: "device-b"}, ConnectorConnect},
		{Resource{ScopeKind: WorkspaceScope, ScopeID: "team", ConnectorID: "device-a"}, ConnectorConnect},
	} {
		if err := p.Check(context.Background(), device, tc.resource, tc.action); !errors.Is(err, ErrForbidden) {
			t.Errorf("connector %s on %+v: got %v, want forbidden", tc.action, tc.resource, err)
		}
	}
}

func TestShareAndAppAuthorizationLayers(t *testing.T) {
	p := Policy{
		Shares: fakeShares{
			allowed:    map[Action]bool{ModelUse: true, MCPCall: true, ConnectorRevoke: true},
			allowAppOK: map[Action]bool{ModelUse: true},
		},
		AppGrants: fakeAppGrants{
			allowed: map[Action]bool{ModelUse: true, MCPCall: true, ConnectorRevoke: true},
		},
	}
	bob := Principal{Kind: BrowserPrincipal, UserID: "bob"}
	aliceConn := Resource{ScopeKind: UserScope, ScopeID: "alice", ConnectorID: "conn-1"}

	// Recipient can use shared model/MCP, but never revoke owner's connector or manage shares.
	if err := p.Check(context.Background(), bob, aliceConn, ModelUse); err != nil {
		t.Fatalf("shared model.use denied: %v", err)
	}
	if err := p.Check(context.Background(), bob, aliceConn, MCPCall); err != nil {
		t.Fatalf("shared mcp.call denied: %v", err)
	}
	if err := p.Check(context.Background(), bob, aliceConn, ConnectorRevoke); !errors.Is(err, ErrForbidden) {
		t.Fatalf("shared connector.revoke: got %v, want forbidden", err)
	}

	// External app acting for bob on alice's connector requires BOTH app grant and share allow_app_use.
	bobApp := Principal{Kind: AppPrincipal, UserID: "bob", AppID: "jpn-learning"}
	if err := p.Check(context.Background(), bobApp, aliceConn, ModelUse); err != nil {
		t.Fatalf("app model.use on shared connector denied: %v", err)
	}
	if err := p.Check(context.Background(), bobApp, aliceConn, MCPCall); !errors.Is(err, ErrForbidden) {
		t.Fatalf("app mcp.call without allow_app_use: got %v, want forbidden", err)
	}
	if err := p.Check(context.Background(), bobApp, aliceConn, ConnectorRevoke); !errors.Is(err, ErrForbidden) {
		t.Fatalf("app connector.revoke: got %v, want forbidden", err)
	}

	// App acting for alice on her own connector needs only app grant (not a share).
	aliceApp := Principal{Kind: AppPrincipal, UserID: "alice", AppID: "jpn-learning"}
	if err := p.Check(context.Background(), aliceApp, aliceConn, MCPCall); err != nil {
		t.Fatalf("owner app mcp.call denied: %v", err)
	}
	if err := p.Check(context.Background(), aliceApp, aliceConn, FilesRead); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ungranted app files.read: got %v, want forbidden", err)
	}
}

func TestGatewayPrincipalLeastPrivilege(t *testing.T) {
	p := Policy{
		Grants: fakeGrants{allowed: map[Action]bool{MCPRead: true, MCPCall: true}},
		Shares: fakeShares{allowed: map[Action]bool{MCPRead: true, MCPCall: true}},
	}
	gw := Principal{Kind: GatewayPrincipal, UserID: "alice", ConnectorID: "dev-1"}
	own := Resource{ScopeKind: UserScope, ScopeID: "alice", ConnectorID: "dev-2"}
	shared := Resource{ScopeKind: UserScope, ScopeID: "bob", ConnectorID: "bob-dev"}
	ws := Resource{ScopeKind: WorkspaceScope, ScopeID: "team-1"}

	for _, res := range []Resource{own, shared, ws} {
		for _, act := range []Action{MCPRead, MCPCall} {
			if err := p.Check(context.Background(), gw, res, act); err != nil {
				t.Errorf("gateway %s on %+v denied: %v", act, res, err)
			}
		}
	}
	for _, tc := range []struct {
		res Resource
		act Action
	}{
		{own, ConnectorConnect},
		{own, ConnectorRevoke},
		{own, MCPGrant},
		{own, ModelUse},
		{own, FilesRead},
		{own, AuditRead},
		{own, ChatRead},
		{Resource{ScopeKind: PlatformScope, ScopeID: PlatformScopeID}, MCPRead},
		{Resource{ScopeKind: UserScope, ScopeID: "bob"}, MCPCall}, // no connectorID
	} {
		if err := p.Check(context.Background(), gw, tc.res, tc.act); !errors.Is(err, ErrForbidden) {
			t.Errorf("gateway %s on %+v: got %v, want forbidden", tc.act, tc.res, err)
		}
	}
}

type fakeRBAC struct {
	last rbac.CheckRequest
	ok   bool
}

func (f *fakeRBAC) Check(_ context.Context, req rbac.CheckRequest) (bool, error) {
	f.last = req
	return f.ok, nil
}

func TestRBACGrantCheckerAdapter(t *testing.T) {
	stub := &fakeRBAC{ok: true}
	checker := RBACGrantChecker{Manager: stub}
	ok, err := checker.Allowed(context.Background(), "alice", PlatformScope, PlatformScopeID, AuditRead)
	if err != nil || !ok {
		t.Fatalf("Allowed() = %t, %v", ok, err)
	}
	if stub.last.UserID != "alice" || stub.last.ResourceType != "platform" || stub.last.ResourceID != PlatformScopeID || stub.last.Action != rbac.Action(AuditRead) {
		t.Fatalf("unexpected RBAC CheckRequest: %+v", stub.last)
	}
}

func TestInvalidScopeAndActionAreDenied(t *testing.T) {
	p := Policy{}
	alice := Principal{Kind: BrowserPrincipal, UserID: "alice"}
	for _, tc := range []struct {
		resource Resource
		action   Action
	}{
		{Resource{ScopeKind: UserScope, ScopeID: "alice"}, "unknown"},
		{Resource{ScopeKind: "", ScopeID: "alice"}, ChatRead},
		{Resource{ScopeKind: UserScope}, ChatRead},
	} {
		if err := p.Check(context.Background(), alice, tc.resource, tc.action); !errors.Is(err, ErrInvalidResource) {
			t.Errorf("check %+v %s: got %v, want invalid resource", tc.resource, tc.action, err)
		}
	}
	if err := p.Check(context.Background(), Principal{}, Resource{ScopeKind: UserScope, ScopeID: "alice"}, ChatRead); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("anonymous access: got %v, want unauthenticated", err)
	}
	if err := p.Check(context.Background(), Principal{Kind: AppPrincipal, UserID: "alice"}, Resource{ScopeKind: UserScope, ScopeID: "alice"}, ModelUse); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("app without AppID: got %v, want unauthenticated", err)
	}
}
