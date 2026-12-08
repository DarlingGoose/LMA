package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/routing"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
)

func (s *Service) buildRoutingCandidates(ctx context.Context, actor authz.Principal) ([]routing.Candidate, error) {
	recs, err := s.Connectors.ListByOwner(ctx, actor.UserID)
	if err != nil {
		return nil, err
	}
	seenID := make(map[string]bool, len(recs))
	for _, r := range recs {
		seenID[r.ID] = true
	}
	if s.Shares != nil {
		if sharedRecs, serr := s.Shares.ListAccessibleSharedConnectors(ctx, actor.UserID); serr == nil {
			for _, sr := range sharedRecs {
				if !seenID[sr.ID] {
					seenID[sr.ID] = true
					recs = append(recs, sr)
				}
			}
		}
	}
	candidates := make([]routing.Candidate, 0, len(recs))
	for _, rec := range recs {
		permitted := s.Policy.Check(ctx, actor, authz.Resource{
			ScopeKind:   authz.UserScope,
			ScopeID:     rec.OwnerUserID,
			ConnectorID: rec.ID,
		}, authz.ModelUse) == nil

		var shareAllowed map[string]bool
		shareAll := true
		if rec.OwnerUserID != actor.UserID && s.Shares != nil {
			shareAllowed, shareAll = s.Shares.AllowedModelsForRecipient(ctx, actor.UserID, rec.ID)
		}

		loadedSet := make(map[string]bool)
		modelsMap := make(map[string]routing.ModelSnapshot)
		if rec.Capabilities.Ollama != nil {
			for _, rm := range rec.Capabilities.Ollama.RunningModels {
				loadedSet[rm.Name] = true
			}
			for _, m := range rec.Capabilities.Ollama.Models {
				if !shareAll && !shareAllowed[strings.ToLower(strings.TrimSpace(m.Name))] {
					continue
				}
				var measuredTPS float64
				if s.Speed != nil {
					if avg, n := s.Speed.RollingAverage(rec.ID, m.Name); n > 0 {
						measuredTPS = avg
					}
				}
				modelsMap[m.Name] = routing.ModelSnapshot{
					Name:          m.Name,
					Digest:        m.Digest,
					Loaded:        loadedSet[m.Name],
					SizeBytes:     m.Size,
					ContextLength: m.ContextLength,
					MeasuredTPS:   measuredTPS,
				}
			}
		}
		capVal := rec.Capacity
		if capVal <= 0 {
			capVal = 1
		}
		var vramTotal, vramAvail, storageFree int64
		var extBusy bool
		var extBusyReason string
		if rec.Capabilities.Hardware != nil {
			hw := rec.Capabilities.Hardware
			if hw.VRAMTotalBytes != nil {
				vramTotal = *hw.VRAMTotalBytes
			}
			if hw.VRAMAvailableBytes != nil {
				vramAvail = *hw.VRAMAvailableBytes
			}
			if hw.StorageFreeBytes != nil {
				storageFree = *hw.StorageFreeBytes
			}
			extBusy = hw.ExternalGPUBusy
			extBusyReason = hw.ExternalGPUBusyReason
		}
		candidates = append(candidates, routing.Candidate{
			ConnectorID:           rec.ID,
			DeviceName:            rec.DeviceName,
			OwnerUserID:           rec.OwnerUserID,
			Permitted:             permitted,
			Connected:             rec.Connected,
			Healthy:               rec.Healthy,
			Draining:              rec.Draining,
			InferencePaused:       rec.InferencePaused,
			ExternalGPUBusy:       extBusy,
			ExternalGPUBusyReason: extBusyReason,
			VRAMTotalBytes:        vramTotal,
			VRAMAvailableBytes:    vramAvail,
			StorageFreeBytes:      storageFree,
			Capacity:              capVal,
			ActiveCount:           rec.ActiveCount,
			EstimatedWaitMs:       int64(rec.ActiveCount * 400),
			Models:                modelsMap,
		})
	}
	return candidates, nil
}

func (s *Service) resolveChatRoute(
	ctx context.Context,
	actor authz.Principal,
	connectorSpec string,
	model string,
	expectedDigest string,
	requiredCaps []string,
	exclude []string,
) (routing.RouteDecision, *tunnel.ConnectorRecord, error) {
	spec := strings.TrimSpace(connectorSpec)
	isAuto := spec == "" || strings.EqualFold(spec, "auto")

	if !isAuto {
		connRec, err := s.Connectors.GetConnector(ctx, spec)
		if err != nil {
			return routing.RouteDecision{Mode: "pinned", Pinned: true, Model: model, Reason: "connector not found"}, nil, err
		}
		if err := s.Policy.Check(ctx, actor, authz.Resource{
			ScopeKind:   authz.UserScope,
			ScopeID:     connRec.OwnerUserID,
			ConnectorID: connRec.ID,
		}, authz.ModelUse); err != nil {
			return routing.RouteDecision{Mode: "pinned", Pinned: true, Model: model, Reason: "forbidden"}, nil, authz.ErrForbidden
		}
		return routing.RouteDecision{
			Selected: &routing.Candidate{
				ConnectorID: connRec.ID,
				DeviceName:  connRec.DeviceName,
				OwnerUserID: connRec.OwnerUserID,
				Permitted:   true,
				Connected:   connRec.Connected,
				Healthy:     connRec.Healthy,
				Capacity:    connRec.Capacity,
				ActiveCount: connRec.ActiveCount,
			},
			Mode:   "pinned",
			Model:  model,
			Pinned: true,
			Reason: fmt.Sprintf("routed to user-pinned connector %s", connRec.DeviceName),
		}, &connRec, nil
	}

	candidates, err := s.buildRoutingCandidates(ctx, actor)
	if err != nil {
		return routing.RouteDecision{}, nil, err
	}
	dec, err := routing.SelectRoute(routing.RouteRequest{
		UserID:               actor.UserID,
		ConnectorID:          "auto",
		Model:                model,
		ExpectedDigest:       expectedDigest,
		RequiredCapabilities: requiredCaps,
		ExcludeConnectorIDs:  exclude,
		AllowQueueOnBusy:     false,
	}, candidates)
	if err != nil || dec.Selected == nil {
		return dec, nil, err
	}
	connRec, err := s.Connectors.GetConnector(ctx, dec.Selected.ConnectorID)
	if err != nil {
		return dec, nil, err
	}
	return dec, &connRec, nil
}

