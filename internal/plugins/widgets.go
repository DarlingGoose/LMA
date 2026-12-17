package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// WidgetDefinition is a versioned, declarative view owned by one plugin.
// Data and actions always resolve to tools already registered by that plugin.
type WidgetDefinition struct {
	ID                    string                             `yaml:"id" json:"id"`
	Name                  string                             `yaml:"name" json:"name"`
	Description           string                             `yaml:"description,omitempty" json:"description,omitempty"`
	Revision              int                                `yaml:"revision" json:"revision"`
	ComponentDependencies []PackageDependency                `yaml:"component_dependencies,omitempty" json:"component_dependencies,omitempty"`
	Parameters            map[string]ParamSpec               `yaml:"parameters,omitempty" json:"parameters,omitempty"`
	State                 map[string]ParamSpec               `yaml:"state,omitempty" json:"state,omitempty"`
	Sources               []WidgetSource                     `yaml:"sources,omitempty" json:"sources,omitempty"`
	Resources             []WidgetResource                   `yaml:"resources,omitempty" json:"resources,omitempty"`
	Actions               []WidgetAction                     `yaml:"actions,omitempty" json:"actions,omitempty"`
	Root                  WidgetNode                         `yaml:"root" json:"root"`
	View                  *WidgetView                        `yaml:"view,omitempty" json:"view,omitempty"`
	ParameterSelectors    map[string]WidgetParameterSelector `yaml:"parameter_selectors,omitempty" json:"parameter_selectors,omitempty"`
}

// WidgetView refers to one immutable, self-contained HTML entry stored under
// the connector's plugin package directory. It runs only inside a sandbox.
type WidgetView struct {
	PackageID    string   `yaml:"package_id" json:"package_id"`
	Entry        string   `yaml:"entry" json:"entry"`
	Version      string   `yaml:"version" json:"version"`
	Digest       string   `yaml:"digest" json:"digest"`
	Capabilities []string `yaml:"capabilities,omitempty" json:"capabilities,omitempty"`
}

var widgetViewEntry = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,127}[.]html$")
var widgetViewVersion = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")
var widgetViewDigest = regexp.MustCompile("^[a-f0-9]{64}$")
var widgetViewCapabilities = map[string]bool{"snapshot": true, "subscribe": true, "invoke": true, "resize": true, "navigate": true}

func validateWidgetView(view *WidgetView) error {
	if view == nil {
		return nil
	}
	if !rePluginID.MatchString(view.PackageID) || !widgetViewEntry.MatchString(view.Entry) || !widgetViewVersion.MatchString(view.Version) || !widgetViewDigest.MatchString(view.Digest) {
		return fmt.Errorf("invalid widget view package reference")
	}
	seen := map[string]bool{}
	for _, capability := range view.Capabilities {
		if !widgetViewCapabilities[capability] || seen[capability] {
			return fmt.Errorf("invalid or duplicate widget view capability %q", capability)
		}
		seen[capability] = true
	}
	return nil
}

