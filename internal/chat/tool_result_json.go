package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/DarlingGoose/lma/internal/datastore"
)

var resultPathKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*`)

// selectToolResultJSON supports bounded object traversal and array paging.
// It deliberately does not implement filters, wildcards or arbitrary queries.
func selectToolResultJSON(artifact datastore.ToolOutputArtifact, path string, args map[string]any) (string, error) {
	dec := json.NewDecoder(strings.NewReader(artifact.Content))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return "", fmt.Errorf("artifact is not JSON: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return "", errors.New("artifact has trailing data after JSON value")
	}
	if path == "" || path[0] != '$' {
		return "", errors.New("path must start with $")
	}
	remaining := path[1:]
	for steps := 0; remaining != ""; steps++ {
		if steps >= 16 {
			return "", errors.New("JSON path is too deep")
		}
		if text, ok := value.(string); ok {
			var nested any
			decoder := json.NewDecoder(strings.NewReader(text))
			decoder.UseNumber()
			if err := decoder.Decode(&nested); err != nil {
				return "", fmt.Errorf("path %q enters text that is not JSON", path)
			}
			if err := decoder.Decode(&trailing); err != io.EOF {
				return "", fmt.Errorf("path %q enters text with trailing data after JSON value", path)
			}
			value = nested
		}
		switch remaining[0] {
		case '.':
			match := resultPathKey.FindString(remaining[1:])
			if match == "" {
				return "", fmt.Errorf("invalid JSON path %q", path)
			}
			object, ok := value.(map[string]any)
			if !ok {
				return "", fmt.Errorf("JSON path %q expects an object at %q", path, match)
			}
			var found bool
			value, found = object[match]
			if !found {
				return "", fmt.Errorf("JSON path %q is missing field %q", path, match)
			}
			remaining = remaining[1+len(match):]
		case '[':
			end := strings.IndexByte(remaining, ']')
			if end < 2 || end > 5 {
				return "", fmt.Errorf("invalid JSON array index in path %q", path)
			}
			index, err := strconv.Atoi(remaining[1:end])
			items, ok := value.([]any)
			if err != nil || !ok || index < 0 || index >= len(items) {
				return "", fmt.Errorf("JSON path %q has invalid array index", path)
			}
			value = items[index]
			remaining = remaining[end+1:]
		default:
			return "", fmt.Errorf("invalid JSON path %q", path)
		}
	}
	offset, err := toolResultIntArg(args, "offset", 0)
	if err != nil {
		return "", err
	}
	if offset < 0 {
		return "", errors.New("offset must be nonnegative")
	}
	if items, ok := value.([]any); ok {
		if offset > len(items) {
			return "", errors.New("offset exceeds record count")
		}
		limit, err := toolResultIntArg(args, "limit", 10)
		if err != nil {
			return "", err
		}
		if limit < 1 || limit > 100 {
			return "", errors.New("record limit must be 1-100")
		}
		end := min(len(items), offset+limit)
		for end >= offset {
			if end == offset && offset < len(items) {
				return "", errors.New("selected record exceeds 8192 bytes; select a narrower path or use byte ranges")
			}
			body, err := json.Marshal(map[string]any{"artifact_id": artifact.ID, "path": path, "offset": offset, "next_offset": end, "total_records": len(items), "has_more": end < len(items), "records": items[offset:end]})
			if err != nil {
				return "", err
			}
			if len(body) <= 8192 {
				return string(body), nil
			}
			end--
		}
		return "", errors.New("selected record exceeds 8192 bytes; select a narrower path or use byte ranges")
	}
	if offset != 0 {
		return "", errors.New("offset applies only to JSON arrays")
	}
	body, err := json.Marshal(map[string]any{"artifact_id": artifact.ID, "path": path, "value": value})
	if err != nil {
		return "", err
	}
	if len(body) > 8192 {
		return "", errors.New("selected value exceeds 8192 bytes; select a narrower path or use byte ranges")
	}
	return string(body), nil
}
