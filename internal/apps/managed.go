package apps

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
)

const (
	MaxManagedRequestBytes  = 512 * 1024
	MaxManagedSchemaBytes   = 64 * 1024
	MaxManagedEvidenceItems = 32
	MaxManagedEvidenceBytes = 256 * 1024
)

// ManagedReferenceInput lets external apps supply bounded reference material
// with explicit caller provenance. External managed calls never access a user's
// private chat history or project data automatically.
type ManagedReferenceInput struct {
	Title      string `json:"title,omitempty"`
	SourceURI  string `json:"source_uri,omitempty"`
	SourcePath string `json:"source_path,omitempty"`
	Content    string `json:"content"`
}

// ManagedReliabilityOptions configures opt-in managed reliability on POST /v1/ext/inference/managed.
type ManagedReliabilityOptions struct {
	Mode                     *reliability.Mode           `json:"mode,omitempty"`
	Profile                  *reliability.Profile        `json:"profile,omitempty"`
	Delivery                 string                      `json:"delivery,omitempty"` // v1 supports "verified_only"
	VerifierModel            string                      `json:"verifier_model,omitempty"`
	AllowCrossDeviceTransfer *bool                       `json:"allow_cross_device_transfer,omitempty"`
	Budget                   *reliability.BudgetOverride `json:"budget,omitempty"`
}

// ManagedInferenceRequest is the request contract for POST /v1/ext/inference/managed.
// V1 managed inference is tool-free (idempotent with respect to external side effects)
// and does not create chat history.
type ManagedInferenceRequest struct {
	ConnectorID    string                     `json:"connector_id,omitempty"`
	Model          string                     `json:"model"`
	Messages       []map[string]any           `json:"messages,omitempty"`
	Prompt         string                     `json:"prompt,omitempty"`
	Schema         json.RawMessage            `json:"schema,omitempty"`
	References     []ManagedReferenceInput    `json:"references,omitempty"`
	Reliability    *ManagedReliabilityOptions `json:"reliability,omitempty"`
	IdempotencyKey string                     `json:"idempotency_key,omitempty"`
}

// ManagedInferenceResponse is the buffered, typed response for POST /v1/ext/inference/managed.
// Content is always empty when Action is rejected, abstained, fallback_unavailable, or error.
type ManagedInferenceResponse struct {
	Action              reliability.ResolutionAction `json:"action"`
	Outcome             reliability.Outcome          `json:"outcome"`
	Content             string                       `json:"content,omitempty"`
	Model               string                       `json:"model"`
	ConnectorID         string                       `json:"connector_id"`
	Report              reliability.Report           `json:"report"`
	Attempts            []reliability.AttemptRecord  `json:"attempts,omitempty"`
	Usage               reliability.Usage            `json:"usage"`
	FallbackUnavailable bool                         `json:"fallback_unavailable,omitempty"`
	ErrorCode           reliability.ErrorCode        `json:"error_code,omitempty"`
	ErrorMessage        string                       `json:"error_message,omitempty"`
}

// ManagedModelInvoker executes a single buffered model request through an
// authorized connector tunnel (injectable for deterministic tests).
type ManagedModelInvoker func(ctx context.Context, actor authz.Principal, connectorID, model string, messages []map[string]any, format json.RawMessage, temp *float64, maxTokens int) (content string, inTokens, outTokens int, err error)

type appAuthContext struct {
	principal authz.Principal
	grant     AppGrant
}

func (a appAuthContext) ActorID() string        { return a.principal.AppID }
func (a appAuthContext) ScopeID() string        { return a.grant.ID }
func (a appAuthContext) AllowCrossDevice() bool { return false }
func (a appAuthContext) Opaque() any            { return a }

type appManagedResolver struct {
	grant         AppGrant
	connRec       tunnel.ConnectorRecord
	primaryModel  string
	verifierModel string
	now           func() time.Time
	store         Store
}

