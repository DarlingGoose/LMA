package chat

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/DarlingGoose/lma/internal/reliability"
)

const (
	ToolFindMCPTools       = "lma_mcp__find_tools"
	MaxTurnToolOutputBytes = 48 << 10 // 48 KiB total tool output budget per turn
)

// builtinWebAlias maps the local web connector's common tool names to the
// built-in web tools. The caller must still resolve the returned alias against
// the turn's authorized tool map; this function grants no permission itself.
func builtinWebAlias(name string) string {
	switch name {
	case "lma_web__search":
		return BuiltinServerID + "__" + BuiltinToolWebSearch
	case "lma_web__fetch":
		return BuiltinServerID + "__" + BuiltinToolWebFetch
	default:
		return ""
	}
}

// resolveToolCall checks an exact authorized name first, then a compatible
// built-in web name. Only definitions in the current turn's map or authorized
// lazy catalog can be returned, so aliases never bypass tool permissions.
func resolveToolCall(name string, specs map[string]allowedToolSpec, catalog *LazyToolCatalog) (string, allowedToolSpec, *LazyToolEntry, bool) {
	lookup := func(alias string) (string, allowedToolSpec, *LazyToolEntry, bool) {
		if spec, ok := specs[alias]; ok {
			return alias, spec, nil, true
		}
		if catalog != nil {
			if entry, ok := catalog.Lookup(alias); ok {
				return alias, entry.Spec, &entry, true
			}
		}
		return "", allowedToolSpec{}, nil, false
	}
	if alias, spec, entry, ok := lookup(name); ok {
		return alias, spec, entry, true
	}
	if alias := builtinWebAlias(name); alias != "" {
		return lookup(alias)
	}
	if name == "lma_files__read_file" {
		return lookup("lma_files__read")
	}
	return "", allowedToolSpec{}, nil, false
}

// ToolCallBudget prevents infinite identical repeat loops and enforces a
// cumulative per-turn tool output byte budget so local model context windows
// are not blown out by multiple large tool responses.
type ToolCallBudget struct {
	seenCalls  map[string]int
	totalBytes int
	maxBytes   int
}

func NewToolCallBudget(maxBytes int) *ToolCallBudget {
	if maxBytes <= 0 {
		maxBytes = MaxTurnToolOutputBytes
	}
	return &ToolCallBudget{
		seenCalls: make(map[string]int),
		maxBytes:  maxBytes,
	}
}

func canonicalCallKey(name string, args map[string]any) string {
	b, _ := json.Marshal(args)
	return name + "::" + string(b)
}

// CheckRepeat returns true if the exact (tool, args) pair was already executed
// in this turn, preventing local-model repeat loops.
func (b *ToolCallBudget) CheckRepeat(name string, args map[string]any) bool {
	key := canonicalCallKey(name, args)
	b.seenCalls[key]++
	return b.seenCalls[key] > 1
}

// ClampOutput truncates a tool output to fit within the remaining turn budget.
func (b *ToolCallBudget) ClampOutput(raw string) string {
	rem := b.maxBytes - b.totalBytes
	if rem <= 0 {
		return "[tool output omitted: per-turn tool output budget reached]"
	}
	if len(raw) > rem {
		b.totalBytes = b.maxBytes
		bounded, _ := reliability.TruncateUTF8(raw, rem)
		return bounded + "\n...[truncated to fit turn context budget]"
	}
	b.totalBytes += len(raw)
	return raw
}

// ValidateToolArguments is a pre-execution deterministic hook that validates
// tool call arguments against the tool's declared JSON schema before approval
// or dispatch. Invalid arguments are rejected before any tool executes.
func ValidateToolArguments(def map[string]any, args map[string]any) error {
	if def == nil {
		return nil
	}
	fn, _ := def["function"].(map[string]any)
	if fn == nil {
		return nil
	}
	params, _ := fn["parameters"].(map[string]any)
	if len(params) == 0 {
		return nil
	}
	// Small local models sometimes quote integer arguments. Normalize only
	// declared integer fields with an exact, safely representable value.
	if properties, ok := params["properties"].(map[string]any); ok {
		for name, rawSpec := range properties {
			fieldSpec, _ := rawSpec.(map[string]any)
			if fieldSpec["type"] != "integer" {
				continue
			}
			quoted, ok := args[name].(string)
			if !ok || strings.TrimSpace(quoted) != quoted {
				continue
			}
			value, err := strconv.ParseInt(quoted, 10, 64)
			if err == nil && value >= -(1<<53) && value <= 1<<53 {
				args[name] = float64(value)
			}
		}
	}
	issues := reliability.ValidateMapAgainstSchema(params, args, reliability.SchemaOptions{})
	if len(issues) == 0 {
		return nil
	}
	msgs := make([]string, 0, len(issues))
	for _, iss := range issues {
		if iss.Path != "" && iss.Path != "$" {
			msgs = append(msgs, fmt.Sprintf("%s: %s", iss.Path, iss.Message))
		} else {
			msgs = append(msgs, iss.Message)
		}
	}
	return fmt.Errorf("invalid tool arguments: %s", strings.Join(msgs, "; "))
}

