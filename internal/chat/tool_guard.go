package chat

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	ToolFindMCPTools       = "lma_mcp__find_tools"
	LazyToolThreshold      = 12
	MaxTurnToolOutputBytes = 48 << 10 // 48 KiB total tool output budget per turn
)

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
		return raw[:rem] + "\n...[truncated to fit turn context budget]"
	}
	b.totalBytes += len(raw)
	return raw
}

// IsReadOnlyBuiltInTool returns true for side-effect-free built-in read tools
// that are safe to execute concurrently within a single tool round.
func IsReadOnlyBuiltInTool(spec allowedToolSpec) bool {
	switch spec.ServerID + "__" + spec.ToolName {
	case ToolSearchHistory, ToolReadConversation, ToolMemorySearch, "lma_files__read":
		return true
	default:
		return false
	}
}

// LazyToolEntry holds one authorized MCP tool definition held back from the
// initial prompt when the chat has > LazyToolThreshold MCP tools enabled.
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
			"description": fmt.Sprintf("Search and load from %d available MCP/plugin tools across servers [%s]. Tools not pre-enabled in this chat will prompt the user for approval before running.", len(c.entries), strings.Join(srvList, ", ")),
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Keywords describing the tool or server you need"},
					"limit": map[string]any{"type": "integer", "description": "Maximum tools to load (1-6, default 5)"},
				},
				"required": []string{"query"},
			},
		},
	}
}

// SearchAndActivate finds up to `limit` matching authorized tools and returns their
// definitions so the caller can append them to the active turn's `ollamaTools` and `toolMap`.
func (c *LazyToolCatalog) SearchAndActivate(query string, limit int) (summary string, newlyLoaded []LazyToolEntry) {
	if limit <= 0 || limit > 6 {
		limit = 5
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))

	type scored struct {
		entry LazyToolEntry
		score int
	}
	var hits []scored
	for _, e := range c.entries {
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
		return fmt.Sprintf("No authorized MCP tools matched %q.", query), nil
	}
	var sb strings.Builder
	sb.WriteString("Loaded matching MCP tools for this turn:\n")
	for _, h := range hits {
		fmt.Fprintf(&sb, "- %s: %s\n", h.entry.Alias, h.entry.Description)
		if !c.loaded[h.entry.Alias] {
			c.loaded[h.entry.Alias] = true
			newlyLoaded = append(newlyLoaded, h.entry)
		}
	}
	return sb.String(), newlyLoaded
}
