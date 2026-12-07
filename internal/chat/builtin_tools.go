package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	lmadocs "github.com/DarlingGoose/lma/docs"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/tunnel"
)

const (
	BuiltinServerID         = "lma_builtin"
	BuiltinToolDocsSearch   = "docs_search"
	BuiltinToolWebSearch    = "web_search"
	BuiltinToolWebFetch     = "web_fetch"
	BuiltinToolCurrentTime  = "current_time"
	BuiltinToolChatSearch     = "chat_search"
	BuiltinToolMemorySearch   = "memory_search"
	BuiltinToolLoadSkill      = "load_skill"
	BuiltinToolListModels     = "list_models"
	BuiltinToolListDevices    = "list_devices"
	BuiltinToolSetContextSize = "set_context_size"
	BuiltinToolSwitchModel    = "switch_model"
	BuiltinToolPullModel      = "pull_model"
	BuiltinToolSearchOllama   = "search_ollama_models"

	defaultWebSearchURL     = "https://html.duckduckgo.com/html/"
	defaultOllamaCatalogURL = "https://ollama.com"
	maxWebResponseBytes     = 512 << 10
	maxDocReadBytes         = 8 << 10
)

// SkillSummary is the lightweight metadata injected into the system prompt
// for progressive disclosure (~20 tokens per enabled skill).
type SkillSummary struct {
	Slug        string
	Name        string
	Description string
}

// SkillDetail contains the full Markdown instructions returned by load_skill.
type SkillDetail struct {
	Slug         string
	Name         string
	Description  string
	Instructions string
}

// SkillProvider supplies per-user enabled skills to the chat service.
type SkillProvider interface {
	ListUserSkills(ctx context.Context, userID string) ([]SkillSummary, error)
	GetUserSkill(ctx context.Context, userID, slug string) (SkillDetail, error)
}

type builtinToolContext struct {
	backend         datastore.Backend
	projectID       string
	userID          string
	unsaved         bool
	userTimezone    string
	ephemeralSkills []EphemeralSkill
}

func (s *Service) resolveBuiltinTools(requested []allowedToolSpec) ([]map[string]any, map[string]allowedToolSpec) {
	if len(requested) == 0 {
		return nil, nil
	}
	var defs []map[string]any
	byName := make(map[string]allowedToolSpec)
	seen := make(map[string]bool)

	for _, spec := range requested {
		if spec.ServerID != BuiltinServerID {
			continue
		}
		if pol := strings.ToLower(strings.TrimSpace(spec.Policy)); pol == "deny" || pol == "off" {
			continue
		}
		switch spec.ToolName {
		case BuiltinToolDocsSearch:
			alias := BuiltinServerID + "__" + BuiltinToolDocsSearch
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolDocsSearch,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Search Local Model Anywhere's built-in documentation, setup guides, and repository files (README, docs, Compose/Kubernetes manifests), or read a specific guide by path.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{
								"type":        "string",
								"description": "Keywords to search for across LMA guides and repository docs (leave empty with no path to list available files).",
							},
							"path": map[string]any{
								"type":        "string",
								"description": "Optional exact document path (e.g. 'docs/DEPLOYMENT.md' or 'README.md') to read its content.",
							},
							"max_results": map[string]any{
								"type":        "integer",
								"description": "Maximum number of matching sections to return (1-10, default 5).",
							},
						},
					},
				},
			})

		case BuiltinToolWebSearch:
			alias := BuiltinServerID + "__" + BuiltinToolWebSearch
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolWebSearch,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Search the public web for up-to-date information and return matching titles, URLs, and snippets.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{
								"type":        "string",
								"description": "Search query to look up on the web.",
							},
							"max_results": map[string]any{
								"type":        "integer",
								"description": "Maximum number of search results to return (1-8, default 5).",
							},
						},
						"required": []string{"query"},
					},
				},
			})

		case BuiltinToolWebFetch:
			alias := BuiltinServerID + "__" + BuiltinToolWebFetch
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolWebFetch,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Fetch a public http(s) web page URL and extract its title and clean readable text (private/local IPs are blocked).",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"url": map[string]any{
								"type":        "string",
								"description": "Public http(s) URL to fetch and read.",
							},
							"max_chars": map[string]any{
								"type":        "integer",
								"description": "Maximum characters of page text to return (default 8000, max 16000).",
							},
						},
						"required": []string{"url"},
					},
				},
			})

		case BuiltinToolCurrentTime:
			alias := BuiltinServerID + "__" + BuiltinToolCurrentTime
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolCurrentTime,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Get the current date, time, day of week, and timezone.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"timezone": map[string]any{
								"type":        "string",
								"description": "Optional IANA timezone (e.g. 'UTC', 'America/New_York', 'Asia/Tokyo'). Defaults to UTC.",
							},
						},
					},
				},
			})

		case BuiltinToolChatSearch:
			alias := BuiltinServerID + "__" + BuiltinToolChatSearch
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolChatSearch,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Search the user's past chat conversations and messages in the current project.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{
								"type":        "string",
								"description": "Keywords or phrase to search for in prior chats.",
							},
							"limit": map[string]any{
								"type":        "integer",
								"description": "Maximum matching snippets to return (1-15, default 5).",
							},
						},
						"required": []string{"query"},
					},
				},
			})

		case BuiltinToolMemorySearch:
			alias := BuiltinServerID + "__" + BuiltinToolMemorySearch
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolMemorySearch,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Search the user's saved opt-in memories for the current project.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{
								"type":        "string",
								"description": "Keywords or topic to search in saved project memories.",
							},
							"limit": map[string]any{
								"type":        "integer",
								"description": "Maximum memory items to return (1-15, default 5).",
							},
						},
						"required": []string{"query"},
					},
				},
			})

		case BuiltinToolListModels:
			alias := BuiltinServerID + "__" + BuiltinToolListModels
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolListModels,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "List all online connected devices (clients) and their available Ollama models, hardware VRAM/RAM, load, and recommended/max context sizes so you can recommend or switch to the best device and model.",
					"parameters": map[string]any{
						"type":       "object",
						"properties": map[string]any{},
					},
				},
			})

		case BuiltinToolListDevices:
			alias := BuiltinServerID + "__" + BuiltinToolListDevices
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolListDevices,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "List all online connected devices (owned and shared) and their active capabilities/services (Ollama models, Files, Sandboxed Execution, MCP servers, Plugins, OpenCode repos, Web, Data, VRAM/RAM, and current load).",
					"parameters": map[string]any{
						"type":       "object",
						"properties": map[string]any{},
					},
				},
			})

		case BuiltinToolSetContextSize:
			alias := BuiltinServerID + "__" + BuiltinToolSetContextSize
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolSetContextSize,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Request adjusting the active model's context window (num_ctx) for this chat turn (e.g. increasing to 32768 or 65536 when analyzing large files or codebases).",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"context_tokens": map[string]any{"type": "integer", "description": "Desired context window size in tokens (e.g. 8192, 16384, 32768, 65536, 131072)."},
							"reason":         map[string]any{"type": "string", "description": "Short explanation shown to the user for why this context size is recommended."},
						},
						"required": []string{"context_tokens"},
					},
				},
			})

		case BuiltinToolSwitchModel:
			alias := BuiltinServerID + "__" + BuiltinToolSwitchModel
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolSwitchModel,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Request switching this chat turn to a different model and/or connected device (e.g. moving to a larger coding/reasoning model on a stronger GPU device). Call lma_builtin__list_models first to see available devices and models.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"model":          map[string]any{"type": "string", "description": "Exact model name to switch to (from lma_builtin__list_models)."},
							"device":         map[string]any{"type": "string", "description": "Optional target device name or connector_id (leave empty to auto-select the best online device with that model)."},
							"context_tokens": map[string]any{"type": "integer", "description": "Optional context window size in tokens to use on the new model."},
							"reason":         map[string]any{"type": "string", "description": "Short explanation shown to the user (e.g. 'Recommend archlinux with qwen3.5:32b for deeper code analysis')."},
						},
						"required": []string{"model"},
					},
				},
			})

		case BuiltinToolPullModel:
			alias := BuiltinServerID + "__" + BuiltinToolPullModel
			if seen[alias] {
				continue
			}
			seen[alias] = true
			// Pulling a new model always requires explicit per-call user approval.
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolPullModel,
				Policy:   "ask",
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Pull (download and install) a new Ollama model onto a connected device after explicit user approval. Use lma_builtin__search_ollama_models to verify model names/tags and lma_builtin__list_models to inspect connected devices first.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"model":  map[string]any{"type": "string", "description": "Exact Ollama model name or tag to pull (e.g. 'qwen4', 'qwen3.8:27b', 'llama3.2:3b')."},
							"device": map[string]any{"type": "string", "description": "Optional target device name or connector_id (defaults to the current chat device if manageable)."},
							"reason": map[string]any{"type": "string", "description": "Short explanation shown to the user for why this model should be pulled."},
						},
						"required": []string{"model"},
					},
				},
			})

		case BuiltinToolSearchOllama:
			alias := BuiltinServerID + "__" + BuiltinToolSearchOllama
			if seen[alias] {
				continue
			}
			seen[alias] = true
			byName[alias] = allowedToolSpec{
				ServerID: BuiltinServerID,
				ToolName: BuiltinToolSearchOllama,
				Policy:   spec.Policy,
			}
			defs = append(defs, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": "Search Ollama's local model catalog (https://ollama.com/search?c=local) and extract clean model names, descriptions, capabilities, sizes, downloads, and tags — or inspect all pullable tags and download sizes for a specific model.",
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query":       map[string]any{"type": "string", "description": "Optional search keywords (e.g. 'qwen4', 'coding', 'vision'). Leave empty to list top local models."},
							"model":       map[string]any{"type": "string", "description": "Optional exact model slug (e.g. 'qwen4', 'qwen3.8') to list its specific pullable tags, download sizes, and context windows."},
							"capability":  map[string]any{"type": "string", "description": "Optional capability filter: tools, thinking, vision, embedding, or decision."},
							"sort":        map[string]any{"type": "string", "description": "Optional sort order: popular, newest, name, or context (default: popular)."},
							"max_size_gb": map[string]any{"type": "string", "description": "Optional download size filter: 8, 16, 32, 64, or over64."},
							"max_results": map[string]any{"type": "integer", "description": "Maximum number of models or tags to return (1-20, default 10)."},
						},
					},
				},
			})
		}
	}
	return defs, byName
}

