package opencode

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
)

// OpenAIAdapterService exposes LMA models to OpenCode via an authenticated
// OpenAI-compatible /v1/openai/v1/chat/completions endpoint honoring owner grants.
type OpenAIAdapterService struct {
	Connectors  tunnel.Store
	Hub         *tunnel.Hub
	Policy      authz.Policy
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
}

func (s OpenAIAdapterService) HandleChatCompletions(w http.ResponseWriter, r *http.Request) {
	u, err := s.SessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req struct {
		Model       string           `json:"model"`
		ConnectorID string           `json:"connector_id"`
		Messages    []map[string]any `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Model) == "" || strings.TrimSpace(req.ConnectorID) == "" {
		http.Error(w, "model and connector_id are required", http.StatusBadRequest)
		return
	}
	connRec, err := s.Connectors.GetConnector(r.Context(), req.ConnectorID)
	if err != nil {
		http.Error(w, "connector not found", http.StatusNotFound)
		return
	}
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: u.UserID}
	if err := s.Policy.Check(r.Context(), actor, authz.Resource{
		ScopeKind:   authz.UserScope,
		ScopeID:     connRec.OwnerUserID,
		ConnectorID: connRec.ID,
	}, authz.ModelUse); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	ollamaBody, _ := json.Marshal(map[string]any{
		"model":    req.Model,
		"messages": req.Messages,
		"stream":   false,
	})
	var out strings.Builder
	err = s.Hub.RouteStream(r.Context(), tunnel.RouteRequest{
		ConnectorID: connRec.ID,
		StreamType:  tunnel.StreamModel,
		Actor:       actor,
		Action:      authz.ModelUse,
		Envelope: tunnel.StreamEnvelope{
			RequestID:   uuid.NewString(),
			Service:     "ollama",
			TargetID:    "/api/chat",
			Method:      http.MethodPost,
			ContentType: "application/json",
		},
		Body: ollamaBody,
	}, nil, func(chunk []byte) error {
		out.Write(chunk)
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	var parsed struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	_ = json.Unmarshal([]byte(out.String()), &parsed)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":      "chatcmpl-" + uuid.NewString()[:12],
		"object":  "chat.completion",
		"model":   req.Model,
		"choices": []map[string]any{{"index": 0, "message": map[string]string{"role": "assistant", "content": parsed.Message.Content}, "finish_reason": "stop"}},
		"lma_route": map[string]string{
			"connector_id": connRec.ID,
			"device_name":  connRec.DeviceName,
			"model":        req.Model,
		},
	})
}
