package apiserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/models"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/shares"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/workflow"
	workflowapi "github.com/DarlingGoose/lma/internal/workflow/api"
	"github.com/DarlingGoose/lma/internal/workflow/artifact"
	"github.com/DarlingGoose/lma/internal/workflow/broker"
	"github.com/DarlingGoose/lma/internal/workflow/events"
	"github.com/DarlingGoose/lma/internal/workflow/recovery"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	wfstore "github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workspace"
	"github.com/DarlingGoose/mserve"
)

type workAuthContext struct {
	actorID          string
	scopeID          string
	projectID        string
	allowCrossDevice bool
}

func (a workAuthContext) ActorID() string        { return a.actorID }
func (a workAuthContext) ScopeID() string        { return a.scopeID }
func (a workAuthContext) AllowCrossDevice() bool { return a.allowCrossDevice }
func (a workAuthContext) Opaque() any            { return a }

var _ reliability.AuthContext = workAuthContext{}

type workAuthenticator struct {
	sessionUser func(*http.Request) (*session.UserSessionData, error)
	workspaces  workspace.Store
	dataSvc     datastore.Service
}

func isWorkMutationAction(action string) bool {
	switch action {
	case "runs:create", "runs:pause", "runs:resume", "runs:cancel", "runs:control", "runs:approve",
		"approvals:decide", "secrets:create", "secrets:update", "secrets:revoke", "subscriptions:upsert":
		return true
	default:
		return false
	}
}

func (a workAuthenticator) AuthenticateProject(r *http.Request, projectID, action string) (workflowapi.AuthenticatedPrincipal, error) {
	if a.sessionUser == nil {
		return workflowapi.AuthenticatedPrincipal{}, workflow.NewError(workflow.ErrCodeUnauthorized, "authentication required")
	}
	ses, err := a.sessionUser(r)
	if err != nil || ses == nil || ses.UserID == "" {
		return workflowapi.AuthenticatedPrincipal{}, workflow.NewError(workflow.ErrCodeUnauthorized, "authentication required")
	}
	acc, err := a.workspaces.CheckProjectAccess(r.Context(), ses.UserID, projectID)
	if err != nil {
		if errors.Is(err, workspace.ErrForbidden) || errors.Is(err, workspace.ErrNotFound) {
			return workflowapi.AuthenticatedPrincipal{}, workflow.NewError(workflow.ErrCodeForbidden, "project access denied")
		}
		return workflowapi.AuthenticatedPrincipal{}, workflow.WrapError(workflow.ErrCodeInternal, "project access check failed", err)
	}
	if isWorkMutationAction(action) && !acc.CanWrite {
		return workflowapi.AuthenticatedPrincipal{}, workflow.NewError(workflow.ErrCodeForbidden, "project is read-only or archived")
	}

	storageMode := workflow.StorageModeHosted
	connectorID := ""
	switch {
	case acc.Project.StorageMode == workspace.StorageLocal:
		storageMode = workflow.StorageModeLocal
		connectorID = acc.Project.StorageConnectorID
	case acc.Workspace.Kind == workspace.KindShared:
		storageMode = workflow.StorageModeHosted
	case a.dataSvc.Hosted.DB != nil:
		if pref, err := a.dataSvc.Hosted.GetStoragePreference(r.Context(), ses.UserID); err == nil && pref.Mode == datastore.ModeLocal {
			storageMode = workflow.StorageModeLocal
			connectorID = pref.ConnectorID
		}
	}

	return workflowapi.AuthenticatedPrincipal{
		PrincipalID:   ses.UserID,
		PrincipalKind: workflow.PrincipalBrowser,
		WorkspaceID:   acc.Workspace.ID,
		StorageMode:   storageMode,
		ConnectorID:   connectorID,
		AuthContext: workAuthContext{
			actorID:   ses.UserID,
			scopeID:   acc.Workspace.ID,
			projectID: projectID,
		},
	}, nil
}