func (s *Service) invokeBuiltinTool(ctx context.Context, bctx builtinToolContext, spec allowedToolSpec, args map[string]any) (string, error) {
	switch spec.ToolName {
	case BuiltinToolDocsSearch:
		return s.runBuiltinDocsSearch(args)
	case BuiltinToolWebSearch:
		return s.runBuiltinWebSearch(ctx, args)
	case BuiltinToolWebFetch:
		return s.runBuiltinWebFetch(ctx, args)
	case BuiltinToolSearchOllama:
		return s.runBuiltinSearchOllama(ctx, args)
	case BuiltinToolCurrentTime:
		return s.runBuiltinCurrentTime(bctx, args)
	case BuiltinToolChatSearch:
		return s.runBuiltinChatSearch(ctx, bctx, args)
	case BuiltinToolMemorySearch:
		return s.runBuiltinMemorySearch(ctx, bctx, args)
	case BuiltinToolLoadSkill:
		return s.runBuiltinLoadSkill(ctx, bctx, args)
	default:
		return "", fmt.Errorf("unknown built-in tool %q", spec.ToolName)
	}
}

func loadSkillToolDef() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        BuiltinServerID + "__" + BuiltinToolLoadSkill,
			"description": "Load the full specialized instructions for one of the user's enabled skills listed in <available_skills>. Call this when a task matches an available skill's description.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{
						"type":        "string",
						"description": "The skill slug/id from <available_skills> (leave empty to list all enabled skills).",
					},
				},
			},
		},
	}
}

func (s *Service) runBuiltinLoadSkill(ctx context.Context, bctx builtinToolContext, args map[string]any) (string, error) {
	id, _ := args["id"].(string)
	id = strings.TrimSpace(id)
	if id == "" {
		var list []SkillSummary
		seen := make(map[string]bool)
		for _, es := range bctx.ephemeralSkills {
			seen[strings.ToLower(es.Slug)] = true
			list = append(list, SkillSummary{
				Slug:        es.Slug,
				Name:        es.Name,
				Description: es.Description + " (ephemeral test skill)",
			})
		}
		if s.Skills != nil && strings.TrimSpace(bctx.userID) != "" {
			if saved, err := s.Skills.ListUserSkills(ctx, bctx.userID); err == nil {
				for _, sk := range saved {
					if !seen[strings.ToLower(sk.Slug)] {
						list = append(list, sk)
					}
				}
			}
		}
		if len(list) == 0 {
			return "No skills are currently enabled.", nil
		}
		var sb strings.Builder
		sb.WriteString("Available enabled skills:\n")
		for _, sk := range list {
			fmt.Fprintf(&sb, "- %s (%s): %s\n", sk.Slug, sk.Name, sk.Description)
		}
		return sb.String(), nil
	}
	// Check session-scoped ephemeral test skills first so users can test drafts in-chat.
	for _, es := range bctx.ephemeralSkills {
		if strings.EqualFold(es.Slug, id) {
			return fmt.Sprintf("<skill id=%q name=%q ephemeral=\"true\">\n%s\n</skill>", es.Slug, es.Name, es.Instructions), nil
		}
	}
	if s.Skills == nil || strings.TrimSpace(bctx.userID) == "" {
		return "", fmt.Errorf("skill %q not found or disabled", id)
	}
	detail, err := s.Skills.GetUserSkill(ctx, bctx.userID, id)
	if err != nil {
		return "", fmt.Errorf("skill %q not found or disabled", id)
	}
	return fmt.Sprintf("<skill id=%q name=%q>\n%s\n</skill>", detail.Slug, detail.Name, detail.Instructions), nil
}

