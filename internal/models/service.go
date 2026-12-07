package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/contextsize"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type ModelView struct {
	Name                     string     `json:"name"`
	ConnectorID              string     `json:"connector_id"`
	Digest                   string     `json:"digest,omitempty"`
	Size                     int64      `json:"size,omitempty"`
	Family                   string     `json:"family,omitempty"`
	ParameterSize            string     `json:"parameter_size,omitempty"`
	Quantization             string     `json:"quantization,omitempty"`
	ContextLength            int        `json:"context_length,omitempty"`
	MaxContextLength         int        `json:"max_context_length,omitempty"`
	RecommendedContextLength int        `json:"recommended_context_length,omitempty"`
	ConfiguredContextMode    string     `json:"configured_context_mode,omitempty"`
	ConfiguredContextLength  int        `json:"configured_context_length,omitempty"`
	Loaded                   bool       `json:"loaded"`
	Capabilities             []string   `json:"capabilities,omitempty"`
	CapabilitySource         string     `json:"capability_source"`
	CapabilitiesVerifiedAt   *time.Time `json:"capabilities_verified_at,omitempty"`
}

type PreflightResponse struct {
	Name                   string    `json:"name"`
	ConnectorID            string    `json:"connector_id"`
	EstimatedTotalBytes    *int64    `json:"estimated_total_bytes,omitempty"`
	EstimatedDownloadBytes *int64    `json:"estimated_download_bytes,omitempty"`
	FreeDiskBytes          *int64    `json:"free_disk_bytes,omitempty"`
	DiskHeadroomBytes      int64     `json:"disk_headroom_bytes"`
	DiskFit                string    `json:"disk_fit"`
	MemoryFit              string    `json:"memory_fit"`
	MemoryConfidence       string    `json:"memory_confidence"`
	AssessmentReason       string    `json:"assessment_reason"`
	EstimateSource         string    `json:"estimate_source"`
	CatalogCapabilities    []string  `json:"catalog_capabilities,omitempty"`
	CapabilitySource       string    `json:"capability_source"`
	RequiresMemoryAck      bool      `json:"requires_memory_ack"`
	PreflightToken         string    `json:"preflight_token"`
	ExpiresAt              time.Time `json:"expires_at"`
}

type ModelFilter interface {
	AllowedModelsForRecipient(ctx context.Context, recipientUserID, connectorID string) (map[string]bool, bool)
}

type Service struct {
	Store       Store
	Connectors  tunnel.Store
	Hub         *tunnel.Hub
	Policy      authz.Policy
	ShareFilter ModelFilter
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
	Estimator   Estimator
}

func (s Service) estimator() Estimator {
	if s.Estimator != nil {
		return s.Estimator
	}
	return RegistryEstimator{}
}

func (s Service) requireBrowserPrincipal(w http.ResponseWriter, r *http.Request) (authz.Principal, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return authz.Principal{}, false
	}
	u, err := s.SessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return authz.Principal{}, false
	}
	return authz.Principal{Kind: authz.BrowserPrincipal, UserID: u.UserID}, true
}

