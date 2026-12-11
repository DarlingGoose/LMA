package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// unloadModelsOnConnector sends keep_alive=0 to Ollama via the connector tunnel
// for each target model to immediately release VRAM.
func (s *Service) unloadModelsOnConnector(
	ctx context.Context,
	actor authz.Principal,
	connRec tunnel.ConnectorRecord,
	modelNames []string,
) ([]string, error) {
	if s.Hub == nil || !connRec.Connected || !connRec.Healthy {
		return nil, nil
	}
	if len(modelNames) == 0 && connRec.Capabilities.Ollama != nil {
		for _, rm := range connRec.Capabilities.Ollama.RunningModels {
			if strings.TrimSpace(rm.Name) != "" {
				modelNames = append(modelNames, rm.Name)
			}
		}
	}
	var unloaded []string
	var lastErr error
	for _, name := range modelNames {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		payload, _ := json.Marshal(map[string]any{
			"model":      name,
			"keep_alive": 0,
		})
		reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.Hub.RouteStream(reqCtx, tunnel.RouteRequest{
			ConnectorID: connRec.ID,
			StreamType:  tunnel.StreamModel,
			Actor:       actor,
			Action:      authz.ModelUse,
			Envelope: tunnel.StreamEnvelope{
				RequestID:   uuid.NewString(),
				Service:     "ollama",
				TargetID:    "/api/generate",
				Method:      "POST",
				ContentType: "application/json",
			},
			Body: payload,
		}, nil, func(_ []byte) error { return nil })
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		unloaded = append(unloaded, name)
	}
	return unloaded, lastErr
}