type WidgetSource struct {
	ID              string         `yaml:"id" json:"id"`
	Internal        bool           `yaml:"internal,omitempty" json:"internal,omitempty"`
	Tool            string         `yaml:"tool" json:"tool"`
	Arguments       map[string]any `yaml:"arguments,omitempty" json:"arguments,omitempty"`
	Decoder         string         `yaml:"decoder,omitempty" json:"decoder,omitempty"`             // json | text
	ResponseView    string         `yaml:"response_view,omitempty" json:"response_view,omitempty"` // raw | projected
	Refresh         string         `yaml:"refresh,omitempty" json:"refresh,omitempty"`             // manual | polling | event | stream
	Event           *WidgetEvent   `yaml:"event,omitempty" json:"event,omitempty"`
	IntervalSeconds int            `yaml:"interval_seconds,omitempty" json:"interval_seconds,omitempty"`
	TimeoutSeconds  int            `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
	HistoryLimit    int            `yaml:"history_limit,omitempty" json:"history_limit,omitempty"`
	OutputSchema    map[string]any `yaml:"output_schema,omitempty" json:"output_schema,omitempty"`
	When            string         `yaml:"when,omitempty" json:"when,omitempty"`
	DebounceMS      int            `yaml:"debounce_ms,omitempty" json:"debounce_ms,omitempty"`
}

// WidgetEvent v1 selects a connector-side provider. The ordinary source tool
// remains the bounded snapshot and authorization fallback.
type WidgetEvent struct {
	Version             int      `yaml:"version" json:"version"`
	Adapter             string   `yaml:"adapter" json:"adapter"`
	Path                string   `yaml:"path,omitempty" json:"path,omitempty"`
	Types               []string `yaml:"types,omitempty" json:"types,omitempty"`
	Delivery            string   `yaml:"delivery,omitempty" json:"delivery,omitempty"`   // payload | snapshot
	Metric              string   `yaml:"metric,omitempty" json:"metric,omitempty"`       // system | gpu for metric_sampler
	EngineIO            int      `yaml:"engine_io,omitempty" json:"engine_io,omitempty"` // 3 | 4 for socketio
	ReconnectMinSeconds int      `yaml:"reconnect_min_seconds,omitempty" json:"reconnect_min_seconds,omitempty"`
	ReconnectMaxSeconds int      `yaml:"reconnect_max_seconds,omitempty" json:"reconnect_max_seconds,omitempty"`
}

type WidgetAction struct {
	ID                 string         `yaml:"id" json:"id"`
	HostButton         bool           `yaml:"host_button,omitempty" json:"host_button,omitempty"`
	Label              string         `yaml:"label,omitempty" json:"label,omitempty"`
	ConfirmText        string         `yaml:"confirm_text,omitempty" json:"confirm_text,omitempty"`
	DocumentInput      bool           `yaml:"document_input,omitempty" json:"document_input,omitempty"`
	Kind               string         `yaml:"kind,omitempty" json:"kind,omitempty"`
	Tool               string         `yaml:"tool,omitempty" json:"tool,omitempty"`
	Arguments          map[string]any `yaml:"arguments,omitempty" json:"arguments,omitempty"`
	Target             string         `yaml:"target,omitempty" json:"target,omitempty"`
	Value              any            `yaml:"value,omitempty" json:"value,omitempty"`
	Confirm            bool           `yaml:"confirm,omitempty" json:"confirm,omitempty"`
	BackgroundProgress bool           `yaml:"background_progress,omitempty" json:"background_progress,omitempty"`
	ResultSource       string         `yaml:"result_source,omitempty" json:"result_source,omitempty"`
	RefreshSources     []string       `yaml:"refresh_sources,omitempty" json:"refresh_sources,omitempty"`
}

// WidgetResource resolves an untrusted URL only through a fresh authorized source.
// Origin is an exact HTTPS origin; no browser-provided URL is accepted.
type WidgetResource struct {
	ID        string                  `yaml:"id" json:"id"`
	Kind      string                  `yaml:"kind,omitempty" json:"kind,omitempty"`
	Origin    string                  `yaml:"origin" json:"origin"`
	Source    string                  `yaml:"source" json:"source"`
	Path      string                  `yaml:"path" json:"path"`
	ItemKey   string                  `yaml:"item_key,omitempty" json:"item_key,omitempty"`
	URLField  string                  `yaml:"url_field,omitempty" json:"url_field,omitempty"`
	Resolver  *WidgetResourceResolver `yaml:"resolver,omitempty" json:"resolver,omitempty"`
	MIMETypes []string                `yaml:"mime_types" json:"mime_types"`
	MaxBytes  int                     `yaml:"max_bytes,omitempty" json:"max_bytes,omitempty"`
}

type WidgetResourceResolver struct {
	Tool               string         `yaml:"tool" json:"tool"`
	Arguments          map[string]any `yaml:"arguments,omitempty" json:"arguments,omitempty"`
	URLField           string         `yaml:"url_field" json:"url_field"`
	AuthorizationField string         `yaml:"authorization_field,omitempty" json:"authorization_field,omitempty"`
	ExpiresAtField     string         `yaml:"expires_at_field,omitempty" json:"expires_at_field,omitempty"`
}

// WidgetNode has a bounded component vocabulary and data bindings only.
type WidgetNode struct {
	ID               string                  `yaml:"id,omitempty" json:"id,omitempty"`
	Type             string                  `yaml:"type" json:"type"`
	ComponentID      string                  `yaml:"component_id,omitempty" json:"component_id,omitempty"`
	ComponentVersion string                  `yaml:"component_version,omitempty" json:"component_version,omitempty"`
	Props            map[string]string       `yaml:"props,omitempty" json:"props,omitempty"`
	Slots            map[string][]WidgetNode `yaml:"slots,omitempty" json:"slots,omitempty"`
	Slot             string                  `yaml:"slot,omitempty" json:"slot,omitempty"`
	Events           map[string]string       `yaml:"events,omitempty" json:"events,omitempty"`
	Label            string                  `yaml:"label,omitempty" json:"label,omitempty"`
	Icon             string                  `yaml:"icon,omitempty" json:"icon,omitempty"`
	Text             string                  `yaml:"text,omitempty" json:"text,omitempty"`
	Value            string                  `yaml:"value,omitempty" json:"value,omitempty"`
	Items            string                  `yaml:"items,omitempty" json:"items,omitempty"`
	Options          string                  `yaml:"options,omitempty" json:"options,omitempty"`
	OptionLabel      string                  `yaml:"option_label,omitempty" json:"option_label,omitempty"`
	OptionValue      string                  `yaml:"option_value,omitempty" json:"option_value,omitempty"`
	ItemKey          string                  `yaml:"item_key,omitempty" json:"item_key,omitempty"`
	CaptionField     string                  `yaml:"caption_field,omitempty" json:"caption_field,omitempty"`
	PageSize         int                     `yaml:"page_size,omitempty" json:"page_size,omitempty"`
	SortFields       []string                `yaml:"sort_fields,omitempty" json:"sort_fields,omitempty"`
	FilterFields     []string                `yaml:"filter_fields,omitempty" json:"filter_fields,omitempty"`
	NextCursor       string                  `yaml:"next_cursor,omitempty" json:"next_cursor,omitempty"`
	Selectable       bool                    `yaml:"selectable,omitempty" json:"selectable,omitempty"`
	Placeholder      string                  `yaml:"placeholder,omitempty" json:"placeholder,omitempty"`
	Visible          string                  `yaml:"visible,omitempty" json:"visible,omitempty"`
	ActionID         string                  `yaml:"action_id,omitempty" json:"action_id,omitempty"`
	ResourceID       string                  `yaml:"resource_id,omitempty" json:"resource_id,omitempty"`
	Format           string                  `yaml:"format,omitempty" json:"format,omitempty"`
	Unit             string                  `yaml:"unit,omitempty" json:"unit,omitempty"`
	Min              *float64                `yaml:"min,omitempty" json:"min,omitempty"`
	Max              *float64                `yaml:"max,omitempty" json:"max,omitempty"`
	MaxValue         string                  `yaml:"max_value,omitempty" json:"max_value,omitempty"`
	Running          string                  `yaml:"running,omitempty" json:"running,omitempty"`
	MaxScale         *float64                `yaml:"max_scale,omitempty" json:"max_scale,omitempty"`
	ImageSize        string                  `yaml:"image_size,omitempty" json:"image_size,omitempty"`
	AspectRatio      string                  `yaml:"aspect_ratio,omitempty" json:"aspect_ratio,omitempty"`
	ObjectFit        string                  `yaml:"object_fit,omitempty" json:"object_fit,omitempty"`
	FallbackIcon     string                  `yaml:"fallback_icon,omitempty" json:"fallback_icon,omitempty"`
	MediaVersion     int                     `yaml:"media_version,omitempty" json:"media_version,omitempty"`
	Provider         string                  `yaml:"provider,omitempty" json:"provider,omitempty"`
	PosterResourceID string                  `yaml:"poster_resource_id,omitempty" json:"poster_resource_id,omitempty"`
	PosterItem       string                  `yaml:"poster_item,omitempty" json:"poster_item,omitempty"`
	Title            string                  `yaml:"title,omitempty" json:"title,omitempty"`
	Duration         string                  `yaml:"duration,omitempty" json:"duration,omitempty"`
	ResumePosition   string                  `yaml:"resume_position,omitempty" json:"resume_position,omitempty"`
	Description      string                  `yaml:"description,omitempty" json:"description,omitempty"`
	ProgressActionID string                  `yaml:"progress_action_id,omitempty" json:"progress_action_id,omitempty"`
	AllowDownload    bool                    `yaml:"allow_download,omitempty" json:"allow_download,omitempty"`
	Variant          string                  `yaml:"variant,omitempty" json:"variant,omitempty"`
	Detail           *WidgetNode             `yaml:"detail,omitempty" json:"detail,omitempty"`
	Children         []WidgetNode            `yaml:"children,omitempty" json:"children,omitempty"`
}

var widgetBinding = regexp.MustCompile(`^\$(sources|params|item|event|state)(\.[A-Za-z_][A-Za-z0-9_]*)+$`)
var widgetEventPath = regexp.MustCompile(`^/[A-Za-z0-9/._-]{1,255}$`)
var widgetEventType = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

func validWidgetEventPath(path string) bool {
	return widgetEventPath.MatchString(path) && !strings.Contains(path, "//") && !strings.Contains(path, "..")
}

var reWidgetField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

var widgetTypes = map[string]bool{
	"row": true, "column": true, "grid": true, "card": true, "tabs": true,
	"text": true, "markdown": true, "icon": true, "link": true, "image": true, "gallery": true, "video": true, "pdf": true, "badge": true, "statistic": true,
	"progress": true, "gauge": true, "timer": true, "chart": true, "table": true, "list": true,
	"logs": true, "button": true, "slider": true, "toggle": true, "select": true, "choice": true, "input": true, "date": true, "form": true, "file": true,
}

func validatePluginWidgets(p Plugin) error {
	if len(p.Widgets) > 32 {
		return fmt.Errorf("plugin may define at most 32 widgets")
	}
	if len(p.Widgets) > 0 && strings.EqualFold(p.Kind, "skill") {
		return fmt.Errorf("skill plugins cannot define widgets without executable tools")
	}
	tools := map[string]CommandToolSpec{}
	for _, t := range p.Tools {
		if strings.EqualFold(p.Kind, "mcp") {
			if !reToolName.MatchString(t.Name) || tools[t.Name].Name != "" {
				return fmt.Errorf("invalid or duplicate MCP tool contract %q", t.Name)
			}
			if t.Command != "" || len(t.Args) != 0 || t.Method != "" || t.Path != "" {
				return fmt.Errorf("MCP tool contract %q may declare metadata only", t.Name)
			}
		}
		tools[t.Name] = t
	}
	seen := map[string]bool{}
	toolActionConfirm := map[string]bool{}
	for _, w := range p.Widgets {
		if encoded, err := json.Marshal(w); err != nil || len(encoded) > 64<<10 {
			return fmt.Errorf("widget %q exceeds 64 KiB definition limit or contains invalid JSON", w.ID)
		}
		if !reToolName.MatchString(w.ID) || seen[w.ID] || w.Revision < 1 || strings.TrimSpace(w.Name) == "" {
			return fmt.Errorf("invalid or duplicate widget %q", w.ID)
		}
		if err := validateWidgetView(w.View); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
		if w.View != nil && w.View.PackageID != p.ID {
			return fmt.Errorf("widget %q package_id must match plugin id", w.ID)
		}
		seen[w.ID] = true
		if len(w.Sources) > 8 || len(w.Resources) > 8 || len(w.Actions) > 16 || len(w.Parameters) > 16 || len(w.State) > 16 {
			return fmt.Errorf("widget %q exceeds source, action, or parameter limit", w.ID)
		}
		for name, spec := range w.Parameters {
			if err := validateParamSpec(spec); err != nil {
				return fmt.Errorf("widget %q parameter %q: %w", w.ID, name, err)
			}
		}
		if err := validateWidgetParameterSelectors(
			p, tools, w,
		); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
		state := map[string]bool{}
		if err := collectWidgetState(w.Root, state); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
		for name, spec := range w.State {
			if !state[name] {
				return fmt.Errorf("widget %q state %q has no input node", w.ID, name)
			}
			if err := validateParamSpec(spec); err != nil {
				return fmt.Errorf("widget %q state %q: %w", w.ID, name, err)
			}
			if spec.Required || spec.Default != "" {
				return fmt.Errorf("widget %q state %q cannot have a required or persisted default value", w.ID, name)
			}
		}
		sources := map[string]bool{}
		for _, s := range w.Sources {
			sources[s.ID] = true
		}
		resources := map[string]bool{}
		internalSources := map[string]bool{}
		for _, source := range w.Sources {
			internalSources[source.ID] = source.Internal
		}
		for _, resource := range w.Resources {
			if !reToolName.MatchString(resource.ID) || resources[resource.ID] {
				return fmt.Errorf("widget %q has invalid or duplicate resource %q", w.ID, resource.ID)
			}
			resources[resource.ID] = true
			if resource.Kind == "connector_file" && !internalSources[resource.Source] {
				return fmt.Errorf("widget %q connector file resource %q requires an internal source", w.ID, resource.ID)
			}
			if err := validateWidgetResource(resource, sources); err != nil {
				return fmt.Errorf("widget %q resource %q: %w", w.ID, resource.ID, err)
			}
			if resource.Resolver != nil {
				if internalSources[resource.Source] {
					return fmt.Errorf(
						"widget %q resource %q requires a normal collection source",
						w.ID, resource.ID,
					)
				}

				if err := validateWidgetResolverTool(
					tools,
					*resource.Resolver,
				); err != nil {
					return fmt.Errorf(
						"widget %q resource %q: %w",
						w.ID, resource.ID, err,
					)
				}
			}
		}
		graph := map[string][]string{}
		for _, s := range w.Sources {
			if !reToolName.MatchString(s.ID) || graph[s.ID] != nil {
				return fmt.Errorf("widget %q has invalid or duplicate source %q", w.ID, s.ID)
			}
			graph[s.ID] = []string{}
			if s.Internal && (s.Refresh != "" && s.Refresh != "manual" || s.Event != nil || s.When != "" || len(s.Arguments) != 0) {
				return fmt.Errorf("widget %q internal source %q must be a manual unparameterized snapshot", w.ID, s.ID)
			}
			if err := validateWidgetTool(p, tools, s.Tool, true); err != nil {
				return fmt.Errorf("widget %q source %q: %w", w.ID, s.ID, err)
			}
			if err := validateWidgetToolArguments(tools[s.Tool], s.Arguments); err != nil {
				return fmt.Errorf("widget %q source %q: %w", w.ID, s.ID, err)
			}
			switch s.Decoder {
			case "", "json", "text":
			default:
				return fmt.Errorf("widget %q source %q has unsupported decoder %q", w.ID, s.ID, s.Decoder)
			}
			switch s.ResponseView {
			case "", "raw", "projected":
			default:
				return fmt.Errorf("widget %q source %q has unsupported response_view %q", w.ID, s.ID, s.ResponseView)
			}
			switch s.Refresh {
			case "", "manual":
			case "polling":
				if s.IntervalSeconds < 2 || s.IntervalSeconds > 3600 {
					return fmt.Errorf("widget %q source %q polling interval must be 2..3600 seconds", w.ID, s.ID)
				}
			case "event", "stream":
				if s.Event == nil || s.Event.Version != 1 || len(s.Event.Types) > 16 {
					return fmt.Errorf("widget %q source %q requires a version 1 event adapter", w.ID, s.ID)
				}
				if s.Event.ReconnectMinSeconds < 0 || s.Event.ReconnectMinSeconds > 30 || s.Event.ReconnectMaxSeconds < 0 || s.Event.ReconnectMaxSeconds > 120 || (s.Event.ReconnectMinSeconds > 0 && s.Event.ReconnectMaxSeconds > 0 && s.Event.ReconnectMinSeconds > s.Event.ReconnectMaxSeconds) {
					return fmt.Errorf("widget %q source %q has invalid reconnect policy", w.ID, s.ID)
				}
				switch s.Event.Delivery {
				case "", "payload", "snapshot":
				default:
					return fmt.Errorf("widget %q source %q has invalid event delivery", w.ID, s.ID)
				}
				switch s.Event.Adapter {
				case "http_sse", "websocket_json", "socketio":
					if p.Kind != "http" || !validWidgetEventPath(s.Event.Path) {
						return fmt.Errorf("widget %q source %q requires a fixed HTTP event path", w.ID, s.ID)
					}
					if p.Auth != nil && p.Auth.Type != "none" && p.Auth.Type != "local_ref" {
						return fmt.Errorf("widget %q source %q event adapter supports local credentials only", w.ID, s.ID)
					}
					if s.Event.Metric != "" || (s.Event.Adapter != "socketio" && s.Event.EngineIO != 0) || (s.Event.EngineIO != 0 && s.Event.EngineIO != 3 && s.Event.EngineIO != 4) {
						return fmt.Errorf("widget %q source %q has invalid event options", w.ID, s.ID)
					}
				case "metric_sampler":
					if p.Kind != "command" || s.Event.Path != "" || s.Event.Delivery == "snapshot" || s.Event.EngineIO != 0 || len(s.Event.Types) > 0 || (s.Event.Metric != "system" && s.Event.Metric != "gpu") {
						return fmt.Errorf("widget %q source %q requires a system or gpu metric sampler on a command plugin", w.ID, s.ID)
					}
					matched := false
					for _, tool := range p.Tools {
						if tool.Name == s.Tool && tool.ReadOnly && !tool.Dangerous && tool.Command == "lma" && len(tool.Args) == 2 && tool.Args[0] == "widget-data" && tool.Args[1] == s.Event.Metric {
							matched = true
						}
					}
					if !matched {
						return fmt.Errorf("widget %q source %q metric sampler must match its read-only lma widget-data tool", w.ID, s.ID)
					}
				default:
					return fmt.Errorf("widget %q source %q has unsupported event adapter %q", w.ID, s.ID, s.Event.Adapter)
				}
				for _, eventType := range s.Event.Types {
					if !widgetEventType.MatchString(eventType) {
						return fmt.Errorf("widget %q source %q has invalid event type", w.ID, s.ID)
					}
				}
				if s.IntervalSeconds < 2 || s.IntervalSeconds > 3600 {
					return fmt.Errorf("widget %q source %q fallback interval must be 2..3600 seconds", w.ID, s.ID)
				}
			default:
				return fmt.Errorf("widget %q source %q has invalid refresh mode", w.ID, s.ID)
			}
			if s.Refresh != "event" && s.Refresh != "stream" && s.Event != nil {
				return fmt.Errorf("widget %q source %q event adapter requires event or stream refresh", w.ID, s.ID)
			}
			if s.TimeoutSeconds < 0 || s.TimeoutSeconds > MaxTimeoutSeconds || s.HistoryLimit < 0 || s.HistoryLimit > 120 {
				return fmt.Errorf("widget %q source %q exceeds timeout or history limit", w.ID, s.ID)
			}
			if s.DebounceMS < 0 || s.DebounceMS > 2000 {
				return fmt.Errorf("widget %q source %q debounce must be 0..2000 ms", w.ID, s.ID)
			}
			deps := graph[s.ID]
			if err := validateWidgetSourceBindings(s.Arguments, sources, w.Parameters, w.State, &deps); err != nil {
				return fmt.Errorf("widget %q source %q: %w", w.ID, s.ID, err)
			}
			if s.When != "" {
				if !strings.HasPrefix(s.When, "$") {
					return fmt.Errorf("widget %q source %q when must be a binding", w.ID, s.ID)
				}
				if err := validateWidgetSourceBindings(s.When, sources, w.Parameters, w.State, &deps); err != nil {
					return fmt.Errorf("widget %q source %q when: %w", w.ID, s.ID, err)
				}
			}
			graph[s.ID] = deps
			if widgetHasStateBinding(s.Arguments) && s.When == "" {
				return fmt.Errorf("widget %q source %q needs when for state-bound arguments", w.ID, s.ID)
			}
			if len(deps) > 2 {
				return fmt.Errorf("widget %q source %q exceeds dependency fan-out", w.ID, s.ID)
			}
			if s.Refresh == "polling" && (len(deps) > 0 || widgetHasStateBinding(s.Arguments) || strings.HasPrefix(s.When, "$state.")) {
				return fmt.Errorf("widget %q source %q reactive bindings require manual refresh", w.ID, s.ID)
			}
			if len(s.OutputSchema) > 0 {
				if kind, ok := s.OutputSchema["type"].(string); !ok || (kind != "object" && kind != "array" && kind != "string" && kind != "number") {
					return fmt.Errorf("widget %q source %q has invalid output_schema type", w.ID, s.ID)
				}
			}
		}
		visiting, visited := map[string]bool{}, map[string]bool{}
		var visit func(string) error
		visit = func(id string) error {
			if visiting[id] {
				return fmt.Errorf("widget %q has a source dependency cycle", w.ID)
			}
			if visited[id] {
				return nil
			}
			visiting[id] = true
			for _, dep := range graph[id] {
				if err := visit(dep); err != nil {
					return err
				}
			}
			visiting[id] = false
			visited[id] = true
			return nil
		}
		for id := range graph {
			if err := visit(id); err != nil {
				return err
			}
		}
		actions := map[string]bool{}
		resultSources := map[string]bool{}
		for _, a := range w.Actions {
			if !reToolName.MatchString(a.ID) || actions[a.ID] {
				return fmt.Errorf("widget %q has invalid or duplicate action %q", w.ID, a.ID)
			}
			actions[a.ID] = true
			if a.HostButton && (a.Kind != "" && a.Kind != "tool" || strings.TrimSpace(a.Label) == "" || len(a.Label) > 80) {
				return fmt.Errorf("widget %q action %q has invalid host button", w.ID, a.ID)
			}
			if len(a.ConfirmText) > 240 || (a.ConfirmText != "" && !a.Confirm) || (a.DocumentInput && (!a.HostButton || a.Kind != "" && a.Kind != "tool")) {
				return fmt.Errorf("widget %q action %q has invalid host action options", w.ID, a.ID)
			}
			if a.BackgroundProgress && a.Kind != "" && a.Kind != "tool" {
				return fmt.Errorf("widget %q action %q background progress must call a tool", w.ID, a.ID)
			}
			if a.Kind == "" || a.Kind == "tool" {
				if prior, used := toolActionConfirm[a.Tool]; used && prior != a.Confirm {
					return fmt.Errorf("widget action tool %q has conflicting confirmation requirements", a.Tool)
				}
				toolActionConfirm[a.Tool] = a.Confirm
				if a.Target != "" || a.Value != nil {
					return fmt.Errorf("widget %q action %q: tool action cannot declare local target or value", w.ID, a.ID)
				}
				if err := validateWidgetTool(p, tools, a.Tool, false); err != nil {
					return fmt.Errorf("widget %q action %q: %w", w.ID, a.ID, err)
				}
				if err := validateWidgetToolArguments(tools[a.Tool], a.Arguments); err != nil {
					return fmt.Errorf("widget %q action %q: %w", w.ID, a.ID, err)
				}
				if t, ok := tools[a.Tool]; ok && (!t.ReadOnly || t.Dangerous) && !a.Confirm && !a.BackgroundProgress {
					return fmt.Errorf("widget %q action %q must require confirmation for mutation", w.ID, a.ID)
				}
				if a.BackgroundProgress {
					t := tools[a.Tool]
					if a.Confirm || a.HostButton || t.Dangerous || t.RequireConfirmation || !widgetProgressAction(w.Root, a.ID) || !validProgressActionArguments(a.Arguments) {
						return fmt.Errorf("widget %q action %q is not a safe background progress action", w.ID, a.ID)
					}
				}
				if t, ok := tools[a.Tool]; ok && t.RequireConfirmation && !a.Confirm {
					return fmt.Errorf("widget %q action %q must require tool confirmation", w.ID, a.ID)
				}
			} else if err := validateLocalWidgetAction(a, state, resources); err != nil {
				return fmt.Errorf("widget %q action %q: %w", w.ID, a.ID, err)
			}
			if err := validateWidgetActionBindings(a.Arguments, sources, w.Parameters, state, widgetCollectionAction(w.Root, a.ID), a.DocumentInput); err != nil {
				return fmt.Errorf("widget %q action %q: %w", w.ID, a.ID, err)
			}
			if err := validateWidgetActionBindings(a.Value, sources, w.Parameters, state, a.Kind != "" && a.Kind != "tool" || widgetCollectionAction(w.Root, a.ID), false); err != nil {
				return fmt.Errorf("widget %q action %q value: %w", w.ID, a.ID, err)
			}
			for _, id := range a.RefreshSources {
				if !sources[id] {
					return fmt.Errorf("widget %q action %q references unknown source %q", w.ID, a.ID, id)
				}
			}
			if a.ResultSource != "" {
				if !reToolName.MatchString(a.ResultSource) || (sources[a.ResultSource] && !resultSources[a.ResultSource]) {
					return fmt.Errorf("widget %q action %q has invalid or duplicate result_source", w.ID, a.ID)
				}
				sources[a.ResultSource] = true
				resultSources[a.ResultSource] = true
			}
		}
		count := 0
		if err := validateWidgetNode(w.Root, sources, w.Parameters, state, actions, 0, &count); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
		if err := validateWidgetProgressActions(w.Root, w.Actions); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
		if err := validateWidgetResourceRefs(w.Root, resources); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
		if err := validateWidgetMediaResources(w.Root, w.Resources); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
		hlsResources := map[string]bool{}
		collectWidgetHLSResources(w.Root, hlsResources)
		legacyHLS := map[string]bool{}
		for _, resource := range w.Resources {
			if hlsResources[resource.ID] && resource.Resolver == nil {
				legacyHLS[resource.ID] = true
			}
		}
		if len(legacyHLS) > 0 && len(w.Parameters) != 0 {
			return fmt.Errorf("widget %q HLS requires a parameter-free widget", w.ID)
		}
		for _, resource := range w.Resources {
			if !legacyHLS[resource.ID] {
				continue
			}
			for _, source := range w.Sources {
				if source.ID == resource.Source && (len(source.Arguments) != 0 || source.When != "") {
					return fmt.Errorf("widget %q HLS source %q must be parameter-free", w.ID, source.ID)
				}
			}
		}
		if err := validateWidgetComponentRefs(w); err != nil {
			return fmt.Errorf("widget %q: %w", w.ID, err)
		}
	}
	return nil
}

func collectWidgetHLSResources(node WidgetNode, resources map[string]bool) {
	if node.Type == "video" && node.Provider == "hls" {
		resources[node.ResourceID] = true
	}
	for _, child := range node.Children {
		collectWidgetHLSResources(child, resources)
	}
	if node.Detail != nil {
		collectWidgetHLSResources(*node.Detail, resources)
	}
	for _, children := range node.Slots {
		for _, child := range children {
			collectWidgetHLSResources(child, resources)
		}
	}
}

func validateWidgetProgressActions(node WidgetNode, actions []WidgetAction) error {
	for _, action := range actions {
		if action.BackgroundProgress && (node.ActionID == action.ID || node.Events != nil && widgetEventUsesAction(node.Events, action.ID)) {
			return fmt.Errorf("background progress action %q cannot be a user control", action.ID)
		}
	}
	if node.ProgressActionID != "" {
		if node.Type != "video" || node.Value == "" {
			return fmt.Errorf("progress action requires a video with an item binding")
		}
		valid := false
		for _, action := range actions {
			if action.ID == node.ProgressActionID && action.BackgroundProgress && !action.Confirm && action.Tool != "" && (action.Kind == "" || action.Kind == "tool") {
				valid = true
			}
		}
		if !valid {
			return fmt.Errorf("progress action %q must be an unconfirmed tool action", node.ProgressActionID)
		}
	}
	for _, child := range node.Children {
		if err := validateWidgetProgressActions(child, actions); err != nil {
			return err
		}
	}
	if node.Detail != nil {
		if err := validateWidgetProgressActions(*node.Detail, actions); err != nil {
			return err
		}
	}
	for _, children := range node.Slots {
		for _, child := range children {
			if err := validateWidgetProgressActions(child, actions); err != nil {
				return err
			}
		}
	}
	return nil
}

func validProgressActionArguments(arguments map[string]any) bool {
	required := map[string]bool{
		"$event.item_id":          false,
		"$event.position_seconds": false,
		"$event.finished":         false,
		"$event.event":            false,
	}
	for _, value := range arguments {
		if binding, ok := value.(string); ok {
			if _, exists := required[binding]; exists {
				required[binding] = true
			}
		}
	}
	for _, present := range required {
		if !present {
			return false
		}
	}
	return true
}

func widgetEventUsesAction(events map[string]string, id string) bool {
	for _, actionID := range events {
		if actionID == id {
			return true
		}
	}
	return false
}

func widgetProgressAction(node WidgetNode, id string) bool {
	if node.Type == "video" && node.ProgressActionID == id {
		return true
	}
	for _, child := range node.Children {
		if widgetProgressAction(child, id) {
			return true
		}
	}
	if node.Detail != nil && widgetProgressAction(*node.Detail, id) {
		return true
	}
	for _, children := range node.Slots {
		for _, child := range children {
			if widgetProgressAction(child, id) {
				return true
			}
		}
	}
	return false
}

func validateWidgetTool(
	p Plugin,
	tools map[string]CommandToolSpec,
	name string,
	read bool,
) error {
	if !reToolName.MatchString(name) {
		return fmt.Errorf("invalid tool reference %q", name)
	}

	t, ok := tools[name]
	if !ok {
		if strings.EqualFold(p.Kind, "mcp") {
			return fmt.Errorf(
				"MCP widget tool %q needs a declared tool contract",
				name,
			)
		}

		return fmt.Errorf(
			"tool %q is not registered in plugin",
			name,
		)
	}

	if t.InternalOnly {
		return fmt.Errorf(
			"internal-only tool %q cannot be used as an ordinary widget tool",
			name,
		)
	}

	if read && (!t.ReadOnly || t.Dangerous) {
		return fmt.Errorf(
			"tool %q is not declared read-only",
			name,
		)
	}

	return nil
}

func validateWidgetToolArguments(tool CommandToolSpec, args map[string]any) error {
	for name, value := range args {
		spec, ok := tool.Parameters[name]
		if !ok {
			return fmt.Errorf("argument %q is not declared by tool %q", name, tool.Name)
		}
		if binding, ok := value.(string); ok && strings.HasPrefix(binding, "$") {
			continue
		}
		if _, err := validateParamValue(name, spec, value); err != nil {
			return err
		}
	}
	for name, spec := range tool.Parameters {
		if spec.Required && spec.Default == "" {
			if _, ok := args[name]; !ok {
				return fmt.Errorf("required tool argument %q is missing", name)
			}
		}
	}
	return nil
}

func validateWidgetBindings(value any, sources map[string]bool, params map[string]ParamSpec, allowEvent bool) error {
	switch v := value.(type) {
	case map[string]any:
		for _, item := range v {
			if err := validateWidgetBindings(item, sources, params, allowEvent); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := validateWidgetBindings(item, sources, params, allowEvent); err != nil {
				return err
			}
		}
	case string:
		if strings.HasPrefix(v, "$") {
			return validateWidgetBinding(v, sources, params, allowEvent)
		}
		if strings.Contains(v, "{{") || strings.Contains(v, "<script") {
			return fmt.Errorf("widget argument contains unsupported template or script")
		}
	}
	return nil
}

func widgetHasStateBinding(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for _, item := range v {
			if widgetHasStateBinding(item) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if widgetHasStateBinding(item) {
				return true
			}
		}
	case string:
		return strings.HasPrefix(v, "$state.")
	}
	return false
}

func validateWidgetSourceBindings(value any, sources map[string]bool, params, state map[string]ParamSpec, deps *[]string) error {
	switch v := value.(type) {
	case map[string]any:
		for _, item := range v {
			if err := validateWidgetSourceBindings(item, sources, params, state, deps); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := validateWidgetSourceBindings(item, sources, params, state, deps); err != nil {
				return err
			}
		}
	case string:
		if !strings.HasPrefix(v, "$") {
			return validateWidgetBindings(v, nil, params, false)
		}
		if !widgetBinding.MatchString(v) {
			return fmt.Errorf("invalid widget binding %q", v)
		}
		parts := strings.Split(v[1:], ".")
		switch parts[0] {
		case "params":
			if _, ok := params[parts[1]]; !ok {
				return fmt.Errorf("binding references unknown parameter %q", v)
			}
		case "state":
			if len(parts) != 2 {
				return fmt.Errorf("source state binding must name one input")
			}
			if _, ok := state[parts[1]]; !ok {
				return fmt.Errorf("binding references undeclared state %q", v)
			}
		case "sources":
			if !sources[parts[1]] {
				return fmt.Errorf("binding references unknown source %q", v)
			}
			for _, dep := range *deps {
				if dep == parts[1] {
					return nil
				}
			}
			*deps = append(*deps, parts[1])
		default:
			return fmt.Errorf("source binding %q is unsupported", v)
		}
	}
	return nil
}

func widgetCollectionAction(node WidgetNode, actionID string) bool {
	if (node.Type == "list" || node.Type == "table") && node.ActionID == actionID {
		return true
	}
	for _, child := range node.Children {
		if widgetCollectionAction(child, actionID) {
			return true
		}
	}
	if node.Detail != nil && widgetCollectionAction(*node.Detail, actionID) {
		return true
	}
	return false
}

func validateWidgetActionBindings(value any, sources map[string]bool, params map[string]ParamSpec, state map[string]bool, allowItem, allowDocument bool) error {
	switch v := value.(type) {
	case map[string]any:
		for _, item := range v {
			if err := validateWidgetActionBindings(item, sources, params, state, allowItem, allowDocument); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := validateWidgetActionBindings(item, sources, params, state, allowItem, allowDocument); err != nil {
				return err
			}
		}
	case string:
		if strings.HasPrefix(v, "$document.") {
			if !allowDocument || (v != "$document.content" && v != "$document.language" && v != "$document.title") {
				return fmt.Errorf("invalid document binding %q", v)
			}
			return nil
		}
		if strings.HasPrefix(v, "$item.") && !allowItem {
			return fmt.Errorf("item binding requires a keyed collection action")
		}
		if strings.HasPrefix(v, "$state.") {
			if !widgetBinding.MatchString(v) || !state[strings.Split(v[7:], ".")[0]] {
				return fmt.Errorf("binding references unknown input state %q", v)
			}
			return nil
		}
		return validateWidgetBindings(v, sources, params, true)
	}
	return nil
}

func validateWidgetBinding(path string, sources map[string]bool, params map[string]ParamSpec, allowEvent bool) error {
	if !widgetBinding.MatchString(path) {
		return fmt.Errorf("invalid widget binding %q", path)
	}
	parts := strings.Split(strings.TrimPrefix(path, "$"), ".")
	switch parts[0] {
	case "sources":
		if len(parts) < 2 || !sources[parts[1]] {
			return fmt.Errorf("binding references unknown source %q", path)
		}
	case "params":
		if len(parts) < 2 {
			return fmt.Errorf("invalid parameter binding %q", path)
		}
		if _, ok := params[parts[1]]; !ok {
			return fmt.Errorf("binding references unknown parameter %q", path)
		}
	case "event":
		if !allowEvent {
			return fmt.Errorf("event binding is only valid in actions")
		}
	case "state":
		if !allowEvent {
			return fmt.Errorf("state binding is only valid in actions")
		}
	}
	return nil
}

func validateVideoBinding(path string, sources map[string]bool, params map[string]ParamSpec, state map[string]bool) error {
	if strings.HasPrefix(path, "$state.") {
		parts := strings.Split(path, ".")
		if len(parts) < 2 || !state[parts[1]] || !widgetBinding.MatchString(path) {
			return fmt.Errorf("video references unknown state %q", path)
		}
		return nil
	}
	return validateWidgetBinding(path, sources, params, false)
}

func collectWidgetState(node WidgetNode, state map[string]bool) error {
	if (node.Type == "input" || node.Type == "choice" || node.Type == "date" || ((node.Type == "list" || node.Type == "table") && node.NextCursor != "")) && node.ID != "" {
		if state[node.ID] {
			return fmt.Errorf("duplicate input id %q", node.ID)
		}
		state[node.ID] = true
	}
	for _, child := range node.Children {
		if err := collectWidgetState(child, state); err != nil {
			return err
		}
	}
	if node.Detail != nil {
		if err := collectWidgetState(*node.Detail, state); err != nil {
			return err
		}
	}
	for _, children := range node.Slots {
		for _, child := range children {
			if err := collectWidgetState(child, state); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateWidgetState accepts only input values from the widget tree. Saved
// live instances may persist the validated state separately from placements.
func ValidateWidgetState(definition WidgetDefinition, values map[string]any) (map[string]any, error) {
	allowed := map[string]bool{}
	if err := collectWidgetState(definition.Root, allowed); err != nil {
		return nil, err
	}
	if len(values) > 16 {
		return nil, fmt.Errorf("widget state exceeds input limit")
	}
	out := make(map[string]any, len(values))
	for name, value := range values {
		if !allowed[name] {
			return nil, fmt.Errorf("unknown widget state %q", name)
		}
		if spec, ok := definition.State[name]; ok {
			validated, err := validateParamValue(name, spec, value)
			if err != nil {
				return nil, err
			}
			if len(validated) > 512 {
				return nil, fmt.Errorf("widget state %q exceeds 512 bytes", name)
			}
			switch strings.ToLower(strings.TrimSpace(spec.Type)) {
			case "integer":
				if validated != "" {
					n, _ := strconv.ParseInt(validated, 10, 64)
					out[name] = n
				} else {
					out[name] = ""
				}
			case "number":
				if validated != "" {
					n, _ := strconv.ParseFloat(validated, 64)
					out[name] = n
				} else {
					out[name] = ""
				}
			case "boolean":
				if validated != "" {
					out[name] = validated == "true"
				} else {
					out[name] = ""
				}
			default:
				out[name] = validated
			}
		} else {
			str, ok := value.(string)
			if !ok || len(str) > 512 {
				return nil, fmt.Errorf("widget state %q must be a short string", name)
			}
			out[name] = str
		}
	}
	return out, nil
}

func validateWidgetNode(node WidgetNode, sources map[string]bool, params map[string]ParamSpec, state map[string]bool, actions map[string]bool, depth int, count *int) error {
	*count++
	if depth > 8 || *count > 128 {
		return fmt.Errorf("component tree exceeds depth or node limit")
	}
	if node.Type == "component" {
		if !componentIDRE.MatchString(node.ComponentID) || node.ComponentVersion == "" || len(node.Props) > 16 || len(node.Slots) > 8 || len(node.Events) > 16 {
			return fmt.Errorf("invalid component reference")
		}
		if _, err := versionMatches("0.0.0", node.ComponentVersion); err != nil {
			return err
		}
		for name, value := range node.Props {
			if !reToolName.MatchString(name) || len(value) > 512 {
				return fmt.Errorf("invalid component prop %q", name)
			}
		}
		for event, action := range node.Events {
			if !reToolName.MatchString(event) || !actions[action] {
				return fmt.Errorf("component event %q has unknown action", event)
			}
		}
		for name, children := range node.Slots {
			if !reToolName.MatchString(name) || len(children) > 16 {
				return fmt.Errorf("invalid component slot %q", name)
			}
			for _, child := range children {
				if err := validateWidgetNode(child, sources, params, state, actions, depth+1, count); err != nil {
					return err
				}
			}
		}
		if len(node.Children) != 0 {
			return fmt.Errorf("component children must use slots")
		}
		return nil
	}
	if !widgetTypes[node.Type] {
		return fmt.Errorf("unknown component type %q", node.Type)
	}
	if node.Type == "video" {
		if node.ProgressActionID != "" && !actions[node.ProgressActionID] {
			return fmt.Errorf("video references unknown progress action %q", node.ProgressActionID)
		}
		if node.MediaVersion != 1 || node.AllowDownload {
			return fmt.Errorf("video requires media_version 1; downloads are unsupported")
		}
		switch node.Provider {
		case "youtube":
			if node.Value == "" || node.ResourceID != "" {
				return fmt.Errorf("youtube video requires an ID binding and no resource")
			}
		case "file", "hls":
			if node.ResourceID == "" {
				return fmt.Errorf("file or HLS video requires an approved resource")
			}
		default:
			return fmt.Errorf("unsupported video provider %q", node.Provider)
		}
		for _, binding := range []string{node.PosterItem, node.Duration, node.ResumePosition} {
			if binding != "" {
				if err := validateVideoBinding(binding, sources, params, state); err != nil {
					return err
				}
			}
		}
		for _, text := range []string{node.Title, node.Description} {
			if len(text) > 512 || strings.ContainsAny(text, "<>\n\r") {
				return fmt.Errorf("invalid video description")
			}
			if strings.HasPrefix(text, "$") {
				if err := validateVideoBinding(text, sources, params, state); err != nil {
					return err
				}
			}
		}
	} else if node.Type == "pdf" {
		if node.MediaVersion != 1 || node.Provider != "" || node.ResourceID == "" || node.Value != "" {
			return fmt.Errorf("pdf requires media_version 1 and an approved PDF resource")
		}
	} else if node.Type == "gallery" {
		if node.ResourceID == "" || node.ItemKey == "" || !reWidgetField.MatchString(node.ItemKey) || !strings.HasPrefix(node.Items, "$sources.") || node.Value != "" {
			return fmt.Errorf("gallery requires source items, item_key, and an approved image resource")
		}
		if node.Variant != "" && node.Variant != "reader" && node.Variant != "carousel" && node.Variant != "grid" {
			return fmt.Errorf("invalid gallery variant %q", node.Variant)
		}
		if node.CaptionField != "" && !reWidgetField.MatchString(node.CaptionField) {
			return fmt.Errorf("invalid gallery caption_field %q", node.CaptionField)
		}
		if node.PageSize < 0 || node.PageSize > 12 {
			return fmt.Errorf("gallery page_size must be 1..12")
		}
	} else if node.MediaVersion != 0 || node.Provider != "" || node.AllowDownload {
		return fmt.Errorf("media options require a video or pdf node")
	}
	if node.Type == "list" || node.Type == "table" {
		if node.CaptionField != "" &&
			!reWidgetField.MatchString(node.CaptionField) {
			return fmt.Errorf(
				"invalid collection caption_field %q",
				node.CaptionField,
			)
		}
		if node.PageSize < 0 || node.PageSize > 100 {
			return fmt.Errorf("collection page_size must be 1..100")
		}
		if (node.Selectable || node.ActionID != "" || node.Detail != nil) && node.ItemKey == "" {
			return fmt.Errorf("selectable collection requires item_key")
		}
		if node.ActionID != "" && !strings.HasPrefix(node.Items, "$sources.") {
			return fmt.Errorf("action collection requires source items binding")
		}
		if node.NextCursor != "" && node.ID == "" {
			return fmt.Errorf("cursor collection requires state id")
		}
		if len(node.SortFields) > 8 || len(node.FilterFields) > 8 {
			return fmt.Errorf("collection field limit exceeded")
		}
		for _, field := range append(append([]string{}, node.SortFields...), node.FilterFields...) {
			if !reWidgetField.MatchString(field) {
				return fmt.Errorf("invalid collection field %q", field)
			}
		}
		if node.ItemKey != "" && !reWidgetField.MatchString(node.ItemKey) {
			return fmt.Errorf("invalid item_key %q", node.ItemKey)
		}
		if node.NextCursor != "" {
			if err := validateWidgetBinding(node.NextCursor, sources, params, false); err != nil {
				return err
			}
		}
	}
	if len(node.Label) > 256 || len(node.Text) > 2000 {
		return fmt.Errorf("component label or text is too long")
	}
	if node.Icon != "" {
		// Only icon collections bundled with the UI are accepted. Never fetch
		// arbitrary icon assets from a plugin-supplied URL.
		if !regexp.MustCompile(`^i-(lucide|mdi)-[a-z0-9]+(?:-[a-z0-9]+)*$`).MatchString(node.Icon) {
			return fmt.Errorf("invalid icon %q: use a bundled i-lucide-* or i-mdi-* Iconify name", node.Icon)
		}
		if node.Type != "icon" && node.Type != "link" && node.Type != "button" && node.Type != "text" && node.Type != "badge" && node.Type != "statistic" {
			return fmt.Errorf("icon is unsupported on %q", node.Type)
		}
	}
	if node.Type == "icon" && node.Icon == "" {
		return fmt.Errorf("icon node requires icon")
	}
	if node.Type == "link" && node.Value == "" {
		return fmt.Errorf("link node requires a URL value binding")
	}
	if node.Format != "" && !map[string]bool{"text": true, "number": true, "percent": true, "bytes": true, "duration": true, "date": true}[node.Format] {
		return fmt.Errorf("invalid component format %q", node.Format)
	}
	if node.ImageSize != "" && !map[string]bool{"small": true, "medium": true, "large": true, "full": true}[node.ImageSize] {
		return fmt.Errorf("invalid image_size %q", node.ImageSize)
	}
	if node.AspectRatio != "" {
		if node.Type != "image" {
			return fmt.Errorf("aspect_ratio requires an image component")
		}

		if !map[string]bool{
			"auto": true,
			"1:1":  true,
			"2:3":  true,
			"3:2":  true,
			"4:3":  true,
			"16:9": true,
		}[node.AspectRatio] {
			return fmt.Errorf(
				"invalid aspect_ratio %q",
				node.AspectRatio,
			)
		}
	}

	if node.ObjectFit != "" {
		if node.Type != "image" ||
			(node.ObjectFit != "cover" &&
				node.ObjectFit != "contain") {
			return fmt.Errorf(
				"invalid object_fit %q",
				node.ObjectFit,
			)
		}
	}

	if node.FallbackIcon != "" {
		if node.Type != "image" || !map[string]bool{
			"image":     true,
			"book":      true,
			"video":     true,
			"music":     true,
			"file":      true,
			"user":      true,
			"image-off": true,
		}[node.FallbackIcon] {
			return fmt.Errorf(
				"invalid fallback_icon %q",
				node.FallbackIcon,
			)
		}
	}
	if node.Variant != "" && !map[string]bool{
		"default":  true,
		"title":    true,
		"muted":    true,
		"reader":   node.Type == "gallery",
		"carousel": node.Type == "gallery" || node.Type == "list",
		"grid":     node.Type == "gallery" || node.Type == "list",
	}[node.Variant] {
		return fmt.Errorf("invalid component variant %q", node.Variant)
	}
	if len(node.Unit) > 32 || strings.ContainsAny(node.Unit, "<>\n\r") {
		return fmt.Errorf("invalid component unit")
	}
	if node.Min != nil && node.Max != nil && *node.Min >= *node.Max {
		return fmt.Errorf("component min must be less than max")
	}
	if (node.Min != nil && (math.IsNaN(*node.Min) || math.IsInf(*node.Min, 0))) || (node.Max != nil && (math.IsNaN(*node.Max) || math.IsInf(*node.Max, 0))) {
		return fmt.Errorf("component range must be finite")
	}
	if node.MaxScale != nil && (*node.MaxScale <= 0 || math.IsNaN(*node.MaxScale) || math.IsInf(*node.MaxScale, 0)) {
		return fmt.Errorf("component max_scale must be positive and finite")
	}
	if node.Type == "slider" && ((node.Min != nil && *node.Min < 0) || (node.Max != nil && *node.Max > 100)) {
		return fmt.Errorf("slider range must remain within 0 and 100")
	}
	if node.Type == "slider" && ((node.Min != nil && *node.Min >= 100) || (node.Max != nil && *node.Max <= 0)) {
		return fmt.Errorf("slider range must be nonempty")
	}
	for _, value := range []string{node.Value, node.Items, node.Visible, node.Options, node.MaxValue, node.Running} {
		if value != "" {
			if node.Type == "video" && value == node.Value && strings.HasPrefix(value, "$state.") {
				parts := strings.Split(value, ".")
				if len(parts) != 2 || !state[parts[1]] {
					return fmt.Errorf("video references unknown state %q", value)
				}
				continue
			}
			if err := validateWidgetBinding(value, sources, params, false); err != nil {
				return err
			}
		}
	}
	if node.Type == "timer" && (node.Value == "" || node.MaxValue == "") {
		return fmt.Errorf("timer requires value and max_value bindings")
	}
	if node.ID != "" && !reToolName.MatchString(node.ID) {
		return fmt.Errorf("invalid component id %q", node.ID)
	}
	if (node.Type == "input" || node.Type == "choice" || node.Type == "date") && node.ID == "" {
		return fmt.Errorf("input or choice requires id for state binding")
	}
	if node.Type == "select" || node.Type == "choice" {
		if node.Options == "" || node.OptionLabel == "" || node.OptionValue == "" {
			return fmt.Errorf("select requires options, option_label, and option_value")
		}
		for _, field := range []string{node.OptionLabel, node.OptionValue} {
			if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(field) {
				return fmt.Errorf("invalid select option field %q", field)
			}
		}
	}
	if len(node.Placeholder) > 256 {
		return fmt.Errorf("component placeholder is too long")
	}
	if node.ActionID != "" && !actions[node.ActionID] {
		return fmt.Errorf("component references unknown action %q", node.ActionID)
	}
	switch node.Type {
	case "button", "slider", "toggle", "select", "form":
		if node.ActionID == "" {
			return fmt.Errorf("control %q requires action_id", node.Type)
		}
	}
	for _, child := range node.Children {
		if err := validateWidgetNode(child, sources, params, state, actions, depth+1, count); err != nil {
			return err
		}
	}
	if node.Detail != nil {
		if node.Type != "list" && node.Type != "table" {
			return fmt.Errorf("detail template requires list or table")
		}
		if err := validateWidgetNode(*node.Detail, sources, params, state, actions, depth+1, count); err != nil {
			return err
		}
	}
	return nil
}

type RegisteredWidget struct {
	ConnectorID string           `json:"connector_id"`
	PluginID    string           `json:"plugin_id"`
	Definition  WidgetDefinition `json:"definition"`
	Fingerprint string           `json:"fingerprint"`
}

// WidgetRegistry stores immutable connector-scoped definition revisions.
type WidgetRegistry struct {
	mu      sync.RWMutex
	entries map[string]RegisteredWidget
}

func NewWidgetRegistry() *WidgetRegistry {
	return &WidgetRegistry{entries: map[string]RegisteredWidget{}}
}

func widgetKey(connectorID, pluginID, widgetID string, revision int) string {
	return fmt.Sprintf("%s/%s/%s@%d", connectorID, pluginID, widgetID, revision)
}

func (r *WidgetRegistry) Register(connectorID string, p Plugin) error {
	if connectorID == "" {
		return fmt.Errorf("connector id is required")
	}
	if err := p.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	pending := make(map[string]RegisteredWidget, len(p.Widgets))
	for _, w := range p.Widgets {
		b, err := json.Marshal(w)
		if err != nil {
			return fmt.Errorf("encode widget %q: %w", w.ID, err)
		}
		sum := sha256.Sum256(b)
		fingerprint := hex.EncodeToString(sum[:])
		key := widgetKey(connectorID, p.ID, w.ID, w.Revision)
		if old, ok := r.entries[key]; ok && old.Fingerprint != fingerprint {
			return fmt.Errorf("widget %q revision %d is immutable", w.ID, w.Revision)
		}
		var copy WidgetDefinition
		if err := json.Unmarshal(b, &copy); err != nil {
			return fmt.Errorf("decode widget %q: %w", w.ID, err)
		}
		pending[key] = RegisteredWidget{ConnectorID: connectorID, PluginID: p.ID, Definition: copy, Fingerprint: fingerprint}
	}
	for key, entry := range pending {
		r.entries[key] = entry
	}
	return nil
}

func cloneRegisteredWidget(entry RegisteredWidget) RegisteredWidget {
	b, _ := json.Marshal(entry.Definition)
	var copy WidgetDefinition
	_ = json.Unmarshal(b, &copy)
	entry.Definition = copy
	return entry
}

// ValidateWidgetParameters normalizes instance parameters before any source is read.
// It rejects undeclared values so a model or browser cannot smuggle tool arguments.
func ValidateWidgetParameters(def WidgetDefinition, provided map[string]any) (map[string]any, error) {
	if len(provided) > 32 {
		return nil, fmt.Errorf("too many widget parameters")
	}
	for key := range provided {
		if _, ok := def.Parameters[key]; !ok {
			return nil, fmt.Errorf("unknown widget parameter %q", key)
		}
	}
	out := make(map[string]any, len(def.Parameters))
	for key, spec := range def.Parameters {
		raw := provided[key]
		if raw == nil && !spec.Required && spec.Default == "" {
			continue
		}
		if (spec.Type == "" || strings.EqualFold(spec.Type, "string")) && raw != nil {
			if _, ok := raw.(string); !ok {
				return nil, fmt.Errorf("invalid widget parameter %q: expected string", key)
			}
		}
		value, err := validateParamValue(key, spec, raw)
		if err != nil {
			return nil, fmt.Errorf("invalid widget parameter %q: %w", key, err)
		}
		switch strings.ToLower(strings.TrimSpace(spec.Type)) {
		case "integer":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid widget parameter %q: %w", key, err)
			}
			out[key] = n
		case "number":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid widget parameter %q: %w", key, err)
			}
			out[key] = n
		case "boolean":
			out[key] = value == "true"
		default:
			out[key] = value
		}
	}
	return out, nil
}

// Find and Search require the caller to supply its authorization decision.
func (r *WidgetRegistry) Find(connectorID, pluginID, widgetID string, revision int, allow func(string, string) bool) (RegisteredWidget, bool) {
	if allow == nil || !allow(connectorID, pluginID) {
		return RegisteredWidget{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.entries[widgetKey(connectorID, pluginID, widgetID, revision)]
	if !ok {
		return RegisteredWidget{}, false
	}
	return cloneRegisteredWidget(entry), true
}

func (r *WidgetRegistry) Search(query string, allow func(string, string) bool, limit int) []RegisteredWidget {
	if allow == nil {
		return nil
	}
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	query = strings.ToLower(strings.TrimSpace(query))
	keys := make([]string, 0, len(r.entries))
	for key := range r.entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]RegisteredWidget, 0)
	for _, key := range keys {
		entry := r.entries[key]
		if !allow(entry.ConnectorID, entry.PluginID) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(entry.Definition.Name+" "+entry.Definition.Description+" "+entry.PluginID), query) {
			continue
		}
		out = append(out, cloneRegisteredWidget(entry))
		if len(out) >= limit {
			break
		}
	}
	return out
}