func formatAvailableSkillsBlock(skills []SkillSummary) string {
	if len(skills) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("You have access to the following user-enabled skills. When a request matches a skill's description, call `lma_builtin__load_skill` with its `id` to load the full instructions before answering:\n<available_skills>\n")
	for _, sk := range skills {
		desc := strings.TrimSpace(sk.Description)
		if len(desc) > 200 {
			desc = desc[:197] + "..."
		}
		fmt.Fprintf(&sb, "  <skill id=%q name=%q>%s</skill>\n", sk.Slug, sk.Name, desc)
	}
	sb.WriteString("</available_skills>")
	return sb.String()
}

type indexedDoc struct {
	Path    string
	Content string
}

func (s *Service) collectRepoDocs() []indexedDoc {
	byPath := make(map[string]string)

	// 1. Always load embedded Markdown guides from docs/.
	_ = fs.WalkDir(lmadocs.GuidesFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(p), ".md") {
			return nil
		}
		raw, rerr := lmadocs.GuidesFS.ReadFile(p)
		if rerr != nil {
			return nil
		}
		byPath["docs/"+p] = string(raw)
		return nil
	})

	// 2. If a local repo checkout is available, also index safe repo-level docs/manifests.
	repoRoot := strings.TrimSpace(s.RepoRoot)
	if repoRoot == "" {
		if wd, err := os.Getwd(); err == nil {
			if _, statErr := os.Stat(filepath.Join(wd, "README.md")); statErr == nil {
				repoRoot = wd
			}
		}
	}
	if repoRoot != "" {
		safeRelPaths := []string{
			"README.md",
			"CONTRIBUTING.md",
			"SECURITY.md",
			"compose.yaml",
			"Dockerfile.api",
			"Dockerfile.ui",
			"deploy/k8s/lma-stack.yaml",
			"deploy/k8s/headless-connector.yaml",
		}
		for _, rel := range safeRelPaths {
			full := filepath.Join(repoRoot, filepath.FromSlash(rel))
			info, err := os.Stat(full)
			if err != nil || info.IsDir() || info.Size() > 128<<10 {
				continue
			}
			if raw, err := os.ReadFile(full); err == nil {
				byPath[rel] = string(raw)
			}
		}
		// Refresh docs/*.md from disk if present so local edits are searchable immediately.
		if entries, err := os.ReadDir(filepath.Join(repoRoot, "docs")); err == nil {
			for _, ent := range entries {
				if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".md") {
					continue
				}
				full := filepath.Join(repoRoot, "docs", ent.Name())
				info, err := os.Stat(full)
				if err != nil || info.Size() > 128<<10 {
					continue
				}
				if raw, err := os.ReadFile(full); err == nil {
					byPath["docs/"+ent.Name()] = string(raw)
				}
			}
		}
	}

	paths := make([]string, 0, len(byPath))
	for p := range byPath {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	out := make([]indexedDoc, 0, len(paths))
	for _, p := range paths {
		out = append(out, indexedDoc{Path: p, Content: byPath[p]})
	}
	return out
}

func (s *Service) runBuiltinDocsSearch(args map[string]any) (string, error) {
	query, _ := args["query"].(string)
	reqPath, _ := args["path"].(string)
	query = strings.TrimSpace(query)
	reqPath = strings.TrimSpace(strings.TrimPrefix(filepath.ToSlash(reqPath), "./"))

	maxResults := 5
	if rawMax, ok := args["max_results"]; ok {
		switch v := rawMax.(type) {
		case float64:
			maxResults = int(v)
		case int:
			maxResults = v
		}
	}
	if maxResults < 1 {
		maxResults = 1
	}
	if maxResults > 10 {
		maxResults = 10
	}

	docs := s.collectRepoDocs()

	// Exact path read (allowlisted strictly to indexed docs/manifests).
	if reqPath != "" {
		if strings.Contains(reqPath, "..") || strings.HasPrefix(reqPath, "/") {
			return "", errors.New("invalid document path")
		}
		for _, doc := range docs {
			if strings.EqualFold(doc.Path, reqPath) {
				content := doc.Content
				truncated := false
				if len(content) > maxDocReadBytes {
					content = content[:maxDocReadBytes]
					truncated = true
				}
				var b strings.Builder
				fmt.Fprintf(&b, "# %s\n\n%s", doc.Path, content)
				if truncated {
					b.WriteString("\n\n...(truncated)")
				}
				return b.String(), nil
			}
		}
		return "", fmt.Errorf("document %q not found in LMA guides/repo index", reqPath)
	}

	// Empty query: list available documents.
	if query == "" {
		var b strings.Builder
		b.WriteString("Available LMA guides and repository files:\n")
		for _, doc := range docs {
			fmt.Fprintf(&b, "- %s\n", doc.Path)
		}
		return b.String(), nil
	}

	terms := tokenizeSearchTerms(query)
	if len(terms) == 0 {
		return "", errors.New("query must contain searchable terms")
	}

	type scoredHit struct {
		path    string
		heading string
		snippet string
		score   int
	}
	var hits []scoredHit

	for _, doc := range docs {
		sections := splitDocSections(doc.Content)
		lowerPath := strings.ToLower(doc.Path)
		for _, sec := range sections {
			lowerHeading := strings.ToLower(sec.heading)
			lowerBody := strings.ToLower(sec.body)
			score := 0
			matchedTerms := 0
			for _, term := range terms {
				termHit := false
				if strings.Contains(lowerPath, term) {
					score += 4
					termHit = true
				}
				if strings.Contains(lowerHeading, term) {
					score += 3
					termHit = true
				}
				if count := strings.Count(lowerBody, term); count > 0 {
					if count > 5 {
						count = 5
					}
					score += count
					termHit = true
				}
				if termHit {
					matchedTerms++
				}
			}
			if score == 0 {
				continue
			}
			// Bonus when all query terms appear in the same section.
			if matchedTerms == len(terms) && len(terms) > 1 {
				score += 4
			}
			snippet := buildSectionSnippet(sec.body, terms, 600)
			hits = append(hits, scoredHit{
				path:    doc.Path,
				heading: sec.heading,
				snippet: snippet,
				score:   score,
			})
		}
	}

	if len(hits) == 0 {
		return fmt.Sprintf("No matches found in LMA guides/repo for %q.", query), nil
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].path != hits[j].path {
			return hits[i].path < hits[j].path
		}
		return hits[i].heading < hits[j].heading
	})

	if len(hits) > maxResults {
		hits = hits[:maxResults]
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Found %d matching section(s) in LMA guides/repo for %q:\n\n", len(hits), query)
	for i, h := range hits {
		title := h.path
		if h.heading != "" {
			title = fmt.Sprintf("%s — %s", h.path, h.heading)
		}
		fmt.Fprintf(&b, "%d. **%s**\n%s\n\n", i+1, title, h.snippet)
	}
	return strings.TrimSpace(b.String()), nil
}

type docSection struct {
	heading string
	body    string
}

func splitDocSections(content string) []docSection {
	lines := strings.Split(content, "\n")
	var sections []docSection
	curHeading := ""
	var curLines []string

	flush := func() {
		body := strings.TrimSpace(strings.Join(curLines, "\n"))
		if body != "" || curHeading != "" {
			sections = append(sections, docSection{heading: curHeading, body: body})
		}
		curLines = nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") && strings.Contains(trimmed, " ") {
			flush()
			curHeading = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			continue
		}
		curLines = append(curLines, line)
	}
	flush()
	if len(sections) == 0 {
		return []docSection{{body: strings.TrimSpace(content)}}
	}
	return sections
}