func buildWorkService(
	ctx context.Context,
	db *sql.DB,
	cfg Config,
	workspaces workspace.Store,
	dataSvc datastore.Service,
	sessionUser func(*http.Request) (*session.UserSessionData, error),
	hub *tunnel.Hub,
	policy *authz.Policy,
	shareSvc shares.Service,
) (*workflowapi.Service, *workRuntime, error) {
	if err := wfstore.MigrateSQL(ctx, db); err != nil {
		return nil, nil, fmt.Errorf("migrate workflow tables: %w", err)
	}
	if err := security.MigrateSQLBudget(ctx, db); err != nil {
		return nil, nil, fmt.Errorf("migrate workflow budgets: %w", err)
	}
	if err := security.MigrateSQLApprovals(ctx, db); err != nil {
		return nil, nil, fmt.Errorf("migrate workflow approvals: %w", err)
	}
	if err := security.MigrateSQLMutations(ctx, db); err != nil {
		return nil, nil, fmt.Errorf("migrate workflow mutations: %w", err)
	}
	st := &wfstore.SQLStore{DB: db}
	approvals := security.NewSQLApprovalStore(db, nil)
	mutations := security.NewSQLMutationLedger(db, nil)
	budgets := security.NewDurableBudgetLedger(nil)
	artSvc, err := artifact.NewService(st, budgets, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize workflow artifacts: %w", err)
	}
	lifecycle, err := recovery.NewLifecycleController(recovery.ControllerConfig{
		Store:     st,
		Approvals: approvals,
		Budgets:   budgets,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("initialize workflow lifecycle: %w", err)
	}
	vaultKey := sha256.Sum256([]byte("lma-workflow-vault:" + cfg.SessionSecret))
	kr, err := broker.NewKeyRing("v1", vaultKey[:])
	if err != nil {
		return nil, nil, fmt.Errorf("initialize workflow vault keyring: %w", err)
	}
	vault, err := broker.NewSecretVault(kr, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize workflow secret vault: %w", err)
	}
	webhooks := events.NewWebhookReceiver(st, nil)
	runtime := &workRuntime{db: db, store: st, connectors: tunnel.Store{DB: db}, models: models.Store{DB: db}, hub: hub, policy: policy, workspaces: workspaces, shares: shareSvc, lifecycle: lifecycle, budgets: budgets, budgetDB: &security.SQLBudgetAccountant{DB: db}, approvals: approvals, mutations: mutations, active: map[string]bool{}}

	return workflowapi.NewService(workflowapi.ServiceConfig{
		Enabled:         cfg.WorkEnabled,
		GlobalReadiness: runtime.globalReadiness,
		Readiness: func(ctx context.Context, projectID string, principal workflowapi.AuthenticatedPrincipal) error {
			if principal.StorageMode == workflow.StorageModeLocal {
				return workflow.NewError(workflow.ErrCodeStorageOffline, "local workflow storage is not connected to the server runner")
			}
			return runtime.readiness(ctx, projectID, principal.PrincipalID)
		},
		Dispatch:    runtime.dispatch,
		BudgetUsage: runtime.budgetDB.Usage,
		Store:       st,
		Artifacts:   artSvc,
		Lifecycle:   lifecycle,
		Approvals:   approvals,
		Mutations:   mutations,
		Budgets:     budgets,
		Vault:       vault,
		Webhooks:    webhooks,
		Auth: workAuthenticator{
			sessionUser: sessionUser,
			workspaces:  workspaces,
			dataSvc:     dataSvc,
		},
	}), runtime, nil
}

func workEndpoints(workSvc *workflowapi.Service) []*mserve.Endpoint {
	return []*mserve.Endpoint{
		{Path: "/v1/work/capabilities", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Public: true}, Handler: workSvc.HandleCapabilities},
		{Path: "/v1/projects/{projectId}/runs", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleListRuns},
		{Path: "/v1/projects/{projectId}/runs", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleCreateRun},
		{Path: "/v1/projects/{projectId}/runs/{runId}", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleGetRun},
		{Path: "/v1/projects/{projectId}/runs/{runId}/tasks", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleListTasks},
		{Path: "/v1/projects/{projectId}/runs/{runId}/events", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleEventsSSE},
		{Path: "/v1/projects/{projectId}/runs/{runId}/pause", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandlePauseRun},
		{Path: "/v1/projects/{projectId}/runs/{runId}/resume", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleResumeRun},
		{Path: "/v1/projects/{projectId}/runs/{runId}/cancel", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleCancelRun},
		{Path: "/v1/projects/{projectId}/runs/{runId}/approvals/{approvalId}", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleApprovalDecision},
		{Path: "/v1/projects/{projectId}/runs/{runId}/mutations/{opId}/reconcile", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleMutationReconcile},
		{Path: "/v1/projects/{projectId}/runs/{runId}/artifacts/{artifactId}/content", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleDownloadArtifact},
		{Path: "/v1/projects/{projectId}/templates/validate", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleValidateTemplate},
		{Path: "/v1/projects/{projectId}/secrets", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleListSecrets},
		{Path: "/v1/projects/{projectId}/secrets", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleCreateSecret},
		{Path: "/v1/projects/{projectId}/secrets/github-repositories", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleListGitHubRepositories},
		{Path: "/v1/projects/{projectId}/secrets/{secretId}", Methods: []string{http.MethodDelete}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleRevokeSecret},
		{Path: "/v1/projects/{projectId}/secrets/{secretId}", Methods: []string{http.MethodPut}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleUpdateSecret},
		{Path: "/v1/projects/{projectId}/event-subscriptions", Methods: []string{http.MethodGet}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleListEventSubscriptions},
		{Path: "/v1/projects/{projectId}/event-subscriptions", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Authenticated: true}, Handler: workSvc.HandleUpsertEventSubscription},
		{Path: "/v1/webhooks/github/{subscriptionId}", Methods: []string{http.MethodPost}, Access: mserve.AccessPolicy{Public: true}, Handler: workSvc.HandleGitHubWebhook},
	}
}