func findToolDefinition(defs []map[string]any, alias string) map[string]any {
	for _, def := range defs {
		fn, _ := def["function"].(map[string]any)
		if name, _ := fn["name"].(string); name == alias {
			return def
		}
	}
	return nil
}

// IsReadOnlyBuiltInTool returns true for side-effect-free built-in read tools
// that are safe to execute concurrently within a single tool round.
func IsReadOnlyBuiltInTool(spec allowedToolSpec) bool {
	switch spec.ServerID + "__" + spec.ToolName {
	case ToolSearchHistory, ToolReadConversation, ToolReadToolResult, ToolMemorySearch, "lma_files__read":
		return true
	default:
		return false
	}
}

// LazyToolEntry holds one authorized tool definition for on-demand discovery.
type LazyToolEntry struct {
	Alias       string
	ServerID    string
	ToolName    string
	Description string
	Spec        allowedToolSpec
	Definition  map[string]any
}

// LazyToolCatalog exposes a single lightweight `lma_mcp__find_tools` meta-tool
// and dynamically injects matching authorized tool schemas on demand.
type LazyToolCatalog struct {
	entries []LazyToolEntry
	loaded  map[string]bool
}

func NewLazyToolCatalog(mcpDefs []map[string]any, mcpMap map[string]allowedToolSpec) *LazyToolCatalog {
	var entries []LazyToolEntry
	for _, def := range mcpDefs {
		fn, _ := def["function"].(map[string]any)
		alias, _ := fn["name"].(string)
		desc, _ := fn["description"].(string)
		spec, ok := mcpMap[alias]
		if !ok || alias == "" {
			continue
		}
		entries = append(entries, LazyToolEntry{
			Alias:       alias,
			ServerID:    spec.ServerID,
			ToolName:    spec.ToolName,
			Description: desc,
			Spec:        spec,
			Definition:  def,
		})
	}
	return &LazyToolCatalog{
		entries: entries,
		loaded:  make(map[string]bool),
	}
}

// MarkLoaded records definitions already in the initial prompt.
func (c *LazyToolCatalog) MarkLoaded(alias string) { c.loaded[alias] = true }

// Lookup finds an authorized tool by exact alias in the lazy catalog.
func (c *LazyToolCatalog) Lookup(alias string) (LazyToolEntry, bool) {
	if c == nil {
		return LazyToolEntry{}, false
	}
	for _, e := range c.entries {
		if e.Alias == alias {
			return e, true
		}
	}
	return LazyToolEntry{}, false
}