func tokenizeSearchTerms(query string) []string {
	raw := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
	})
	seen := make(map[string]bool, len(raw))
	var out []string
	for _, tok := range raw {
		if len(tok) < 2 || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

func buildSectionSnippet(body string, terms []string, maxLen int) string {
	clean := strings.TrimSpace(body)
	if len(clean) <= maxLen {
		return clean
	}
	lower := strings.ToLower(clean)
	bestIdx := -1
	for _, t := range terms {
		if idx := strings.Index(lower, t); idx >= 0 && (bestIdx == -1 || idx < bestIdx) {
			bestIdx = idx
		}
	}
	start := 0
	if bestIdx > 120 {
		start = bestIdx - 120
	}
	end := start + maxLen
	if end > len(clean) {
		end = len(clean)
	}
	snippet := strings.TrimSpace(clean[start:end])
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(clean) {
		snippet += "..."
	}
	return snippet
}

// --- Built-in basic web search ---

type webSearchItem struct {
	Title   string
	URL     string
	Snippet string
}

var (
	reDDGLink    = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	reDDGSnippet = regexp.MustCompile(`(?is)<(?:a|div|span)[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</(?:a|div|span)>`)
	reHTMLTags   = regexp.MustCompile(`(?is)<[^>]+>`)
	reWhitespace = regexp.MustCompile(`\s+`)
)

func (s *Service) runBuiltinWebSearch(ctx context.Context, args map[string]any) (string, error) {
	query, _ := args["query"].(string)
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("query is required")
	}

	maxResults := 5
	if rawMax, ok := args["max_results"]; ok {
		switch v := rawMax.(type) {
		case float64:
			maxResults = int(v)
		case int:
			maxResults = v
		}
	}
	if maxResults < 1 {
		maxResults = 1
	}
	if maxResults > 8 {
		maxResults = 8
	}

	baseURL := strings.TrimSpace(s.WebSearchURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("LMA_WEB_SEARCH_URL"))
	}
	if baseURL == "" {
		baseURL = defaultWebSearchURL
	}

	u, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("invalid web search URL: %w", err)
	}
	q := u.Query()
	q.Set("q", query)
	u.RawQuery = q.Encode()

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LMA-BuiltinWebSearch/1.0)")
	req.Header.Set("Accept", "text/html,application/json;q=0.9,*/*;q=0.5")

	client := s.WebHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("web search request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("web search returned HTTP %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxWebResponseBytes))
	if err != nil {
		return "", fmt.Errorf("read web search response: %w", err)
	}

	var items []webSearchItem
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") || strings.HasPrefix(strings.TrimSpace(string(bodyBytes)), "{") {
		items = parseJSONSearchResults(bodyBytes, maxResults)
	} else {
		items = parseDDGHTMLResults(string(bodyBytes), maxResults)
	}

	if len(items) == 0 {
		return fmt.Sprintf("No web search results found for %q.", query), nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Web search results for %q:\n\n", query)
	for i, item := range items {
		fmt.Fprintf(&b, "%d. **%s**\n   URL: %s\n", i+1, item.Title, item.URL)
		if item.Snippet != "" {
			fmt.Fprintf(&b, "   %s\n", item.Snippet)
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String()), nil
}

func parseJSONSearchResults(raw []byte, maxResults int) []webSearchItem {
	var parsed struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
			Snippet string `json:"snippet"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	out := make([]webSearchItem, 0, maxResults)
	for _, r := range parsed.Results {
		if len(out) >= maxResults {
			break
		}
		title := stripHTML(r.Title)
		link := strings.TrimSpace(r.URL)
		if title == "" || link == "" {
			continue
		}
		snip := stripHTML(r.Content)
		if snip == "" {
			snip = stripHTML(r.Snippet)
		}
		if len(snip) > 320 {
			snip = snip[:320] + "..."
		}
		out = append(out, webSearchItem{Title: title, URL: link, Snippet: snip})
	}
	return out
}

func parseDDGHTMLResults(body string, maxResults int) []webSearchItem {
	linkMatches := reDDGLink.FindAllStringSubmatch(body, maxResults*2)
	snippetMatches := reDDGSnippet.FindAllStringSubmatch(body, maxResults*2)

	out := make([]webSearchItem, 0, maxResults)
	for i, m := range linkMatches {
		if len(out) >= maxResults {
			break
		}
		rawHref := html.UnescapeString(strings.TrimSpace(m[1]))
		targetURL := unwrapDDGURL(rawHref)
		title := stripHTML(m[2])
		if title == "" || targetURL == "" {
			continue
		}
		snippet := ""
		if i < len(snippetMatches) && len(snippetMatches[i]) > 1 {
			snippet = stripHTML(snippetMatches[i][1])
			if len(snippet) > 320 {
				snippet = snippet[:320] + "..."
			}
		}
		out = append(out, webSearchItem{
			Title:   title,
			URL:     targetURL,
			Snippet: snippet,
		})
	}
	return out
}

func unwrapDDGURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if uddg := u.Query().Get("uddg"); uddg != "" {
		if decoded, err := url.QueryUnescape(uddg); err == nil {
			return decoded
		}
		return uddg
	}
	return raw
}

// --- Built-in Ollama local model catalog search ---

type ollamaCatalogEntry struct {
	Name         string
	URL          string
	Description  string
	Capabilities []string
	Sizes        []string
	Downloads    string
	TagCount     string
	Updated      string
}

type ollamaTagEntry struct {
	Name    string
	Size    string
	Context string
	Input   string
	Updated string
}

var (
	reOllamaListItem   = regexp.MustCompile(`(?is)<li[^>]*>\s*<a[^>]*href="(/library/[^"]+)"[^>]*>(.*?)</a>\s*</li>`)
	reOllamaH2         = regexp.MustCompile(`(?is)<h2[^>]*>(.*?)</h2>`)
	reOllamaUpdated    = regexp.MustCompile(`(?is)title="(Updated [^"]+)"[^>]*>([^<]*)</span>`)
	reOllamaDownloads  = regexp.MustCompile(`(?is)title="([0-9,]+\s+downloads)"[^>]*>.*?<span[^>]*>([^<]+)</span>`)
	reOllamaTagsCount  = regexp.MustCompile(`(?is)>(\d+\s+tags?)</span>`)
	reOllamaCapBadge   = regexp.MustCompile(`(?is)bg-indigo-50[^>]*>([^<]+)</span>`)
	reOllamaSizeBadge  = regexp.MustCompile(`(?is)bg-\[#ddf4ff\][^>]*>([^<]+)</span>`)
	reOllamaDescP      = regexp.MustCompile(`(?is)<p[^>]*class="[^"]*line-clamp[^"]*"[^>]*>(.*?)</p>`)
	reOllamaSummary    = regexp.MustCompile(`(?is)<span[^>]*id="summary-content"[^>]*>(.*?)</span>`)
	reOllamaTagLink    = regexp.MustCompile(`(?is)<a[^>]*href="/library/([^"]+)"[^>]*>([^<]+)</a>`)
	reOllamaTagCols    = regexp.MustCompile(`(?is)<(?:p|div)[^>]*class="[^"]*col-span-2[^"]*"[^>]*>(.*?)</(?:p|div)>`)
	reOllamaTagUpdated = regexp.MustCompile(`(?is)</span>\s*(?:&nbsp;|&#160;|\s)*(?:·|&middot;|&#183;)\s*(?:&nbsp;|&#160;|\s)*([^<\n]+)`)
	reOllamaModelSlug  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$`)
)

func (s *Service) runBuiltinSearchOllama(ctx context.Context, args map[string]any) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(s.OllamaCatalogURL), "/")
	if baseURL == "" {
		baseURL = strings.TrimRight(strings.TrimSpace(os.Getenv("LMA_OLLAMA_CATALOG_URL")), "/")
	}
	if baseURL == "" {
		baseURL = defaultOllamaCatalogURL
	}

	maxResults := 10
	if rawMax, ok := args["max_results"]; ok {
		switch v := rawMax.(type) {
		case float64:
			maxResults = int(v)
		case int:
			maxResults = v
		}
	}
	if maxResults < 1 {
		maxResults = 1
	}
	if maxResults > 20 {
		maxResults = 20
	}

	modelSlug, _ := args["model"].(string)
	modelSlug = strings.TrimSpace(strings.TrimPrefix(modelSlug, "/library/"))
	if idx := strings.Index(modelSlug, ":"); idx > 0 {
		modelSlug = modelSlug[:idx]
	}

	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	client := s.WebHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}

	// Mode 1: Inspect specific model's tags on /library/<model>/tags.
	if modelSlug != "" {
		if !reOllamaModelSlug.MatchString(modelSlug) || strings.Contains(modelSlug, "..") {
			return "", fmt.Errorf("invalid Ollama model slug %q", modelSlug)
		}
		targetURL := fmt.Sprintf("%s/library/%s/tags", baseURL, modelSlug)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LMA-OllamaCatalog/1.0)")
		req.Header.Set("Accept", "text/html,*/*;q=0.5")

		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("ollama catalog request failed: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return fmt.Sprintf("Model %q was not found on Ollama (%s).", modelSlug, targetURL), nil
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("ollama catalog returned HTTP %d", resp.StatusCode)
		}
		rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxWebResponseBytes))
		if err != nil {
			return "", fmt.Errorf("read ollama tags page: %w", err)
		}
		summary, caps, tags := parseOllamaTagsHTML(string(rawBytes), maxResults)
		if len(tags) == 0 {
			return fmt.Sprintf("No pullable tags found for %q at %s.", modelSlug, targetURL), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Ollama model %q (%s)\n", modelSlug, targetURL)
		if summary != "" {
			fmt.Fprintf(&b, "Summary: %s\n", summary)
		}
		if len(caps) > 0 {
			fmt.Fprintf(&b, "Capabilities: %s\n", strings.Join(caps, ", "))
		}
		fmt.Fprintf(&b, "\nAvailable tags (%d shown):\n", len(tags))
		for i, t := range tags {
			var parts []string
			if t.Size != "" {
				parts = append(parts, "size="+t.Size)
			}
			if t.Context != "" {
				parts = append(parts, "context="+t.Context)
			}
			if t.Input != "" {
				parts = append(parts, "input="+t.Input)
			}
			if t.Updated != "" {
				parts = append(parts, "updated="+t.Updated)
			}
			if len(parts) > 0 {
				fmt.Fprintf(&b, "%d. `%s` (%s)\n", i+1, t.Name, strings.Join(parts, ", "))
			} else {
				fmt.Fprintf(&b, "%d. `%s`\n", i+1, t.Name)
			}
		}
		return strings.TrimSpace(b.String()), nil
	}

	// Mode 2: Search https://ollama.com/search?c=local
	query, _ := args["query"].(string)
	query = strings.TrimSpace(query)
	capability, _ := args["capability"].(string)
	capability = strings.ToLower(strings.TrimSpace(capability))
	sortOrder, _ := args["sort"].(string)
	sortOrder = strings.ToLower(strings.TrimSpace(sortOrder))
	maxSize, _ := args["max_size_gb"].(string)
	maxSize = strings.ToLower(strings.TrimSpace(maxSize))

	u, err := url.Parse(baseURL + "/search")
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Add("c", "local")
	if query != "" {
		q.Set("q", query)
	}
	switch capability {
	case "tools", "thinking", "vision", "embedding", "decision":
		q.Add("c", capability)
	}
	switch sortOrder {
	case "popular", "newest", "name", "context":
		q.Set("o", sortOrder)
	}
	switch maxSize {
	case "8", "16", "32", "64", "over64":
		q.Set("s", maxSize)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LMA-OllamaCatalog/1.0)")
	req.Header.Set("Accept", "text/html,*/*;q=0.5")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("ollama catalog search failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("ollama catalog returned HTTP %d", resp.StatusCode)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxWebResponseBytes))
	if err != nil {
		return "", fmt.Errorf("read ollama catalog response: %w", err)
	}

	entries := parseOllamaSearchHTML(string(rawBytes), baseURL, maxResults)
	if len(entries) == 0 {
		if query != "" {
			return fmt.Sprintf("No local Ollama models matched %q (%s).", query, u.String()), nil
		}
		return fmt.Sprintf("No local Ollama models found (%s).", u.String()), nil
	}

	var b strings.Builder
	if query != "" {
		fmt.Fprintf(&b, "Ollama local models matching %q (%s):\n\n", query, u.String())
	} else {
		fmt.Fprintf(&b, "Ollama local models (%s):\n\n", u.String())
	}
	for i, e := range entries {
		var meta []string
		if len(e.Sizes) > 0 {
			meta = append(meta, "sizes: "+strings.Join(e.Sizes, ", "))
		}
		if len(e.Capabilities) > 0 {
			meta = append(meta, "capabilities: "+strings.Join(e.Capabilities, ", "))
		}
		if e.Downloads != "" {
			meta = append(meta, e.Downloads+" pulls")
		}
		if e.TagCount != "" {
			meta = append(meta, e.TagCount)
		}
		if e.Updated != "" {
			meta = append(meta, e.Updated)
		}
		fmt.Fprintf(&b, "%d. **%s**", i+1, e.Name)
		if len(meta) > 0 {
			fmt.Fprintf(&b, " (%s)", strings.Join(meta, " · "))
		}
		b.WriteString("\n")
		if e.Description != "" {
			fmt.Fprintf(&b, "   %s\n", e.Description)
		}
		fmt.Fprintf(&b, "   URL: %s\n\n", e.URL)
	}
	b.WriteString("Tip: Call `lma_builtin__search_ollama_models` with `model: \"<name>\"` to see exact pullable tags & download sizes before calling `lma_builtin__pull_model`.")
	return strings.TrimSpace(b.String()), nil
}

