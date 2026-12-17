package apiserver

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
)

func (s *widgetRuntime) HandlePlaybackHLS(
	w http.ResponseWriter,
	r *http.Request,
) {
	playbackHeaders(w)

	// Private HLS v1 supports complete MPEG-TS segments,
	// not byte-range playlists.
	if len(r.Header.Values("Range")) != 0 {
		widgetError(w, 416, "HLS ranges unsupported")
		return
	}

	if len(r.URL.RawQuery) > maxPlaybackHLSReference+32 {
		widgetError(w, 400, "invalid HLS request")
		return
	}

	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		widgetError(w, 400, "invalid HLS request")
		return
	}

	for key, values := range query {
		if key != "asset" ||
			len(values) != 1 ||
			values[0] == "" ||
			len(values[0]) > maxPlaybackHLSReference {
			widgetError(w, 400, "invalid HLS request")
			return
		}
	}

	delivery, ok := s.beginPlaybackDelivery(
		w, r, "hls",
	)
	if !ok {
		return
	}
	defer delivery.Close()

	resource := delivery.Resource
	authorization := delivery.Authorization

	root, err := playbackHLSRoot(
		authorization,
		resource,
	)
	if err != nil {
		widgetError(w, 502, "HLS authorization unavailable")
		return
	}

	target := root.String()
	assetType := "playlist"
	limit := int64(hlsPlaylistLimit)

	if resource.MaxBytes > 0 &&
		int64(resource.MaxBytes) < limit {
		limit = int64(resource.MaxBytes)
	}

	if token := query.Get("asset"); token != "" {
		ref, err := s.openPlaybackHLSReference(
			delivery.Session.Binding,
			token,
		)
		if err != nil {
			widgetError(w, 403, "invalid HLS reference")
			return
		}

		target, err = playbackHLSSegmentURL(
			authorization,
			resource,
			ref,
		)
		if err != nil {
			widgetError(w, 403, "invalid HLS destination")
			return
		}

		assetType = "video/mp2t"
		limit = int64(hlsSegmentLimit)
	}

	requestResource := resource

	if assetType == "playlist" {
		requestResource.MIMETypes = []string{
			"application/vnd.apple.mpegurl",
			"application/x-mpegurl",
		}
	} else {
		requestResource.MIMETypes = []string{
			"video/mp2t",
		}
	}

	response, closeTransport, err :=
		s.openPlaybackUpstream(
			delivery.Context,
			requestResource,
			target,
			"",
			authorization.Authorization,
		)

	if err != nil {
		widgetError(w, 502, "HLS upstream unavailable")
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

		widgetError(w, 502, "HLS authorization rejected")
		return
	}

	if response.StatusCode != http.StatusOK {
		widgetError(w, 502, "HLS asset unavailable")
		return
	}

	declared, _, err := mime.ParseMediaType(
		response.Header.Get("Content-Type"),
	)

	if err != nil ||
		!hlsMIMEAllowed(assetType, declared) {
		widgetError(w, 502, "invalid HLS content type")
		return
	}

	if encoding := response.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		widgetError(w, 502, "unsupported HLS encoding")
		return
	}

	if response.ContentLength > limit ||
		response.ContentLength == 0 {
		widgetError(w, 502, "invalid HLS response size")
		return
	}

	if assetType == "playlist" {
		body, err := io.ReadAll(
			io.LimitReader(response.Body, limit+1),
		)

		if err != nil ||
			len(body) == 0 ||
			int64(len(body)) > limit {
			widgetError(w, 502, "HLS playlist unavailable")
			return
		}

		if response.ContentLength >= 0 &&
			int64(len(body)) != response.ContentLength {
			widgetError(w, 502, "incomplete HLS playlist")
			return
		}

		rewritten, err := s.rewritePlaybackHLSPlaylist(
			body,
			authorization,
			resource,
			delivery.Session.Binding,
			r.URL.EscapedPath(),
		)

		if err != nil {
			widgetError(w, 502, "unsupported HLS playlist")
			return
		}

		finishWrite, err := preparePlaybackWriter(
			w, delivery.Context,
		)
		if err != nil {
			widgetError(w, 503, "stream deadline unavailable")
			return
		}
		defer finishWrite()

		if delivery.Context.Err() != nil {
			widgetError(w, 503, "playback cancelled")
			return
		}

		w.Header().Set(
			"Content-Type",
			"application/vnd.apple.mpegurl",
		)
		w.Header().Set(
			"Content-Length",
			strconv.Itoa(len(rewritten)),
		)

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rewritten)
		return
	}

	// Segments must have a known bounded size.
	length := response.ContentLength

	if length < 377 || length > limit {
		widgetError(w, 502, "invalid HLS segment size")
		return
	}

	// Check MPEG-TS synchronization bytes before sending
	// the response headers to the browser.
	prefix := make([]byte, 377)

	if _, err := io.ReadFull(response.Body, prefix); err != nil ||
		prefix[0] != 0x47 ||
		prefix[188] != 0x47 ||
		prefix[376] != 0x47 {
		widgetError(w, 502, "invalid MPEG-TS segment")
		return
	}

	finishWrite, err := preparePlaybackWriter(
		w, delivery.Context,
	)
	if err != nil {
		widgetError(w, 503, "stream deadline unavailable")
		return
	}
	defer finishWrite()

	if delivery.Context.Err() != nil {
		widgetError(w, 503, "playback cancelled")
		return
	}

	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set(
		"Content-Length",
		strconv.FormatInt(length, 10),
	)
	w.Header().Set("Accept-Ranges", "none")

	w.WriteHeader(http.StatusOK)

	if _, err := w.Write(prefix); err != nil {
		return
	}

	_, _ = io.CopyN(
		w,
		response.Body,
		length-int64(len(prefix)),
	)
}
