package scheduler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/gorilla/mux"
)

type Service struct {
	Store       Store
	Connectors  tunnel.Store
	Policy      authz.Policy
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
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

// HandleGetPolicy serves GET /v1/connectors/{connectorId}/queue/policy (owner only).
func (s Service) HandleGetPolicy(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connID := mux.Vars(r)["connectorId"]
	rec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}
	if rec.OwnerUserID != userID {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only connector owner can view queue policy"})
		return
	}
	pol, err := s.Store.GetPolicy(r.Context(), connID, rec.OwnerUserID, rec.Capacity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, pol)
}

// HandleSavePolicy serves PUT /v1/connectors/{connectorId}/queue/policy (owner only).
func (s Service) HandleSavePolicy(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connID := mux.Vars(r)["connectorId"]
	rec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}
	if rec.OwnerUserID != userID {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only connector owner can update queue policy"})
		return
	}
	var pol QueuePolicy
	if err := json.NewDecoder(r.Body).Decode(&pol); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	pol.ConnectorID = connID
	pol.OwnerUserID = rec.OwnerUserID
	saved, err := s.Store.SavePolicy(r.Context(), pol, rec.Capacity)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

// HandleGetQueue serves GET /v1/connectors/{connectorId}/queue (sanitized per caller).
func (s Service) HandleGetQueue(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connID := mux.Vars(r)["connectorId"]
	rec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connector not found"})
		return
	}
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	if err := s.Policy.Check(r.Context(), actor, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     rec.OwnerUserID,
		ConnectorID: rec.ID,
	}, authz.ConnectorRead); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	pol, err := s.Store.GetPolicy(r.Context(), connID, rec.OwnerUserID, rec.Capacity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	var loaded []string
	if rec.Capabilities.Ollama != nil {
		for _, rm := range rec.Capabilities.Ollama.RunningModels {
			loaded = append(loaded, rm.Name)
		}
	}
	snap, err := s.Store.Snapshot(r.Context(), connID, userID, pol, loaded)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// HandleCancelQueueItem serves DELETE /v1/connectors/{connectorId}/queue/{itemId}.
func (s Service) HandleCancelQueueItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	vars := mux.Vars(r)
	err := s.Store.Cancel(r.Context(), vars["connectorId"], vars["itemId"], userID)
	if errors.Is(err, ErrForbidden) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "queue item not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