func (r appManagedResolver) Resolve(ctx context.Context, _ reliability.AuthContext, req reliability.ModelResolveRequest) (reliability.ResolvedModel, error) {
	if req.AllowCrossDevice {
		return reliability.ResolvedModel{}, reliability.NewError(reliability.ErrCodeCrossDeviceDenied, "app grants are scoped to one connector; cross-device transfer denied")
	}

	targetModel := r.primaryModel
	if req.Role == reliability.RoleVerification && r.verifierModel != "" {
		targetModel = r.verifierModel
	} else if req.Preferred != nil && strings.TrimSpace(req.Preferred.Model) != "" {
		targetModel = strings.TrimSpace(req.Preferred.Model)
	}

	// Re-validate app grant for the selected verifier/repair model on every route.
	now := r.now().UTC()
	var usage DailyUsage
	if r.store.DB != nil {
		usage, _ = r.store.GetDailyUsage(ctx, r.grant.ID, UsageDateInTZ(now, r.grant.Timezone))
	}
	dec := EvaluateAppGrant(now, r.grant, usage, authz.ModelUse, targetModel, "")
	if !dec.Allowed {
		return reliability.ResolvedModel{}, reliability.NewError(reliability.ErrCodeAuthDenied, "model not permitted by app grant: "+dec.Reason)
	}

	independent := !strings.EqualFold(targetModel, r.primaryModel)
	if req.RequireIndependent && !independent {
		return reliability.ResolvedModel{}, reliability.NewError(reliability.ErrCodeModelUnavailable, "independent verifier model required but not configured or permitted")
	}

	return reliability.ResolvedModel{
		Model: reliability.ModelRef{
			Model:       targetModel,
			ConnectorID: r.connRec.ID,
		},
		Independent: independent,
		CrossDevice: false,
		Grant:       r.connRec.ID,
	}, nil
}

type appManagedExecutor struct {
	principal authz.Principal
	invoker   ManagedModelInvoker
}

func (e appManagedExecutor) Execute(ctx context.Context, _ reliability.AuthContext, req reliability.ModelRequest) (reliability.ModelResponse, error) {
	connID, _ := req.Grant.(string)
	if connID == "" {
		return reliability.ModelResponse{}, reliability.NewError(reliability.ErrCodeAuthDenied, "missing verified connector grant")
	}
	msgs := make([]map[string]any, 0, 2)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": req.SystemPrompt})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": req.Prompt})

	start := time.Now()
	content, inTok, outTok, err := e.invoker(ctx, e.principal, connID, req.Target.Model, msgs, req.JSONSchema, req.Temperature, req.MaxTokens)
	if err != nil {
		return reliability.ModelResponse{}, err
	}
	return reliability.ModelResponse{
		Content:      content,
		Model:        req.Target,
		Independent:  req.RequireIndependent,
		InputTokens:  inTok,
		OutputTokens: outTok,
		Duration:     time.Since(start),
	}, nil
}

