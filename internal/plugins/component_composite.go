package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// validateCompositeTemplate rejects executable or unbounded component trees at
// publish time. Binding and action references are checked again after a tree
// is expanded into a particular widget's contract.
func validateCompositeTemplate(c ComponentDefinition) error {
	if c.Root == nil {
		return nil
	}
	encoded, err := json.Marshal(c)
	if err != nil || len(encoded) > 64<<10 {
		return fmt.Errorf("component %s exceeds 64 KiB definition limit", c.ID)
	}
	if len(c.Props) > 16 || len(c.Slots) > 8 {
		return fmt.Errorf("component %s exceeds prop or slot limit", c.ID)
	}
	for name, spec := range c.Props {
		if !reToolName.MatchString(name) {
			return fmt.Errorf("component %s has invalid prop %q", c.ID, name)
		}
		if err := validateParamSpec(spec); err != nil {
			return fmt.Errorf("component %s prop %s: %w", c.ID, name, err)
		}
	}
	allowedSlots := map[string]bool{}
	for _, slot := range c.Slots {
		if !reToolName.MatchString(slot) || allowedSlots[slot] {
			return fmt.Errorf("component %s has invalid slot %q", c.ID, slot)
		}
		allowedSlots[slot] = true
	}
	allowedEvents := map[string]bool{}
	for _, event := range c.Events {
		allowedEvents[event] = true
	}
	allowedDeps := map[string]bool{}
	for _, dep := range c.Dependencies {
		allowedDeps[dep.ID] = true
	}
	count := 0
	var visit func(WidgetNode, int) error
	visit = func(node WidgetNode, depth int) error {
		count++
		if depth > 8 || count > 128 {
			return fmt.Errorf("component %s tree exceeds limits", c.ID)
		}
		switch node.Type {
		case "slot":
			if !allowedSlots[node.Slot] {
				return fmt.Errorf("component %s uses undeclared slot %q", c.ID, node.Slot)
			}
		case "component":
			if !allowedDeps[node.ComponentID] || node.ComponentVersion == "" {
				return fmt.Errorf("component %s uses undeclared dependency %q", c.ID, node.ComponentID)
			}
			if _, err := versionMatches("0.0.0", node.ComponentVersion); err != nil {
				return err
			}
			for _, forwarded := range node.Events {
				if !allowedEvents[forwarded] {
					return fmt.Errorf("component %s forwards undeclared event %q", c.ID, forwarded)
				}
			}
		case "button", "slider", "toggle", "select":
			if !allowedEvents[node.ActionID] || !c.Accessibility.Keyboard {
				return fmt.Errorf("component %s control has no keyboard-accessible declared event", c.ID)
			}
		default:
			if !widgetTypes[node.Type] {
				return fmt.Errorf("component %s has unsupported node %q", c.ID, node.Type)
			}
		}
		if len(node.Label) > 256 || len(node.Text) > 2000 || len(node.Children) > 32 || len(node.Slots) > 8 || len(node.Props) > 16 || len(node.Events) > 16 {
			return fmt.Errorf("component %s node exceeds limits", c.ID)
		}
		for _, value := range []string{node.Label, node.Text, node.Value, node.Items, node.Options, node.Visible, node.Placeholder, node.MaxValue, node.Running} {
			if strings.HasPrefix(value, "{{props.") {
				name := strings.TrimSuffix(strings.TrimPrefix(value, "{{props."), "}}")
				if !strings.HasSuffix(value, "}}") || !hasCompositeProp(c.Props, name) {
					return fmt.Errorf("component %s references unknown prop %s", c.ID, name)
				}
			}
		}
		for _, child := range node.Children {
			if err := visit(child, depth+1); err != nil {
				return err
			}
		}
		if node.Detail != nil {
			if err := visit(*node.Detail, depth+1); err != nil {
				return err
			}
		}
		for _, children := range node.Slots {
			for _, child := range children {
				if err := visit(child, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return visit(*c.Root, 0)
}

func hasCompositeProp(props map[string]ParamSpec, name string) bool { _, ok := props[name]; return ok }

func validateWidgetComponentRefs(widget WidgetDefinition) error {
	deps := map[string][]string{}
	for _, dep := range widget.ComponentDependencies {
		deps[dep.ID] = append(deps[dep.ID], dep.Version)
	}
	var visit func(WidgetNode) error
	visit = func(node WidgetNode) error {
		if node.Type == "component" {
			if len(deps[node.ComponentID]) == 0 {
				return fmt.Errorf("component %s is not declared in component_dependencies", node.ComponentID)
			}
		}
		for _, child := range node.Children {
			if err := visit(child); err != nil {
				return err
			}
		}
		if node.Detail != nil {
			if err := visit(*node.Detail); err != nil {
				return err
			}
		}
		for _, children := range node.Slots {
			for _, child := range children {
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return visit(widget.Root)
}

// ExpandWidgetComponents substitutes only pinned declarative trees. Failure
// returns an accessible inert fallback; no custom node reaches the UI/runtime.
func ExpandWidgetComponents(dir, pluginID string, widget WidgetDefinition) WidgetDefinition {
	if !containsCompositeNode(widget.Root) {
		return widget
	}
	fallback := unavailableCompositeWidget(widget)
	lock, err := ReadComponentLock(dir, pluginID)
	if err != nil {
		return fallback
	}
	revoked, err := readComponentRevocations(dir)
	if err != nil {
		return fallback
	}
	definitions := map[string]ComponentDefinition{}
	for _, entry := range lock.Entries {
		if entry.Kind != "component" || strings.HasPrefix(entry.ID, "builtin/") {
			continue
		}
		owner := strings.SplitN(entry.ID, "/", 2)[0]
		manifest, err := LoadFile(filepath.Join(dir, owner+".yaml"))
		if err != nil {
			return fallback
		}
		for _, component := range manifest.Components {
			if component.ID == entry.ID && component.Version == entry.Version {
				definitions[entry.ID+"@"+entry.Version] = component
			}
		}
	}
	allowed := map[string]string{}
	for _, dep := range widget.ComponentDependencies {
		allowed[dep.ID] = dep.Version
	}
	actions := map[string]bool{}
	for _, action := range widget.Actions {
		actions[action.ID] = true
	}
	sources := map[string]bool{}
	for _, source := range widget.Sources {
		sources[source.ID] = true
	}
	count := 0
	var expand func(WidgetNode, map[string]string, map[string]string, map[string][]WidgetNode, map[string]string, int) (WidgetNode, error)
	expand = func(node WidgetNode, deps, props map[string]string, slots map[string][]WidgetNode, events map[string]string, depth int) (WidgetNode, error) {
		count++
		if depth > 8 || count > 128 {
			return WidgetNode{}, fmt.Errorf("expanded component exceeds limits")
		}
		if node.Type == "slot" {
			children, ok := slots[node.Slot]
			if !ok {
				children = node.Children
			}
			out := WidgetNode{Type: "column", Label: node.Label}
			for _, child := range children {
				next, err := expand(child, allowed, nil, nil, nil, depth+1)
				if err != nil {
					return WidgetNode{}, err
				}
				out.Children = append(out.Children, next)
			}
			return out, nil
		}
		if node.Type == "component" {
			rangeValue, ok := deps[node.ComponentID]
			if !ok {
				return WidgetNode{}, fmt.Errorf("undeclared component %s", node.ComponentID)
			}
			var chosen *ComponentDefinition
			chosenVersion := ""
			for _, entry := range lock.Entries {
				if entry.Kind != "component" || entry.ID != node.ComponentID {
					continue
				}
				matchDeclared, _ := versionMatches(entry.Version, rangeValue)
				matchNode, _ := versionMatches(entry.Version, node.ComponentVersion)
				if matchDeclared && matchNode {
					if chosen != nil {
						current, _ := parseSemver(chosenVersion)
						candidate, _ := parseSemver(entry.Version)
						if compareSemver(candidate, current) <= 0 {
							continue
						}
					}
					item := definitions[entry.ID+"@"+entry.Version]
					chosen, chosenVersion = &item, entry.Version
				}
			}
			if revoked[node.ComponentID+"@"+chosenVersion] {
				return WidgetNode{}, fmt.Errorf("component %s revoked", node.ComponentID)
			}
			if chosen == nil || chosen.Root == nil {
				return WidgetNode{}, fmt.Errorf("component %s unavailable", node.ComponentID)
			}
			resolvedProps := map[string]string{}
			for name, spec := range chosen.Props {
				raw, present := node.Props[name]
				if present {
					var err error
					raw, err = substituteCompositeProp(raw, props)
					if err != nil {
						return WidgetNode{}, err
					}
				}
				if !present && spec.Default == "" && spec.Required {
					return WidgetNode{}, fmt.Errorf("component %s missing prop %s", chosen.ID, name)
				}
				if strings.HasPrefix(raw, "$") {
					if spec.Type != "" && spec.Type != "string" {
						return WidgetNode{}, fmt.Errorf("component %s prop %s requires a literal typed value", chosen.ID, name)
					}
					if err := validateWidgetBinding(raw, sources, widget.Parameters, false); err != nil {
						return WidgetNode{}, err
					}
					resolvedProps[name] = raw
					continue
				}
				value, err := validateParamValue(name, spec, raw)
				if err != nil {
					return WidgetNode{}, err
				}
				resolvedProps[name] = value
			}
			for name := range node.Props {
				if _, ok := chosen.Props[name]; !ok {
					return WidgetNode{}, fmt.Errorf("component %s unknown prop %s", chosen.ID, name)
				}
			}
			allowedSlots := map[string]bool{}
			for _, name := range chosen.Slots {
				allowedSlots[name] = true
			}
			for name := range node.Slots {
				if !allowedSlots[name] {
					return WidgetNode{}, fmt.Errorf("component %s unknown slot %s", chosen.ID, name)
				}
			}
			mappedEvents := map[string]string{}
			for _, event := range chosen.Events {
				if target := node.Events[event]; target != "" {
					if events != nil {
						target = events[target]
						if target == "" {
							return WidgetNode{}, fmt.Errorf("component %s forwards undeclared event", chosen.ID)
						}
					}
					if !actions[target] {
						return WidgetNode{}, fmt.Errorf("component %s event %s references unknown action", chosen.ID, event)
					}
					mappedEvents[event] = target
				}
			}
			for event := range node.Events {
				found := false
				for _, declared := range chosen.Events {
					if declared == event {
						found = true
					}
				}
				if !found {
					return WidgetNode{}, fmt.Errorf("component %s unknown event %s", chosen.ID, event)
				}
			}
			childDeps := map[string]string{}
			for _, dep := range chosen.Dependencies {
				childDeps[dep.ID] = dep.Version
			}
			return expand(*chosen.Root, childDeps, resolvedProps, node.Slots, mappedEvents, depth+1)
		}
		var err error
		for _, field := range []*string{&node.Label, &node.Text, &node.Value, &node.Items, &node.Options, &node.Visible, &node.Placeholder, &node.MaxValue, &node.Running} {
			*field, err = substituteCompositeProp(*field, props)
			if err != nil {
				return WidgetNode{}, err
			}
		}
		if node.ActionID != "" && events != nil {
			mapped := events[node.ActionID]
			if mapped == "" {
				return WidgetNode{}, fmt.Errorf("component event %s was not mapped", node.ActionID)
			}
			node.ActionID = mapped
		}
		for i, child := range node.Children {
			node.Children[i], err = expand(child, deps, props, slots, events, depth+1)
			if err != nil {
				return WidgetNode{}, err
			}
		}
		if node.Detail != nil {
			resolved, err := expand(*node.Detail, deps, props, slots, events, depth+1)
			if err != nil {
				return WidgetNode{}, err
			}
			node.Detail = &resolved
		}
		return node, nil
	}
	root, err := expand(widget.Root, allowed, nil, nil, nil, 0)
	if err != nil {
		return fallback
	}
	state := map[string]bool{}
	if err = collectWidgetState(root, state); err != nil {
		return fallback
	}
	count = 0
	if err = validateWidgetNode(root, sources, widget.Parameters, state, actions, 0, &count); err != nil {
		return fallback
	}
	widget.Root = root
	if encoded, err := json.Marshal(widget); err != nil || len(encoded) > 64<<10 {
		return fallback
	}
	return widget
}

func unavailableCompositeWidget(widget WidgetDefinition) WidgetDefinition {
	widget.Root = WidgetNode{Type: "text", Text: "Component unavailable. Reinstall the plugin or review its dependencies."}
	widget.Sources = nil
	widget.Actions = nil
	return widget
}

func readComponentRevocations(dir string) (map[string]bool, error) {
	path := filepath.Join(dir, "component-revocations.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 8192 {
		return nil, fmt.Errorf("invalid component revocation file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil || len(values) > 128 {
		return nil, fmt.Errorf("invalid component revocations")
	}
	out := map[string]bool{}
	for _, value := range values {
		parts := strings.Split(value, "@")
		if len(parts) != 2 || !componentIDRE.MatchString(parts[0]) {
			return nil, fmt.Errorf("invalid component revocation")
		}
		if _, err := parseSemver(parts[1]); err != nil {
			return nil, err
		}
		out[value] = true
	}
	return out, nil
}

// SetComponentRevocation immediately makes matching composite trees inert on
// the next connector capability refresh without mutating pinned manifests.
func SetComponentRevocation(dir, id, version string, revoke bool) error {
	if !componentIDRE.MatchString(id) {
		return fmt.Errorf("invalid component id")
	}
	if _, err := parseSemver(version); err != nil {
		return err
	}
	values, err := readComponentRevocations(dir)
	if err != nil {
		return err
	}
	key := id + "@" + version
	if revoke {
		values[key] = true
	} else {
		delete(values, key)
	}
	if len(values) > 128 {
		return fmt.Errorf("component revocation limit exceeded")
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	data, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	write := componentWrite{path: filepath.Join(dir, "component-revocations.json"), data: append(data, '\n')}
	if err := write.preflight(dir); err != nil {
		return err
	}
	return write.commit()
}

func substituteCompositeProp(value string, props map[string]string) (string, error) {
	if !strings.HasPrefix(value, "{{props.") {
		return value, nil
	}
	if !strings.HasSuffix(value, "}}") {
		return "", fmt.Errorf("invalid component prop placeholder")
	}
	name := strings.TrimSuffix(strings.TrimPrefix(value, "{{props."), "}}")
	resolved, ok := props[name]
	if !ok {
		return "", fmt.Errorf("unknown component prop %s", name)
	}
	return resolved, nil
}

func containsCompositeNode(node WidgetNode) bool {
	if node.Type == "component" || node.Type == "slot" {
		return true
	}
	for _, child := range node.Children {
		if containsCompositeNode(child) {
			return true
		}
	}
	if node.Detail != nil && containsCompositeNode(*node.Detail) {
		return true
	}
	for _, children := range node.Slots {
		for _, child := range children {
			if containsCompositeNode(child) {
				return true
			}
		}
	}
	return false
}

func ExpandWidgetSummaries(dir string, summaries []tunnel.WidgetManifestSummary) []tunnel.WidgetManifestSummary {
	expanded, _ := ExpandWidgetSummariesWithDiagnostics(dir, summaries)
	return expanded
}

func ExpandWidgetSummariesWithDiagnostics(dir string, summaries []tunnel.WidgetManifestSummary) ([]tunnel.WidgetManifestSummary, []WidgetAdvertisementDiagnostic) {
	total := 0
	out := make([]tunnel.WidgetManifestSummary, 0, len(summaries))
	var diagnostics []WidgetAdvertisementDiagnostic
	for i := range summaries {
		var widget WidgetDefinition
		if json.Unmarshal(summaries[i].Definition, &widget) != nil {
			diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{summaries[i].PluginID, "unknown", "definition", "widget definition is invalid JSON"})
			continue
		}
		expanded := ExpandWidgetComponents(dir, summaries[i].PluginID, widget)
		data, err := json.Marshal(expanded)
		if err != nil {
			diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{summaries[i].PluginID, widget.ID, "definition", "expanded widget cannot be serialized"})
			continue
		}
		if total+len(data) > 256<<10 {
			data, err = json.Marshal(unavailableCompositeWidget(widget))
			if err != nil || total+len(data) > 256<<10 {
				diagnostics = append(diagnostics, WidgetAdvertisementDiagnostic{summaries[i].PluginID, widget.ID, "definition", "connector widget catalog exceeds 256 KiB after component expansion"})
				continue
			}
		}
		summaries[i].Definition = data
		total += len(data)
		out = append(out, summaries[i])
	}
	return out, diagnostics
}