// HandleListModels serves GET /v1/connectors/{connectorId}/models.
func (s Service) HandleListModels(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	connectorID := mux.Vars(r)["connectorId"]
	if _, err := uuid.Parse(connectorID); err != nil {
		http.Error(w, "invalid connector id", http.StatusBadRequest)
		return
	}
	rec, err := s.Connectors.GetConnector(r.Context(), connectorID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ConnectorRead); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	verified, _ := s.Store.ListCapabilities(r.Context(), connectorID)
	loadedSet := map[string]bool{}
	var ollamaVersion string
	var models []tunnel.ModelInfo
	if rec.Capabilities.Ollama != nil {
		ollamaVersion = rec.Capabilities.Ollama.Version
		models = rec.Capabilities.Ollama.Models
		for _, rm := range rec.Capabilities.Ollama.RunningModels {
			loadedSet[rm.Name] = true
		}
	}

	var shareAllowed map[string]bool
	shareAll := true
	if rec.OwnerUserID != principal.UserID {
		shareAll = false
		if s.ShareFilter != nil {
			shareAllowed, shareAll = s.ShareFilter.AllowedModelsForRecipient(r.Context(), principal.UserID, connectorID)
		}
	}

	now := time.Now().UTC()
	canInspect := s.Hub != nil && rec.IsRoutable(now)
	inspectBudgetCtx, cancelInspect := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancelInspect()
	inspectedCount := 0
	ctxSettings, _ := s.Store.ListModelContextSettings(r.Context(), connectorID)

	items := make([]ModelView, 0, len(models))
	for _, m := range models {
		if !shareAll && !shareAllowed[strings.ToLower(strings.TrimSpace(m.Name))] {
			continue
		}
		mv := ModelView{
			Name:             m.Name,
			ConnectorID:      connectorID,
			Digest:           m.Digest,
			Size:             m.Size,
			Family:           m.Family,
			ParameterSize:    m.ParameterSize,
			Quantization:     m.Quantization,
			MaxContextLength: m.MaxContextLength,
			Loaded:           loadedSet[m.Name],
			CapabilitySource: CapabilitySourceUnknown,
		}
		if m.MaxContextLength > 0 || mv.Loaded {
			mv.ContextLength = m.ContextLength
		}
		var running *tunnel.RunningModel
		if rec.Capabilities.Ollama != nil {
			for i := range rec.Capabilities.Ollama.RunningModels {
				if rec.Capabilities.Ollama.RunningModels[i].Name == m.Name {
					running = &rec.Capabilities.Ollama.RunningModels[i]
					break
				}
			}
		}
		mv.RecommendedContextLength = contextsize.RecommendMax(rec.Capabilities.Hardware, m, running)
		if vc, exists := verified[m.Name]; exists && vc.Digest == m.Digest && vc.OllamaVersion == ollamaVersion {
			mv.Capabilities = vc.Capabilities
			mv.CapabilitySource = vc.CapabilitySource
			if mv.MaxContextLength == 0 {
				mv.MaxContextLength = vc.ContextLength
			}
			t := vc.VerifiedAt
			mv.CapabilitiesVerifiedAt = &t
		} else if canInspect && inspectedCount < 20 && inspectBudgetCtx.Err() == nil {
			inspectedCount++
			if vc, ok := s.inspectAndCacheModelShow(inspectBudgetCtx, principal, connectorID, m.Name, m.Digest, ollamaVersion); ok {
				mv.Capabilities = vc.Capabilities
				mv.CapabilitySource = vc.CapabilitySource
				if mv.MaxContextLength == 0 {
					mv.MaxContextLength = vc.ContextLength
				}
				t := vc.VerifiedAt
				mv.CapabilitiesVerifiedAt = &t
			}
		}
		if mv.MaxContextLength > 0 && mv.RecommendedContextLength > mv.MaxContextLength {
			mv.RecommendedContextLength = mv.MaxContextLength
		}
		if cs, ok := ctxSettings[m.Name]; ok && cs.ContextMaxTokens > 0 {
			mv.ConfiguredContextMode = cs.ContextMode
			mv.ConfiguredContextLength = cs.ContextMaxTokens
		}
		items = append(items, mv)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
}

// HandleSetModelContext serves PUT /v1/connectors/{connectorId}/models/context.
// Strictly owner-only: saves or clears a per-model context window override for a connector.
func (s Service) HandleSetModelContext(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	connectorID := mux.Vars(r)["connectorId"]
	if _, err := uuid.Parse(connectorID); err != nil {
		http.Error(w, "invalid connector id", http.StatusBadRequest)
		return
	}
	rec, err := s.Connectors.GetConnector(r.Context(), connectorID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if rec.OwnerUserID != principal.UserID {
		http.Error(w, "only the connector owner can configure model context size", http.StatusForbidden)
		return
	}
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ModelManage); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	var req struct {
		Model     string `json:"model"`
		Name      string `json:"name"`
		Mode      string `json:"mode"`       // "recommended" | "auto" | "fixed"
		MaxTokens int    `json:"max_tokens"` // 0 = device recommended
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		modelName = strings.TrimSpace(req.Name)
	}
	if modelName == "" {
		http.Error(w, "model name is required", http.StatusBadRequest)
		return
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	maxTokens := req.MaxTokens
	if mode == "recommended" || maxTokens <= 0 {
		mode = ""
		maxTokens = 0
	} else {
		if mode != "fixed" {
			mode = "auto"
		}
		if maxTokens < 2048 {
			maxTokens = 2048
		}
		if maxTokens > 262144 {
			maxTokens = 262144
		}
	}

	if err := s.Store.SetModelContextSetting(r.Context(), connectorID, modelName, mode, maxTokens); err != nil {
		http.Error(w, "could not save model context setting", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"connector_id":              connectorID,
		"model":                     modelName,
		"configured_context_mode":   mode,
		"configured_context_length": maxTokens,
	})
}

// HandleSetPreferred serves PUT /v1/connectors/{connectorId}/prefer.
func (s Service) HandleSetPreferred(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	connectorID := mux.Vars(r)["connectorId"]
	if _, err := uuid.Parse(connectorID); err != nil {
		http.Error(w, "invalid connector id", http.StatusBadRequest)
		return
	}
	rec, err := s.Connectors.GetConnector(r.Context(), connectorID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ConnectorRead); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := s.Store.SetPreferredConnector(r.Context(), principal.UserID, connectorID); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleGetPreferences serves GET /v1/models/preferences.
func (s Service) HandleGetPreferences(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	prefConn, _ := s.Store.GetPreferredConnector(r.Context(), principal.UserID)
	defaults, err := s.Store.ListDefaultModels(r.Context(), principal.UserID)
	if err != nil {
		defaults = map[string]string{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"preferred_connector_id": prefConn,
		"default_models":         defaults,
	})
}

// HandleSetDefaultModel serves PUT /v1/connectors/{connectorId}/default-model.
func (s Service) HandleSetDefaultModel(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	connectorID := mux.Vars(r)["connectorId"]
	if _, err := uuid.Parse(connectorID); err != nil {
		http.Error(w, "invalid connector id", http.StatusBadRequest)
		return
	}
	rec, err := s.Connectors.GetConnector(r.Context(), connectorID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ConnectorRead); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var body struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Model) == "" {
		http.Error(w, "model is required", http.StatusBadRequest)
		return
	}
	if err := s.Store.SetDefaultModel(r.Context(), principal.UserID, connectorID, strings.TrimSpace(body.Model)); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"connector_id":  connectorID,
		"default_model": strings.TrimSpace(body.Model),
	})
}