func parseOllamaSearchHTML(body, baseURL string, maxResults int) []ollamaCatalogEntry {
	matches := reOllamaListItem.FindAllStringSubmatch(body, maxResults*2)
	out := make([]ollamaCatalogEntry, 0, min(len(matches), maxResults))
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(out) >= maxResults {
			break
		}
		href := strings.TrimSpace(m[1])
		inner := m[2]
		name := ""
		if hm := reOllamaH2.FindStringSubmatch(inner); len(hm) > 1 {
			name = stripHTML(hm[1])
		}
		if name == "" {
			name = strings.TrimPrefix(href, "/library/")
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true

		entry := ollamaCatalogEntry{
			Name: name,
			URL:  strings.TrimRight(baseURL, "/") + href,
		}
		if um := reOllamaUpdated.FindStringSubmatch(inner); len(um) > 2 {
			if full := strings.TrimSpace(um[1]); full != "" {
				entry.Updated = full
			} else {
				entry.Updated = stripHTML(um[2])
			}
		}
		if dm := reOllamaDownloads.FindStringSubmatch(inner); len(dm) > 2 {
			entry.Downloads = stripHTML(dm[2])
		}
		if tm := reOllamaTagsCount.FindStringSubmatch(inner); len(tm) > 1 {
			entry.TagCount = stripHTML(tm[1])
		}
		if pm := reOllamaDescP.FindStringSubmatch(inner); len(pm) > 1 {
			entry.Description = stripHTML(pm[1])
		}
		capSeen := make(map[string]bool)
		for _, cm := range reOllamaCapBadge.FindAllStringSubmatch(inner, -1) {
			c := stripHTML(cm[1])
			if c != "" && !capSeen[c] {
				capSeen[c] = true
				entry.Capabilities = append(entry.Capabilities, c)
			}
		}
		sizeSeen := make(map[string]bool)
		for _, sm := range reOllamaSizeBadge.FindAllStringSubmatch(inner, -1) {
			sz := stripHTML(sm[1])
			if sz != "" && !sizeSeen[sz] {
				sizeSeen[sz] = true
				entry.Sizes = append(entry.Sizes, sz)
			}
		}
		out = append(out, entry)
	}
	return out
}

