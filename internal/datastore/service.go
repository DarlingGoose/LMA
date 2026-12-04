package datastore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/workspace"
)

type AuditCallback func(ctx context.Context, actorUserID, operation, scopeKind, scopeID, targetID, decision string, statusCode int)

type Service struct {
	Hosted      HostedStore
	Workspaces  workspace.Store
	Connectors  tunnel.Store
	Hub         *tunnel.Hub
	SessionUser func(*http.Request) (*session.UserSessionData, error)
	OnAudit     AuditCallback
}

type StorageModeStatus struct {
	Mode              StorageMode `json:"mode"`
	ConnectorID       string      `json:"connector_id,omitempty"`
	ConnectorOnline   bool        `json:"connector_online"`
	EncryptedAtRest   bool        `json:"encrypted_at_rest,omitempty"`
	UnsavedIfOffline  bool        `json:"unsaved_if_offline"`
	OfflineNotice     string      `json:"offline_notice,omitempty"`
	LiveRelayNotice   string      `json:"live_relay_notice"`
	UpdatedAt         time.Time   `json:"updated_at,omitempty"`
}

const liveRelayDisclosure = "Local storage keeps saved chats, memories, instructions, and search indexes on your own device at rest. Live API pods still relay active request and response traffic in memory while streaming."

func (s Service) requireBrowserUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "browser session required")
		return "", false
	}
	if s.SessionUser == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return "", false
	}
	ses, err := s.SessionUser(r)
	if err != nil || ses == nil || ses.UserID == "" {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return "", false
	}
	return ses.UserID, true
}

func (s Service) dataConnectorStatus(ctx context.Context, connectorID string) (online bool, encrypted bool) {
	if connectorID == "" || s.Connectors.DB == nil {
		return false, false
	}
	rec, err := s.Connectors.GetConnector(ctx, connectorID)
	if err != nil {
		return false, false
	}
	if !rec.Connected || !rec.Healthy || rec.Draining || rec.RevokedAt != nil {
		return false, false
	}
	if rec.LeaseExpiresAt != nil && time.Now().UTC().After(*rec.LeaseExpiresAt) {
		return false, false
	}
	if rec.Capabilities.Data == nil || !rec.Capabilities.Data.Healthy {
		return false, false
	}
	return true, rec.Capabilities.Data.EncryptedAtRest
}

// ResolveBackend returns the active Backend for (userID, projectID) without
// ever silently falling back to hosted persistence when local mode is selected
// and the local data connector is offline.
func (s Service) ResolveBackend(ctx context.Context, userID, projectID string) (Backend, StorageMode, string, error) {
	if projectID != "" && s.Workspaces.DB != nil {
		acc, err := s.Workspaces.CheckProjectAccess(ctx, userID, projectID)
		if err != nil {
			if errors.Is(err, workspace.ErrForbidden) {
				return nil, "", "", ErrForbidden
			}
			if errors.Is(err, workspace.ErrNotFound) {
				return nil, "", "", ErrNotFound
			}
			return nil, "", "", err
		}
		if acc.Project.StorageMode == workspace.StorageLocal {
			connID := acc.Project.StorageConnectorID
			online, _ := s.dataConnectorStatus(ctx, connID)
			if !online {
				return nil, ModeLocal, connID, ErrConnectorOffline
			}
			return RemoteStore{
				Hub:         s.Hub,
				ConnectorID: connID,
				Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID},
			}, ModeLocal, connID, nil
		}
		if acc.Workspace.Kind == workspace.KindShared {
			return s.Hosted, ModeHosted, "", nil
		}
	}

	pref, err := s.Hosted.GetStoragePreference(ctx, userID)
	if err != nil {
		return nil, "", "", err
	}
	if pref.Mode == ModeLocal {
		online, _ := s.dataConnectorStatus(ctx, pref.ConnectorID)
		if !online {
			return nil, ModeLocal, pref.ConnectorID, ErrConnectorOffline
		}
		return RemoteStore{
			Hub:         s.Hub,
			ConnectorID: pref.ConnectorID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID},
		}, ModeLocal, pref.ConnectorID, nil
	}
	return s.Hosted, ModeHosted, "", nil
}

