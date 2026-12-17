package apiserver

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

const widgetPlaybackRangeLimit int64 = 8 << 20

var (
	playbackRangePattern = regexp.MustCompile(
		`^bytes=([0-9]*)-([0-9]*)$`,
	)

	playbackContentRangePattern = regexp.MustCompile(
		`^bytes ([0-9]+)-([0-9]+)/([0-9]+)$`,
	)

	errPlaybackRange = errors.New("invalid playback range")
)

func boundedPlaybackRange(
	header string,
) (string, error) {
	if header == "" {
		return "", nil
	}

	if len(header) > 128 {
		return "", errPlaybackRange
	}

	match := playbackRangePattern.FindStringSubmatch(header)

	if len(match) != 3 ||
		(match[1] == "" && match[2] == "") {
		return "", errPlaybackRange
	}

	// Suffix range.
	if match[1] == "" {
		length, err := strconv.ParseInt(match[2], 10, 64)

		if err != nil || length <= 0 {
			return "", errPlaybackRange
		}

		if length > widgetPlaybackRangeLimit {
			length = widgetPlaybackRangeLimit
		}

		return fmt.Sprintf("bytes=-%d", length), nil
	}

	start, err := strconv.ParseInt(match[1], 10, 64)

	if err != nil ||
		start < 0 ||
		start >= 512<<20 {
		return "", errPlaybackRange
	}

	end := start + widgetPlaybackRangeLimit - 1

	if match[2] != "" {
		requestedEnd, err := strconv.ParseInt(
			match[2], 10, 64,
		)

		if err != nil || requestedEnd < start {
			return "", errPlaybackRange
		}

		if requestedEnd < end {
			end = requestedEnd
		}
	}

	return fmt.Sprintf("bytes=%d-%d", start, end), nil
}

type playbackContentRange struct {
	Start int64
	End   int64
	Total int64
}

func parsePlaybackContentRange(
	header string,
) (playbackContentRange, error) {
	var result playbackContentRange

	match := playbackContentRangePattern.FindStringSubmatch(
		header,
	)

	if len(match) != 4 {
		return result, errPlaybackRange
	}

	values := make([]int64, 3)

	for i := range values {
		value, err := strconv.ParseInt(
			match[i+1], 10, 64,
		)

		if err != nil || value < 0 {
			return result, errPlaybackRange
		}

		values[i] = value
	}

	result.Start = values[0]
	result.End = values[1]
	result.Total = values[2]

	if result.Total <= 0 ||
		result.Start > result.End ||
		result.End >= result.Total {
		return playbackContentRange{}, errPlaybackRange
	}

	return result, nil
}

func playbackRangeMatches(
	requested string,
	actual playbackContentRange,
) bool {
	match := playbackRangePattern.FindStringSubmatch(
		requested,
	)

	if len(match) != 3 {
		return false
	}

	if match[1] == "" {
		length, err := strconv.ParseInt(match[2], 10, 64)

		if err != nil || length <= 0 {
			return false
		}

		if length > actual.Total {
			length = actual.Total
		}

		return actual.Start == actual.Total-length &&
			actual.End == actual.Total-1
	}

	start, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || actual.Start != start {
		return false
	}

	end, err := strconv.ParseInt(match[2], 10, 64)
	if err != nil {
		return false
	}

	if end >= actual.Total {
		end = actual.Total - 1
	}

	return actual.End == end
}