// HandleSetInferencePaused handles POST /v1/connectors/{connectorId}/inference-pause.
// Toggles Gaming/DND mode (pausing inference routing to this device without
// disconnecting Files/MCP) and optionally unloads loaded Ollama models to free VRAM.
func (s *Service) HandleSetInferencePaused(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connID := strings.TrimSpace(mux.Vars(r)["connectorId"])
	if connID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "connectorId is required")
		return
	}
	var req struct {
		Paused       bool `json:"paused"`
		UnloadModels bool `json:"unload_models"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json", "invalid request body")
		return
	}
	connRec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "connector not found")
		return
	}
	if connRec.OwnerUserID != userID {
		writeErr(w, http.StatusForbidden, "forbidden", "only the device owner can pause inference")
		return
	}
	if err := s.Connectors.SetInferencePaused(r.Context(), connID, req.Paused); err != nil {
		writeErr(w, http.StatusInternalServerError, "update_failed", err.Error())
		return
	}

	var unloaded []string
	if req.Paused && req.UnloadModels {
		actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
		unloaded, _ = s.unloadModelsOnConnector(r.Context(), actor, connRec, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connector_id":     connID,
		"inference_paused": req.Paused,
		"unloaded_models":  unloaded,
	})
}

// HandleSetSingleModelPerDevice controls how many Ollama models LMA keeps loaded
// on an owned device. The connector applies it to each inference request.
func (s *Service) HandleSetSingleModelPerDevice(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connID := strings.TrimSpace(mux.Vars(r)["connectorId"])
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if connID == "" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "connectorId and enabled are required")
		return
	}
	connRec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "connector not found")
		return
	}
	if connRec.OwnerUserID != userID {
		writeErr(w, http.StatusForbidden, "forbidden", "only the device owner can change model loading")
		return
	}
	if err := s.Connectors.SetSingleModelPerDevice(r.Context(), connID, *req.Enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, "update_failed", err.Error())
		return
	}
	var unloaded []string
	if *req.Enabled && connRec.Connected && connRec.Healthy && connRec.Capabilities.Ollama != nil {
		for i, model := range connRec.Capabilities.Ollama.RunningModels {
			if i > 0 && strings.TrimSpace(model.Name) != "" {
				unloaded = append(unloaded, model.Name)
			}
		}
		if len(unloaded) > 0 {
			actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
			unloaded, _ = s.unloadModelsOnConnector(r.Context(), actor, connRec, unloaded)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connector_id": connID, "single_model_per_device": *req.Enabled, "unloaded_models": unloaded})
}

// HandleUnloadModels handles POST /v1/connectors/{connectorId}/unload-models.
// Immediately sends keep_alive=0 to Ollama for all currently loaded models (or
// a specific model) to free VRAM on that device.
func (s *Service) HandleUnloadModels(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connID := strings.TrimSpace(mux.Vars(r)["connectorId"])
	if connID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "connectorId is required")
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	connRec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "connector not found")
		return
	}
	if connRec.OwnerUserID != userID {
		writeErr(w, http.StatusForbidden, "forbidden", "only the device owner can unload models")
		return
	}
	if !connRec.Connected || !connRec.Healthy {
		writeErr(w, http.StatusBadGateway, "connector_offline", "connector is offline")
		return
	}
	var targets []string
	if strings.TrimSpace(req.Model) != "" {
		targets = []string{strings.TrimSpace(req.Model)}
	}
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	unloaded, uerr := s.unloadModelsOnConnector(r.Context(), actor, connRec, targets)
	if uerr != nil && len(unloaded) == 0 {
		writeErr(w, http.StatusBadGateway, "unload_failed", uerr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connector_id":    connID,
		"unloaded_models": unloaded,
	})
}

// HandleBenchmarkModel handles POST /v1/connectors/{connectorId}/benchmark.
// Runs a fast ~48-token generation probe on Ollama, records the measured TPS
// into SpeedTracker for auto-routing, and returns TPS + timing metrics.
func (s *Service) HandleBenchmarkModel(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connID := strings.TrimSpace(mux.Vars(r)["connectorId"])
	if connID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "connectorId is required")
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	connRec, err := s.Connectors.GetConnector(r.Context(), connID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "connector not found")
		return
	}
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	if err := s.Policy.Check(r.Context(), actor, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     connRec.OwnerUserID,
		ConnectorID: connRec.ID,
	}, authz.ModelUse); err != nil {
		writeErr(w, http.StatusForbidden, "forbidden", "not authorized to benchmark this connector")
		return
	}
	if !connRec.Connected || !connRec.Healthy {
		writeErr(w, http.StatusBadGateway, "connector_offline", "connector is offline")
		return
	}
	modelName := strings.TrimSpace(req.Model)
	if modelName == "" && connRec.Capabilities.Ollama != nil {
		if len(connRec.Capabilities.Ollama.RunningModels) > 0 {
			modelName = connRec.Capabilities.Ollama.RunningModels[0].Name
		} else if len(connRec.Capabilities.Ollama.Models) > 0 {
			modelName = connRec.Capabilities.Ollama.Models[0].Name
		}
	}
	if modelName == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "model is required")
		return
	}

	payload, _ := json.Marshal(map[string]any{
		"model":  modelName,
		"prompt": "Count from 1 to 25 separated by single spaces:",
		"stream": false,
		"options": map[string]any{
			"num_predict": 48,
			"temperature": 0,
		},
	})

	benchCtx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	var buf strings.Builder
	err = s.Hub.RouteStream(benchCtx, tunnel.RouteRequest{
		ConnectorID: connRec.ID,
		StreamType:  tunnel.StreamModel,
		Actor:       actor,
		Action:      authz.ModelUse,
		Envelope: tunnel.StreamEnvelope{
			RequestID:   uuid.NewString(),
			Service:     "ollama",
			TargetID:    "/api/generate",
			Method:      "POST",
			ContentType: "application/json",
		},
		Body: payload,
	}, nil, func(chunk []byte) error {
		buf.Write(chunk)
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "benchmark_failed", fmt.Sprintf("benchmark request failed: %v", err))
		return
	}

	var resp struct {
		EvalCount          int   `json:"eval_count"`
		EvalDuration       int64 `json:"eval_duration"`
		PromptEvalCount    int   `json:"prompt_eval_count"`
		PromptEvalDuration int64 `json:"prompt_eval_duration"`
		LoadDuration       int64 `json:"load_duration"`
		TotalDuration      int64 `json:"total_duration"`
	}
	if err := json.Unmarshal([]byte(buf.String()), &resp); err != nil {
		writeErr(w, http.StatusBadGateway, "benchmark_parse_failed", "invalid Ollama benchmark response")
		return
	}
	var tps float64
	if resp.EvalCount > 0 && resp.EvalDuration > 0 {
		tps = float64(resp.EvalCount) / (float64(resp.EvalDuration) / 1e9)
		if s.Speed != nil {
			s.Speed.RecordTPS(connRec.ID, modelName, tps)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"connector_id":      connRec.ID,
		"device_name":       connRec.DeviceName,
		"model":             modelName,
		"tokens_per_second": tps,
		"eval_count":        resp.EvalCount,
		"load_ms":           resp.LoadDuration / 1e6,
		"ttft_ms":           (resp.LoadDuration + resp.PromptEvalDuration) / 1e6,
		"total_ms":          resp.TotalDuration / 1e6,
	})
}

// HandleGetConnectorSpeeds handles GET /v1/connectors/{connectorId}/speeds.
// Returns measured rolling-average tokens/sec keyed by model name for the device.
func (s *Service) HandleGetConnectorSpeeds(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireBrowserUser(w, r); !ok {
		return
	}
	connID := strings.TrimSpace(mux.Vars(r)["connectorId"])
	if connID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "connectorId is required")
		return
	}
	speeds := map[string]float64{}
	if s.Speed != nil {
		speeds = s.Speed.SnapshotForConnector(connID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connector_id": connID,
		"speeds":       speeds,
	})
}