// HandleGetStorageMode handles GET /v1/storage/mode.
func (s Service) HandleGetStorageMode(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	pref, err := s.Hosted.GetStoragePreference(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to load storage mode")
		return
	}
	st := StorageModeStatus{
		Mode:            pref.Mode,
		ConnectorID:     pref.ConnectorID,
		LiveRelayNotice: liveRelayDisclosure,
		UpdatedAt:       pref.UpdatedAt,
	}
	if pref.Mode == ModeHosted {
		st.ConnectorOnline = true
		st.UnsavedIfOffline = false
	} else {
		online, enc := s.dataConnectorStatus(r.Context(), pref.ConnectorID)
		st.ConnectorOnline = online
		st.EncryptedAtRest = enc
		st.UnsavedIfOffline = !online
		if !online {
			st.OfflineNotice = "Your local data connector is offline. Saved history, search, memories, and instructions are unavailable; new chats remain unsaved in the current browser session only."
		}
	}
	writeJSON(w, http.StatusOK, st)
}

// HandleSetStorageMode handles PUT /v1/storage/mode.
// Changing between hosted and local storage requires explicit confirm_migration=true
// so LMA never silently copies local data into hosted MySQL or switches modes on disconnect.
func (s Service) HandleSetStorageMode(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Mode             StorageMode `json:"mode"`
		ConnectorID      string      `json:"connector_id"`
		ConfirmMigration bool        `json:"confirm_migration"`
		MigrateData      bool        `json:"migrate_data"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if req.Mode != ModeHosted && req.Mode != ModeLocal {
		writeErr(w, http.StatusBadRequest, "invalid_request", "mode must be hosted or local")
		return
	}
	if !req.ConfirmMigration {
		writeErr(w, http.StatusBadRequest, "review_required", ErrReviewRequired.Error())
		return
	}

	current, err := s.Hosted.GetStoragePreference(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to read current storage mode")
		return
	}

	connID := strings.TrimSpace(req.ConnectorID)
	if req.Mode == ModeLocal {
		if connID == "" {
			writeErr(w, http.StatusBadRequest, "invalid_request", "connector_id is required for local mode")
			return
		}
		rec, err := s.Connectors.GetConnector(r.Context(), connID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "not_found", "data connector not found")
			return
		}
		if rec.OwnerUserID != userID {
			writeErr(w, http.StatusForbidden, "forbidden", "connector does not belong to user")
			return
		}
		if rec.RevokedAt != nil {
			writeErr(w, http.StatusConflict, "conflict", "connector has been revoked")
			return
		}
	}

	// Optional explicit data migration between stores when requested by the user.
	if req.MigrateData && current.Mode != req.Mode {
		var srcBackend, dstBackend Backend
		if current.Mode == ModeHosted && req.Mode == ModeLocal {
			srcBackend = s.Hosted
			dstBackend = RemoteStore{
				Hub:         s.Hub,
				ConnectorID: connID,
				Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID},
			}
		} else if current.Mode == ModeLocal && req.Mode == ModeHosted {
			srcBackend = RemoteStore{
				Hub:         s.Hub,
				ConnectorID: current.ConnectorID,
				Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID},
			}
			dstBackend = s.Hosted
		}
		if srcBackend != nil && dstBackend != nil {
			bundle, err := srcBackend.ExportAll(r.Context(), userID, "")
			if err != nil {
				status := http.StatusBadGateway
				if errors.Is(err, ErrConnectorOffline) {
					status = http.StatusServiceUnavailable
				}
				writeErr(w, status, "migration_failed", err.Error())
				return
			}
			if err := dstBackend.ImportBundle(r.Context(), userID, bundle); err != nil {
				status := http.StatusBadGateway
				if errors.Is(err, ErrConnectorOffline) {
					status = http.StatusServiceUnavailable
				}
				writeErr(w, status, "migration_failed", err.Error())
				return
			}
		}
	}

	updated, err := s.Hosted.SetStoragePreference(r.Context(), userID, req.Mode, connID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "failed to save storage mode")
		return
	}
	if s.OnAudit != nil {
		s.OnAudit(r.Context(), userID, "storage.mode.update", "user", userID, string(updated.Mode), "allow", http.StatusOK)
	}
	s.HandleGetStorageMode(w, r)
}

// HandleExportStorage handles GET /v1/storage/export.
func (s Service) HandleExportStorage(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	backend, _, _, err := s.ResolveBackend(r.Context(), userID, projectID)
	if err != nil {
		writeBackendErr(w, err)
		return
	}
	bundle, err := backend.ExportAll(r.Context(), userID, projectID)
	if err != nil {
		writeBackendErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bundle)
}

func writeBackendErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrConnectorOffline):
		writeErr(w, http.StatusServiceUnavailable, "connector_offline", err.Error())
	case errors.Is(err, ErrForbidden):
		writeErr(w, http.StatusForbidden, "forbidden", "forbidden")
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, ErrInvalidInput):
		writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		writeErr(w, http.StatusBadGateway, "upstream_error", err.Error())
	}
}

func writeErr(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
