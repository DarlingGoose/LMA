package apiserver

import (
	"bytes"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/plugins"
)

var errPlaybackHLSPlaylist = errors.New(
	"unsupported playback HLS playlist",
)

func (s *widgetRuntime) rewritePlaybackHLSPlaylist(
	data []byte,
	result resolvedWidgetResource,
	resource plugins.WidgetResource,
	binding playbackAuthorizationBinding,
	endpoint string,
) ([]byte, error) {
	if len(data) == 0 ||
		len(data) > hlsPlaylistLimit ||
		!utf8.Valid(data) ||
		bytes.ContainsRune(data, 0) {
		return nil, errPlaybackHLSPlaylist
	}

	root, err := playbackHLSRoot(result, resource)
	if err != nil {
		return nil, err
	}

	lines := strings.Split(
		strings.ReplaceAll(string(data), "\r\n", "\n"),
		"\n",
	)

	if len(lines) == 0 || lines[0] != "#EXTM3U" {
		return nil, errPlaybackHLSPlaylist
	}

	var output strings.Builder

	pendingSegment := false
	ended := false
	segments := 0

	output.WriteString("#EXTM3U\n")

	for _, line := range lines[1:] {
		if line == "" {
			continue
		}

		if ended ||
			strings.TrimSpace(line) != line ||
			strings.ContainsAny(line, "\r\x00") {
			return nil, errPlaybackHLSPlaylist
		}

		if strings.HasPrefix(line, "#") {
			if pendingSegment {
				return nil, errPlaybackHLSPlaylist
			}

			switch {
			case strings.HasPrefix(line, "#EXTINF:"):
				value := strings.TrimPrefix(
					line, "#EXTINF:",
				)

				duration, _, found := strings.Cut(
					value, ",",
				)

				seconds, err := strconv.ParseFloat(
					duration, 64,
				)

				if !found || err != nil ||
					!(seconds > 0 && seconds <= 3600) {
					return nil, errPlaybackHLSPlaylist
				}

				pendingSegment = true

				// Discard optional segment titles.
				line = "#EXTINF:" + duration + ","

			case strings.HasPrefix(
				line, "#EXT-X-VERSION:",
			):
				if !validPlaybackHLSInteger(
					line, "#EXT-X-VERSION:", 1, 10,
				) {
					return nil, errPlaybackHLSPlaylist
				}

			case strings.HasPrefix(
				line, "#EXT-X-TARGETDURATION:",
			):
				if !validPlaybackHLSInteger(
					line, "#EXT-X-TARGETDURATION:", 1, 3600,
				) {
					return nil, errPlaybackHLSPlaylist
				}

			case strings.HasPrefix(
				line, "#EXT-X-MEDIA-SEQUENCE:",
			):
				if !validPlaybackHLSInteger(
					line, "#EXT-X-MEDIA-SEQUENCE:", 0, 1<<53,
				) {
					return nil, errPlaybackHLSPlaylist
				}

			case line == "#EXT-X-PLAYLIST-TYPE:VOD",
				line == "#EXT-X-PLAYLIST-TYPE:EVENT",
				line == "#EXT-X-INDEPENDENT-SEGMENTS",
				line == "#EXT-X-DISCONTINUITY":

			case line == "#EXT-X-ENDLIST":
				ended = true

			default:
				// Reject unknown tags, keys, maps,
				// variants, variables and byte ranges.
				return nil, errPlaybackHLSPlaylist
			}

			output.WriteString(line)
			output.WriteByte('\n')
		} else {
			if !pendingSegment ||
				!validPlaybackHLSSegment(line) {
				return nil, errPlaybackHLSPlaylist
			}

			token, err := s.sealPlaybackHLSReference(
				binding,
				playbackHLSReference{
					RootPath: root.Path,
					Segment:  line,
				},
			)

			if err != nil {
				return nil, err
			}

			query := url.Values{
				"asset": {token},
			}

			output.WriteString(endpoint)
			output.WriteByte('?')
			output.WriteString(query.Encode())
			output.WriteByte('\n')

			pendingSegment = false
			segments++
		}

		if output.Len() > maxPlaybackHLSRewritten {
			return nil, errPlaybackHLSPlaylist
		}
	}

	if pendingSegment || segments == 0 {
		return nil, errPlaybackHLSPlaylist
	}

	return []byte(output.String()), nil
}

func validPlaybackHLSInteger(
	line, prefix string,
	minimum, maximum int64,
) bool {
	value := strings.TrimPrefix(line, prefix)

	if value == "" {
		return false
	}

	for _, c := range value {
		if c < '0' || c > '9' {
			return false
		}
	}

	n, err := strconv.ParseInt(value, 10, 64)

	return err == nil &&
		n >= minimum &&
		n <= maximum
}
