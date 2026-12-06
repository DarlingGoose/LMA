package shares

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/credentials/user"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type UserLookup interface {
	GetUserByID(ctx context.Context, id string) (*user.User, error)
	GetUserByUsername(ctx context.Context, username string) (*user.User, error)
}

type AuditFunc func(ctx context.Context, actorUserID, operation, scopeKind, scopeID, targetID, decision string, statusCode int)

type Service struct {
	Store       Store
	Connectors  tunnel.Store
	Users       UserLookup
	Tracker     *ActiveTracker
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
	OnAudit     AuditFunc
}

func (s Service) audit(ctx context.Context, actorID, op, targetID, decision string, code int) {
	if s.OnAudit != nil {
		s.OnAudit(ctx, actorID, op, string(authz.UserScope), actorID, targetID, decision, code)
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

func (s Service) enrichNames(ctx context.Context, list []ShareRecord) []ShareRecord {
	now := time.Now().UTC()
	for i := range list {
		if s.Users != nil {
			if u, err := s.Users.GetUserByID(ctx, list[i].OwnerUserID); err == nil && u != nil {
				list[i].OwnerUsername = u.Username
			}
			if u, err := s.Users.GetUserByID(ctx, list[i].RecipientUserID); err == nil && u != nil {
				list[i].RecipientUsername = u.Username
			}
		}
		if rec, err := s.Connectors.GetConnector(ctx, list[i].ConnectorID); err == nil {
			list[i].ConnectorName = rec.DeviceName
		}
		usageDate := UsageDateInTimezone(now, list[i].Timezone)
		if usage, err := s.Store.GetDailyUsage(ctx, list[i].ID, usageDate); err == nil {
			list[i].ActiveRequests = usage.ActiveRequests
			list[i].DailyUsedSeconds = usage.ActiveSeconds
		}
	}
	return list
}

// EnforceAndTrack checks an active share for a non-owner request, acquires a concurrency
// slot, returns a deadline-bounded context + finish callback that records ONLY active
// execution seconds (not queue wait) and releases the slot.
func (s Service) EnforceAndTrack(
	ctx context.Context,
	recipientUserID, ownerUserID, connectorID string,
	action authz.Action,
	model, tool string,
	viaApp bool,
) (context.Context, func(), AccessDecision, error) {
	if recipientUserID == ownerUserID {
		return ctx, func() {}, AccessDecision{Allowed: true}, nil
	}
	list, err := s.Store.ListActiveForRecipientAndConnector(ctx, recipientUserID, connectorID)
	if err != nil {
		return ctx, nil, AccessDecision{}, err
	}
	now := time.Now().UTC()
	var lastDenied AccessDecision
	for _, rec := range list {
		if rec.OwnerUserID != ownerUserID {
			continue
		}
		usageDate := UsageDateInTimezone(now, rec.Timezone)
		usage, _ := s.Store.GetDailyUsage(ctx, rec.ID, usageDate)
		dec := EvaluateAccess(now, rec, usage, AccessRequest{
			Action: action,
			Model:  model,
			Tool:   tool,
			ViaApp: viaApp,
		})
		if !dec.Allowed {
			lastDenied = dec
			continue
		}

		// Acquire active concurrency slot & track execution runtime.
		_ = s.Store.AdjustActiveRequests(ctx, rec.ID, usageDate, 1)
		reqCtx, cancel := context.WithCancel(ctx)
		if dec.EffectiveDeadline != nil {
			var cancelDL context.CancelFunc
			reqCtx, cancelDL = context.WithDeadline(reqCtx, *dec.EffectiveDeadline)
			prevCancel := cancel
			cancel = func() {
				cancelDL()
				prevCancel()
			}
		}
		reqID := uuid.NewString()
		if s.Tracker != nil {
			s.Tracker.Register(rec.ID, reqID, cancel)
		}
		startExec := time.Now().UTC()

		finish := func() {
			cancel()
			if s.Tracker != nil {
				s.Tracker.Unregister(rec.ID, reqID)
			}
			elapsed := int64(time.Since(startExec).Seconds())
			if elapsed < 1 {
				elapsed = 1
			}
			bgCtx, bgCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer bgCancel()
			_ = s.Store.AddActiveRuntimeSeconds(bgCtx, rec.ID, usageDate, elapsed)
			_ = s.Store.AdjustActiveRequests(bgCtx, rec.ID, usageDate, -1)
		}
		return reqCtx, finish, dec, nil
	}
	// Fallback: check shared-workspace device shares for this recipient & connector.
	if !viaApp {
		if wsShares, werr := s.Store.ListWorkspaceDeviceSharesForUserAndConnector(ctx, recipientUserID, connectorID); werr == nil {
			for _, ws := range wsShares {
				if ws.OwnerUserID != ownerUserID {
					continue
				}
				switch action {
				case authz.ConnectorRead:
					if ws.AllowModels || ws.AllowMCP {
						return ctx, func() {}, AccessDecision{Allowed: true, ShareID: "ws:" + ws.WorkspaceID}, nil
					}
				case authz.ModelUse:
					if ws.PermitsModel(model) {
						return ctx, func() {}, AccessDecision{Allowed: true, ShareID: "ws:" + ws.WorkspaceID}, nil
					}
				case authz.MCPRead, authz.MCPCall:
					srvID := tool
					if idx := strings.IndexByte(srvID, '/'); idx > 0 {
						srvID = srvID[:idx]
					}
					if ws.AllowMCP && (srvID == "" || ws.PermitsMCPServer(srvID)) {
						return ctx, func() {}, AccessDecision{Allowed: true, ShareID: "ws:" + ws.WorkspaceID}, nil
					}
				}
			}
		}
	}
	if lastDenied.Reason == "" {
		lastDenied.Reason = "no active share grants this capability"
	}
	return ctx, nil, lastDenied, ErrForbidden
}

// AllowedModelsForRecipient returns the exact set of models permitted by active shares
// (both direct user shares and shared-workspace device shares) for (recipientUserID, connectorID).
func (s Service) AllowedModelsForRecipient(ctx context.Context, recipientUserID, connectorID string) (map[string]bool, bool) {
	list, err := s.Store.ListActiveForRecipientAndConnector(ctx, recipientUserID, connectorID)
	allowed := make(map[string]bool)
	allModels := false
	now := time.Now().UTC()
	if err == nil {
		for _, rec := range list {
			usageDate := UsageDateInTimezone(now, rec.Timezone)
			usage, _ := s.Store.GetDailyUsage(ctx, rec.ID, usageDate)
			dec := EvaluateAccess(now, rec, usage, AccessRequest{Action: authz.ConnectorRead})
			if !dec.Allowed {
				continue
			}
			if rec.AllowAllModels && rec.AllowAllModelsConfirm {
				allModels = true
				continue
			}
			for _, m := range rec.ModelAllowlist {
				allowed[strings.ToLower(strings.TrimSpace(m))] = true
			}
		}
	}
	if wsShares, werr := s.Store.ListWorkspaceDeviceSharesForUserAndConnector(ctx, recipientUserID, connectorID); werr == nil {
		for _, ws := range wsShares {
			if !ws.AllowModels {
				continue
			}
			if len(ws.AllowedModels) == 0 {
				allModels = true
				continue
			}
			for _, m := range ws.AllowedModels {
				allowed[strings.ToLower(strings.TrimSpace(m))] = true
			}
		}
	}
	return allowed, allModels
}

// HandleCreateShare serves POST /v1/shares (owner creates invitation for existing user).
func (s Service) HandleCreateShare(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		ConnectorID           string                     `json:"connector_id"`
		RecipientUsername     string                     `json:"recipient_username"`
		RecipientUserID       string                     `json:"recipient_user_id"`
		ProjectID             string                     `json:"project_id"`
		Capabilities          map[string]CapabilityGrant `json:"capabilities"`
		ModelAllowlist        []string                   `json:"model_allowlist"`
		AllowAllModels        bool                       `json:"allow_all_models"`
		AllowAllModelsConfirm bool                       `json:"allow_all_models_confirmed"`
		ToolAllowlist         []string                   `json:"tool_allowlist"`
		Timezone              string                     `json:"timezone"`
		AccessStartAt         *time.Time                 `json:"access_start_at"`
		AccessEndAt           *time.Time                 `json:"access_end_at"`
		MaxLifespanDays       int                        `json:"max_lifespan_days"`
		DailyWindowStart      string                     `json:"daily_window_start"`
		DailyWindowEnd        string                     `json:"daily_window_end"`
		DailyRuntimeMinutes   int                        `json:"daily_runtime_minutes"`
		MaxConcurrency        int                        `json:"max_concurrency"`
		RecipientPriority     int                        `json:"recipient_priority"`
		OwnerPriority         int                        `json:"owner_priority"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}

	// Only the connector OWNER can share it (prevents recipient re-sharing).
	connRec, err := s.Connectors.GetConnector(r.Context(), req.ConnectorID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}
	if connRec.OwnerUserID != ownerID {
		s.audit(r.Context(), ownerID, "share.create", req.ConnectorID, "deny", http.StatusForbidden)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only the connector owner can share a connector"})
		return
	}

	recipientID := strings.TrimSpace(req.RecipientUserID)
	recipientName := strings.TrimPrefix(strings.TrimSpace(req.RecipientUsername), "@")
	if recipientID == "" && recipientName != "" && s.Users != nil {
		u, err := s.Users.GetUserByUsername(r.Context(), recipientName)
		if err != nil || u == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "recipient account not found"})
			return
		}
		recipientID = u.ID
	}
	if recipientID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "recipient_username or recipient_user_id is required"})
		return
	}

	created, err := s.Store.Create(r.Context(), ShareRecord{
		OwnerUserID:           ownerID,
		ConnectorID:           connRec.ID,
		RecipientUserID:       recipientID,
		ProjectID:             req.ProjectID,
		Capabilities:          req.Capabilities,
		ModelAllowlist:        req.ModelAllowlist,
		AllowAllModels:        req.AllowAllModels,
		AllowAllModelsConfirm: req.AllowAllModelsConfirm,
		ToolAllowlist:         req.ToolAllowlist,
		Timezone:              req.Timezone,
		AccessStartAt:         req.AccessStartAt,
		AccessEndAt:           req.AccessEndAt,
		MaxLifespanDays:       req.MaxLifespanDays,
		DailyWindowStart:      req.DailyWindowStart,
		DailyWindowEnd:        req.DailyWindowEnd,
		DailyRuntimeMinutes:   req.DailyRuntimeMinutes,
		MaxConcurrency:        req.MaxConcurrency,
		RecipientPriority:     req.RecipientPriority,
		OwnerPriority:         req.OwnerPriority,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), ownerID, "share.create", created.ID, "allow", http.StatusCreated)
	enriched := s.enrichNames(r.Context(), []ShareRecord{created})
	writeJSON(w, http.StatusCreated, enriched[0])
}

// HandleListShares serves GET /v1/shares.
func (s Service) HandleListShares(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	outgoing, err := s.Store.ListByOwner(r.Context(), userID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	incoming, err := s.Store.ListByRecipient(r.Context(), userID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if outgoing == nil {
		outgoing = []ShareRecord{}
	}
	if incoming == nil {
		incoming = []ShareRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"outgoing": s.enrichNames(r.Context(), outgoing),
		"incoming": s.enrichNames(r.Context(), incoming),
	})
}

// HandleRespondShare serves POST /v1/shares/{shareId}/respond.
func (s Service) HandleRespondShare(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	shareID := mux.Vars(r)["shareId"]
	var body struct {
		Decision string `json:"decision"` // accept | decline
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	accept := strings.EqualFold(strings.TrimSpace(body.Decision), "accept")
	updated, err := s.Store.Respond(r.Context(), shareID, userID, accept)
	if err != nil {
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), userID, "share.respond."+body.Decision, shareID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, updated)
}

// HandleUpdateShare serves PATCH /v1/shares/{shareId}.
func (s Service) HandleUpdateShare(w http.ResponseWriter, r *http.Request) {
	ownerID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	shareID := mux.Vars(r)["shareId"]
	existing, err := s.Store.Get(r.Context(), shareID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "share not found"})
		return
	}
	if existing.OwnerUserID != ownerID {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only the connector owner can update share limits or priority"})
		return
	}
	var patch struct {
		Capabilities          map[string]CapabilityGrant `json:"capabilities"`
		ModelAllowlist        []string                   `json:"model_allowlist"`
		AllowAllModels        *bool                      `json:"allow_all_models"`
		AllowAllModelsConfirm *bool                      `json:"allow_all_models_confirmed"`
		ToolAllowlist         []string                   `json:"tool_allowlist"`
		Timezone              *string                    `json:"timezone"`
		AccessStartAt         *time.Time                 `json:"access_start_at"`
		AccessEndAt           *time.Time                 `json:"access_end_at"`
		MaxLifespanDays       *int                       `json:"max_lifespan_days"`
		DailyWindowStart      *string                    `json:"daily_window_start"`
		DailyWindowEnd        *string                    `json:"daily_window_end"`
		DailyRuntimeMinutes   *int                       `json:"daily_runtime_minutes"`
		MaxConcurrency        *int                       `json:"max_concurrency"`
		RecipientPriority     *int                       `json:"recipient_priority"`
		OwnerPriority         *int                       `json:"owner_priority"`
	}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if patch.Capabilities != nil {
		existing.Capabilities = patch.Capabilities
	}
	if patch.ModelAllowlist != nil {
		existing.ModelAllowlist = patch.ModelAllowlist
	}
	if patch.AllowAllModels != nil {
		existing.AllowAllModels = *patch.AllowAllModels
	}
	if patch.AllowAllModelsConfirm != nil {
		existing.AllowAllModelsConfirm = *patch.AllowAllModelsConfirm
	}
	if patch.ToolAllowlist != nil {
		existing.ToolAllowlist = patch.ToolAllowlist
	}
	if patch.Timezone != nil {
		existing.Timezone = *patch.Timezone
	}
	if patch.AccessStartAt != nil {
		existing.AccessStartAt = patch.AccessStartAt
	}
	if patch.AccessEndAt != nil {
		existing.AccessEndAt = patch.AccessEndAt
	}
	if patch.MaxLifespanDays != nil {
		existing.MaxLifespanDays = *patch.MaxLifespanDays
	}
	if patch.DailyWindowStart != nil {
		existing.DailyWindowStart = *patch.DailyWindowStart
	}
	if patch.DailyWindowEnd != nil {
		existing.DailyWindowEnd = *patch.DailyWindowEnd
	}
	if patch.DailyRuntimeMinutes != nil {
		existing.DailyRuntimeMinutes = *patch.DailyRuntimeMinutes
	}
	if patch.MaxConcurrency != nil {
		existing.MaxConcurrency = *patch.MaxConcurrency
	}
	if patch.RecipientPriority != nil {
		existing.RecipientPriority = *patch.RecipientPriority
	}
	if patch.OwnerPriority != nil {
		existing.OwnerPriority = *patch.OwnerPriority
	}
	updated, err := s.Store.Update(r.Context(), existing)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.audit(r.Context(), ownerID, "share.update", shareID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, updated)
}

// HandleRevokeShare serves DELETE /v1/shares/{shareId}.
func (s Service) HandleRevokeShare(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	shareID := mux.Vars(r)["shareId"]
	revoked, err := s.Store.Revoke(r.Context(), shareID, userID)
	if err != nil {
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if s.Tracker != nil {
		s.Tracker.CancelShare(shareID)
	}
	s.audit(r.Context(), userID, "share.revoke", shareID, "allow", http.StatusOK)
	writeJSON(w, http.StatusOK, revoked)
}

// HandleListSharedConnectors serves GET /v1/shares/connectors, returning sanitized
// incoming shared connectors and strictly filtered model allowlists with remaining allowance.
func (s Service) HandleListSharedConnectors(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	incoming, err := s.Store.ListByRecipient(r.Context(), userID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	incoming = s.enrichNames(r.Context(), incoming)
	now := time.Now().UTC()

	type sharedConnectorView struct {
		ShareID             string   `json:"share_id"`
		ConnectorID         string   `json:"connector_id"`
		ConnectorName       string   `json:"connector_name"`
		OwnerUsername       string   `json:"owner_username"`
		Online              bool     `json:"online"`
		AllowedModels       []string `json:"allowed_models"`
		AllowedTools        []string `json:"allowed_tools"`
		RemainingSeconds    *int64   `json:"remaining_seconds,omitempty"`
		NextAvailableWindow string   `json:"next_available_window,omitempty"`
		Reason              string   `json:"reason,omitempty"`
	}

	views := []sharedConnectorView{}
	for _, rec := range incoming {
		if rec.Status != StatusActive || rec.RevokedAt != nil {
			continue
		}
		connRec, cerr := s.Connectors.GetConnector(r.Context(), rec.ConnectorID)
		online := cerr == nil && connRec.IsRoutable(now)
		usageDate := UsageDateInTimezone(now, rec.Timezone)
		usage, _ := s.Store.GetDailyUsage(r.Context(), rec.ID, usageDate)
		dec := EvaluateAccess(now, rec, usage, AccessRequest{Action: authz.ConnectorRead})

		var models []string
		if cerr == nil && connRec.Capabilities.Ollama != nil {
			for _, m := range connRec.Capabilities.Ollama.Models {
				if rec.AllowAllModels && rec.AllowAllModelsConfirm {
					models = append(models, m.Name)
					continue
				}
				for _, allow := range rec.ModelAllowlist {
					if strings.EqualFold(strings.TrimSpace(allow), m.Name) {
						models = append(models, m.Name)
						break
					}
				}
			}
		}
		if models == nil {
			models = []string{}
		}
		views = append(views, sharedConnectorView{
			ShareID:             rec.ID,
			ConnectorID:         rec.ConnectorID,
			ConnectorName:       rec.ConnectorName,
			OwnerUsername:       rec.OwnerUsername,
			Online:              online,
			AllowedModels:       models,
			AllowedTools:        rec.ToolAllowlist,
			RemainingSeconds:    dec.RemainingSeconds,
			NextAvailableWindow: dec.NextAvailableWindow,
			Reason:              dec.Reason,
		})
	}
	// Also include connectors shared with any shared workspace the user belongs to.
	seenConn := make(map[string]bool, len(views))
	for _, v := range views {
		seenConn[v.ConnectorID] = true
	}
	if wsShares, werr := s.Store.ListWorkspaceDeviceSharesForUser(r.Context(), userID); werr == nil {
		for _, ws := range wsShares {
			if seenConn[ws.ConnectorID] || (!ws.AllowModels && !ws.AllowMCP) {
				continue
			}
			seenConn[ws.ConnectorID] = true
			connRec, cerr := s.Connectors.GetConnector(r.Context(), ws.ConnectorID)
			online := cerr == nil && connRec.IsRoutable(now)
			connName := ws.ConnectorID
			if cerr == nil && strings.TrimSpace(connRec.DeviceName) != "" {
				connName = connRec.DeviceName
			}
			ownerName := ""
			if s.Users != nil {
				if u, uerr := s.Users.GetUserByID(r.Context(), ws.OwnerUserID); uerr == nil && u != nil {
					ownerName = u.Username
				}
			}
			models := []string{}
			if ws.AllowModels && cerr == nil && connRec.Capabilities.Ollama != nil {
				for _, m := range connRec.Capabilities.Ollama.Models {
					if ws.PermitsModel(m.Name) {
						models = append(models, m.Name)
					}
				}
			}
			views = append(views, sharedConnectorView{
				ShareID:       "ws:" + ws.WorkspaceID + ":" + ws.ConnectorID,
				ConnectorID:   ws.ConnectorID,
				ConnectorName: connName,
				OwnerUsername: ownerName,
				Online:        online,
				AllowedModels: models,
				AllowedTools:  ws.AllowedMCPServers,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": views})
}