// SelectInitialTools keeps only a few relevant schemas in a small model's
// prompt. Every other authorized tool remains reachable through find_tools.
func SelectInitialTools(defs []map[string]any, specs map[string]allowedToolSpec, prompt string, contextTokens int) ([]map[string]any, map[string]allowedToolSpec) {
	limit := 4
	if contextTokens <= 4096 {
		limit = 2
	} else if contextTokens <= 8192 {
		limit = 3
	}
	lowerPrompt := strings.ToLower(prompt)
	hasURLOrDomain := strings.Contains(lowerPrompt, "http://") ||
		strings.Contains(lowerPrompt, "https://") ||
		strings.Contains(lowerPrompt, ".dev/") ||
		strings.Contains(lowerPrompt, ".org/") ||
		strings.Contains(lowerPrompt, ".com/") ||
		strings.Contains(lowerPrompt, ".io/") ||
		strings.Contains(lowerPrompt, "go.dev")
	hasWebLookupCue := hasURLOrDomain ||
		strings.Contains(lowerPrompt, "release notes") ||
		strings.Contains(lowerPrompt, "look up") ||
		strings.Contains(lowerPrompt, "latest") ||
		strings.Contains(lowerPrompt, "official docs") ||
		strings.Contains(lowerPrompt, "verify")
	terms := strings.FieldsFunc(lowerPrompt, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	type ranked struct {
		def   map[string]any
		spec  allowedToolSpec
		alias string
		score int
	}
	var hits []ranked
	for _, def := range defs {
		fn, _ := def["function"].(map[string]any)
		alias, _ := fn["name"].(string)
		spec, ok := specs[alias]
		if !ok {
			continue
		}
		desc, _ := fn["description"].(string)
		name := strings.ToLower(strings.ReplaceAll(alias, "_", " "))
		hay := strings.ToLower(desc)
		score := 0
		for _, term := range terms {
			if len(term) < 3 || term == "the" || term == "and" || term == "for" || term == "with" {
				continue
			}
			if strings.Contains(name, term) {
				score += 3
			} else if strings.Contains(hay, term) {
				score++
			}
		}
		if hasURLOrDomain && alias == BuiltinServerID+"__"+BuiltinToolWebFetch {
			score += 8
		}
		if hasWebLookupCue && alias == BuiltinServerID+"__"+BuiltinToolWebSearch {
			score += 5
		}
		if hasWebLookupCue && alias == BuiltinServerID+"__"+BuiltinToolWebFetch {
			score += 3
		}
		if score > 0 {
			hits = append(hits, ranked{def: def, spec: spec, alias: alias, score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].alias < hits[j].alias
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	selected := make([]map[string]any, 0, len(hits))
	selectedSpecs := make(map[string]allowedToolSpec, len(hits))
	for _, hit := range hits {
		selected = append(selected, hit.def)
		selectedSpecs[hit.alias] = hit.spec
	}
	return selected, selectedSpecs
}

// PrepareToolCatalog advertises a compact direct set plus permanent discovery
// for all authorized tools, including MCP tools not pre-enabled in this chat.
func PrepareToolCatalog(directDefs []map[string]any, directSpecs map[string]allowedToolSpec, discoverableDefs []map[string]any, discoverableSpecs map[string]allowedToolSpec, prompt string, contextTokens int) ([]map[string]any, map[string]allowedToolSpec, *LazyToolCatalog) {
	allDefs := append(append([]map[string]any(nil), directDefs...), discoverableDefs...)
	if len(allDefs) == 0 {
		return directDefs, directSpecs, nil
	}
	allSpecs := make(map[string]allowedToolSpec, len(directSpecs)+len(discoverableSpecs))
	for alias, spec := range directSpecs {
		allSpecs[alias] = spec
	}
	for alias, spec := range discoverableSpecs {
		allSpecs[alias] = spec
	}
	catalog := NewLazyToolCatalog(allDefs, allSpecs)
	if contextTokens <= 0 {
		contextTokens = 4096
	}
	selected, selectedSpecs := SelectInitialTools(allDefs, allSpecs, prompt, contextTokens)
	// Tool outputs can be offloaded at any point in a turn. Keep their scoped
	// reader callable even when the initial prompt did not mention artifacts.
	if spec, ok := allSpecs[ToolReadToolResult]; ok && selectedSpecs[ToolReadToolResult].ToolName == "" {
		if def := findToolDefinition(allDefs, ToolReadToolResult); def != nil {
			selected = append(selected, def)
			selectedSpecs[ToolReadToolResult] = spec
		}
	}
	for alias := range selectedSpecs {
		catalog.MarkLoaded(alias)
	}
	selected = append(selected, catalog.MetaToolDef())
	selectedSpecs[ToolFindMCPTools] = allowedToolSpec{ServerID: "lma_mcp", ToolName: "find_tools"}
	return selected, selectedSpecs, catalog
}

func (c *LazyToolCatalog) MetaToolDef() map[string]any {
	servers := map[string]bool{}
	for _, e := range c.entries {
		servers[e.ServerID] = true
	}
	var srvList []string
	for s := range servers {
		srvList = append(srvList, s)
	}
	sort.Strings(srvList)
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        ToolFindMCPTools,
			"description": fmt.Sprintf("Find tools for this task among %d authorized tools on [%s]. Connected MCP tools can be searched here on every turn. Discovered tools follow this chat's MCP approval setting and server requirements.", len(c.entries), strings.Join(srvList, ", ")),
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Keywords describing the tool or server you need"},
					"limit": map[string]any{"type": "integer", "description": "Maximum tools to load (1-3, default 2)"},
				},
				"required": []string{"query"},
			},
		},
	}
}

// SearchAndActivate finds up to `limit` matching authorized tools and returns their
// definitions so the caller can append them to the active turn's `ollamaTools` and `toolMap`.
func (c *LazyToolCatalog) SearchAndActivate(query string, limit int) (summary string, newlyLoaded []LazyToolEntry) {
	if limit <= 0 || limit > 3 {
		limit = 2
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))

	type scored struct {
		entry LazyToolEntry
		score int
	}
	var hits []scored
	for _, e := range c.entries {
		if c.loaded[e.Alias] {
			continue
		}
		hay := strings.ToLower(e.ServerID + " " + e.ToolName + " " + e.Description)
		score := 0
		if len(terms) == 0 {
			score = 1
		} else {
			for _, t := range terms {
				if strings.Contains(strings.ToLower(e.ToolName), t) {
					score += 3
				} else if strings.Contains(strings.ToLower(e.ServerID), t) {
					score += 2
				} else if strings.Contains(hay, t) {
					score += 1
				}
			}
		}
		if score > 0 {
			hits = append(hits, scored{entry: e, score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return hits[i].score > hits[j].score
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No additional authorized tools matched %q.", query), nil
	}
	var sb strings.Builder
	sb.WriteString("Loaded matching tools for this turn:\n")
	for _, h := range hits {
		fmt.Fprintf(&sb, "- %s: %s\n", h.entry.Alias, h.entry.Description)
		if !c.loaded[h.entry.Alias] {
			c.loaded[h.entry.Alias] = true
			newlyLoaded = append(newlyLoaded, h.entry)
		}
	}
	return sb.String(), newlyLoaded
}
