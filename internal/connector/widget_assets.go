package connector

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/hashicorp/yamux"
)

type widgetAssetRequest struct {
	PluginID string `json:"plugin_id"`
	WidgetID string `json:"widget_id"`
	Revision int    `json:"revision"`
	Digest   string `json:"digest"`
}

func (a *Agent) handleWidgetAssetStream(stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	if len(body) > 4096 || strings.TrimSpace(a.cfg.PluginsDir) == "" {
		writeStreamErr(stream, tunnel.StreamWidgetAsset, env.RequestID, gen, tunnel.ErrCodeForbidden, "widget package unavailable")
		return
	}
	var req widgetAssetRequest
	if json.Unmarshal(body, &req) != nil {
		writeStreamErr(stream, tunnel.StreamWidgetAsset, env.RequestID, gen, tunnel.ErrCodeForbidden, "invalid widget asset request")
		return
	}
	asset, err := plugins.ReadWidgetAsset(a.cfg.PluginsDir, req.PluginID, req.WidgetID, req.Revision, req.Digest)
	if err != nil {
		writeStreamErr(stream, tunnel.StreamWidgetAsset, env.RequestID, gen, tunnel.ErrCodeNotFound, err.Error())
		return
	}
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamWidgetAsset, tunnel.StreamEnvelope{
		RequestID: env.RequestID, ConnectorGeneration: gen, StatusCode: http.StatusOK,
		Service: "widget_asset", ContentType: "text/html; charset=utf-8",
	}); err != nil {
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, bytes.NewReader(asset), 16*1024)
}
