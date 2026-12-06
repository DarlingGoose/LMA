package apps

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/shares"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type AuditFunc func(ctx context.Context, actorKind, actorID, operation, targetID, decision string, statusCode int)

type Service struct {
	Store       Store
	Connectors  tunnel.Store
	Shares      *shares.Service
	Hub         *tunnel.Hub
	Policy      authz.Policy
	Tracker     *ActiveTracker
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
	AccessTTL      time.Duration
	RefreshTTL     time.Duration
	OnAudit        AuditFunc
	ManagedInvoker ManagedModelInvoker
}

func (s Service) accessTTL() time.Duration {
	if s.AccessTTL > 0 {
		return s.AccessTTL
	}
	return 1 * time.Hour
}

func (s Service) refreshTTL() time.Duration {
	if s.RefreshTTL > 0 {
		return s.RefreshTTL
	}
	return 30 * 24 * time.Hour
}

func (s Service) audit(ctx context.Context, actorKind, actorID, op, target, decision string, code int) {
	if s.OnAudit != nil {
		s.OnAudit(ctx, actorKind, actorID, op, target, decision, code)
	}
}

func (s Service) requireBrowserUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return "", false
	}
	u, err := s.SessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return u.UserID, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s Service) authenticateAppBearer(r *http.Request) (TokenRecord, AppGrant, authz.Principal, error) {
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(raw, "Bearer ") {
		return TokenRecord{}, AppGrant{}, authz.Principal{}, ErrUnauthorized
	}
	plain := strings.TrimSpace(strings.TrimPrefix(raw, "Bearer "))
	tok, grant, err := s.Store.LookupAccessToken(r.Context(), plain)
	if err != nil {
		return TokenRecord{}, AppGrant{}, authz.Principal{}, ErrUnauthorized
	}
	principal := authz.Principal{
		Kind:   authz.AppPrincipal,
		UserID: tok.UserID,
		AppID:  tok.AppID,
	}
	return tok, grant, principal, nil
}

