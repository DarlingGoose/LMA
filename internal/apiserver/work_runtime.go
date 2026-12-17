package apiserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/models"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/routing"
	"github.com/DarlingGoose/lma/internal/shares"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
	"github.com/DarlingGoose/lma/internal/workflow/planner"
	"github.com/DarlingGoose/lma/internal/workflow/recovery"
	"github.com/DarlingGoose/lma/internal/workflow/security"
	wfstore "github.com/DarlingGoose/lma/internal/workflow/store"
	"github.com/DarlingGoose/lma/internal/workflow/wreliability"
	"github.com/DarlingGoose/lma/internal/workflow/wrouting"
	"github.com/DarlingGoose/lma/internal/workflow/wscheduler"
	"github.com/DarlingGoose/lma/internal/workspace"
	"github.com/google/uuid"
)

// workRuntime owns background execution. The database is the source of truth;
// the in-memory set only prevents duplicate work within this process.
type workRuntime struct {
	db         *sql.DB
	store      workflow.RunStore
	connectors tunnel.Store
	models     models.Store
	hub        *tunnel.Hub
	policy     *authz.Policy
	workspaces workspace.Store
	shares     shares.Service
	lifecycle  *recovery.LifecycleController
	budgets    *security.DurableBudgetLedger
	budgetDB   *security.SQLBudgetAccountant
	approvals  *security.ApprovalStore
	mutations  *security.MutationLedger
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	active     map[string]bool
	pending    map[string]workflow.Run
	slots      chan struct{}
	wg         sync.WaitGroup
}

func (w *workRuntime) readiness(ctx context.Context, projectID, principalID string) error {
	if w.hub == nil {
		return fmt.Errorf("connector tunnel is unavailable")
	}
	candidates, err := (workCandidates{runtime: w}).ListCandidates(ctx, nil, workflow.Scope{ProjectID: projectID, PrincipalID: principalID})
	if err != nil {
		return fmt.Errorf("cannot inspect model connectors: %w", err)
	}
	for _, c := range candidates {
		if c.Connected && c.Healthy && !c.InferencePaused && len(c.Models) > 0 {
			return nil
		}
	}
	return fmt.Errorf("no online, healthy model connector with an installed model is available for this user")
}

func (w *workRuntime) globalReadiness(ctx context.Context) error {
	if w.hub == nil {
		return fmt.Errorf("connector tunnel is unavailable")
	}
	rows, err := w.db.QueryContext(ctx, `SELECT capabilities_json FROM lma_connectors WHERE connected=1 AND healthy=1 AND draining=0 AND inference_paused=0 AND revoked_at IS NULL AND lease_expires_at>UTC_TIMESTAMP(6) LIMIT 200`)
	if err != nil {
		return fmt.Errorf("connector registry is unavailable")
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var caps tunnel.Capabilities
		if json.Unmarshal([]byte(raw), &caps) == nil && caps.Ollama != nil && caps.Ollama.Healthy && len(caps.Ollama.Models) > 0 {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("connector registry is unavailable")
	}
	return fmt.Errorf("no online model connector with an installed model is available")
}

func (w *workRuntime) availableConnectors(ctx context.Context, userID string) ([]tunnel.ConnectorRecord, error) {
	owned, err := w.connectors.ListByOwner(ctx, userID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(owned))
	for _, c := range owned {
		seen[c.ID] = true
	}
	shared, err := w.shares.Store.ListByRecipient(ctx, userID)
	if err != nil {
		return nil, err
	}
	workspaceShared, err := w.shares.Store.ListWorkspaceDeviceSharesForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(shared)+len(workspaceShared))
	for _, s := range shared {
		ids = append(ids, s.ConnectorID)
	}
	for _, s := range workspaceShared {
		if s.AllowModels {
			ids = append(ids, s.ConnectorID)
		}
	}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		c, err := w.connectors.GetConnector(ctx, id)
		if err == nil {
			owned = append(owned, c)
		}
	}
	return owned, nil
}

func (w *workRuntime) dispatch(run workflow.Run) {
	if w.ctx == nil || w.ctx.Err() != nil {
		return
	}
	w.mu.Lock()
	if w.active[run.ID] {
		if w.pending == nil {
			w.pending = map[string]workflow.Run{}
		}
		w.pending[run.ID] = run
		w.mu.Unlock()
		return
	}
	if w.ctx.Err() != nil {
		w.mu.Unlock()
		return
	}
	w.active[run.ID] = true
	w.wg.Add(1)
	w.mu.Unlock()
	go func() {
		defer w.wg.Done()
		defer func() {
			w.mu.Lock()
			delete(w.active, run.ID)
			next, ok := w.pending[run.ID]
			delete(w.pending, run.ID)
			w.mu.Unlock()
			if ok && w.ctx.Err() == nil {
				w.dispatch(next)
			}
		}()
		select {
		case w.slots <- struct{}{}:
			defer func() { <-w.slots }()
		case <-w.ctx.Done():
			return
		}
		w.execute(run.Scope.ProjectID, run.ID)
	}()
}

