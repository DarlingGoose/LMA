package wrouting

import (
	"context"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/compaction"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/routing"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/wcontext"
)

// CandidateProvider supplies authorized, live routing candidates for the
// principal and scope. Unpermitted/revoked connectors must have Permitted=false
// or be omitted, and app runtime limits are checked here.
type CandidateProvider interface {
	ListCandidates(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope) ([]routing.Candidate, error)
}

// StageTransferAuthorizer verifies whether context from originConnectorID may
// be transferred to targetConnectorID for a specific workflow stage.
type StageTransferAuthorizer interface {
	AuthorizeTransfer(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, taskID, originConnectorID, targetConnectorID string) error
}

// AppLimitChecker enforces existing external app runtime limits before model dispatch.
type AppLimitChecker interface {
	CheckAppLimits(ctx context.Context, auth reliability.AuthContext, scope workflow.Scope, connectorID, model string) error
}

// RouteRequest asks Router.ResolveRoute to choose an authorized connector and
// model using internal/routing.SelectForWorkload.
type RouteRequest struct {
	Scope                     workflow.Scope
	TaskID                    string
	Requirement               *workflow.ModelRequirement
	OriginConnectorID         string
	OriginModel               string
	OriginDigest              string
	RequireSameDigestFallback bool
	EstimatedInputTokens      int
	ModelContextLengths       map[string]int // optional verified max context tokens keyed by model name
	AllowQueueOnBusy          bool
}

// RouteDecision captures the resolved route, capability mode, and audit metadata.
type RouteDecision struct {
	ConnectorID       string
	Model             string
	ContextWindow     int
	MaxContextWindow  int
	Digest            string
	Family            string
	Capabilities      []string
	UseStructuredOnly bool // true when falling back from tool-calling to structured non-tool mode
	Independent       bool
	CrossDevice       bool
	Queued            bool
	Reason            string
	WorkloadDecision  routing.WorkloadRouteDecision
}

// ModelInvoker executes an authorized inference call against a specific
// resolved connector and model (backed by LMA's connector tunnel in production).
type ModelInvoker interface {
	Invoke(ctx context.Context, auth reliability.AuthContext, route RouteDecision, req workflow.ModelCallRequest) (workflow.ModelCallResult, error)
}

// RouterConfig configures Router and RoutedModelRunner.
type RouterConfig struct {
	Candidates         CandidateProvider
	TransferAuth       StageTransferAuthorizer
	AppLimits          AppLimitChecker
	Admitter           workflow.ResourceAdmitter
	Invoker            ModelInvoker
	CompactionPolicy   compaction.Policy
	ModelContextWindow func(connectorID, model string) int
	Clock              workflow.Clock
}

// Router routes workflow model calls through LMA's existing routing.SelectForWorkload,
// enforcing grants, pinned routes, digest identity, role constraints, Strict
// independence, and per-stage cross-device context transfer authorization.
type Router struct {
	cfg RouterConfig
}

// NewRouter creates a workflow Router.
func NewRouter(cfg RouterConfig) (*Router, error) {
	if cfg.Candidates == nil {
		return nil, workflow.NewError(workflow.ErrCodeInvalidContract, "wrouting requires a CandidateProvider")
	}
	if cfg.Clock == nil {
		cfg.Clock = workflow.RealClock{}
	}
	return &Router{cfg: cfg}, nil
}