func parseOllamaTagsHTML(body string, maxResults int) (summary string, caps []string, tags []ollamaTagEntry) {
	if sm := reOllamaSummary.FindStringSubmatch(body); len(sm) > 1 {
		summary = stripHTML(sm[1])
	}
	capSeen := make(map[string]bool)
	for _, cm := range reOllamaCapBadge.FindAllStringSubmatch(body, 16) {
		c := stripHTML(cm[1])
		if c != "" && !capSeen[c] {
			capSeen[c] = true
			caps = append(caps, c)
		}
	}

	seen := make(map[string]bool)
	parts := strings.Split(body, "hidden md:flex")
	for _, block := range parts[1:] {
		if len(tags) >= maxResults {
			break
		}
		if endIdx := strings.Index(block, "</section>"); endIdx >= 0 {
			block = block[:endIdx]
		}
		if nextIdx := strings.Index(block, `<div class="group px-4 py-3"`); nextIdx >= 0 {
			block = block[:nextIdx]
		}
		lm := reOllamaTagLink.FindStringSubmatch(block)
		if len(lm) < 3 {
			continue
		}
		tagName := stripHTML(lm[2])
		if tagName == "" || seen[tagName] {
			continue
		}
		seen[tagName] = true

		entry := ollamaTagEntry{Name: tagName}
		cols := reOllamaTagCols.FindAllStringSubmatch(block, 4)
		if len(cols) >= 1 {
			entry.Size = stripHTML(cols[0][1])
		}
		if len(cols) >= 2 {
			entry.Context = stripHTML(cols[1][1])
		}
		if len(cols) >= 3 {
			entry.Input = stripHTML(cols[2][1])
		}
		if um := reOllamaTagUpdated.FindStringSubmatch(block); len(um) > 1 {
			entry.Updated = stripHTML(um[1])
		}
		tags = append(tags, entry)
	}
	return summary, caps, tags
}

func connectorHasService(rec tunnel.ConnectorRecord, name string) bool {
	for _, svc := range rec.Capabilities.Services {
		if strings.EqualFold(strings.TrimSpace(svc), name) {
			return true
		}
	}
	return false
}

// resolveUserFilesConnectors returns online connector IDs (and human-readable labels)
// owned by userID that advertise the "files" service, preferring activeConn first,
// plus the subset of connector IDs that allow writes and the ordered list of connector IDs
// that have sandboxed code execution (execute_mode: docker|kubernetes) enabled.
func (s *Service) resolveUserFilesConnectors(ctx context.Context, userID string, activeConn *tunnel.ConnectorRecord) ([]string, []string, map[string]bool, []string) {
	if s.Files == nil {
		return nil, nil, nil, nil
	}
	seen := make(map[string]bool)
	writable := make(map[string]bool)
	var ids, labels, execConnIDs []string

	addConn := func(rec tunnel.ConnectorRecord) {
		if rec.ID == "" || seen[rec.ID] {
			return
		}
		if rec.OwnerUserID != userID || !rec.Connected || rec.Draining || rec.RevokedAt != nil {
			return
		}
		if !connectorHasService(rec, "files") {
			return
		}
		seen[rec.ID] = true
		ids = append(ids, rec.ID)
		if rec.Capabilities.Files != nil && rec.Capabilities.Files.AllowWrite {
			writable[rec.ID] = true
		}
		if rec.Capabilities.Files != nil && rec.Capabilities.Files.AllowExecute {
			execConnIDs = append(execConnIDs, rec.ID)
		}
		label := rec.DeviceName
		if label == "" {
			label = rec.ID
		} else {
			label = fmt.Sprintf("%s (%s)", label, rec.ID)
		}
		labels = append(labels, label)
	}

	if activeConn != nil {
		addConn(*activeConn)
	}
	if s.Connectors.DB != nil {
		if list, err := s.Connectors.ListByOwner(ctx, userID); err == nil {
			for _, rec := range list {
				addConn(rec)
			}
		}
		// Also include online file connectors where userID has an explicit shared folder/file grant
		// (either direct user share or via shared workspace membership). Sandboxed exec remains owner-only.
		if s.Files.FileShares != nil {
			if incoming, serr := s.Files.FileShares.ListIncoming(ctx, userID); serr == nil {
				byConn := make(map[string][]string)
				connCanWrite := make(map[string]bool)
				for _, sh := range incoming {
					if !sh.CanRead {
						continue
					}
					perm := "read"
					if sh.CanWrite {
						perm = "read/write"
						connCanWrite[sh.ConnectorID] = true
					}
					byConn[sh.ConnectorID] = append(byConn[sh.ConnectorID], fmt.Sprintf("%s [%s]", sh.PathPrefix, perm))
				}
				for cid, prefixes := range byConn {
					if seen[cid] {
						continue
					}
					rec, rerr := s.Connectors.GetConnector(ctx, cid)
					if rerr != nil || !rec.Connected || rec.Draining || rec.RevokedAt != nil || !connectorHasService(rec, "files") {
						continue
					}
					seen[cid] = true
					ids = append(ids, cid)
					if connCanWrite[cid] && rec.Capabilities.Files != nil && rec.Capabilities.Files.AllowWrite {
						writable[cid] = true
					}
					devName := rec.DeviceName
					if devName == "" {
						devName = cid
					}
					labels = append(labels, fmt.Sprintf("%s (%s — shared locations: %s)", devName, cid, strings.Join(prefixes, ", ")))
				}
			}
		}
	}
	return ids, labels, writable, execConnIDs
}