// HandlePreflight serves POST /v1/connectors/{connectorId}/models/pull/preflight.
func (s Service) HandlePreflight(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	connectorID := mux.Vars(r)["connectorId"]
	if _, err := uuid.Parse(connectorID); err != nil {
		http.Error(w, "invalid connector id", http.StatusBadRequest)
		return
	}
	rec, err := s.Connectors.GetConnector(r.Context(), connectorID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ModelManage); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !rec.IsRoutable(time.Now()) {
		writeJSONError(w, http.StatusServiceUnavailable, tunnel.ErrCodeConnectorOffline, "connector is offline or unhealthy")
		return
	}

	var req struct {
		Name  string `json:"name"`
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "model name is required", http.StatusBadRequest)
		return
	}
	modelName := strings.TrimSpace(req.Name)
	if modelName == "" {
		modelName = strings.TrimSpace(req.Model)
	}
	if modelName == "" {
		http.Error(w, "model name is required", http.StatusBadRequest)
		return
	}

	est, _ := s.estimator().Estimate(r.Context(), modelName)
	var downloadBytes *int64
	if est.TotalBytes != nil {
		// Subtract size if exact model digest is already present on this connector.
		dl := *est.TotalBytes
		if rec.Capabilities.Ollama != nil {
			for _, m := range rec.Capabilities.Ollama.Models {
				if m.Name == modelName && m.Size > 0 && dl >= m.Size {
					dl = 0
					break
				}
			}
		}
		downloadBytes = &dl
	}

	var freeDisk *int64
	if rec.Capabilities.Hardware != nil {
		freeDisk = rec.Capabilities.Hardware.StorageFreeBytes
	}
	reserved, _ := s.Store.ActiveReservedBytes(r.Context(), connectorID)
	diskFit, headroom, effectiveFree := AssessDiskFit(downloadBytes, freeDisk, reserved)

	var running []tunnel.RunningModel
	if rec.Capabilities.Ollama != nil {
		running = rec.Capabilities.Ollama.RunningModels
	}
	memFit, memConf, reason := AssessMemoryFit(est.TotalBytes, rec.Capabilities.Hardware, running)
	requiresMemAck := memFit == MemoryFitLikelyTooLarge || memFit == MemoryFitMayOffloadOrSlow || memFit == MemoryFitUnknown

	expiresAt := time.Now().UTC().Add(preflightTokenLifetime)
	token, err := s.Store.CreatePreflight(r.Context(), PreflightRecord{
		ConnectorID:            connectorID,
		UserID:                 principal.UserID,
		ModelName:              modelName,
		EstimatedDownloadBytes: downloadBytes,
		DiskHeadroomBytes:      headroom,
		DiskFit:                diskFit,
		MemoryFit:              memFit,
		RequiresMemoryAck:      requiresMemAck,
		ExpiresAt:              expiresAt,
	})
	if err != nil {
		http.Error(w, "could not create preflight token", http.StatusInternalServerError)
		return
	}

	resp := PreflightResponse{
		Name:                   modelName,
		ConnectorID:            connectorID,
		EstimatedTotalBytes:    est.TotalBytes,
		EstimatedDownloadBytes: downloadBytes,
		DiskHeadroomBytes:      headroom,
		DiskFit:                diskFit,
		MemoryFit:              memFit,
		MemoryConfidence:       memConf,
		AssessmentReason:       reason,
		EstimateSource:         est.EstimateSource,
		CatalogCapabilities:    est.CatalogCapabilities,
		CapabilitySource:       est.CapabilitySource,
		RequiresMemoryAck:      requiresMemAck,
		PreflightToken:         token,
		ExpiresAt:              expiresAt,
	}
	// Exact free-disk bytes are owner-visible only.
	if principal.UserID == rec.OwnerUserID {
		resp.FreeDiskBytes = effectiveFree
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// HandlePullModel serves POST /v1/connectors/{connectorId}/models/pull.
func (s Service) HandlePullModel(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	connectorID := mux.Vars(r)["connectorId"]
	if _, err := uuid.Parse(connectorID); err != nil {
		http.Error(w, "invalid connector id", http.StatusBadRequest)
		return
	}
	rec, err := s.Connectors.GetConnector(r.Context(), connectorID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ModelManage); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !rec.IsRoutable(time.Now()) {
		writeJSONError(w, http.StatusServiceUnavailable, tunnel.ErrCodeConnectorOffline, "connector is offline or unhealthy")
		return
	}

	var req struct {
		Name                     string `json:"name"`
		Model                    string `json:"model"`
		PreflightToken           string `json:"preflight_token"`
		Confirmed                bool   `json:"confirmed"`
		AcknowledgeMemoryWarning bool   `json:"acknowledge_memory_warning"`
		OverrideStoragePolicy    bool   `json:"override_storage_policy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "name, preflight_token, and explicit confirmed=true are required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = strings.TrimSpace(req.Model)
	}
	if strings.TrimSpace(req.Name) == "" || !req.Confirmed {
		http.Error(w, "name, preflight_token, and explicit confirmed=true are required", http.StatusBadRequest)
		return
	}
	// Only the connector owner may override storage policy.
	overrideStorage := req.OverrideStoragePolicy && principal.UserID == rec.OwnerUserID

	var freeDisk *int64
	if rec.Capabilities.Hardware != nil {
		freeDisk = rec.Capabilities.Hardware.StorageFreeBytes
	}
	resID, err := s.Store.ConsumePreflightAndReserve(
		r.Context(),
		req.PreflightToken, connectorID, principal.UserID, strings.TrimSpace(req.Name),
		freeDisk, req.AcknowledgeMemoryWarning, overrideStorage,
	)
	if err != nil {
		switch {
		case errors.Is(err, ErrDiskInsufficient):
			writeJSONError(w, http.StatusConflict, "disk_insufficient", err.Error())
		case errors.Is(err, ErrMemoryAckRequired):
			writeJSONError(w, http.StatusConflict, "memory_ack_required", err.Error())
		case errors.Is(err, ErrInvalidPreflight):
			writeJSONError(w, http.StatusBadRequest, "invalid_preflight", err.Error())
		default:
			http.Error(w, "could not reserve pull capacity", http.StatusInternalServerError)
		}
		return
	}
	defer func() { _ = s.Store.ReleaseReservation(context.Background(), resID) }()

	pullBody, _ := json.Marshal(map[string]any{"name": strings.TrimSpace(req.Name), "stream": true})
	flusher, _ := w.(http.Flusher)
	headerWritten := false
	err = s.Hub.RouteStream(
		r.Context(),
		tunnel.RouteRequest{
			ConnectorID: connectorID,
			Actor:       principal,
			Action:      authz.ModelManage,
			StreamType:  tunnel.StreamModel,
			Envelope: tunnel.StreamEnvelope{
				Service:     "ollama",
				TargetID:    "/api/pull",
				Method:      http.MethodPost,
				ContentType: "application/json",
			},
			Body: pullBody,
		},
		func(env tunnel.StreamEnvelope) error {
			headerWritten = true
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.Header().Set("X-LMA-Connector-ID", connectorID)
			w.Header().Set("X-LMA-Model", strings.TrimSpace(req.Name))
			status := env.StatusCode
			if status == 0 {
				status = http.StatusOK
			}
			w.WriteHeader(status)
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		},
		func(chunk []byte) error {
			if _, wErr := w.Write(chunk); wErr != nil {
				return wErr
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		},
	)
	if err != nil {
		s.Store.RecordUsage(context.Background(), connectorID, strings.TrimSpace(req.Name), string(principal.Kind), principal.UserID, "model.pull", http.StatusBadGateway)
		if !headerWritten {
			writeTunnelErr(w, err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":           "interrupted",
			"partial_download": true,
			"error":            err.Error(),
		})
		if flusher != nil {
			flusher.Flush()
		}
		return
	}

	s.Store.RecordUsage(context.Background(), connectorID, strings.TrimSpace(req.Name), string(principal.Kind), principal.UserID, "model.pull", http.StatusOK)

	// After installation, query the connector's Ollama /api/show for the exact
	// installed tag and record its reported capabilities with source and verification time.
	s.verifyInstalledCapabilities(context.Background(), connectorID, principal, rec, strings.TrimSpace(req.Name))
}

// RecordPulledModel records model.pull usage and verifies installed capabilities
// after a pull initiated outside HandlePullModel (for example via the chat pull_model tool).
func (s Service) RecordPulledModel(ctx context.Context, connectorID string, principal authz.Principal, rec tunnel.ConnectorRecord, modelName string, statusCode int) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return
	}
	s.Store.RecordUsage(context.Background(), connectorID, modelName, string(principal.Kind), principal.UserID, "model.pull", statusCode)
	if statusCode >= 200 && statusCode < 300 {
		s.verifyInstalledCapabilities(ctx, connectorID, principal, rec, modelName)
	}
}

func (s Service) verifyInstalledCapabilities(ctx context.Context, connectorID string, principal authz.Principal, rec tunnel.ConnectorRecord, modelName string) {
	showCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	showBody, _ := json.Marshal(map[string]string{"name": modelName})
	var out bytes.Buffer
	err := s.Hub.RouteStream(
		showCtx,
		tunnel.RouteRequest{
			ConnectorID: connectorID,
			Actor:       principal,
			Action:      authz.ModelManage,
			StreamType:  tunnel.StreamModel,
			Envelope: tunnel.StreamEnvelope{
				Service:     "ollama",
				TargetID:    "/api/show",
				Method:      http.MethodPost,
				ContentType: "application/json",
			},
			Body: showBody,
		},
		nil,
		func(chunk []byte) error {
			out.Write(chunk)
			return nil
		},
	)
	if err != nil {
		return
	}
	caps, source := ParseShowCapabilities(out.Bytes())
	ctxLen := ParseShowContextLength(out.Bytes())
	var digest, ollamaVer string
	if rec.Capabilities.Ollama != nil {
		ollamaVer = rec.Capabilities.Ollama.Version
	}
	// Query /api/tags on the connector to capture the exact newly installed digest.
	var tagsOut bytes.Buffer
	if err := s.Hub.RouteStream(
		showCtx,
		tunnel.RouteRequest{
			ConnectorID: connectorID,
			Actor:       principal,
			Action:      authz.ModelManage,
			StreamType:  tunnel.StreamModel,
			Envelope: tunnel.StreamEnvelope{
				Service:  "ollama",
				TargetID: "/api/tags",
				Method:   http.MethodGet,
			},
		},
		nil,
		func(chunk []byte) error {
			tagsOut.Write(chunk)
			return nil
		},
	); err == nil {
		var tags struct {
			Models []struct {
				Name   string `json:"name"`
				Digest string `json:"digest"`
			} `json:"models"`
		}
		if json.Unmarshal(tagsOut.Bytes(), &tags) == nil {
			for _, m := range tags.Models {
				if m.Name == modelName {
					digest = m.Digest
					break
				}
			}
		}
	}
	_ = s.Store.SaveCapabilities(ctx, VerifiedCapabilityRecord{
		ConnectorID:      connectorID,
		ModelName:        modelName,
		Digest:           digest,
		OllamaVersion:    ollamaVer,
		Capabilities:     caps,
		CapabilitySource: source,
		ContextLength:    ctxLen,
		VerifiedAt:       time.Now().UTC(),
	})
}

func (s Service) inspectAndCacheModelShow(
	ctx context.Context,
	principal authz.Principal,
	connectorID, modelName, digest, ollamaVer string,
) (VerifiedCapabilityRecord, bool) {
	showBody, _ := json.Marshal(map[string]string{"name": modelName})
	var out bytes.Buffer
	err := s.Hub.RouteStream(
		ctx,
		tunnel.RouteRequest{
			ConnectorID: connectorID,
			Actor:       principal,
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope: tunnel.StreamEnvelope{
				Service:     "ollama",
				TargetID:    "/api/show",
				Method:      http.MethodPost,
				ContentType: "application/json",
			},
			Body: showBody,
		},
		nil,
		func(chunk []byte) error {
			if out.Len() < 512<<10 {
				out.Write(chunk)
			}
			return nil
		},
	)
	if err != nil || out.Len() == 0 {
		return VerifiedCapabilityRecord{}, false
	}
	caps, source := ParseShowCapabilities(out.Bytes())
	ctxLen := ParseShowContextLength(out.Bytes())
	rec := VerifiedCapabilityRecord{
		ConnectorID:      connectorID,
		ModelName:        modelName,
		Digest:           digest,
		OllamaVersion:    ollamaVer,
		Capabilities:     caps,
		CapabilitySource: source,
		ContextLength:    ctxLen,
		VerifiedAt:       time.Now().UTC(),
	}
	_ = s.Store.SaveCapabilities(ctx, rec)
	return rec, true
}

// HandleDeleteModel serves DELETE /v1/connectors/{connectorId}/models/{modelName}.
func (s Service) HandleDeleteModel(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	connectorID := mux.Vars(r)["connectorId"]
	modelName := mux.Vars(r)["modelName"]
	if _, err := uuid.Parse(connectorID); err != nil || strings.TrimSpace(modelName) == "" {
		http.Error(w, "invalid connector or model name", http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("confirm") != "true" && r.Header.Get("X-LMA-Confirm") != "true" {
		http.Error(w, "explicit confirmation required (confirm=true)", http.StatusBadRequest)
		return
	}
	rec, err := s.Connectors.GetConnector(r.Context(), connectorID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ModelManage); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	delBody, _ := json.Marshal(map[string]string{"name": modelName})
	var upstreamStatus int
	err = s.Hub.RouteStream(
		r.Context(),
		tunnel.RouteRequest{
			ConnectorID: connectorID,
			Actor:       principal,
			Action:      authz.ModelManage,
			StreamType:  tunnel.StreamModel,
			Envelope: tunnel.StreamEnvelope{
				Service:     "ollama",
				TargetID:    "/api/delete",
				Method:      http.MethodDelete,
				ContentType: "application/json",
			},
			Body: delBody,
		},
		func(env tunnel.StreamEnvelope) error {
			upstreamStatus = env.StatusCode
			return nil
		},
		nil,
	)
	if err != nil {
		writeTunnelErr(w, err)
		return
	}
	if upstreamStatus >= 400 {
		writeJSONError(w, upstreamStatus, tunnel.ErrCodeModelUnavailable, fmt.Sprintf("ollama delete returned HTTP %d", upstreamStatus))
		return
	}
	_ = s.Store.DeleteCapabilities(r.Context(), connectorID, modelName)
	s.Store.RecordUsage(context.Background(), connectorID, modelName, string(principal.Kind), principal.UserID, "model.delete", http.StatusNoContent)
	w.WriteHeader(http.StatusNoContent)
}

// HandleInferenceStream serves POST /v1/inference/stream, routing to an explicit
// connector_id or the user's preferred connector, verifying model availability on
// that exact connector, and recording actual connector/model metadata.
func (s Service) HandleInferenceStream(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requireBrowserPrincipal(w, r)
	if !ok {
		return
	}
	var req struct {
		ConnectorID string            `json:"connector_id"`
		Model       string            `json:"model"`
		Messages    []json.RawMessage `json:"messages,omitempty"`
		Prompt      string            `json:"prompt,omitempty"`
		Stream      *bool             `json:"stream,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Model) == "" {
		http.Error(w, "model is required", http.StatusBadRequest)
		return
	}
	connectorID := strings.TrimSpace(req.ConnectorID)
	if connectorID == "" {
		pref, err := s.Store.GetPreferredConnector(r.Context(), principal.UserID)
		if err != nil || pref == "" {
			writeJSONError(w, http.StatusBadRequest, tunnel.ErrCodeNotFound, "connector_id is required when no preferred connector is set")
			return
		}
		connectorID = pref
	}
	if _, err := uuid.Parse(connectorID); err != nil {
		http.Error(w, "invalid connector_id", http.StatusBadRequest)
		return
	}

	rec, err := s.Connectors.GetConnector(r.Context(), connectorID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, tunnel.ErrCodeNotFound, "connector not found")
		return
	}
	if err := s.Policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ModelUse); err != nil {
		writeJSONError(w, http.StatusForbidden, tunnel.ErrCodeForbidden, "forbidden")
		return
	}
	if !rec.IsRoutable(time.Now()) {
		writeJSONError(w, http.StatusServiceUnavailable, tunnel.ErrCodeConnectorOffline, "connector is offline or unhealthy")
		return
	}

	// Verify the requested model exists on this specific connector.
	modelName := strings.TrimSpace(req.Model)
	found := false
	if rec.Capabilities.Ollama != nil {
		for _, m := range rec.Capabilities.Ollama.Models {
			if m.Name == modelName {
				found = true
				break
			}
		}
	}
	if !found {
		writeJSONError(w, http.StatusNotFound, tunnel.ErrCodeModelUnavailable, fmt.Sprintf("model %q is not installed on connector %s", modelName, connectorID))
		return
	}

	streamFlag := true
	if req.Stream != nil {
		streamFlag = *req.Stream
	}
	targetPath := "/api/chat"
	var payload []byte
	if len(req.Messages) > 0 {
		payload, _ = json.Marshal(map[string]any{"model": modelName, "messages": req.Messages, "stream": streamFlag})
	} else {
		targetPath = "/api/generate"
		payload, _ = json.Marshal(map[string]any{"model": modelName, "prompt": req.Prompt, "stream": streamFlag})
	}

	flusher, _ := w.(http.Flusher)
	headerWritten := false
	err = s.Hub.RouteStream(
		r.Context(),
		tunnel.RouteRequest{
			ConnectorID: connectorID,
			Actor:       principal,
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope: tunnel.StreamEnvelope{
				Service:     "ollama",
				TargetID:    targetPath,
				Method:      http.MethodPost,
				ContentType: "application/json",
			},
			Body: payload,
		},
		func(env tunnel.StreamEnvelope) error {
			headerWritten = true
			ct := env.ContentType
			if ct == "" {
				ct = "application/x-ndjson"
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("X-LMA-Connector-ID", connectorID)
			w.Header().Set("X-LMA-Model", modelName)
			status := env.StatusCode
			if status == 0 {
				status = http.StatusOK
			}
			w.WriteHeader(status)
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		},
		func(chunk []byte) error {
			if _, wErr := w.Write(chunk); wErr != nil {
				return wErr
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		},
	)
	if err != nil {
		s.Store.RecordUsage(context.Background(), connectorID, modelName, string(principal.Kind), principal.UserID, "model.use", http.StatusBadGateway)
		if !headerWritten {
			writeTunnelErr(w, err)
		}
		return
	}
	s.Store.RecordUsage(context.Background(), connectorID, modelName, string(principal.Kind), principal.UserID, "model.use", http.StatusOK)
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(tunnel.TunnelError{Code: code, Message: msg})
}

func writeTunnelErr(w http.ResponseWriter, err error) {
	var te *tunnel.TunnelError
	if errors.As(err, &te) {
		status := http.StatusBadGateway
		switch te.Code {
		case tunnel.ErrCodeForbidden:
			status = http.StatusForbidden
		case tunnel.ErrCodeNotFound, tunnel.ErrCodeModelUnavailable:
			status = http.StatusNotFound
		case tunnel.ErrCodeConnectorOffline:
			status = http.StatusServiceUnavailable
		case tunnel.ErrCodeConnectorBusy:
			status = http.StatusTooManyRequests
		case tunnel.ErrCodeCancelled:
			status = 499
		}
		writeJSONError(w, status, te.Code, te.Message)
		return
	}
	writeJSONError(w, http.StatusBadGateway, tunnel.ErrCodeUpstreamError, err.Error())
}
