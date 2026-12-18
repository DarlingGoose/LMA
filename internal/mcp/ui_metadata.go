package mcp

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

const maxUIResourceURIBytes = 512

func parseMCPUIReference(raw json.RawMessage) *tunnel.MCPUIReference {
	if len(raw) == 0 || len(raw) > 4096 {
		return nil
	}
	var meta map[string]json.RawMessage
	if json.Unmarshal(raw, &meta) != nil {
		return nil
	}
	var ref tunnel.MCPUIReference
	for key, scheme := range map[string]string{"ui": "ui", "org.a2ui/ui": "a2ui"} {
		var entry struct {
			ResourceURI string `json:"resourceUri"`
		}
		if json.Unmarshal(meta[key], &entry) != nil {
			continue
		}
		uri := validatedUIResourceURI(entry.ResourceURI, scheme)
		if scheme == "ui" {
			ref.AppResourceURI = uri
		} else {
			ref.A2UIResourceURI = uri
		}
	}
	if ref.AppResourceURI == "" && ref.A2UIResourceURI == "" {
		return nil
	}
	return &ref
}

func appOnlyMCPTool(name string, raw json.RawMessage) bool {
	switch name {
	case "a2ui_action", "a2ui_error", "a2ui_call_function", "a2ui_function_response":
		return true
	}
	if len(raw) == 0 || len(raw) > 4096 {
		return false
	}
	var meta map[string]json.RawMessage
	if json.Unmarshal(raw, &meta) != nil {
		return false
	}
	for _, key := range []string{"ui", "org.a2ui/ui"} {
		var entry struct {
			Visibility []string `json:"visibility"`
		}
		if json.Unmarshal(meta[key], &entry) != nil || len(entry.Visibility) == 0 {
			continue
		}
		app, model := false, false
		for _, visibility := range entry.Visibility {
			if visibility == "app" {
				app = true
			}
			if visibility == "model" {
				model = true
			}
		}
		if app && !model {
			return true
		}
	}
	return false
}

func validatedUIResourceURI(raw, scheme string) string {
	if raw == "" || strings.TrimSpace(raw) != raw || len(raw) > maxUIResourceURIBytes {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != scheme || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return ""
	}
	return raw
}
