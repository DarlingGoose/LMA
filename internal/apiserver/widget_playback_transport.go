package apiserver

import (
	"context"
	"net/http"

	"github.com/DarlingGoose/lma/internal/plugins"
)

type widgetPlaybackTransport func(
	context.Context,
	plugins.WidgetResource,
	string,
	string,
	*widgetMediaAuthorization,
) (*http.Response, func(), error)

func (s *widgetRuntime) openPlaybackUpstream(
	ctx context.Context,
	resource plugins.WidgetResource,
	target string,
	rangeHeader string,
	authorization *widgetMediaAuthorization,
) (*http.Response, func(), error) {
	if s.playbackTransport != nil {
		return s.playbackTransport(
			ctx,
			resource,
			target,
			rangeHeader,
			authorization,
		)
	}

	return openAuthorizedWidgetResource(
		ctx,
		resource,
		target,
		rangeHeader,
		authorization,
		nil,
		nil,
		nil,
	)
}
