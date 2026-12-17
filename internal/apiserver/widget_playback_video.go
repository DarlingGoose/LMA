package apiserver

import (
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

func (s *widgetRuntime) HandlePlaybackVideo(
	w http.ResponseWriter,
	r *http.Request,
) {
	playbackHeaders(w)

	if len(r.Header.Values("Range")) > 1 {
		widgetError(w, 416, "invalid playback range")
		return
	}

	rangeHeader, err := boundedPlaybackRange(
		r.Header.Get("Range"),
	)

	if err != nil {
		widgetError(w, 416, "invalid playback range")
		return
	}

	delivery, ok := s.beginPlaybackDelivery(
		w, r, "file",
	)

	if !ok {
		return
	}

	defer delivery.Close()

	resource := delivery.Resource
	authorization := delivery.Authorization

	limit := int64(resource.MaxBytes)

	if limit <= 0 {
		limit = 128 << 20
	}

	if limit > 512<<20 {
		limit = 512 << 20
	}

	response, closeTransport, err :=
		s.openPlaybackUpstream(
			delivery.Context,
			resource,
			authorization.URL,
			rangeHeader,
			authorization.Authorization,
		)

	if err != nil {
		widgetError(w, 502, "video upstream unavailable")
		return
	}

	defer closeTransport()
	defer response.Body.Close()

	if response.StatusCode == http.StatusUnauthorized ||
		response.StatusCode == http.StatusForbidden {
		_ = s.invalidatePlaybackAuthorization(
			delivery.Context,
			delivery.CredentialSession,
		)

		widgetError(w, 502, "video authorization rejected")
		return
	}

	if response.StatusCode ==
		http.StatusRequestedRangeNotSatisfiable {
		widgetError(w, 416, "video range unavailable")
		return
	}

	if response.StatusCode != http.StatusOK &&
		response.StatusCode != http.StatusPartialContent {
		widgetError(w, 502, "invalid video response")
		return
	}

	contentType, _, err := mime.ParseMediaType(
		response.Header.Get("Content-Type"),
	)

	if err != nil {
		widgetError(w, 502, "invalid video content type")
		return
	}

	allowed := false

	for _, candidate := range resource.MIMETypes {
		if candidate == contentType &&
			strings.HasPrefix(candidate, "video/") {
			allowed = true
			break
		}
	}

	if !allowed {
		widgetError(w, 502, "video content type not approved")
		return
	}

	if encoding := response.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		widgetError(w, 502, "unsupported video encoding")
		return
	}

	length := response.ContentLength

	if length <= 0 || length > limit {
		widgetError(w, 502, "invalid video response size")
		return
	}

	if response.StatusCode == http.StatusPartialContent {
		actual, err := parsePlaybackContentRange(
			response.Header.Get("Content-Range"),
		)

		if err != nil ||
			actual.Total > limit ||
			actual.End-actual.Start+1 != length ||
			length > widgetPlaybackRangeLimit ||
			!playbackRangeMatches(rangeHeader, actual) {
			widgetError(w, 502, "invalid upstream video range")
			return
		}

		w.Header().Set(
			"Content-Range",
			response.Header.Get("Content-Range"),
		)
	} else {
		if rangeHeader != "" {
			widgetError(w, 502, "video requires range support")
			return
		}
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set(
		"Content-Length",
		strconv.FormatInt(length, 10),
	)
	w.Header().Set("Accept-Ranges", "bytes")

	finishWrite, err := preparePlaybackWriter(
		w, delivery.Context,
	)
	if err != nil {
		w.Header().Del("Content-Length")
		w.Header().Del("Content-Range")
		w.Header().Del("Content-Type")
		widgetError(w, 503, "stream deadline unavailable")
		return
	}
	defer finishWrite()

	w.WriteHeader(response.StatusCode)

	_, _ = io.CopyN(w, response.Body, length)
}