// HandleRegisterApp serves POST /v1/apps.
func (s Service) HandleRegisterApp(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Name            string   `json:"name"`
		Publisher       string   `json:"publisher"`
		ClientType      string   `json:"client_type"`
		RedirectURIs    []string `json:"redirect_uris"`
		RequestedScopes []string `json:"requested_scopes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	created, secret, err := s.Store.CreateApp(r.Context(), AppRecord{
		Name:            req.Name,
		Publisher:       req.Publisher,
		OwnerUserID:     userID,
		ClientType:      req.ClientType,
		RedirectURIs:    req.RedirectURIs,
		RequestedScopes: req.RequestedScopes,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), string(authz.BrowserPrincipal), userID, "app.register", created.ID, "allow", http.StatusCreated)
	resp := map[string]any{"app": created}
	if secret != "" {
		resp["client_secret"] = secret // returned once only; stored as hash
	}
	writeJSON(w, http.StatusCreated, resp)
}

// HandleListAppsAndGrants serves GET /v1/apps.
func (s Service) HandleListAppsAndGrants(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	appsList, err := s.Store.ListApps(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	grants, err := s.Store.ListGrantsByUser(r.Context(), userID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if appsList == nil {
		appsList = []AppRecord{}
	}
	if grants == nil {
		grants = []AppGrant{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apps":   appsList,
		"grants": grants,
	})
}

// HandleAuthorize serves POST /v1/oauth/authorize (explicit user consent creating a grant + single-use PKCE code).
func (s Service) HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		AppID               string     `json:"app_id"`
		RedirectURI         string     `json:"redirect_uri"`
		State               string     `json:"state"`
		CodeChallenge       string     `json:"code_challenge"`
		CodeChallengeMethod string     `json:"code_challenge_method"`
		ConnectorID         string     `json:"connector_id"`
		Scopes              []string   `json:"scopes"`
		ModelAllowlist      []string   `json:"model_allowlist"`
		ToolAllowlist       []string   `json:"tool_allowlist"`
		AllowInstructions   bool       `json:"allow_instructions"`
		Timezone            string     `json:"timezone"`
		DailyWindowStart    string     `json:"daily_window_start"`
		DailyWindowEnd      string     `json:"daily_window_end"`
		AccessEndAt         *time.Time `json:"access_end_at"`
		MaxLifespanDays     int        `json:"max_lifespan_days"`
		DailyRuntimeMinutes int        `json:"daily_runtime_minutes"`
		MaxConcurrency      int        `json:"max_concurrency"`
		Priority            int        `json:"priority"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	app, err := s.Store.GetApp(r.Context(), req.AppID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}

	// Exact redirect_uri binding.
	redirMatched := false
	for _, allowed := range app.RedirectURIs {
		if allowed == req.RedirectURI {
			redirMatched = true
			break
		}
	}
	if !redirMatched {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "redirect_uri does not match registered URI"})
		return
	}
	if strings.ToUpper(strings.TrimSpace(req.CodeChallengeMethod)) != "S256" || strings.TrimSpace(req.CodeChallenge) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "PKCE code_challenge with S256 is required"})
		return
	}

	// Verify the user actually owns or holds an active allow_app_use share for the selected connector.
	connRec, err := s.Connectors.GetConnector(r.Context(), req.ConnectorID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}
	if connRec.OwnerUserID != userID {
		if s.Shares == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "cannot delegate a shared connector without share service"})
			return
		}
		okShare, _ := s.Shares.Store.AllowedShare(r.Context(), userID, connRec.OwnerUserID, connRec.ID, authz.ModelUse, true)
		if !okShare {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "connector owner has not enabled allow_app_use for your share"})
			return
		}
	}

	// Default scopes: connector.read + model.use only; no files/chat/exec by default.
	scopes := req.Scopes
	if len(scopes) == 0 {
		scopes = []string{string(authz.ConnectorRead), string(authz.ModelUse)}
	}

	grant, err := s.Store.CreateGrant(r.Context(), AppGrant{
		AppID:               app.ID,
		UserID:              userID,
		ConnectorID:         connRec.ID,
		Scopes:              scopes,
		ModelAllowlist:      req.ModelAllowlist,
		ToolAllowlist:       req.ToolAllowlist,
		AllowInstructions:   req.AllowInstructions,
		Timezone:            req.Timezone,
		DailyWindowStart:    req.DailyWindowStart,
		DailyWindowEnd:      req.DailyWindowEnd,
		AccessEndAt:         req.AccessEndAt,
		MaxLifespanDays:     req.MaxLifespanDays,
		DailyRuntimeMinutes: req.DailyRuntimeMinutes,
		MaxConcurrency:      req.MaxConcurrency,
		Priority:            req.Priority,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	plainCode, err := RandomToken(AuthCodePrefix)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "code generation failed"})
		return
	}
	if err := s.Store.CreateAuthCode(r.Context(), AuthCodeRecord{
		CodeHash:            HashToken(plainCode),
		AppID:               app.ID,
		UserID:              userID,
		GrantID:             grant.ID,
		RedirectURI:         req.RedirectURI,
		CodeChallenge:       req.CodeChallenge,
		CodeChallengeMethod: "S256",
		ExpiresAt:           time.Now().UTC().Add(5 * time.Minute),
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	s.audit(r.Context(), string(authz.BrowserPrincipal), userID, "app.authorize", grant.ID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{
		"code":         plainCode,
		"state":        req.State,
		"redirect_uri": req.RedirectURI,
		"grant":        grant,
	})
}

// HandleToken serves POST /v1/oauth/token (public OAuth token endpoint).
func (s Service) HandleToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GrantType    string `json:"grant_type"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		Code         string `json:"code"`
		RedirectURI  string `json:"redirect_uri"`
		CodeVerifier string `json:"code_verifier"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	app, err := s.Store.GetApp(r.Context(), req.ClientID)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	if app.ClientType == "confidential" {
		if req.ClientSecret == "" || subtle.ConstantTimeCompare([]byte(HashToken(req.ClientSecret)), []byte(app.ClientSecretHash)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
			return
		}
	}

	switch req.GrantType {
	case "authorization_code":
		codeRec, err := s.Store.ConsumeAuthCode(r.Context(), HashToken(req.Code))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": err.Error()})
			return
		}
		if codeRec.AppID != app.ID || codeRec.RedirectURI != req.RedirectURI {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "client_id or redirect_uri mismatch"})
			return
		}
		if !VerifyPKCE(req.CodeVerifier, codeRec.CodeChallenge, codeRec.CodeChallengeMethod) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "PKCE verification failed"})
			return
		}
		acc, ref, rec, err := s.Store.IssueTokens(r.Context(), codeRec.GrantID, app.ID, codeRec.UserID, s.accessTTL(), s.refreshTTL())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"token_type":    "Bearer",
			"access_token":  acc,
			"refresh_token": ref,
			"expires_in":    int(time.Until(rec.ExpiresAt).Seconds()),
			"grant_id":      rec.GrantID,
		})

	case "refresh_token":
		acc, ref, rec, err := s.Store.RotateRefreshToken(r.Context(), req.RefreshToken, app.ID, s.accessTTL(), s.refreshTTL())
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_grant", "error_description": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"token_type":    "Bearer",
			"access_token":  acc,
			"refresh_token": ref,
			"expires_in":    int(time.Until(rec.ExpiresAt).Seconds()),
			"grant_id":      rec.GrantID,
		})

	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