// HandleExternalManagedInference serves POST /v1/ext/inference/managed for
// external applications opting into managed reliability verification without
// altering the native Ollama-compatible proxy endpoints.
func (s Service) HandleExternalManagedInference(w http.ResponseWriter, r *http.Request) {
	_, grant, principal, err := s.authenticateAppBearer(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired app token"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxManagedRequestBytes)
	var req ManagedInferenceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid or oversized JSON request"})
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "model is required"})
		return
	}
	if len(req.Messages) == 0 && strings.TrimSpace(req.Prompt) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "messages or prompt is required"})
		return
	}
	if len(req.Schema) > MaxManagedSchemaBytes {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "schema exceeds maximum allowed size"})
		return
	}
	if len(req.References) > MaxManagedEvidenceItems {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "too many reference items"})
		return
	}

	if req.ConnectorID == "" {
		req.ConnectorID = grant.ConnectorID
	}
	if req.ConnectorID != grant.ConnectorID {
		s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference.managed", req.ConnectorID, "deny", http.StatusForbidden)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "connector not granted to this app token"})
		return
	}

	// Validate reliability options fail-closed.
	if req.Reliability != nil {
		if req.Reliability.Delivery != "" && req.Reliability.Delivery != "verified_only" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("unsupported delivery mode %q for managed inference v1 (use verified_only)", req.Reliability.Delivery)})
			return
		}
		if req.Reliability.AllowCrossDeviceTransfer != nil && *req.Reliability.AllowCrossDeviceTransfer {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":      "cross-device transfer is not permitted for single-connector app grants",
				"error_code": string(reliability.ErrCodeCrossDeviceDenied),
			})
			return
		}
	}

	policy, err := resolveManagedPolicy(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":      err.Error(),
			"error_code": string(reliability.CodeOf(err)),
		})
		return
	}

	connRec, err := s.Connectors.GetConnector(r.Context(), grant.ConnectorID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}

	// Enforce Policy intersection (AppGrant + Owner/Share with viaApp=true).
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     connRec.OwnerUserID,
		ConnectorID: connRec.ID,
	}, authz.ModelUse); err != nil {
		s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference.managed", connRec.ID, "deny", http.StatusForbidden)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "not authorized for model.use on this connector"})
		return
	}

	now := time.Now().UTC()
	appUsageDate := UsageDateInTZ(now, grant.Timezone)
	appUsage, _ := s.Store.GetDailyUsage(r.Context(), grant.ID, appUsageDate)
	appDec := EvaluateAppGrant(now, grant, appUsage, authz.ModelUse, req.Model, "")
	if !appDec.Allowed {
		s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference.managed", grant.ID, "deny", http.StatusForbidden)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": appDec.Reason})
		return
	}

	// Validate requested verifier model separately against app grant!
	verifierModel := ""
	if req.Reliability != nil && strings.TrimSpace(req.Reliability.VerifierModel) != "" {
		verifierModel = strings.TrimSpace(req.Reliability.VerifierModel)
		vDec := EvaluateAppGrant(now, grant, appUsage, authz.ModelUse, verifierModel, "")
		if !vDec.Allowed {
			s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference.managed.verifier", grant.ID, "deny", http.StatusForbidden)
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":      "verifier model not permitted by app grant: " + vDec.Reason,
				"error_code": string(reliability.ErrCodeAuthDenied),
			})
			return
		}
	}

	// Enforce underlying share limits if connector is owned by another user.
	execCtx := r.Context()
	finishShare := func() {}
	if connRec.OwnerUserID != principal.UserID {
		if s.Shares == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "share service unavailable"})
			return
		}
		sCtx, sFinish, sDec, sErr := s.Shares.EnforceAndTrack(execCtx, principal.UserID, connRec.OwnerUserID, connRec.ID, authz.ModelUse, req.Model, "", true)
		if sErr != nil {
			s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference.managed", connRec.ID, "deny", http.StatusForbidden)
			writeJSON(w, http.StatusForbidden, map[string]string{"error": sDec.Reason})
			return
		}
		execCtx = sCtx
		finishShare = sFinish
	}
	defer finishShare()

	_ = s.Store.AdjustActiveRequests(execCtx, grant.ID, appUsageDate, 1)
	appCtx, cancelApp := context.WithCancel(execCtx)
	if appDec.EffectiveDeadline != nil {
		var cancelDL context.CancelFunc
		appCtx, cancelDL = context.WithDeadline(appCtx, *appDec.EffectiveDeadline)
		defer cancelDL()
	}
	reqID := uuid.NewString()
	if s.Tracker != nil {
		s.Tracker.Register(grant.ID, reqID, cancelApp)
	}
	startedAt := time.Now()
	defer func() {
		cancelApp()
		if s.Tracker != nil {
			s.Tracker.Unregister(grant.ID, reqID)
		}
		elapsed := int64(time.Since(startedAt).Seconds())
		if elapsed < 1 {
			elapsed = 1
		}
		bgCtx, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		_ = s.Store.AddActiveRuntimeSeconds(bgCtx, grant.ID, appUsageDate, elapsed)
		_ = s.Store.AdjustActiveRequests(bgCtx, grant.ID, appUsageDate, -1)
	}()

	invoker := s.ManagedInvoker
	if invoker == nil {
		invoker = s.defaultManagedModelInvoker
	}

	statusCode, resp := executeManagedInference(appCtx, req, policy, grant, principal, connRec, verifierModel, s.Store, invoker)
	writeJSON(w, statusCode, resp)
}

func resolveManagedPolicy(req ManagedInferenceRequest) (reliability.Policy, error) {
	defaultMode := reliability.ModeFast
	var modePtr *reliability.Mode = &defaultMode
	var profilePtr *reliability.Profile
	var budgetPtr *reliability.BudgetOverride
	if req.Reliability != nil {
		if req.Reliability.Mode != nil {
			modePtr = req.Reliability.Mode
		}
		profilePtr = req.Reliability.Profile
		budgetPtr = req.Reliability.Budget
	}
	allowCross := false
	pol, err := reliability.ResolvePolicy(reliability.PolicyLayers{
		Request: &reliability.PolicyOverride{
			Mode:    modePtr,
			Profile: profilePtr,
			Budget:  budgetPtr,
		},
		Server: &reliability.ServerConstraints{
			AllowCrossDeviceTransfer: &allowCross,
		},
	})
	if err != nil {
		return reliability.Policy{}, err
	}
	if pol.Mode != reliability.ModeOff && len(pol.RequiredValidators) == 0 {
		pol.RequiredValidators = []string{reliability.ValidatorNameCitation}
		if len(bytes.TrimSpace(req.Schema)) > 0 {
			pol.RequiredValidators = append([]string{reliability.ValidatorNameSchema}, pol.RequiredValidators...)
		}
	}
	return pol, nil
}

