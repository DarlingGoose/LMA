package apiserver

import (
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/gorilla/mux"
)

func validPlaybackSessionID(id string) bool {
	if len(id) != 32 {
		return false
	}

	raw, err := hex.DecodeString(id)
	return err == nil && len(raw) == 16
}

func (s *widgetRuntime) authorizedPlaybackSession(
	w http.ResponseWriter,
	r *http.Request,
) (
	widgetPlaybackSession,
	plugins.WidgetResource,
	widgetRequest,
	bool,
) {
	var session widgetPlaybackSession
	var resource plugins.WidgetResource
	var req widgetRequest

	playbackHeaders(w)

	owner, ok := s.backgroundOwner(r)
	if !ok {
		widgetError(w, 401, "authentication required")
		return session, resource, req, false
	}

	id := mux.Vars(r)["sessionId"]

	if !validPlaybackSessionID(id) {
		widgetError(w, 404, "playback session unavailable")
		return session, resource, req, false
	}

	var err error

	session, err = s.loadPlaybackSession(
		r.Context(),
		owner,
		id,
	)
	if err != nil ||
		!playbackRouteMatches(r, session.Binding) {
		widgetError(w, 404, "playback session unavailable")
		return session, resource, req, false
	}

	req.Revision = session.Binding.Revision

	if json.Unmarshal(
		session.ParametersJSON,
		&req.Parameters,
	) != nil ||
		json.Unmarshal(
			session.StateJSON,
			&req.State,
		) != nil {
		widgetError(w, 503, "invalid playback session")
		return session, resource, req, false
	}

	if session.Binding.ItemID != "" {
		req.Event = session.Binding.ItemID
	}

	// Recheck the current connector owner, availability,
	// plugin catalog and widget revision.
	definition, _, status, err := s.resolve(r, req)

	if err != nil {
		widgetError(w, status, "playback resource unavailable")
		return session, resource, req, false
	}

	if !normalizeWidgetRequest(w, definition, &req) {
		return session, resource, req, false
	}

	resource, ok = findPlaybackResource(
		definition,
		session.Binding.ResourceID,
	)
	if !ok {
		widgetError(w, 404, "playback resource unavailable")
		return session, resource, req, false
	}

	if (resource.ItemKey != "") !=
		(session.Binding.ItemID != "") {
		widgetError(w, 404, "playback item unavailable")
		return session, resource, req, false
	}

	if err := s.authorizePlaybackTools(
		r,
		definition,
		resource,
	); err != nil {
		widgetError(w, 403, "playback permission denied")
		return session, resource, req, false
	}

	return session, resource, req, true
}