var (
	reFetchScript = regexp.MustCompile(`(?is)<(script|style|noscript)[^>]*>.*?</(script|style|noscript)>`)
	reFetchTitle  = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

func isPrivateOrLocalIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func (s *Service) validatePublicWebURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("url must be a valid http:// or https:// URL")
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateOrLocalIP(ip) {
			return nil, errors.New("fetching loopback, private, or metadata IP addresses is blocked")
		}
		return u, nil
	}
	lookup := s.WebLookupIP
	if lookup == nil {
		lookup = net.LookupIP
	}
	ips, err := lookup(host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("could not resolve host %s: %w", host, err)
	}
	for _, ip := range ips {
		if isPrivateOrLocalIP(ip) {
			return nil, errors.New("target resolves to a private, loopback, or metadata IP address")
		}
	}
	return u, nil
}

const maxDownloadImageBytes = 15 << 20 // 15 MiB

func imageExtForMIME(mimeType string) (string, bool) {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch base {
	case "image/png":
		return ".png", true
	case "image/jpeg", "image/jpg":
		return ".jpg", true
	case "image/webp":
		return ".webp", true
	case "image/gif":
		return ".gif", true
	case "image/svg+xml":
		return ".svg", true
	case "image/avif":
		return ".avif", true
	case "image/bmp":
		return ".bmp", true
	case "image/x-icon", "image/vnd.microsoft.icon":
		return ".ico", true
	default:
		return "", false
	}
}

func (s *Service) downloadImageFromPublicURL(ctx context.Context, rawURL string) ([]byte, string, string, error) {
	parsed, err := s.validatePublicWebURL(rawURL)
	if err != nil {
		return nil, "", "", err
	}
	var transport http.RoundTripper
	if s.WebHTTPClient != nil {
		transport = s.WebHTTPClient.Transport
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			_, verr := s.validatePublicWebURL(req.URL.String())
			return verr
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", "", err
	}
	req.Header.Set("User-Agent", "LMA-ImageFetch/1.0")
	req.Header.Set("Accept", "image/*,*/*;q=0.5")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", fmt.Errorf("download image: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", "", fmt.Errorf("download image failed with HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadImageBytes+1))
	if err != nil {
		return nil, "", "", fmt.Errorf("read image response: %w", err)
	}
	if len(data) == 0 {
		return nil, "", "", errors.New("downloaded image is empty")
	}
	if len(data) > maxDownloadImageBytes {
		return nil, "", "", fmt.Errorf("image exceeds maximum allowed size (%d MiB)", maxDownloadImageBytes>>20)
	}

	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	ext, ok := imageExtForMIME(ct)
	if !ok {
		detected := http.DetectContentType(data)
		ext, ok = imageExtForMIME(detected)
		if ok {
			ct = detected
		} else if strings.Contains(strings.ToLower(string(data[:min(len(data), 512)])), "<svg") {
			ct = "image/svg+xml"
			ext = ".svg"
			ok = true
		}
	}
	if !ok {
		return nil, "", "", fmt.Errorf("URL did not return a supported image (content-type: %q)", ct)
	}
	return data, strings.Split(ct, ";")[0], ext, nil
}