func executeManagedInference(
	ctx context.Context,
	req ManagedInferenceRequest,
	policy reliability.Policy,
	grant AppGrant,
	principal authz.Principal,
	connRec tunnel.ConnectorRecord,
	verifierModel string,
	store Store,
	invoker ManagedModelInvoker,
) (int, ManagedInferenceResponse) {
	ledger := reliability.NewEvidenceLedger("app:"+grant.ID, reliability.EvidenceLimits{
		MaxItems:      MaxManagedEvidenceItems,
		MaxTotalBytes: MaxManagedEvidenceBytes,
	})
	for _, ref := range req.References {
		if _, err := ledger.AddCallerReference(ref.Title, ref.SourceURI, ref.SourcePath, ref.Content, reliability.OriginCallerReference); err != nil {
			code := reliability.CodeOf(err)
			return http.StatusBadRequest, ManagedInferenceResponse{
				Action:       reliability.ResolutionError,
				Outcome:      reliability.OutcomeError,
				Model:        req.Model,
				ConnectorID:  connRec.ID,
				ErrorCode:    code,
				ErrorMessage: err.Error(),
			}
		}
	}

	messages := req.Messages
	promptText := req.Prompt
	if len(messages) == 0 {
		messages = []map[string]any{{"role": "user", "content": req.Prompt}}
	} else if promptText == "" {
		if content, _ := messages[len(messages)-1]["content"].(string); content != "" {
			promptText = content
		}
	}

	// Execute initial generation (tool-free in v1).
	genContent, inTok, outTok, genErr := invoker(ctx, principal, connRec.ID, req.Model, messages, req.Schema, nil, 0)
	if genErr != nil {
		code := reliability.CodeOf(genErr)
		status := http.StatusBadGateway
		if code == reliability.ErrCodeCanceled || code == reliability.ErrCodeDeadlineExceeded {
			status = http.StatusRequestTimeout
		}
		return status, ManagedInferenceResponse{
			Action:       reliability.ResolutionError,
			Outcome:      reliability.OutcomeError,
			Model:        req.Model,
			ConnectorID:  connRec.ID,
			ErrorCode:    code,
			ErrorMessage: genErr.Error(),
		}
	}

	reg := reliability.NewRegistry()
	_ = reg.RegisterBuiltinDeterministicValidators(reliability.SchemaOptions{})
	_ = reg.Register(reliability.NewSemanticValidator(reliability.NewLLMCriticVerifier(reliability.CriticOptions{}), nil, nil))

	resolver := appManagedResolver{
		grant:         grant,
		connRec:       connRec,
		primaryModel:  req.Model,
		verifierModel: verifierModel,
		now:           time.Now,
		store:         store,
	}
	executor := appManagedExecutor{
		principal: principal,
		invoker:   invoker,
	}
	engine, _ := reliability.NewEngine(reg, reliability.WithResolver(resolver), reliability.WithExecutor(executor))
	corrector := reliability.NewCorrector(engine, resolver, executor, nil)

	corrOut, corrErr := corrector.Resolve(ctx, reliability.CorrectiveRequest{
		Policy: policy,
		Input: reliability.Input{
			TurnID:   uuid.NewString(),
			Prompt:   promptText,
			Response: genContent,
			Profile:  policy.Profile,
			Model:    reliability.ModelRef{Model: req.Model, ConnectorID: connRec.ID},
			Schema:   req.Schema,
			Ledger:   ledger,
			Auth:     appAuthContext{principal: principal, grant: grant},
		},
	})

	totalUsage := corrOut.TotalUsage
	totalUsage.ModelCalls++
	totalUsage.Tokens += inTok + outTok

	accepted := corrOut.Action == reliability.ResolutionAccepted ||
		corrOut.Action == reliability.ResolutionRepaired ||
		corrOut.Action == reliability.ResolutionEscalated ||
		corrOut.Action == reliability.ResolutionWarned

	resp := ManagedInferenceResponse{
		Action:              corrOut.Action,
		Outcome:             corrOut.FinalReport.Outcome,
		Model:               req.Model,
		ConnectorID:         connRec.ID,
		Report:              corrOut.FinalReport,
		Attempts:            corrOut.Attempts,
		Usage:               totalUsage,
		FallbackUnavailable: corrOut.FallbackUnavailable,
		ErrorCode:           corrOut.FinalReport.ErrorCode,
		ErrorMessage:        corrOut.FinalReport.ErrorMessage,
	}

	// Never leak rejected/abstained/error draft content!
	if accepted {
		resp.Content = corrOut.FinalResponse
		return http.StatusOK, resp
	}

	if corrErr != nil && resp.ErrorCode == "" {
		resp.ErrorCode = reliability.CodeOf(corrErr)
		resp.ErrorMessage = corrErr.Error()
	}

	switch corrOut.Action {
	case reliability.ResolutionFallbackUnavailable:
		return http.StatusServiceUnavailable, resp
	case reliability.ResolutionRejected, reliability.ResolutionAbstained:
		return http.StatusUnprocessableEntity, resp
	default:
		if resp.ErrorCode == reliability.ErrCodeCanceled || resp.ErrorCode == reliability.ErrCodeDeadlineExceeded {
			return http.StatusRequestTimeout, resp
		}
		if resp.ErrorCode == reliability.ErrCodeAuthDenied || resp.ErrorCode == reliability.ErrCodeCrossDeviceDenied {
			return http.StatusForbidden, resp
		}
		return http.StatusUnprocessableEntity, resp
	}
}

