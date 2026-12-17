package apiserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

func playbackHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func findPlaybackResource(
	definition plugins.WidgetDefinition,
	id string,
) (plugins.WidgetResource, bool) {
	for _, resource := range definition.Resources {
		if resource.ID != id {
			continue
		}

		if resource.Kind == "connector_file" {
			break
		}

		if widgetVideoResource(resource) ||
			widgetHLSResource(resource) {
			return resource, true
		}

		break
	}

	return plugins.WidgetResource{}, false
}

func playbackRouteMatches(
	r *http.Request,
	b playbackAuthorizationBinding,
) bool {
	vars := mux.Vars(r)

	return vars["connectorId"] == b.ConnectorID &&
		vars["pluginId"] == b.PluginID &&
		vars["widgetId"] == b.WidgetID &&
		vars["resourceId"] == b.ResourceID &&
		vars["sessionId"] == b.SessionID
}

func (s *widgetRuntime) HandleCreatePlayback(
	w http.ResponseWriter,
	r *http.Request,
) {
	playbackHeaders(w)

	owner, ok := s.backgroundOwner(r)
	if !ok {
		widgetError(w, 401, "authentication required")
		return
	}

	req, ok := decodeWidgetRequest(w, r)
	if !ok {
		return
	}

	if req.Document != nil || req.ApprovalID != "" {
		widgetError(w, 400, "invalid playback request")
		return
	}

	definition, connectorID, status, err := s.resolve(r, req)
	if err != nil {
		widgetError(w, status, "playback resource unavailable")
		return
	}

	if !normalizeWidgetRequest(w, definition, &req) {
		return
	}

	vars := mux.Vars(r)

	resource, ok := findPlaybackResource(
		definition,
		vars["resourceId"],
	)
	if !ok {
		widgetError(w, 404, "playback resource unavailable")
		return
	}

	itemID := ""

	if resource.ItemKey != "" {
		itemID, ok = req.Event.(string)

		if !ok || itemID == "" || len(itemID) > 128 {
			widgetError(w, 400, "invalid playback item")
			return
		}
	} else if req.Event != nil {
		widgetError(w, 400, "unexpected playback item")
		return
	}

	parameters, err := json.Marshal(req.Parameters)
	if err != nil {
		widgetError(w, 400, "invalid playback parameters")
		return
	}

	state, err := json.Marshal(req.State)
	if err != nil {
		widgetError(w, 400, "invalid playback state")
		return
	}

	session := widgetPlaybackSession{
		Binding: playbackAuthorizationBinding{
			OwnerID:     owner,
			ConnectorID: connectorID,
			PluginID:    vars["pluginId"],
			WidgetID:    vars["widgetId"],
			ResourceID:  resource.ID,
			ItemID:      itemID,
			Revision:    definition.Revision,
		},
		ParametersJSON: parameters,
		StateJSON:      state,
	}

	if err := s.createPlaybackSession(
		r.Context(),
		&session,
	); err != nil {
		if errors.Is(err, errPlaybackSessionLimit) {
			widgetError(w, 429, "playback session limit reached")
			return
		}

		widgetError(w, 503, "playback session unavailable")
		return
	}

	committed := false

	defer func() {
		if committed {
			return
		}

		ctx, cancel := context.WithTimeout(
			context.Background(),
			3*time.Second,
		)
		defer cancel()

		_ = s.closePlaybackSession(
			ctx,
			owner,
			session.Binding.SessionID,
		)
	}()

	// Resolve membership and upstream authorization before
	// returning a usable playback session to the caller.
	ctx, cancel := context.WithTimeout(
		r.Context(),
		45*time.Second,
	)
	defer cancel()

	authorization, err := s.resolveWidgetResourceResult(
		r.Clone(ctx),
		req,
		resource,
	)
	if err != nil {
		logWidgetResourceFailure(w, r, "playback_source_or_resolver:"+err.Error())
		widgetError(w, 502, "playback resource unavailable")
		return
	}

	if err := validateResolvedWidgetResource(
		authorization,
		resource,
		time.Now(),
	); err != nil {
		logWidgetResourceFailure(w, r, "playback_authorization_validation")
		widgetError(w, 502, "playback authorization unavailable")
		return
	}

	if widgetHLSResource(resource) {
		if _, err := playbackHLSRoot(
			authorization,
			resource,
		); err != nil {
			logWidgetResourceFailure(w, r, "playback_hls_root_validation")
			widgetError(w, 502, "unsupported HLS authorization")
			return
		}
	}

	lease, acquired, err := s.acquirePlaybackRenewal(
		ctx,
		owner,
		session.Binding.SessionID,
	)
	if err != nil || !acquired {
		widgetError(w, 503, "playback session unavailable")
		return
	}

	if err := s.completePlaybackRenewal(
		ctx,
		session,
		lease,
		authorization,
	); err != nil {
		widgetError(w, 503, "playback authorization unavailable")
		return
	}

	committed = true

	provider := "file"

	if widgetHLSResource(resource) {
		provider = "hls"
	}

	streamSuffix := "/stream"
	if provider == "hls" {
		streamSuffix = "/hls"
	}

	streamURL := r.URL.EscapedPath() +
		"/" + session.Binding.SessionID +
		streamSuffix

	writeWidgetJSON(w, http.StatusCreated, map[string]any{
		"stream_url": streamURL,
		"session_id": session.Binding.SessionID,
		"provider":   provider,
		"expires_at": session.ExpiresAt.Unix(),
		"idle_timeout_seconds": int(
			widgetPlaybackIdleTTL.Seconds(),
		),
	})
}

func (s *widgetRuntime) HandleClosePlayback(
	w http.ResponseWriter,
	r *http.Request,
) {
	playbackHeaders(w)

	owner, ok := s.backgroundOwner(r)
	if !ok {
		widgetError(w, 401, "authentication required")
		return
	}

	id := mux.Vars(r)["sessionId"]

	session, err := s.loadPlaybackSession(
		r.Context(),
		owner,
		id,
	)
	if err != nil ||
		!playbackRouteMatches(r, session.Binding) {
		widgetError(w, 404, "playback session unavailable")
		return
	}

	if err := s.closePlaybackSession(
		r.Context(),
		owner,
		id,
	); err != nil {
		widgetError(w, 503, "playback session unavailable")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