func (w *workRuntime) execute(projectID, runID string) {
	ctx, cancel := context.WithCancel(w.ctx)
	defer cancel()
	// A run can be discovered by every API pod. Keep one database session lock
	// for its whole execution so planning and effects have a single owner.
	conn, err := w.db.Conn(ctx)
	if err != nil {
		return
	}
	defer conn.Close()
	lockName := "lma-work-" + runID
	var acquired sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 0)`, lockName).Scan(&acquired); err != nil || !acquired.Valid || acquired.Int64 != 1 {
		return
	}
	defer func() {
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer releaseCancel()
		_, _ = conn.ExecContext(releaseCtx, `SELECT RELEASE_LOCK(?)`, lockName)
	}()
	w.lifecycle.RegisterCancel(projectID, runID, cancel)
	defer w.lifecycle.UnregisterCancel(projectID, runID)
	run, err := w.store.GetRun(ctx, projectID, runID)
	if err != nil || run.Status.IsTerminal() || run.Status == workflow.RunStatusPaused {
		return
	}
	if run.Scope.StorageMode == workflow.StorageModeLocal {
		w.fail(ctx, run, workflow.ErrCodeStorageOffline, "local workflow storage is not connected to the server runner")
		return
	}
	acc, err := w.workspaces.CheckProjectAccess(ctx, run.Scope.PrincipalID, projectID)
	if err != nil || !acc.CanWrite || acc.Workspace.ID != run.Scope.WorkspaceID {
		w.fail(ctx, run, workflow.ErrCodeForbidden, "project access is no longer available")
		return
	}
	if err := w.readiness(ctx, projectID, run.Scope.PrincipalID); err != nil {
		// A connector can disconnect between submission and dispatch, or remain
		// offline during a server restart. Keep the durable run for the next scan.
		// Submission readiness and the capability endpoint expose the reason.
		return
	}
	auth := workAuthContext{actorID: run.Scope.PrincipalID, scopeID: run.Scope.WorkspaceID, projectID: projectID, allowCrossDevice: run.Snapshot.AllowCrossDevice}
	router, err := wrouting.NewRouter(wrouting.RouterConfig{Candidates: workCandidates{runtime: w}, Invoker: workInvoker{runtime: w}})
	if err != nil {
		w.fail(ctx, run, workflow.ErrCodeInternal, err.Error())
		return
	}
	modelRunner := &workPinnedRunner{inner: router, allowCrossDevice: run.Snapshot.AllowCrossDevice, contextMode: run.Snapshot.ContextMode, contextMaxTokens: run.Snapshot.ContextMaxTokens}
	if prior, perr := w.store.ListAttempts(ctx, projectID, runID, ""); perr == nil {
		for _, att := range prior {
			if att.RouteAudit != nil && att.RouteAudit.ConnectorID != "" {
				modelRunner.connectorID = att.RouteAudit.ConnectorID
				break
			}
		}
	}
	registry := capability.NewRegistry(capability.RegistryOptions{AllowExternalMutations: true})
	if err := capability.RegisterTransform(registry); err != nil {
		w.fail(ctx, run, workflow.ErrCodeInternal, err.Error())
		return
	}
	if err := w.registerMCP(ctx, run, registry); err != nil {
		w.fail(ctx, run, workflow.ErrCodeInternal, err.Error())
		return
	}
	guarded := guardedCapabilities{catalog: registry, inner: registry, guard: security.NewExecutionGuard(nil, w.approvals, nil, w.mutations, nil), mutations: w.mutations, origin: modelRunner}
	w.budgets.BindRun(run.ID, run.Snapshot.Budget, run.CreatedAt)
	if err := w.budgetDB.EnsureRun(ctx, run); err != nil {
		w.fail(ctx, run, workflow.ErrCodeInternal, err.Error())
		return
	}
	if run.ActivePlanRevision == 0 {
		views, derr := registry.Discover(ctx, auth, run.Scope, 64)
		if derr != nil {
			w.fail(ctx, run, workflow.CodeOf(derr), derr.Error())
			return
		}
		allowed := make([]workflow.CapabilitySummary, 0, len(views))
		for _, view := range views {
			allowed = append(allowed, workflow.CapabilitySummary{ID: view.ID, Version: view.Version, EffectClass: view.EffectClass, InputSchema: view.InputSchema, OutputSchema: view.OutputSchema})
		}
		p, perr := planner.New(planner.Config{Models: planningBudgetRunner{router: modelRunner, budgets: w.budgetDB}, Catalog: registry, Capabilities: planningCapabilityRunner{inner: guarded, budgets: w.budgetDB}, Store: w.store, Limits: planner.DefaultPlanLimits()})
		if perr != nil {
			w.fail(ctx, run, workflow.ErrCodeInternal, perr.Error())
			return
		}
		planned, perr := p.Plan(ctx, auth, workflow.PlannerRequest{Run: run, AllowedCapabilities: allowed})
		if perr != nil {
			if ctx.Err() == nil {
				w.fail(ctx, run, workflow.CodeOf(perr), perr.Error())
			}
			return
		}
		run, err = w.store.SavePlanRevision(ctx, projectID, planned.Plan, run.Version)
		if err != nil {
			w.fail(ctx, run, workflow.CodeOf(err), err.Error())
			return
		}
	}
	if run.Status == workflow.RunStatusPlanning || run.Status == workflow.RunStatusWaitingResource {
		next := run
		next.Status = workflow.RunStatusQueued
		next.UpdatedAt = time.Now().UTC()
		run, err = w.store.TransitionRun(ctx, projectID, runID, run.Version, next, nil)
		if err != nil {
			return
		}
	}
	if err := w.reconcileActiveAttempts(ctx, run); err != nil {
		if ctx.Err() == nil {
			w.fail(ctx, run, workflow.CodeOf(err), err.Error())
		}
		return
	}
	validators, err := wreliability.NewWorkflowValidatorRegistry(reliability.NewLLMCriticVerifier(reliability.CriticOptions{}))
	if err != nil {
		w.fail(ctx, run, workflow.ErrCodeInternal, err.Error())
		return
	}
	reliabilityEngine, err := reliability.NewEngine(validators, reliability.WithResolver(router.AsReliabilityResolver(run.Scope, "", "")), reliability.WithExecutor(workReliabilityExecutor{router: router, scope: run.Scope, contextMode: run.Snapshot.ContextMode, contextMaxTokens: run.Snapshot.ContextMaxTokens}))
	if err != nil {
		w.fail(ctx, run, workflow.ErrCodeInternal, err.Error())
		return
	}
	stageValidator, err := wreliability.NewStageReliabilityAdapter(wreliability.StageAdapterConfig{Engine: reliabilityEngine, Budget: w.budgetDB})
	if err != nil {
		w.fail(ctx, run, workflow.ErrCodeInternal, err.Error())
		return
	}
	coordinator, err := wscheduler.NewCoordinator(wscheduler.CoordinatorConfig{Store: w.store, Catalog: registry, Capabilities: guarded, Models: modelRunner, Validator: stageValidator, Budget: w.budgetDB, Approvals: workApprovalGate{approvals: w.approvals}})
	if err != nil {
		w.fail(ctx, run, workflow.ErrCodeInternal, err.Error())
		return
	}
	_, _ = coordinator.ExecuteRun(ctx, auth, projectID, runID)
}

func (w *workRuntime) reconcileActiveAttempts(ctx context.Context, run workflow.Run) error {
	attempts, err := w.store.ListAttempts(ctx, run.Scope.ProjectID, run.ID, "")
	if err != nil {
		return err
	}
	var newest time.Time
	for _, att := range attempts {
		if !att.Status.IsTerminal() && att.UpdatedAt.After(newest) {
			newest = att.UpdatedAt
		}
	}
	if !newest.IsZero() {
		// A previous worker may still own a live lease on another API process.
		deadline := newest.Add(2*time.Minute + time.Second)
		if wait := time.Until(deadline); wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
		_, err = w.lifecycle.ReconcileOnStartup(ctx, run.Scope.ProjectID, run.ID, 2*time.Minute, time.Hour)
		if err != nil {
			return err
		}
	}
	if w.mutations != nil {
		_, err = w.mutations.MarkRunDispatchedUnknown(ctx, run.ID, time.Now().UTC().Add(-2*time.Minute))
	}
	return err
}

type workReliabilityExecutor struct {
	router           workflow.ModelRunner
	scope            workflow.Scope
	contextMode      string
	contextMaxTokens int
}

type guardedCapabilities struct {
	catalog   workflow.CapabilityCatalog
	inner     workflow.CapabilityExecutor
	guard     *security.ExecutionGuard
	mutations *security.MutationLedger
	origin    *workPinnedRunner
}

func (g guardedCapabilities) Execute(ctx context.Context, auth reliability.AuthContext, req workflow.CapabilityCallRequest) (workflow.CapabilityCallResult, error) {
	summary, found, err := g.catalog.Resolve(ctx, auth, req.Scope, req.CapabilityID)
	if err != nil {
		return workflow.CapabilityCallResult{}, err
	}
	if !found {
		return workflow.CapabilityCallResult{}, workflow.NewError(workflow.ErrCodeCapabilityNotFound, "capability is unavailable")
	}
	if g.origin != nil {
		g.origin.mu.Lock()
		originID, allowCross := g.origin.connectorID, g.origin.allowCrossDevice
		g.origin.mu.Unlock()
		if originID != "" && !allowCross && strings.HasPrefix(req.CapabilityID, "mcp.") && !strings.HasPrefix(req.CapabilityID, "mcp."+originID+".") {
			return workflow.CapabilityCallResult{}, workflow.NewError(workflow.ErrCodeForbidden, "cross-device tool context transfer is not enabled")
		}
	}
	task := workflow.TaskSpec{ID: req.TaskID, Kind: workflow.TaskKindTool, Capability: &workflow.CapabilityRequirement{CapabilityID: req.CapabilityID, Version: summary.Version, EffectClass: summary.EffectClass, Required: true}, Arguments: req.Arguments}
	mut, err := g.guard.AuthorizeDispatch(ctx, auth, req.Scope, req.RunID, task, req.AttemptID, req.PlanRevision, req.ApprovalID)
	if err != nil {
		return workflow.CapabilityCallResult{}, err
	}
	result, execErr := g.inner.Execute(ctx, auth, req)
	if mut != nil && g.mutations != nil {
		state := security.MutationConfirmedSucceeded
		if execErr != nil {
			state = security.MutationUnknownEffect
			if workflow.CodeOf(execErr) == workflow.ErrCodeForbidden || workflow.CodeOf(execErr) == workflow.ErrCodeCapabilityDenied {
				state = security.MutationConfirmedFailed
			}
		}
		if _, recordErr := g.mutations.RecordOutcome(mut.OpID, state, result.Receipt.CallID, ""); recordErr != nil {
			return workflow.CapabilityCallResult{}, recordErr
		}
	}
	return result, execErr
}

func (e workReliabilityExecutor) Execute(ctx context.Context, auth reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
	if req.AllowTools {
		return reliability.ModelResponse{}, reliability.NewError(reliability.ErrCodeAuthDenied, "verifier tools are disabled")
	}
	connectorID, _ := req.Grant.(string)
	if connectorID == "" || connectorID != req.Target.ConnectorID {
		return reliability.ModelResponse{}, reliability.NewError(reliability.ErrCodeAuthDenied, "verified model route is required")
	}
	target := req.Target
	target.Pinned = true
	role := workflow.ModelRoleReviewer
	switch req.Role {
	case reliability.RoleRepair:
		role = workflow.ModelRoleRepairer
	case reliability.RoleClaimExtraction:
		role = workflow.ModelRoleExtractor
	case reliability.RoleGeneration:
		role = workflow.ModelRoleGenerator
	}
	started := time.Now()
	res, err := e.router.RunModel(ctx, auth, workflow.ModelCallRequest{RunID: "reliability", TaskID: "verify", AttemptID: "verify-" + uuid.NewString(), Scope: e.scope, Task: workflow.TaskSpec{ID: "verify", Name: "Workflow reliability check", Kind: workflow.TaskKindValidate, Model: &workflow.ModelRequirement{Role: role, PreferredModel: &target, RequireStructuredOutput: len(req.JSONSchema) > 0}, ExpectedOutput: workflow.OutputBounds{OutputName: "validation", MediaType: "application/json", Schema: req.JSONSchema}}, Objective: req.SystemPrompt, ResolvedInputs: map[string][]byte{"verification_prompt": []byte(req.Prompt)}, ContextMode: e.contextMode, ContextMaxTokens: e.contextMaxTokens})
	if err != nil {
		return reliability.ModelResponse{}, err
	}
	return reliability.ModelResponse{Content: string(res.Payload), Model: req.Target, Independent: req.RequireIndependent, Duration: time.Since(started)}, nil
}

type planningBudgetRunner struct {
	router  workflow.ModelRunner
	budgets wscheduler.BudgetAccountant
}

// workPinnedRunner keeps contextual stages on the first authorized connector.
// A task cannot transfer prior output to another device without an explicit
// cross-device authorization contract.
type workPinnedRunner struct {
	mu               sync.Mutex
	inner            workflow.ModelRunner
	connectorID      string
	allowCrossDevice bool
	contextMode      string
	contextMaxTokens int
}

func (p *workPinnedRunner) RunModel(ctx context.Context, auth reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	req.ContextMode = p.contextMode
	req.ContextMaxTokens = p.contextMaxTokens
	if p.connectorID != "" {
		req.Scope.StorageConnectorID = p.connectorID
	}
	if p.allowCrossDevice {
		if req.Task.Model == nil {
			req.Task.Model = &workflow.ModelRequirement{Role: workflow.ModelRoleGenerator}
		}
		copyReq := *req.Task.Model
		copyReq.AllowCrossDevice = true
		req.Task.Model = &copyReq
	}
	result, err := p.inner.RunModel(ctx, auth, req)
	if err == nil && result.Audit.ConnectorID != "" {
		p.connectorID = result.Audit.ConnectorID
	}
	return result, err
}

type planningCapabilityRunner struct {
	inner   workflow.CapabilityExecutor
	budgets wscheduler.BudgetAccountant
}

func (p planningCapabilityRunner) Execute(ctx context.Context, auth reliability.AuthContext, req workflow.CapabilityCallRequest) (workflow.CapabilityCallResult, error) {
	reservation, err := p.budgets.Reserve(ctx, req.RunID, req.TaskID, 0, 0, 1)
	if err != nil {
		return workflow.CapabilityCallResult{}, err
	}
	result, err := p.inner.Execute(ctx, auth, req)
	if budgetErr := p.budgets.Reconcile(ctx, reservation, wscheduler.ActualUsage{ToolCall: 1}); budgetErr != nil {
		return workflow.CapabilityCallResult{}, budgetErr
	}
	return result, err
}

func (p planningBudgetRunner) RunModel(ctx context.Context, auth reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	estimatedTokens := int64(len(req.Objective)+len(req.Task.Name)+len(req.Task.Description)) / 4
	for _, constraint := range req.Constraints {
		estimatedTokens += int64(len(constraint)) / 4
	}
	for _, input := range req.ResolvedInputs {
		estimatedTokens += int64(len(input)) / 4
	}
	estimatedTokens += 2048 // Reserve room for the response and prompt framing.
	if estimatedTokens < 4096 {
		estimatedTokens = 4096
	}
	reservation, err := p.budgets.Reserve(ctx, req.RunID, req.TaskID, estimatedTokens, 1, 0)
	if err != nil {
		return workflow.ModelCallResult{}, err
	}
	result, err := p.router.RunModel(ctx, auth, req)
	actualTokens := result.Audit.InputTokens + result.Audit.OutputTokens
	if actualTokens <= 0 {
		actualTokens = estimatedTokens
	}
	if budgetErr := p.budgets.Reconcile(ctx, reservation, wscheduler.ActualUsage{Tokens: actualTokens, ModelCall: 1}); budgetErr != nil {
		return workflow.ModelCallResult{}, budgetErr
	}
	return result, err
}

// MCP tools are rechecked against live policy at dispatch. Mutable and
// confirmation-requiring tools are gated by durable human approval.
func (w *workRuntime) registerMCP(ctx context.Context, run workflow.Run, registry *capability.Registry) error {
	ms := mcp.Store{DB: w.db}
	servers, err := ms.ListOwnerServers(ctx, run.Scope.PrincipalID)
	if err != nil {
		return err
	}
	shared, err := ms.ListGrantedServers(ctx, run.Scope.PrincipalID, []string{"user:" + run.Scope.PrincipalID, "workspace:" + run.Scope.WorkspaceID})
	if err != nil {
		return err
	}
	servers = append(servers, shared...)
	project, err := w.workspaces.GetProject(ctx, run.Scope.ProjectID)
	if err != nil {
		return err
	}
	for _, srv := range servers {
		connector, cerr := w.connectors.GetConnector(ctx, srv.ConnectorID)
		if cerr != nil || !connector.IsRoutable(time.Now()) || !srv.Enabled || !srv.Healthy || !time.Now().Before(srv.LeaseExpiresAt) || !project.IsMCPServerAllowed(srv.ServerID) {
			continue
		}
		if w.policy.Check(ctx, authz.Principal{Kind: authz.BrowserPrincipal, UserID: run.Scope.PrincipalID}, authz.Resource{ScopeKind: authz.UserScope, ScopeID: srv.OwnerUserID, ConnectorID: srv.ConnectorID}, authz.MCPCall) != nil {
			continue
		}
		for _, tool := range srv.Tools {
			if tool.InternalOnly {
				continue
			}
			requiresApproval := !tool.ReadOnlyHint || tool.DestructiveHint || tool.RequireConfirmation
			pol, perr := ms.GetToolPolicy(ctx, srv.ConnectorID, srv.ServerID, tool.Name)
			if perr != nil {
				return perr
			}
			if pol != nil && !pol.Allowed {
				continue
			}
			if pol != nil && pol.RequireConfirmation {
				requiresApproval = true
			}
			if srv.OwnerUserID != run.Scope.PrincipalID {
				grant, gerr := ms.FindActiveGrant(ctx, srv.ConnectorID, srv.ServerID, tool.Name, "user:"+run.Scope.PrincipalID, "workspace:"+run.Scope.WorkspaceID)
				if gerr != nil {
					return gerr
				}
				if grant == nil || capability.ValidateMCPGrant(*grant, tool.SchemaHash, time.Now().UTC()) != nil {
					continue
				}
				if grant.RequireConfirmation {
					requiresApproval = true
				}
			}
			srv, tool := srv, tool
			desc := capability.DescriptorFromMCPTool(srv, tool, pol)
			desc.ID = "mcp." + srv.ConnectorID + "." + srv.ServerID + "." + tool.Name
			desc.Permissions.RequiredScopes = nil
			if requiresApproval {
				desc.EffectClass = workflow.EffectExternalMutation
				desc.Permissions.RequireApproval = true
				desc.Permissions.AllowExternal = true
			}
			err := registry.Register(desc, capability.HandlerFunc(func(callCtx context.Context, _ reliability.AuthContext, _ capability.Descriptor, req workflow.CapabilityCallRequest, args map[string]any) (string, []byte, error) {
				access, aerr := w.workspaces.CheckProjectAccess(callCtx, req.Scope.PrincipalID, req.Scope.ProjectID)
				if aerr != nil || !access.CanWrite || !access.Project.IsMCPServerAllowed(srv.ServerID) {
					return "", nil, workflow.NewError(workflow.ErrCodeForbidden, "MCP project permission revoked")
				}
				if srv.OwnerUserID != req.Scope.PrincipalID {
					grant, gerr := ms.FindActiveGrant(callCtx, srv.ConnectorID, srv.ServerID, tool.Name, "user:"+req.Scope.PrincipalID, "workspace:"+req.Scope.WorkspaceID)
					if gerr != nil {
						return "", nil, gerr
					}
					if grant == nil || (grant.RequireConfirmation && req.ApprovalID == "") {
						return "", nil, workflow.NewError(workflow.ErrCodeForbidden, "MCP tool grant revoked or requires confirmation")
					}
					if gerr := capability.ValidateMCPGrant(*grant, tool.SchemaHash, time.Now().UTC()); gerr != nil {
						return "", nil, gerr
					}
				}
				current, aerr := ms.GetServer(callCtx, srv.ConnectorID, srv.ServerID)
				if aerr != nil || current == nil || !current.Enabled || !current.Healthy {
					return "", nil, workflow.NewError(workflow.ErrCodeCapabilityDenied, "MCP server unavailable")
				}
				if !current.LeaseExpiresAt.IsZero() && time.Now().After(current.LeaseExpiresAt) {
					return "", nil, workflow.NewError(workflow.ErrCodeCapabilityDenied, "MCP server lease expired")
				}
				tools, aerr := ms.ListServerTools(callCtx, srv.ConnectorID, srv.ServerID)
				if aerr != nil {
					return "", nil, aerr
				}
				valid := false
				for _, live := range tools {
					if !live.InternalOnly &&
						live.Name == tool.Name &&
						live.SchemaHash == tool.SchemaHash &&
						live.ReadOnlyHint == tool.ReadOnlyHint &&
						live.DestructiveHint == tool.DestructiveHint &&
						live.RequireConfirmation == tool.RequireConfirmation {
						valid = true
						break
					}
				}
				if !valid {
					return "", nil, workflow.NewError(workflow.ErrCodeCapabilityDenied, "MCP tool grant or schema changed")
				}
				livePolicy, perr := ms.GetToolPolicy(callCtx, srv.ConnectorID, srv.ServerID, tool.Name)
				if perr != nil {
					return "", nil, perr
				}
				if livePolicy != nil && (!livePolicy.Allowed || (livePolicy.RequireConfirmation && req.ApprovalID == "")) {
					return "", nil, workflow.NewError(workflow.ErrCodeCapabilityDenied, "MCP tool policy changed")
				}
				body, _ := json.Marshal(mcp.CallRequest{ServerID: srv.ServerID, ToolName: tool.Name, Arguments: args, ExpectedSchemaHash: tool.SchemaHash})
				var out []byte
				err := w.hub.RouteStream(callCtx, tunnel.RouteRequest{ConnectorID: srv.ConnectorID, Actor: authz.Principal{Kind: authz.BrowserPrincipal, UserID: req.Scope.PrincipalID}, Action: authz.MCPCall, StreamType: tunnel.StreamMCPCall, Envelope: tunnel.StreamEnvelope{RequestID: uuid.NewString(), Service: "mcp", TargetID: srv.ServerID + "/" + tool.Name, Method: "tools/call", ContentType: "application/json", MaxPayloadBytes: capability.DefaultMaxOutputBytes}, Body: body}, nil, func(chunk []byte) error {
					if len(out)+len(chunk) > capability.DefaultMaxOutputBytes {
						return fmt.Errorf("MCP result too large")
					}
					out = append(out, chunk...)
					return nil
				})
				if err != nil {
					return "", nil, err
				}
				var resp mcp.CallResponse
				if err := json.Unmarshal(out, &resp); err != nil {
					return "", nil, err
				}
				if resp.SchemaHash != "" && resp.SchemaHash != tool.SchemaHash {
					return "", nil, workflow.NewError(workflow.ErrCodeCapabilityDenied, "MCP response schema changed")
				}
				data, _ := json.Marshal(resp.Result)
				return "application/json", data, nil
			}))
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *workRuntime) fail(ctx context.Context, run workflow.Run, code workflow.ErrorCode, msg string) {
	if ctx.Err() != nil {
		return
	}
	latest, err := w.store.GetRun(ctx, run.Scope.ProjectID, run.ID)
	if err != nil || latest.Status.IsTerminal() || latest.Status == workflow.RunStatusPaused {
		return
	}
	latest.Status = workflow.RunStatusFailed
	latest.ErrorCode = code
	latest.ErrorMessage = msg
	latest.UpdatedAt = time.Now().UTC()
	latest.CompletedAt = &latest.UpdatedAt
	_, _ = w.store.TransitionRun(ctx, run.Scope.ProjectID, run.ID, latest.Version, latest, nil)
}

func (w *workRuntime) start() {
	w.ctx, w.cancel = context.WithCancel(context.Background())
	w.slots = make(chan struct{}, 4)
	w.scanPending()
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-w.ctx.Done():
				return
			case <-ticker.C:
				w.scanPending()
			}
		}
	}()
}

func (w *workRuntime) scanPending() {
	// Recover runs left by a previous server process. The worker rechecks project
	// membership and model availability before any new effect.
	rows, err := w.db.QueryContext(w.ctx, `SELECT run_json FROM lma_workflow_runs WHERE status IN ('created','planning','queued','running','waiting_resource') ORDER BY created_at ASC`)
	if err != nil {
		return
	}
	var pending []workflow.Run
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var run workflow.Run
			if json.Unmarshal([]byte(raw), &run) == nil {
				pending = append(pending, run)
			}
		}
	}
	_ = rows.Close()
	for _, run := range pending {
		w.mu.Lock()
		active := w.active[run.ID]
		w.mu.Unlock()
		if active {
			continue
		}
		if run.ActivePlanRevision > 0 {
			_, _ = w.lifecycle.ReconcileOnStartup(w.ctx, run.Scope.ProjectID, run.ID, 2*time.Minute, time.Hour)
		}
		w.dispatch(run)
	}
}

func (w *workRuntime) close() {
	if w == nil {
		return
	}
	if w.cancel != nil {
		w.cancel()
	}
	w.wg.Wait()
}

type workCandidates struct{ runtime *workRuntime }

func (p workCandidates) ListCandidates(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope) ([]routing.Candidate, error) {
	access, err := p.runtime.workspaces.CheckProjectAccess(ctx, scope.PrincipalID, scope.ProjectID)
	if err != nil || !access.CanWrite || (scope.WorkspaceID != "" && access.Workspace.ID != scope.WorkspaceID) {
		return nil, workflow.NewError(workflow.ErrCodeForbidden, "project access is no longer available")
	}
	cs, err := p.runtime.availableConnectors(ctx, scope.PrincipalID)
	if err != nil {
		return nil, err
	}
	project, err := p.runtime.workspaces.GetProject(ctx, scope.ProjectID)
	if err != nil {
		return nil, err
	}
	out := make([]routing.Candidate, 0, len(cs))
	for _, c := range cs {
		if c.Capabilities.Ollama == nil || !c.Capabilities.Ollama.Healthy {
			continue
		}
		if err := p.runtime.policy.Check(ctx, authz.Principal{Kind: authz.BrowserPrincipal, UserID: scope.PrincipalID}, authz.Resource{ScopeKind: authz.UserScope, ScopeID: c.OwnerUserID, ConnectorID: c.ID}, authz.ModelUse); err != nil {
			continue
		}
		models := map[string]routing.ModelSnapshot{}
		allowed, all := p.runtime.shares.AllowedModelsForRecipient(ctx, scope.PrincipalID, c.ID)
		verified, _ := p.runtime.models.ListCapabilities(ctx, c.ID)
		for _, m := range c.Capabilities.Ollama.Models {
			if !project.IsModelAllowed(m.Name) || (c.OwnerUserID != scope.PrincipalID && !all && !allowed[strings.ToLower(strings.TrimSpace(m.Name))]) {
				continue
			}
			caps := []string{}
			ctxLen := m.RecommendedContextLength
			if ctxLen <= 0 {
				ctxLen = m.ContextLength
			}
			if v, ok := verified[m.Name]; ok && (v.Digest == "" || v.Digest == m.Digest) {
				caps = v.Capabilities
				if v.ContextLength > 0 && (ctxLen <= 0 || v.ContextLength < ctxLen) {
					ctxLen = v.ContextLength
				}
			}
			if ctxLen <= 0 {
				ctxLen = 8192
			}
			maxCtxLen := m.MaxContextLength
			if v, ok := verified[m.Name]; ok && (v.Digest == "" || v.Digest == m.Digest) && v.ContextLength > 0 {
				maxCtxLen = v.ContextLength
			}
			models[m.Name] = routing.ModelSnapshot{Name: m.Name, Digest: m.Digest, Capabilities: caps, ContextLength: ctxLen, MaxContextLength: maxCtxLen, SizeBytes: m.Size}
		}
		out = append(out, routing.Candidate{ConnectorID: c.ID, DeviceName: c.DeviceName, OwnerUserID: c.OwnerUserID, Permitted: true, Connected: c.IsRoutable(time.Now()), Healthy: c.Healthy, Draining: c.Draining, InferencePaused: c.InferencePaused, Capacity: c.Capacity, ActiveCount: c.ActiveCount, Models: models})
	}
	return out, nil
}

type workInvoker struct{ runtime *workRuntime }

func (i workInvoker) Invoke(ctx context.Context, _ reliability.AuthContext, route wrouting.RouteDecision, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	access, err := i.runtime.workspaces.CheckProjectAccess(ctx, req.Scope.PrincipalID, req.Scope.ProjectID)
	if err != nil || !access.CanWrite || !access.Project.IsModelAllowed(route.Model) {
		return workflow.ModelCallResult{}, workflow.NewError(workflow.ErrCodeForbidden, "model access revoked for project")
	}
	var prompt strings.Builder
	prompt.WriteString("Objective: ")
	prompt.WriteString(req.Objective)
	for _, c := range req.Constraints {
		prompt.WriteString("\nConstraint: ")
		prompt.WriteString(c)
	}
	prompt.WriteString("\nTask: ")
	prompt.WriteString(req.Task.Name)
	prompt.WriteString("\n")
	prompt.WriteString(req.Task.Description)
	names := make([]string, 0, len(req.ResolvedInputs))
	for name := range req.ResolvedInputs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		data := req.ResolvedInputs[name]
		prompt.WriteString("\nInput ")
		prompt.WriteString(name)
		prompt.WriteString(":\n")
		prompt.Write(data)
	}
	request := map[string]any{"model": route.Model, "stream": false, "messages": []map[string]string{{"role": "user", "content": prompt.String()}}}
	options := map[string]int{}
	if route.ContextWindow > 0 && req.ContextMode != "default" {
		options["num_ctx"] = route.ContextWindow
	}
	if req.Task.Model != nil && req.Task.Model.Role == workflow.ModelRolePlanner {
		predictionLimit := 4096
		if req.ContextMode == "default" {
			predictionLimit = 2048
		}
		if route.ContextWindow > 0 && route.ContextWindow/2 < predictionLimit {
			predictionLimit = route.ContextWindow / 2
		}
		options["num_predict"] = predictionLimit
	}
	if len(options) > 0 {
		request["options"] = options
	}
	if len(req.Task.ExpectedOutput.Schema) > 0 {
		request["format"] = req.Task.ExpectedOutput.Schema
	}
	body, _ := json.Marshal(request)
	var status int
	var result []byte
	err = i.runtime.hub.RouteStream(ctx, tunnel.RouteRequest{ConnectorID: route.ConnectorID, Actor: authz.Principal{Kind: authz.BrowserPrincipal, UserID: req.Scope.PrincipalID}, Action: authz.ModelUse, StreamType: tunnel.StreamModel, Envelope: tunnel.StreamEnvelope{RequestID: uuid.NewString(), Service: "ollama", TargetID: "/api/chat", Method: http.MethodPost, ContentType: "application/json"}, Body: body}, func(env tunnel.StreamEnvelope) error { status = env.StatusCode; return nil }, func(chunk []byte) error {
		if len(result)+len(chunk) > workflow.DefaultMaxPayloadBytes {
			return fmt.Errorf("model response exceeds workflow limit")
		}
		result = append(result, chunk...)
		return nil
	})
	if err != nil {
		return workflow.ModelCallResult{}, err
	}
	if status != http.StatusOK {
		return workflow.ModelCallResult{}, fmt.Errorf("model connector returned HTTP %d", status)
	}
	var response struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error           string `json:"error"`
		PromptEvalCount int64  `json:"prompt_eval_count"`
		EvalCount       int64  `json:"eval_count"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		return workflow.ModelCallResult{}, err
	}
	if response.Error != "" {
		return workflow.ModelCallResult{}, fmt.Errorf("model error: %s", response.Error)
	}
	if response.Message.Content == "" {
		return workflow.ModelCallResult{}, fmt.Errorf("model returned empty content")
	}
	mediaType := req.Task.ExpectedOutput.MediaType
	if mediaType == "" {
		mediaType = "text/plain"
	}
	return workflow.ModelCallResult{MediaType: mediaType, Payload: []byte(response.Message.Content), Audit: workflow.RouteAudit{InputTokens: response.PromptEvalCount, OutputTokens: response.EvalCount}}, nil
}

var _ workflow.RunStore = (*wfstore.SQLStore)(nil)
