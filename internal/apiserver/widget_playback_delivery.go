package apiserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
)

type widgetPlaybackDelivery struct {
	Session           widgetPlaybackSession
	Resource          plugins.WidgetResource
	Request           widgetRequest
	Authorization     resolvedWidgetResource
	CredentialSession widgetPlaybackSession
	Context           context.Context
	Close             func()
}

func (s *widgetRuntime) beginPlaybackDelivery(
	w http.ResponseWriter,
	r *http.Request,
	expectedProvider string,
) (*widgetPlaybackDelivery, bool) {
	ctx, cancel := context.WithTimeout(
		r.Context(),
		widgetPlaybackRequestTimeout,
	)

	r = r.Clone(ctx)

	session, resource, req, ok :=
		s.authorizedPlaybackSession(w, r)

	if !ok {
		cancel()
		return nil, false
	}

	switch expectedProvider {
	case "file":
		ok = widgetVideoResource(resource)
	case "hls":
		ok = widgetHLSResource(resource)
	default:
		ok = false
	}

	if !ok {
		cancel()
		widgetError(w, 404, "playback resource unavailable")
		return nil, false
	}

	lease, err := s.acquirePlaybackRequest(
		ctx,
		session,
	)

	if err != nil {
		cancel()

		if errors.Is(err, errPlaybackRequestLimit) {
			w.Header().Set("Retry-After", "1")
			widgetError(w, 429, "playback request limit reached")
		} else {
			widgetError(w, 503, "playback session unavailable")
		}

		return nil, false
	}

	release := func() {
		cancel()

		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(),
			3*time.Second,
		)
		defer cleanupCancel()

		_ = s.releasePlaybackRequest(
			cleanupCtx,
			session,
			lease,
		)
	}

	credential, err := s.refreshPlaybackAuthorization(
		r,
		session,
		resource,
		req,
	)

	if err != nil {
		release()
		widgetError(w, 502, "playback authorization unavailable")
		return nil, false
	}

	// Ensure the session and widget remain authorized
	// after a potentially slow credential refresh.
	current, _, _, ok :=
		s.authorizedPlaybackSession(w, r)

	if !ok {
		release()
		return nil, false
	}

	if current.Binding != session.Binding {
		release()
		widgetError(w, 404, "playback session unavailable")
		return nil, false
	}

	permissionCheck := func(checkCtx context.Context) bool {
		recorder := httptest.NewRecorder()

		checked, _, _, allowed :=
			s.authorizedPlaybackSession(
				recorder,
				r.Clone(checkCtx),
			)

		return allowed &&
			checked.Binding == current.Binding
	}

	go s.monitorPlaybackRequest(
		ctx,
		cancel,
		current,
		lease,
		permissionCheck,
	)

	return &widgetPlaybackDelivery{
		Session:           current,
		Resource:          resource,
		Request:           req,
		Authorization:     credential.Resource,
		CredentialSession: credential.Session,
		Context:           ctx,
		Close:             release,
	}, true
}
