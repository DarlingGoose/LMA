package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/google/uuid"
)

const (
	WidgetServerID    = "lma_widgets"
	ToolSearchWidgets = "lma_widgets__search_widgets"
	ToolShowWidget    = "lma_widgets__show_widget"
	ToolComposeUI     = "lma_widgets__compose_ui"
	ToolListInstances = "lma_widgets__list_instances"
	ToolUseInstance   = "lma_widgets__use_instance"
)

type widgetCandidate struct {
	ConnectorID string                   `json:"connector_id"`
	PluginID    string                   `json:"plugin_id"`
	Definition  plugins.WidgetDefinition `json:"-"`
	DeviceName  string                   `json:"device_name"`
}

func (c widgetCandidate) ref() string {
	return fmt.Sprintf("%s/%s/%s@%d", c.ConnectorID, c.PluginID, c.Definition.ID, c.Definition.Revision)
}

func widgetPresentationCapabilities(node plugins.WidgetNode) []string {
	seen := map[string]bool{}
	var walk func(plugins.WidgetNode)
	walk = func(current plugins.WidgetNode) {
		switch current.Type {
		case "image", "gallery":
			seen["images"] = true
		case "video":
			seen["video playback"] = true
		case "list", "table":
			seen["collection"] = true
		}
		for _, child := range current.Children {
			walk(child)
		}
		if current.Detail != nil {
			walk(*current.Detail)
		}
		for _, slot := range current.Slots {
			for _, child := range slot {
				walk(child)
			}
		}
	}
	walk(node)
	out := make([]string, 0, len(seen))
	for capability := range seen {
		out = append(out, capability)
	}
	sort.Strings(out)
	return out
}

func registerWidgetTools(defs []map[string]any, byName map[string]allowedToolSpec, denied map[string]bool) ([]map[string]any, map[string]allowedToolSpec) {
	if byName == nil {
		byName = make(map[string]allowedToolSpec)
	}
	for _, item := range []struct {
		name, tool, desc string
		properties       map[string]any
		required         []string
	}{
		{ToolSearchWidgets, "search_widgets", "Find widgets advertised by connected plugins, including image collections, video playback, and player controls. Search by plugin, widget name, or capability; call before show_widget.", map[string]any{"query": map[string]any{"type": "string"}, "offset": map[string]any{"type": "integer"}, "limit": map[string]any{"type": "integer"}}, nil},
		{ToolShowWidget, "show_widget", "Display one previously found widget in chat. Use the exact widget_ref returned by search_widgets. This does not inspect live data unless mode is snapshot.", map[string]any{"widget_ref": map[string]any{"type": "string"}, "mode": map[string]any{"type": "string", "enum": []string{"live", "snapshot"}}, "parameters": map[string]any{"type": "object"}}, []string{"widget_ref"}},
		{ToolComposeUI, "compose_ui", "Display an interactive chat card. First search_widgets, then include an exact widget_ref for each live widget. Use {title:\"My card\",components:[{type:\"text\",text:\"Intro\"},{type:\"widget\",widget_ref:\"connector/plugin/widget@revision\",parameters:{}}]}. Text requires text; metric requires label and value; widget requires widget_ref and optional parameters. Do not include private URLs or credentials. Report success only when displayed:true is returned.", map[string]any{"title": map[string]any{"type": "string", "description": "Short card title"}, "components": map[string]any{"type": "array", "description": "1 to 8 component objects; use an array, not a prose or Markdown card", "items": map[string]any{"type": "object", "properties": map[string]any{"type": map[string]any{"type": "string", "enum": []string{"text", "metric", "widget"}}, "text": map[string]any{"type": "string", "description": "Required for type text"}, "label": map[string]any{"type": "string", "description": "Required for type metric"}, "value": map[string]any{"type": "string", "description": "Required for type metric"}, "widget_ref": map[string]any{"type": "string", "description": "Required for type widget: exact ref returned by search_widgets"}, "parameters": map[string]any{"type": "object", "description": "Optional object of validated widget parameters"}}, "required": []string{"type"}}}}, []string{"title", "components"}},
		{ToolListInstances, "list_instances", "Find displayed widget instances. Returns IDs and versions; use use_instance to inspect or interact.", map[string]any{"offset": map[string]any{"type": "integer"}, "limit": map[string]any{"type": "integer"}}, nil},
		{ToolUseInstance, "use_instance", "Inspect, read, change state, invoke a permitted action, refresh, or navigate a displayed widget. Mutations require the current state_version and a new UUID idempotency_key. Restricted actions need a human.", map[string]any{"instance_id": map[string]any{"type": "string"}, "operation": map[string]any{"type": "string", "enum": []string{"inspect", "read", "state", "invoke", "refresh", "navigate"}}, "source_id": map[string]any{"type": "string"}, "action_id": map[string]any{"type": "string"}, "state": map[string]any{"type": "object"}, "event": map[string]any{}, "expected_version": map[string]any{"type": "integer"}, "idempotency_key": map[string]any{"type": "string"}}, []string{"instance_id", "operation"}},
	} {
		if denied[item.name] {
			continue
		}
		byName[item.name] = allowedToolSpec{ServerID: WidgetServerID, ToolName: item.tool, Policy: "allow"}
		defs = append(defs, map[string]any{"type": "function", "function": map[string]any{"name": item.name, "description": item.desc, "parameters": map[string]any{"type": "object", "properties": item.properties, "required": item.required}}})
	}
	return defs, byName
}