func (s *Service) runBuiltinWebFetch(ctx context.Context, args map[string]any) (string, error) {
	rawURL, _ := args["url"].(string)
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("url is required")
	}
	maxChars := 8000
	if rawMax, ok := args["max_chars"]; ok {
		switch v := rawMax.(type) {
		case float64:
			maxChars = int(v)
		case int:
			maxChars = v
		}
	}
	if maxChars < 500 {
		maxChars = 500
	}
	if maxChars > 16000 {
		maxChars = 16000
	}

	u, err := s.validatePublicWebURL(rawURL)
	if err != nil {
		return "", err
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var cli http.Client
	if s.WebHTTPClient != nil {
		cli = *s.WebHTTPClient
	} else {
		cli = http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				Proxy: nil,
			},
		}
	}
	cli.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		_, verr := s.validatePublicWebURL(req.URL.String())
		return verr
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LMA-BuiltinWebFetch/1.0)")
	req.Header.Set("Accept", "text/html,text/plain,application/json;q=0.9,*/*;q=0.5")

	resp, err := cli.Do(req)
	if err != nil {
		return "", fmt.Errorf("web fetch failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("web fetch returned HTTP %d", resp.StatusCode)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxWebResponseBytes))
	if err != nil {
		return "", fmt.Errorf("read web page: %w", err)
	}

	bodyStr := string(rawBytes)
	title := ""
	if m := reFetchTitle.FindStringSubmatch(bodyStr); len(m) > 1 {
		title = stripHTML(m[1])
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	text := bodyStr
	if strings.Contains(ct, "html") || strings.Contains(strings.ToLower(bodyStr[:min(len(bodyStr), 512)]), "<html") {
		text = stripHTML(reFetchScript.ReplaceAllString(bodyStr, " "))
	} else {
		text = strings.TrimSpace(bodyStr)
	}

	truncated := false
	if len(text) > maxChars {
		text = text[:maxChars]
		truncated = true
	}

	var b strings.Builder
	if title != "" {
		fmt.Fprintf(&b, "Title: %s\n", title)
	}
	fmt.Fprintf(&b, "URL: %s\n\n%s", resp.Request.URL.String(), text)
	if truncated {
		b.WriteString("\n\n...(truncated)")
	}
	return b.String(), nil
}

func (s *Service) runBuiltinCurrentTime(bctx builtinToolContext, args map[string]any) (string, error) {
	tzName, _ := args["timezone"].(string)
	tzName = strings.TrimSpace(tzName)
	if tzName == "" {
		tzName = strings.TrimSpace(bctx.userTimezone)
	}
	loc := time.UTC
	if tzName != "" && !strings.EqualFold(tzName, "UTC") {
		loaded, err := time.LoadLocation(tzName)
		if err != nil {
			// If an explicit model-supplied timezone was invalid, surface the error;
			// if the user's default timezone was invalid, fall back safely to UTC.
			if rawArg, _ := args["timezone"].(string); strings.TrimSpace(rawArg) != "" {
				return "", fmt.Errorf("invalid timezone %q: %w", tzName, err)
			}
		} else {
			loc = loaded
		}
	}
	now := time.Now().In(loc)
	return fmt.Sprintf(
		"Current time (%s): %s (%s)\nISO-8601: %s\nUTC: %s\nUnix: %d",
		loc.String(),
		now.Format("2006-01-02 15:04:05 MST"),
		now.Weekday().String(),
		now.Format(time.RFC3339),
		now.UTC().Format(time.RFC3339),
		now.Unix(),
	), nil
}

func (s *Service) runBuiltinChatSearch(ctx context.Context, bctx builtinToolContext, args map[string]any) (string, error) {
	if bctx.unsaved || bctx.backend == nil {
		return "Chat search is unavailable while running in unsaved offline browser-session mode.", nil
	}
	query, _ := args["query"].(string)
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("query is required")
	}
	limit := 5
	if rawLim, ok := args["limit"]; ok {
		switch v := rawLim.(type) {
		case float64:
			limit = int(v)
		case int:
			limit = v
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 15 {
		limit = 15
	}

	hits, err := bctx.backend.SearchMessages(ctx, datastore.SearchQuery{
		ProjectID: bctx.projectID,
		Query:     query,
		Limit:     limit,
	})
	if err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No prior chat messages in this project matched %q.", query), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Found %d matching prior chat message(s) for %q:\n\n", len(hits), query)
	for i, h := range hits {
		title := h.ConversationTitle
		if title == "" {
			title = h.ConversationID
		}
		fmt.Fprintf(&b, "%d. [%s] (%s)\n   %s\n\n", i+1, title, h.CreatedAt.UTC().Format("2006-01-02"), strings.TrimSpace(h.Snippet))
	}
	return strings.TrimSpace(b.String()), nil
}

func (s *Service) runBuiltinMemorySearch(ctx context.Context, bctx builtinToolContext, args map[string]any) (string, error) {
	if bctx.unsaved || bctx.backend == nil {
		return "Memory search is unavailable while running in unsaved offline browser-session mode.", nil
	}
	query, _ := args["query"].(string)
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("query is required")
	}
	limit := 5
	if rawLim, ok := args["limit"]; ok {
		switch v := rawLim.(type) {
		case float64:
			limit = int(v)
		case int:
			limit = v
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 15 {
		limit = 15
	}

	mems, err := bctx.backend.SearchMemories(ctx, bctx.projectID, query, limit)
	if err != nil {
		return "", err
	}
	if len(mems) == 0 {
		return fmt.Sprintf("No saved project memories matched %q.", query), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Found %d saved project memor(ies) for %q:\n\n", len(mems), query)
	for i, m := range mems {
		fmt.Fprintf(&b, "%d. %s (updated %s)\n", i+1, strings.TrimSpace(m.Content), m.UpdatedAt.UTC().Format("2006-01-02"))
	}
	return strings.TrimSpace(b.String()), nil
}

func stripHTML(s string) string {
	noTags := reHTMLTags.ReplaceAllString(s, " ")
	unescaped := html.UnescapeString(noTags)
	return strings.TrimSpace(reWhitespace.ReplaceAllString(unescaped, " "))
}

// --- Optional Web Link Previews (GET /v1/chat/link-preview?url=...) ---

type LinkPreview struct {
	URL         string `json:"url"`
	Domain      string `json:"domain"`
	SiteName    string `json:"site_name,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Image       string `json:"image,omitempty"`
}

type cachedLinkPreview struct {
	preview   LinkPreview
	expiresAt time.Time
}

var (
	linkPreviewCacheMu sync.Mutex
	linkPreviewCache   = make(map[string]cachedLinkPreview)

	reMetaTag  = regexp.MustCompile(`(?is)<meta\s+[^>]+>`)
	reMetaAttr = regexp.MustCompile(`(?is)([a-zA-Z0-9:_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

func extractLinkPreviewMeta(finalURL *url.URL, body string) LinkPreview {
	lp := LinkPreview{
		URL:      finalURL.String(),
		Domain:   finalURL.Hostname(),
		SiteName: finalURL.Hostname(),
	}
	meta := make(map[string]string)
	for _, tag := range reMetaTag.FindAllString(body, 64) {
		attrs := make(map[string]string)
		for _, m := range reMetaAttr.FindAllStringSubmatch(tag, -1) {
			k := strings.ToLower(strings.TrimSpace(m[1]))
			v := m[2]
			if v == "" {
				v = m[3]
			}
			attrs[k] = html.UnescapeString(strings.TrimSpace(v))
		}
		key := strings.ToLower(attrs["property"])
		if key == "" {
			key = strings.ToLower(attrs["name"])
		}
		if key != "" && attrs["content"] != "" {
			if _, exists := meta[key]; !exists {
				meta[key] = attrs["content"]
			}
		}
	}

	lp.Title = firstNonEmpty(meta["og:title"], meta["twitter:title"])
	if lp.Title == "" {
		if m := reFetchTitle.FindStringSubmatch(body); len(m) > 1 {
			lp.Title = stripHTML(m[1])
		}
	}
	lp.Description = firstNonEmpty(meta["og:description"], meta["twitter:description"], meta["description"])
	if sn := meta["og:site_name"]; sn != "" {
		lp.SiteName = sn
	}
	if rawImg := firstNonEmpty(meta["og:image"], meta["twitter:image"]); rawImg != "" {
		if imgURL, err := finalURL.Parse(rawImg); err == nil && (imgURL.Scheme == "https" || imgURL.Scheme == "http") {
			lp.Image = imgURL.String()
		}
	}
	if len(lp.Title) > 180 {
		lp.Title = lp.Title[:180] + "…"
	}
	if len(lp.Description) > 260 {
		lp.Description = lp.Description[:260] + "…"
	}
	return lp
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// FetchLinkPreview safely fetches OpenGraph/HTML metadata for a public http(s) URL
// with SSRF/private-IP blocking and a short in-memory cache.
func (s *Service) FetchLinkPreview(ctx context.Context, rawURL string) (LinkPreview, error) {
	u, err := s.validatePublicWebURL(rawURL)
	if err != nil {
		return LinkPreview{}, err
	}
	cacheKey := u.String()

	linkPreviewCacheMu.Lock()
	if ent, ok := linkPreviewCache[cacheKey]; ok && time.Now().Before(ent.expiresAt) {
		linkPreviewCacheMu.Unlock()
		return ent.preview, nil
	}
	linkPreviewCacheMu.Unlock()

	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	var cli http.Client
	if s.WebHTTPClient != nil {
		cli = *s.WebHTTPClient
	} else {
		cli = http.Client{
			Timeout:   6 * time.Second,
			Transport: &http.Transport{Proxy: nil},
		}
	}
	cli.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		_, verr := s.validatePublicWebURL(req.URL.String())
		return verr
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return LinkPreview{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LMA-LinkPreview/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")

	resp, err := cli.Do(req)
	if err != nil {
		return LinkPreview{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return LinkPreview{}, fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return LinkPreview{}, err
	}
	lp := extractLinkPreviewMeta(resp.Request.URL, string(raw))

	linkPreviewCacheMu.Lock()
	if len(linkPreviewCache) > 256 {
		now := time.Now()
		for k, v := range linkPreviewCache {
			if now.After(v.expiresAt) {
				delete(linkPreviewCache, k)
			}
		}
	}
	linkPreviewCache[cacheKey] = cachedLinkPreview{
		preview:   lp,
		expiresAt: time.Now().Add(15 * time.Minute),
	}
	linkPreviewCacheMu.Unlock()

	return lp, nil
}

// HandleLinkPreview serves GET /v1/chat/link-preview?url=...
func (s *Service) HandleLinkPreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireBrowserUser(w, r); !ok {
		return
	}
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "url query parameter is required")
		return
	}
	lp, err := s.FetchLinkPreview(r.Context(), rawURL)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "preview_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, lp)
}