// ResolveRoute selects an authorized connector and model for req without
// silently switching to an unapproved device or external cloud provider.
func (r *Router) ResolveRoute(ctx context.Context, auth reliability.AuthContext, req RouteRequest) (RouteDecision, error) {
	rc, err := MergeTaskRequirement(req.Requirement)
	if err != nil {
		return RouteDecision{}, err
	}

	candidates, err := r.cfg.Candidates.ListCandidates(ctx, auth, req.Scope)
	if err != nil {
		return RouteDecision{}, err
	}
	if len(candidates) == 0 {
		return RouteDecision{}, workflow.NewError(workflow.ErrCodeUnauthorized, "no authorized model connectors available for scope")
	}

	// Filter candidates for verified context length and optional same-digest fallback.
	filtered := make([]routing.Candidate, 0, len(candidates))
	var contextOverflowSeen bool
	var digestMismatchSeen bool
	for _, c := range candidates {
		if !c.Permitted {
			filtered = append(filtered, c)
			continue
		}
		keptModels := make(map[string]routing.ModelSnapshot, len(c.Models))
		for key, m := range c.Models {
			ctxLen := req.ModelContextLengths[m.Name]
			if req.EstimatedInputTokens > 0 && ctxLen > 0 && req.EstimatedInputTokens > ctxLen {
				contextOverflowSeen = true
				continue
			}
			if rc.MinContextTokens > 0 && ctxLen > 0 && ctxLen < rc.MinContextTokens {
				contextOverflowSeen = true
				continue
			}
			// When automatic fallback requires verified same-digest identity across connectors.
			if req.RequireSameDigestFallback && req.OriginDigest != "" && c.ConnectorID != req.OriginConnectorID {
				if m.Digest == "" || m.Digest != req.OriginDigest {
					digestMismatchSeen = true
					continue
				}
			}
			keptModels[key] = m
		}
		cCopy := c
		cCopy.Models = keptModels
		filtered = append(filtered, cCopy)
	}

	allowCrossDevice := req.Requirement != nil && req.Requirement.AllowCrossDevice
	if auth != nil && !auth.AllowCrossDevice() {
		allowCrossDevice = false
	}

	wreq := routing.WorkloadRouteRequest{
		Role:                   rc.RoutingRole,
		OriginConnectorID:      req.OriginConnectorID,
		OriginModel:            req.OriginModel,
		RequiredCapabilities:   rc.RequiredCapabilities,
		RequireIndependent:     req.Requirement != nil && req.Requirement.RequireIndependentVerifier,
		AllowSameModelFallback: !(req.Requirement != nil && req.Requirement.RequireIndependentVerifier),
		AllowCrossDevice:       allowCrossDevice,
		AllowQueueOnBusy:       req.AllowQueueOnBusy,
	}
	if req.Requirement != nil && req.Requirement.PreferredModel != nil {
		pm := req.Requirement.PreferredModel
		if pm.Pinned {
			wreq.PinnedConnectorID = pm.ConnectorID
			wreq.PinnedModel = pm.Model
			wreq.AllowPinnedFallback = false
		} else {
			wreq.PreferredConnectorID = pm.ConnectorID
			wreq.PreferredModel = pm.Model
		}
	}

	dec, err := routing.SelectForWorkload(wreq, filtered)
	if err != nil {
		// Map typed failure causes cleanly.
		if wreq.RequireIndependent {
			return RouteDecision{}, workflow.WrapError(workflow.ErrCodeCapabilityNotFound, "independent verifier model unavailable under strict policy", err)
		}
		if contextOverflowSeen {
			return RouteDecision{}, workflow.WrapError(workflow.ErrCodePayloadTooLarge, "model context length exceeded by task input", err)
		}
		if digestMismatchSeen {
			return RouteDecision{}, workflow.WrapError(workflow.ErrCodeCapabilityNotFound, "no authorized fallback connector with matching model digest", err)
		}
		// Check if every candidate was denied due to permission/cross-device.
		allAuthDenied := len(dec.Rejected) > 0
		for _, rej := range dec.Rejected {
			if rej.Reason != "not permitted" && rej.Reason != "cross_device_transfer_denied" {
				allAuthDenied = false
				break
			}
		}
		if allAuthDenied {
			return RouteDecision{}, workflow.WrapError(workflow.ErrCodeForbidden, "model route denied by grant or cross-device policy", err)
		}
		return RouteDecision{}, workflow.WrapError(workflow.ErrCodeCapabilityNotFound, "no authorized model route available: "+dec.Reason, err)
	}

	if dec.Selected == nil {
		return RouteDecision{}, workflow.NewError(workflow.ErrCodeCapabilityNotFound, "routing returned no selected connector")
	}

	// Enforce explicit Strict independence: never accept same-model fallback when RequireIndependentVerifier is set.
	if wreq.RequireIndependent && (!dec.Independent || dec.SameModelFallback) {
		return RouteDecision{}, workflow.NewError(workflow.ErrCodeCapabilityNotFound, "strict independent verifier cannot be satisfied by same model")
	}

	// Enforce per-stage cross-device context transfer authorization (not only verification!).
	if dec.CrossDevice {
		if !allowCrossDevice {
			return RouteDecision{}, workflow.NewError(workflow.ErrCodeForbidden, "cross-device context transfer not enabled for stage")
		}
		if r.cfg.TransferAuth != nil {
			if err := r.cfg.TransferAuth.AuthorizeTransfer(ctx, auth, req.Scope, req.TaskID, req.OriginConnectorID, dec.Selected.ConnectorID); err != nil {
				return RouteDecision{}, workflow.WrapError(workflow.ErrCodeForbidden, "stage cross-device context transfer denied", err)
			}
		}
	}

	// Enforce external app runtime limits if configured.
	if r.cfg.AppLimits != nil {
		if err := r.cfg.AppLimits.CheckAppLimits(ctx, auth, req.Scope, dec.Selected.ConnectorID, dec.Model); err != nil {
			return RouteDecision{}, workflow.WrapError(workflow.ErrCodeForbidden, "app runtime limit exceeded", err)
		}
	}

	// Inspect verified model capabilities (distinguished from unverified model name labels).
	var verifiedCaps []string
	contextWindow := 0
	maxContextWindow := 0
	for _, m := range dec.Selected.Models {
		if strings.EqualFold(m.Name, dec.Model) {
			verifiedCaps = append([]string(nil), m.Capabilities...)
			contextWindow = m.ContextLength
			maxContextWindow = m.MaxContextLength
			break
		}
	}
	hasTools := false
	for _, capName := range verifiedCaps {
		if strings.EqualFold(capName, "tools") {
			hasTools = true
			break
		}
	}

	return RouteDecision{
		ConnectorID:       dec.Selected.ConnectorID,
		Model:             dec.Model,
		ContextWindow:     contextWindow,
		MaxContextWindow:  maxContextWindow,
		Digest:            dec.Digest,
		Family:            dec.Family,
		Capabilities:      verifiedCaps,
		UseStructuredOnly: !hasTools && rc.AllowNoToolsFallback,
		Independent:       dec.Independent,
		CrossDevice:       dec.CrossDevice,
		Queued:            dec.Queued,
		Reason:            dec.Reason,
		WorkloadDecision:  dec,
	}, nil
}