// Some model adapters encode a nested tool argument as a JSON string. Accept
// that form only when it decodes to an object, then validate against the same
// declared widget schema as a native object.
func normalizeShowWidgetArguments(args map[string]any) (map[string]any, error) {
	raw, ok := args["parameters"].(string)
	if !ok {
		return args, nil
	}
	if len(raw) > 16<<10 {
		return nil, errors.New("widget parameters exceed limit")
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(raw), &params); err != nil || params == nil {
		return nil, errors.New("widget parameters must be a JSON object")
	}
	normalized := make(map[string]any, len(args))
	for key, value := range args {
		normalized[key] = value
	}
	normalized["parameters"] = params
	return normalized, nil
}

func (s *Service) availableWidgets(ctx context.Context, userID string) ([]widgetCandidate, error) {
	if s.Connectors.DB == nil {
		return nil, nil
	}
	connectors, err := s.Connectors.ListByOwner(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]widgetCandidate, 0)
	for _, conn := range connectors {
		if !conn.IsRoutable(time.Now()) || conn.Capabilities.Plugins == nil {
			continue
		}
		for _, item := range conn.Capabilities.Plugins.Widgets {
			var def plugins.WidgetDefinition
			if json.Unmarshal(item.Definition, &def) != nil || def.ID == "" || def.Revision < 1 {
				continue
			}
			out = append(out, widgetCandidate{ConnectorID: conn.ID, PluginID: item.PluginID, Definition: def, DeviceName: conn.DeviceName})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ref() < out[j].ref() })
	return out, nil
}