func (s Service) defaultManagedModelInvoker(
	ctx context.Context,
	actor authz.Principal,
	connectorID, model string,
	messages []map[string]any,
	format json.RawMessage,
	temp *float64,
	maxTokens int,
) (string, int, int, error) {
	reqBody := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	}
	if len(bytes.TrimSpace(format)) > 0 {
		reqBody["format"] = json.RawMessage(format)
	}
	opts := map[string]any{}
	if temp != nil {
		opts["temperature"] = *temp
	}
	if maxTokens > 0 {
		opts["num_predict"] = maxTokens
	}
	if len(opts) > 0 {
		reqBody["options"] = opts
	}
	wireBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", 0, 0, err
	}

	var (
		fullText strings.Builder
		partial  bytes.Buffer
		inTok    int
		outTok   int
		sawDone  bool
	)
	processLine := func(line []byte) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			return
		}
		var chunk struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			Done            bool `json:"done"`
			PromptEvalCount int  `json:"prompt_eval_count"`
			EvalCount       int  `json:"eval_count"`
		}
		if json.Unmarshal(line, &chunk) != nil {
			return
		}
		fullText.WriteString(chunk.Message.Content)
		if chunk.Done {
			sawDone = true
			inTok = chunk.PromptEvalCount
			outTok = chunk.EvalCount
		}
	}

	err = s.Hub.RouteStream(ctx, tunnel.RouteRequest{
		ConnectorID: connectorID,
		Actor:       actor,
		Action:      authz.ModelUse,
		StreamType:  tunnel.StreamModel,
		Envelope: tunnel.StreamEnvelope{
			RequestID:   uuid.NewString(),
			Service:     "ollama",
			TargetID:    "/api/chat",
			Method:      http.MethodPost,
			ContentType: "application/json",
		},
		Body: wireBody,
	}, nil, func(chunk []byte) error {
		partial.Write(chunk)
		sc := bufio.NewScanner(&partial)
		data := partial.Bytes()
		for {
			idx := bytes.IndexByte(data, '\n')
			if idx < 0 {
				break
			}
			line := append([]byte(nil), data[:idx]...)
			data = data[idx+1:]
			processLine(line)
		}
		rem := append([]byte(nil), data...)
		partial.Reset()
		partial.Write(rem)
		_ = sc
		return nil
	})
	if partial.Len() > 0 {
		processLine(partial.Bytes())
	}
	if err != nil {
		return "", 0, 0, err
	}
	if !sawDone {
		return "", 0, 0, errors.New("model stream ended before final marker")
	}
	return fullText.String(), inTok, outTok, nil
}