// HandleUpdateGrant serves PATCH /v1/apps/grants/{grantId}.
func (s Service) HandleUpdateGrant(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	grantID := mux.Vars(r)["grantId"]
	existing, err := s.Store.GetGrant(r.Context(), grantID)
	if err != nil || existing.UserID != userID {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "grant not found"})
		return
	}
	var patch struct {
		ModelAllowlist      []string `json:"model_allowlist"`
		AllowInstructions   *bool    `json:"allow_instructions"`
		DailyRuntimeMinutes *int     `json:"daily_runtime_minutes"`
		MaxConcurrency      *int     `json:"max_concurrency"`
	}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if patch.ModelAllowlist != nil {
		existing.ModelAllowlist = patch.ModelAllowlist
	}
	if patch.AllowInstructions != nil {
		existing.AllowInstructions = *patch.AllowInstructions
	}
	if patch.DailyRuntimeMinutes != nil {
		existing.DailyRuntimeMinutes = *patch.DailyRuntimeMinutes
	}
	if patch.MaxConcurrency != nil {
		existing.MaxConcurrency = *patch.MaxConcurrency
	}
	updated, err := s.Store.UpdateGrant(r.Context(), existing)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// HandleRevokeGrant serves DELETE /v1/apps/grants/{grantId}.
func (s Service) HandleRevokeGrant(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	grantID := mux.Vars(r)["grantId"]
	if err := s.Store.RevokeGrant(r.Context(), grantID, userID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if s.Tracker != nil {
		s.Tracker.CancelGrant(grantID)
	}
	s.audit(r.Context(), string(authz.BrowserPrincipal), userID, "app.revoke", grantID, "allow", http.StatusNoContent)
	w.WriteHeader(http.StatusNoContent)
}

// HandleExternalConnectors serves GET /v1/ext/connectors (authenticated strictly by lma_app_ bearer token).
func (s Service) HandleExternalConnectors(w http.ResponseWriter, r *http.Request) {
	_, grant, principal, err := s.authenticateAppBearer(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired app token"})
		return
	}
	connRec, err := s.Connectors.GetConnector(r.Context(), grant.ConnectorID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"connectors": []any{}})
		return
	}
	// Check full authorization intersection (app grant + owner or allow_app_use share).
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     connRec.OwnerUserID,
		ConnectorID: connRec.ID,
	}, authz.ConnectorRead); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"connectors": []any{}})
		return
	}

	now := time.Now().UTC()
	var permittedModels []string
	if connRec.Capabilities.Ollama != nil {
		var shareAllowed map[string]bool
		shareAll := true
		if connRec.OwnerUserID != principal.UserID && s.Shares != nil {
			shareAllowed, shareAll = s.Shares.AllowedModelsForRecipient(r.Context(), principal.UserID, connRec.ID)
		}
		for _, m := range connRec.Capabilities.Ollama.Models {
			if !shareAll && !shareAllowed[strings.ToLower(m.Name)] {
				continue
			}
			for _, gm := range grant.ModelAllowlist {
				if strings.EqualFold(strings.TrimSpace(gm), m.Name) {
					permittedModels = append(permittedModels, m.Name)
					break
				}
			}
		}
	}
	if permittedModels == nil {
		permittedModels = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connectors": []map[string]any{
			{
				"connector_id":   connRec.ID,
				"device_name":    connRec.DeviceName,
				"online":         connRec.IsRoutable(now),
				"allowed_models": permittedModels,
				"grant_id":       grant.ID,
			},
		},
	})
}