func (s *Service) runWidgetTool(ctx context.Context, request *http.Request, userID, tool string, args map[string]any, allowedServers []string) (string, *datastore.WidgetBlock, error) {
	if tool == "list_instances" || tool == "use_instance" {
		if s.WidgetInteract == nil {
			return "", nil, errors.New("widget instance interaction is unavailable")
		}
		output, err := s.WidgetInteract(ctx, request, userID, tool, args, allowedServers)
		return output, nil, err
	}
	candidates, err := s.availableWidgets(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	if len(allowedServers) > 0 {
		allowed := make(map[string]bool, len(allowedServers))
		for _, name := range allowedServers {
			allowed[strings.ToLower(strings.TrimSpace(name))] = true
		}
		filtered := candidates[:0]
		for _, candidate := range candidates {
			if allowed[strings.ToLower(candidate.PluginID)] {
				filtered = append(filtered, candidate)
			}
		}
		candidates = filtered
	}
	output, block, err := s.runWidgetToolWithCandidates(ctx, request, candidates, tool, args)
	if err == nil && block != nil && s.WidgetRegister != nil {
		if err := s.WidgetRegister(ctx, userID, *block); err != nil {
			return "", nil, err
		}
	}
	return output, block, err
}

func (s *Service) runWidgetToolWithCandidates(ctx context.Context, request *http.Request, candidates []widgetCandidate, tool string, args map[string]any) (string, *datastore.WidgetBlock, error) {
	switch tool {
	case "search_widgets":
		query, _ := args["query"].(string)
		query = strings.ToLower(strings.TrimSpace(query))
		if len(query) > 128 {
			return "", nil, errors.New("widget query is too long")
		}
		offset, limit := 0, 6
		if raw, ok := args["offset"].(float64); ok && raw >= 0 && raw <= 100 && raw == float64(int(raw)) {
			offset = int(raw)
		}
		if raw, ok := args["limit"].(float64); ok && raw >= 1 && raw <= 10 && raw == float64(int(raw)) {
			limit = int(raw)
		}
		matched := make([]widgetCandidate, 0)
		for _, c := range candidates {
			text := c.Definition.Name + " " + c.Definition.Description + " " + c.PluginID
			for _, capability := range widgetPresentationCapabilities(c.Definition.Root) {
				text += " " + capability
				if capability == "images" {
					text += " cover thumbnail preview"
				}
			}
			for _, source := range c.Definition.Sources {
				text += " " + source.Tool
			}
			for _, action := range c.Definition.Actions {
				text += " " + action.Tool
			}
			match := true
			for _, word := range strings.Fields(query) {
				if !strings.Contains(strings.ToLower(text), word) {
					match = false
					break
				}
			}
			if match {
				matched = append(matched, c)
			}
		}
		items := make([]map[string]any, 0, limit)
		for i := offset; i < len(matched) && len(items) < limit; i++ {
			c := matched[i]
			items = append(items, map[string]any{"widget_ref": c.ref(), "plugin_id": c.PluginID, "name": c.Definition.Name, "description": c.Definition.Description, "device": c.DeviceName, "capabilities": widgetPresentationCapabilities(c.Definition.Root), "parameters": c.Definition.Parameters})
		}
		encoded, _ := json.Marshal(map[string]any{"items": items, "total": len(matched), "next_offset": offset + len(items)})
		return string(encoded), nil, nil
	case "show_widget":
		ref, _ := args["widget_ref"].(string)
		mode, _ := args["mode"].(string)
		if mode == "" {
			mode = "live"
		}
		if mode != "live" && mode != "snapshot" {
			return "", nil, errors.New("widget mode must be live or snapshot")
		}
		var chosen *widgetCandidate
		for i := range candidates {
			if candidates[i].ref() == ref {
				chosen = &candidates[i]
				break
			}
		}
		if chosen == nil {
			return "", nil, errors.New("widget not found or no longer authorized; search again")
		}
		params, ok := args["parameters"].(map[string]any)
		if args["parameters"] != nil && !ok {
			return "", nil, errors.New("widget parameters must be a JSON object")
		}
		normalized, err := plugins.ValidateWidgetParameters(chosen.Definition, params)
		if err != nil {
			return "", nil, err
		}
		block := datastore.WidgetBlock{InstanceID: uuid.NewString(), Placement: "chat", PreferredSize: "normal", ConnectorID: chosen.ConnectorID, PluginID: chosen.PluginID, WidgetID: chosen.Definition.ID, Revision: chosen.Definition.Revision, Parameters: normalized, Mode: mode, Label: chosen.Definition.Name}
		if mode == "snapshot" {
			if s.WidgetSnapshot == nil {
				return "", nil, errors.New("widget snapshot is unavailable")
			}
			block.Snapshot = make(map[string]datastore.WidgetSourceSnapshot)
			for _, source := range chosen.Definition.Sources {
				if source.Internal {
					continue
				}
				data, timestamp, err := s.WidgetSnapshot(ctx, request, block, source.ID)
				if err != nil {
					return "", nil, fmt.Errorf("widget snapshot failed: %w", err)
				}
				block.Snapshot[source.ID] = datastore.WidgetSourceSnapshot{Data: data, Timestamp: timestamp}
			}
			encoded, err := json.Marshal(block.Snapshot)
			if err != nil || len(encoded) > 32<<10 {
				return "", nil, errors.New("widget snapshot exceeds limit")
			}
		}
		result := map[string]any{"instance_id": block.InstanceID, "widget_ref": ref, "mode": mode, "displayed": true, "data_inspected": mode == "snapshot"}
		if mode == "snapshot" {
			result["snapshot"] = block.Snapshot
		}
		encoded, _ := json.Marshal(result)
		return string(encoded), &block, nil
	default:
		return "", nil, errors.New("unknown widget tool")
	}
}
