package apiserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

func (s *widgetRuntime) HandleAsset(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
	if err != nil || revision < 1 {
		widgetError(w, http.StatusBadRequest, "valid widget revision is required")
		return
	}
	definition, connectorID, status, err := s.resolve(r, widgetRequest{Revision: revision})
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	digest := mux.Vars(r)["digest"]
	if definition.View == nil || definition.View.Digest != digest || definition.View.PackageID != mux.Vars(r)["pluginId"] {
		widgetError(w, http.StatusNotFound, "widget package unavailable")
		return
	}
	session, err := s.mcp.SessionUser(r)
	if err != nil || session == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	body, _ := json.Marshal(map[string]any{"plugin_id": mux.Vars(r)["pluginId"], "widget_id": definition.ID, "revision": revision, "digest": digest})
	var asset bytes.Buffer
	var responseStatus int
	err = s.mcp.Hub.RouteStream(r.Context(), tunnel.RouteRequest{
		ConnectorID: connectorID,
		Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: session.UserID},
		Action:      authz.MCPCall,
		StreamType:  tunnel.StreamWidgetAsset,
		Envelope:    tunnel.StreamEnvelope{RequestID: uuid.NewString(), Service: "widget_asset", TargetID: definition.ID, Method: http.MethodGet, MaxPayloadBytes: 4096},
		Body:        body,
	}, func(header tunnel.StreamEnvelope) error {
		responseStatus = header.StatusCode
		return nil
	}, func(chunk []byte) error {
		if asset.Len()+len(chunk) > plugins.MaxWidgetAssetBytes {
			return http.ErrContentLength
		}
		_, err := asset.Write(chunk)
		return err
	})
	if err != nil || responseStatus != http.StatusOK {
		widgetError(w, http.StatusBadGateway, "widget package unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(asset.Bytes())
}