// ResolveReliabilityRoute resolves an authorized connector and model for a
// reliability workload role (verification, claim extraction, repair,
// classification) by re-evaluating actor grants, connector inventory,
// residency, pins, and cross-device policy on every call.
func (s *Service) ResolveReliabilityRoute(
	ctx context.Context,
	actor authz.Principal,
	req routing.WorkloadRouteRequest,
) (routing.WorkloadRouteDecision, *tunnel.ConnectorRecord, error) {
	candidates, err := s.buildRoutingCandidates(ctx, actor)
	if err != nil {
		return routing.WorkloadRouteDecision{Role: req.Role, FallbackUnavailable: true, Reason: err.Error()}, nil, err
	}
	dec, routeErr := routing.SelectForWorkload(req, candidates)
	if routeErr != nil || dec.Selected == nil {
		return dec, nil, routeErr
	}
	connRec, err := s.Connectors.GetConnector(ctx, dec.Selected.ConnectorID)
	if err != nil {
		return dec, nil, err
	}
	if err := s.Policy.Check(ctx, actor, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     connRec.OwnerUserID,
		ConnectorID: connRec.ID,
	}, authz.ModelUse); err != nil {
		return routing.WorkloadRouteDecision{Role: req.Role, Reason: "forbidden"}, nil, authz.ErrForbidden
	}
	return dec, &connRec, nil
}

// HandleRoutePreview serves POST /v1/routing/preview.
func (s *Service) HandleRoutePreview(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req routing.RouteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	req.UserID = userID
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	candidates, err := s.buildRoutingCandidates(r.Context(), actor)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "routing_error", err.Error())
		return
	}
	dec, routeErr := routing.SelectRoute(req, candidates)
	resp := map[string]any{
		"decision": dec,
		"eligible": routeErr == nil && dec.Selected != nil,
	}
	if routeErr != nil {
		resp["error"] = routeErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

// HandleDividedTask serves POST /v1/chat/divided, streaming multi-role subtask progress & provenance over SSE.
func (s *Service) HandleDividedTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var req routing.DividedTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Prompt) == "" || len(req.Roles) == 0 {
		writeErr(w, http.StatusBadRequest, "invalid_request", "prompt and at least one role are required")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming_unsupported", "streaming not supported")
		return
	}

	turnID := strings.TrimSpace(req.TurnID)
	if turnID == "" {
		turnID = uuid.NewString()
	}
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	var writeMu sync.Mutex
	sendEvent := func(event string, payload any) {
		b, _ := json.Marshal(payload)
		writeMu.Lock()
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		flusher.Flush()
		writeMu.Unlock()
	}

	taskCtx, cancelTask := context.WithCancel(r.Context())
	defer cancelTask()
	s.registerTurn(turnID, userID, cancelTask)
	defer s.unregisterTurn(turnID)

	sendEvent("divided_started", map[string]any{
		"turn_id": turnID,
		"mode":    req.Mode,
		"roles":   len(req.Roles),
	})

	result, err := routing.RunDividedTask(
		taskCtx,
		req,
		func(subCtx context.Context, role routing.DividedRoleSpec, input string) (string, string, string, error) {
			dec, connRec, rErr := s.resolveChatRoute(subCtx, actor, role.ConnectorID, role.Model, "", nil, nil)
			if rErr != nil || connRec == nil {
				return "", role.ConnectorID, "", fmt.Errorf("route failed for role %s: %w", role.Name, rErr)
			}
			var out strings.Builder
			_, _, _, _, sErr := s.streamOllamaRound(
				subCtx,
				actor,
				connRec.ID,
				role.Model,
				[]map[string]any{{"role": "user", "content": input}},
				nil,
				func(delta string) {
					out.WriteString(delta)
				},
				nil,
			)
			if sErr != nil {
				return "", connRec.ID, connRec.DeviceName, sErr
			}
			_ = dec
			return out.String(), connRec.ID, connRec.DeviceName, nil
		},
		func(event string, payload map[string]any) {
			payload["turn_id"] = turnID
			sendEvent(event, payload)
		},
	)

	if err != nil {
		if errors.Is(err, context.Canceled) || result.Cancelled {
			sendEvent("cancelled", map[string]any{
				"turn_id":  turnID,
				"subtasks": result.Subtasks,
				"reason":   "divided task cancelled",
			})
			return
		}
		sendEvent("error", map[string]any{
			"turn_id": turnID,
			"message": err.Error(),
		})
		return
	}

	sendEvent("final", map[string]any{
		"turn_id":            turnID,
		"mode":               result.Mode,
		"subtasks":           result.Subtasks,
		"final_answer":       result.FinalAnswer,
		"final_model":        result.FinalModel,
		"final_connector_id": result.FinalConnectorID,
	})
}