// RunModel implements workflow.ModelRunner: resolves an authorized route,
// acquires and ALWAYS releases any configured ResourceAdmitter lease, invokes
// the backend ModelInvoker, and returns complete RouteAudit telemetry.
func (r *Router) RunModel(ctx context.Context, auth reliability.AuthContext, req workflow.ModelCallRequest) (workflow.ModelCallResult, error) {
	if r.cfg.Invoker == nil {
		return workflow.ModelCallResult{}, workflow.NewError(workflow.ErrCodeInvalidContract, "wrouting requires a ModelInvoker")
	}

	counter := compaction.DefaultCounters.ForModel("")
	estTokens := counter.Count(req.Objective) + 4
	for _, constraint := range req.Constraints {
		estTokens += counter.Count(constraint) + 4
	}
	estTokens += counter.Count(req.Task.Name) + counter.Count(req.Task.Description) + 16
	for _, b := range req.ResolvedInputs {
		estTokens += counter.Count(string(b)) + 4
	}

	route, err := r.ResolveRoute(ctx, auth, RouteRequest{
		Scope:                req.Scope,
		TaskID:               req.TaskID,
		Requirement:          req.Task.Model,
		OriginConnectorID:    req.Scope.StorageConnectorID,
		EstimatedInputTokens: estTokens,
		AllowQueueOnBusy:     true,
	})
	if err != nil {
		return workflow.ModelCallResult{}, err
	}
	counter = compaction.DefaultCounters.ForModel(route.Model)
	estTokens = counter.Count(req.Objective) + counter.Count(req.Task.Name) + counter.Count(req.Task.Description) + 20
	for _, constraint := range req.Constraints {
		estTokens += counter.Count(constraint) + 4
	}
	for _, input := range req.ResolvedInputs {
		estTokens += counter.Count(string(input)) + 4
	}
	window := route.ContextWindow
	if window <= 0 {
		window = 8192
	}
	if r.cfg.ModelContextWindow != nil {
		if configured := r.cfg.ModelContextWindow(route.ConnectorID, route.Model); configured > 0 {
			window = configured
		}
	}
	if req.Task.Model != nil && req.Task.Model.MinContextTokens > window {
		window = req.Task.Model.MinContextTokens
	}
	capTokens := req.ContextMaxTokens
	if capTokens <= 0 {
		capTokens = window
	}
	if route.MaxContextWindow > 0 && capTokens > route.MaxContextWindow {
		capTokens = route.MaxContextWindow
	}
	outputReserve := 1024
	if req.Task.Model != nil && req.Task.Model.Role == workflow.ModelRolePlanner {
		// A plan is a JSON object with nested tasks. Leave enough room for it to
		// close even when the input context itself is relatively small.
		outputReserve = 4096
	}
	switch req.ContextMode {
	case "default":
		window = 4096 // Unknown Ollama default: compact conservatively.
		route.ContextWindow = 0
	case "fixed", "": // Older runs keep the recommended fixed allocation.
		window = capTokens
		route.ContextWindow = window
	case "auto":
		window = min(4096, capTokens)
		for window < estTokens+outputReserve && window < capTokens {
			window = min(window*2, capTokens)
		}
		route.ContextWindow = window
	}
	policy := compaction.ResolvePolicy(r.cfg.CompactionPolicy, req.CompactionPolicy)
	reserveOutput := window / 8
	if req.Task.Model != nil && req.Task.Model.Role == workflow.ModelRolePlanner && outputReserve > reserveOutput {
		reserveOutput = outputReserve
	}
	if reserveOutput < 128 {
		reserveOutput = 128
	}
	maxReserveOutput := 2048
	if req.Task.Model != nil && req.Task.Model.Role == workflow.ModelRolePlanner {
		maxReserveOutput = 4096
	}
	if reserveOutput > maxReserveOutput {
		reserveOutput = maxReserveOutput
	}
	if reserveOutput > window/2 {
		reserveOutput = window / 2
	}
	reserveSystem := window / 8
	if reserveSystem > 512 {
		reserveSystem = 512
	}
	budget := wcontext.TokenBudget{Model: route.Model, TotalContextTokens: window, ReserveSystem: reserveSystem, ReserveOutput: reserveOutput, CompactionPolicy: policy}
	if estTokens > budget.AvailableInputTokens() {
		view, assembleErr := wcontext.Assemble(ctx, auth, wcontext.AssembleRequest{
			Run:  workflow.Run{ID: req.RunID, Scope: req.Scope, Snapshot: workflow.RunSnapshot{Objective: req.Objective, Constraints: req.Constraints}},
			Task: req.Task, Budget: budget, AncestorOutputs: req.ResolvedInputs,
		})
		if assembleErr != nil {
			return workflow.ModelCallResult{}, assembleErr
		}
		req.ResolvedInputs = map[string][]byte{"compacted_context": []byte(view.DataBlock)}
	}

	// Acquire scheduler/capacity lease and guarantee release on EVERY exit path.
	if r.cfg.Admitter != nil {
		adm, aerr := r.cfg.Admitter.Acquire(ctx, auth, req.Scope, req.Task)
		if aerr != nil {
			return workflow.ModelCallResult{}, aerr
		}
		defer adm.Release()
	}

	started := r.cfg.Clock.Now()
	res, err := r.cfg.Invoker.Invoke(ctx, auth, route, req)
	elapsedMS := r.cfg.Clock.Now().Sub(started).Milliseconds()
	if err != nil {
		return workflow.ModelCallResult{}, err
	}

	// Populate authoritative route audit metadata.
	res.Audit.ConnectorID = route.ConnectorID
	res.Audit.Model = route.Model
	res.Audit.ModelDigest = route.Digest
	res.Audit.Family = route.Family
	res.Audit.Independent = route.Independent
	res.Audit.CrossDevice = route.CrossDevice
	if res.Audit.Reason == "" {
		res.Audit.Reason = route.Reason
	}
	if res.Audit.DurationMS == 0 {
		res.Audit.DurationMS = elapsedMS
	}
	return res, nil
}