// HandleExternalInferenceStream serves POST /v1/ext/inference/stream for external apps (such as jpn-learning).
func (s Service) HandleExternalInferenceStream(w http.ResponseWriter, r *http.Request) {
	_, grant, principal, err := s.authenticateAppBearer(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired app token"})
		return
	}
	var req struct {
		ConnectorID string           `json:"connector_id"`
		Model       string           `json:"model"`
		Messages    []map[string]any `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ConnectorID == "" {
		req.ConnectorID = grant.ConnectorID
	}
	if req.ConnectorID != grant.ConnectorID {
		s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference", req.ConnectorID, "deny", http.StatusForbidden)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "connector not granted to this app token"})
		return
	}

	connRec, err := s.Connectors.GetConnector(r.Context(), grant.ConnectorID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}

	// 1. Check Policy intersection (AppGrant + Owner/Share with viaApp=true).
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     connRec.OwnerUserID,
		ConnectorID: connRec.ID,
	}, authz.ModelUse); err != nil {
		s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference", connRec.ID, "deny", http.StatusForbidden)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "not authorized for model.use on this connector"})
		return
	}

	// 2. Check AppGrant limits (model allowlist, window, runtime, concurrency).
	now := time.Now().UTC()
	appUsageDate := UsageDateInTZ(now, grant.Timezone)
	appUsage, _ := s.Store.GetDailyUsage(r.Context(), grant.ID, appUsageDate)
	appDec := EvaluateAppGrant(now, grant, appUsage, authz.ModelUse, req.Model, "")
	if !appDec.Allowed {
		s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference", grant.ID, "deny", http.StatusForbidden)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": appDec.Reason})
		return
	}

	// 3. If connector belongs to another user (shared), ALSO enforce & charge the underlying share (viaApp=true)!
	execCtx := r.Context()
	finishShare := func() {}
	if connRec.OwnerUserID != principal.UserID {
		if s.Shares == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "share service unavailable"})
			return
		}
		sCtx, sFinish, sDec, sErr := s.Shares.EnforceAndTrack(execCtx, principal.UserID, connRec.OwnerUserID, connRec.ID, authz.ModelUse, req.Model, "", true)
		if sErr != nil {
			s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference", connRec.ID, "deny", http.StatusForbidden)
			writeJSON(w, http.StatusForbidden, map[string]string{"error": sDec.Reason})
			return
		}
		execCtx = sCtx
		finishShare = sFinish
	}
	defer finishShare()

	// 4. Track & charge app grant active runtime + cancel on app revocation!
	_ = s.Store.AdjustActiveRequests(execCtx, grant.ID, appUsageDate, 1)
	appCtx, cancelApp := context.WithCancel(execCtx)
	if appDec.EffectiveDeadline != nil {
		var cancelDL context.CancelFunc
		appCtx, cancelDL = context.WithDeadline(appCtx, *appDec.EffectiveDeadline)
		prev := cancelApp
		cancelApp = func() {
			cancelDL()
			prev()
		}
	}
	reqID := uuid.NewString()
	if s.Tracker != nil {
		s.Tracker.Register(grant.ID, reqID, cancelApp)
	}
	startExec := time.Now().UTC()
	defer func() {
		cancelApp()
		if s.Tracker != nil {
			s.Tracker.Unregister(grant.ID, reqID)
		}
		elapsed := int64(time.Since(startExec).Seconds())
		if elapsed < 1 {
			elapsed = 1
		}
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer bgCancel()
		_ = s.Store.AddActiveRuntimeSeconds(bgCtx, grant.ID, appUsageDate, elapsed)
		_ = s.Store.AdjustActiveRequests(bgCtx, grant.ID, appUsageDate, -1)
	}()

	// Route streamed Ollama inference over the tunnel; never inject private user instructions by default.
	ollamaReq, _ := json.Marshal(map[string]any{
		"model":    req.Model,
		"messages": req.Messages,
		"stream":   true,
	})

	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")

	routeErr := s.Hub.RouteStream(
		appCtx,
		tunnel.RouteRequest{
			ConnectorID: connRec.ID,
			StreamType:  tunnel.StreamModel,
			Actor:       principal,
			Action:      authz.ModelUse,
			Envelope: tunnel.StreamEnvelope{
				RequestID:   uuid.NewString(),
				Service:     "ollama",
				TargetID:    "/api/chat",
				Method:      http.MethodPost,
				ContentType: "application/json",
			},
			Body: ollamaReq,
		},
		func(hdr tunnel.StreamEnvelope) error {
			if hdr.ErrorCode != "" {
				return errors.New(hdr.ErrorMessage)
			}
			return nil
		},
		func(chunk []byte) error {
			_, werr := w.Write(chunk)
			if flusher != nil {
				flusher.Flush()
			}
			return werr
		},
	)
	if routeErr != nil {
		s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference", connRec.ID, "error", http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, `{"error":%q}`+"\n", routeErr.Error())
		return
	}
	s.audit(r.Context(), string(authz.AppPrincipal), principal.AppID, "ext.inference", connRec.ID, "allow", http.StatusOK)
}
