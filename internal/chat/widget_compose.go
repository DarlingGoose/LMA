package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/google/uuid"
)

const (
	maxComposedComponents = 8
	maxComposedWidgets    = 4
	maxComposedBlocksTurn = 4
	maxComposedInputBytes = 16 << 10
	maxComposedTitleBytes = 120
	maxComposedTextBytes  = 1000
	maxComposedValueBytes = 160
)

func normalizeComposeUIArguments(args map[string]any) (map[string]any, error) {
	entries, ok := args["components"].([]any)
	if !ok {
		if raw, isString := args["components"].(string); isString {
			if len(raw) > maxComposedInputBytes {
				return nil, errors.New("components exceed size limit")
			}
			if err := json.Unmarshal([]byte(raw), &entries); err != nil || entries == nil {
				return nil, errors.New("components must be a JSON array of text, metric, or widget objects")
			}
		} else {
			return args, nil
		}
	}
	normalized := make(map[string]any, len(args))
	for key, value := range args {
		normalized[key] = value
	}
	items := make([]any, len(entries))
	for i, entry := range entries {
		item, ok := entry.(map[string]any)
		if !ok || item["type"] != "widget" {
			items[i] = entry
			continue
		}
		parsed, err := normalizeShowWidgetArguments(item)
		if err != nil {
			return nil, fmt.Errorf("component %d: %w", i+1, err)
		}
		items[i] = parsed
	}
	normalized["components"] = items
	return normalized, nil
}

func (s *Service) runComposeUI(ctx context.Context, request *http.Request, userID string, args map[string]any, allowedServers []string) (string, *datastore.ComposedUIBlock, error) {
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
	out, block, err := s.runComposeUIWithCandidates(ctx, request, candidates, args)
	if err != nil || block == nil || s.WidgetRegister == nil {
		return out, block, err
	}
	for _, component := range block.Components {
		if component.Widget != nil {
			if err := s.WidgetRegister(ctx, userID, *component.Widget); err != nil {
				return "", nil, err
			}
		}
	}
	return out, block, nil
}

func (s *Service) runComposeUIWithCandidates(ctx context.Context, request *http.Request, candidates []widgetCandidate, args map[string]any) (string, *datastore.ComposedUIBlock, error) {
	raw, err := json.Marshal(args)
	if err != nil || len(raw) > maxComposedInputBytes {
		return "", nil, errors.New("composed interface exceeds size limit")
	}
	title, ok := args["title"].(string)
	title = strings.TrimSpace(title)
	if !ok || title == "" || len(title) > maxComposedTitleBytes {
		return "", nil, errors.New("title must be 1 to 120 bytes")
	}
	entries, ok := args["components"].([]any)
	if !ok || len(entries) == 0 || len(entries) > maxComposedComponents {
		return "", nil, errors.New("components must contain 1 to 8 items")
	}
	block := &datastore.ComposedUIBlock{ID: uuid.NewString(), Title: title, Components: make([]datastore.ComposedUIComponent, 0, len(entries))}
	widgetCount := 0
	for i, entry := range entries {
		item, ok := entry.(map[string]any)
		if !ok {
			return "", nil, fmt.Errorf("component %d must be an object", i+1)
		}
		typ, _ := item["type"].(string)
		component := datastore.ComposedUIComponent{Type: typ}
		switch typ {
		case "text":
			if err := exactComposeKeys(item, "type", "text"); err != nil {
				return "", nil, fmt.Errorf("component %d: %w", i+1, err)
			}
			component.Text, _ = item["text"].(string)
			component.Text = strings.TrimSpace(component.Text)
			if component.Text == "" || len(component.Text) > maxComposedTextBytes {
				return "", nil, fmt.Errorf("component %d: text must be 1 to 1000 bytes", i+1)
			}
		case "metric":
			if err := exactComposeKeys(item, "type", "label", "value"); err != nil {
				return "", nil, fmt.Errorf("component %d: %w", i+1, err)
			}
			component.Label, _ = item["label"].(string)
			component.Value, _ = item["value"].(string)
			component.Label = strings.TrimSpace(component.Label)
			component.Value = strings.TrimSpace(component.Value)
			if component.Label == "" || len(component.Label) > maxComposedTitleBytes || component.Value == "" || len(component.Value) > maxComposedValueBytes {
				return "", nil, fmt.Errorf("component %d: metric label or value is missing or too long", i+1)
			}
		case "widget":
			if err := exactComposeKeys(item, "type", "widget_ref", "parameters"); err != nil {
				return "", nil, fmt.Errorf("component %d: %w", i+1, err)
			}
			widgetCount++
			if widgetCount > maxComposedWidgets {
				return "", nil, errors.New("too many widgets in composed interface")
			}
			ref, _ := item["widget_ref"].(string)
			widgetArgs := map[string]any{"widget_ref": ref, "mode": "live"}
			if params, exists := item["parameters"]; exists {
				widgetArgs["parameters"] = params
			}
			widgetArgs, err = normalizeShowWidgetArguments(widgetArgs)
			if err != nil {
				return "", nil, fmt.Errorf("component %d: %w", i+1, err)
			}
			_, widget, err := s.runWidgetToolWithCandidates(ctx, request, candidates, "show_widget", widgetArgs)
			if err != nil {
				return "", nil, fmt.Errorf("component %d: %w", i+1, err)
			}
			component.Widget = widget
		default:
			return "", nil, fmt.Errorf("component %d: unsupported type %q", i+1, typ)
		}
		block.Components = append(block.Components, component)
	}
	result, _ := json.Marshal(map[string]any{"displayed": true, "composition_id": block.ID, "component_count": len(block.Components), "widget_count": widgetCount})
	return string(result), block, nil
}

func exactComposeKeys(item map[string]any, keys ...string) error {
	allowed := make(map[string]bool, len(keys))
	for _, key := range keys {
		allowed[key] = true
	}
	for key := range item {
		if !allowed[key] {
			return fmt.Errorf("unsupported property %q", key)
		}
	}
	return nil
}