// AsReliabilityResolver returns a reliability.ModelResolver backed by this Router
// so reliability.Engine can resolve verifier/repairer models through the exact
// same grant, independence, and cross-device controls.
func (r *Router) AsReliabilityResolver(scope workflow.Scope, originConnectorID, originModel string) reliability.ModelResolver {
	return &reliabilityResolverAdapter{
		router:            r,
		scope:             scope,
		originConnectorID: originConnectorID,
		originModel:       originModel,
	}
}

type reliabilityResolverAdapter struct {
	router            *Router
	scope             workflow.Scope
	originConnectorID string
	originModel       string
}

func (a *reliabilityResolverAdapter) Resolve(ctx context.Context, auth reliability.AuthContext, req reliability.ModelResolveRequest) (reliability.ResolvedModel, error) {
	role := workflow.ModelRoleReviewer
	switch req.Role {
	case reliability.RoleRepair:
		role = workflow.ModelRoleRepairer
	case reliability.RoleClaimExtraction:
		role = workflow.ModelRoleExtractor
	case reliability.RoleGeneration:
		role = workflow.ModelRoleGenerator
	}
	mreq := &workflow.ModelRequirement{
		Role:                       role,
		PreferredModel:             req.Preferred,
		RequireIndependentVerifier: req.RequireIndependent,
		AllowCrossDevice:           req.AllowCrossDevice,
	}
	originConnectorID := a.originConnectorID
	originModel := a.originModel
	if req.AvoidModel != nil {
		if originConnectorID == "" {
			originConnectorID = req.AvoidModel.ConnectorID
		}
		if originModel == "" {
			originModel = req.AvoidModel.Model
		}
	}
	dec, err := a.router.ResolveRoute(ctx, auth, RouteRequest{
		Scope:             a.scope,
		TaskID:            "reliability-" + string(req.Role),
		Requirement:       mreq,
		OriginConnectorID: originConnectorID,
		OriginModel:       originModel,
		AllowQueueOnBusy:  true,
	})
	if err != nil {
		code := reliability.ErrCodeModelUnavailable
		if workflow.CodeOf(err) == workflow.ErrCodeForbidden || workflow.CodeOf(err) == workflow.ErrCodeUnauthorized {
			code = reliability.ErrCodeAuthDenied
		}
		return reliability.ResolvedModel{}, reliability.WrapError(code, err.Error(), err)
	}
	return reliability.ResolvedModel{
		Model: reliability.ModelRef{
			Model:       dec.Model,
			ConnectorID: dec.ConnectorID,
			Family:      dec.Family,
		},
		Independent: dec.Independent,
		CrossDevice: dec.CrossDevice,
		Grant:       dec.ConnectorID,
	}, nil
}

var _ workflow.ModelRunner = (*Router)(nil)
var _ time.Time // keep time import active
