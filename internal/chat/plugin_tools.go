package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/google/uuid"
)

const (
	PluginServerID         = "lma_plugins"
	ToolPluginSearchStore  = "lma_plugins__search_store"
	ToolPluginDraft        = "lma_plugins__draft"
	maxPluginSearchResults = 10
	maxEphemeralSkills     = 5
	maxDraftYAMLBytes      = 64 << 10
)

// PluginStoreItem is a store catalog entry returned by lma_plugins__search_store
// and emitted to the chat UI as an interactive suggestion card.
type PluginStoreItem struct {
	ID             string   `json:"id"`
	Slug           string   `json:"slug"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Kind           string   `json:"kind"` // skill | command | mcp
	Tags           []string `json:"tags"`
	Capabilities   []string `json:"capabilities,omitempty"`
	YAMLManifest   string   `json:"yaml_manifest,omitempty"`
	ManifestSHA256 string   `json:"manifest_sha256,omitempty"`
	AuthorUsername string   `json:"author_username,omitempty"`
	TrustTier      string   `json:"trust_tier"` // official | verified | community
	InstallCount   int      `json:"install_count"`
	Installed      bool     `json:"installed"`
	InstalledWhere string   `json:"installed_where,omitempty"`
	ExamplePrompts []string `json:"example_prompts,omitempty"`
	Dependencies   []string `json:"dependencies,omitempty"`
}

// PluginStoreProvider supplies read-only access to the LMA Plugin Store for chat discovery.
type PluginStoreProvider interface {
	SearchPlugins(ctx context.Context, query, kind, tag string, limit int) ([]PluginStoreItem, error)
}

// EphemeralSkill is a session-scoped drafted skill attached to a chat turn for
// live testing without persisting to the user's saved skills.
type EphemeralSkill struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
}

// PluginDraftParamPreview describes one parameter for the in-chat sandbox tester UI.
type PluginDraftParamPreview struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     string   `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
}

// PluginDraftToolPreview describes one tool in a drafted command plugin.
type PluginDraftToolPreview struct {
	Name                string                    `json:"name"`
	Description         string                    `json:"description"`
	Command             string                    `json:"command"`
	ExecutionTarget     string                    `json:"execution_target"`
	SandboxImage        string                    `json:"sandbox_image,omitempty"`
	SandboxNetwork      bool                      `json:"sandbox_network,omitempty"`
	ReadOnly            bool                      `json:"read_only,omitempty"`
	RequireConfirmation bool                      `json:"require_confirmation,omitempty"`
	Parameters          []PluginDraftParamPreview `json:"parameters,omitempty"`
}

// PluginDraftPayload is emitted via SSE (`plugin_draft`) so the UI can render an
// interactive Draft Card with validation results, download, and ephemeral testing.
type PluginDraftPayload struct {
	Slug           string                   `json:"slug"`
	Name           string                   `json:"name"`
	Description    string                   `json:"description"`
	Kind           string                   `json:"kind"` // skill | command | mcp
	Tags           []string                 `json:"tags,omitempty"`
	YAMLManifest   string                   `json:"yaml_manifest"`
	Verification   plugins.VerifyReport     `json:"verification"`
	RiskLevel      string                   `json:"risk_level"` // low | medium | high
	TestMode       string                   `json:"test_mode"`  // ephemeral_skill | sandbox_command | download_only
	Warnings       []string                 `json:"warnings,omitempty"`
	Instructions   string                   `json:"instructions,omitempty"`
	Tools          []PluginDraftToolPreview `json:"tools,omitempty"`
	ExamplePrompts []string                 `json:"example_prompts,omitempty"`
	TestToolName   string                   `json:"test_tool_name,omitempty"`
	TestArgs       map[string]any           `json:"test_args,omitempty"`
}

// pluginToolEvent is an optional structured SSE event emitted after a plugin tool runs.
type pluginToolEvent struct {
	Event   string
	Payload map[string]any
}

func registerPluginTools(
	ollamaTools []map[string]any,
	toolMap map[string]allowedToolSpec,
	deniedTools map[string]bool,
	hasStore bool,
) ([]map[string]any, map[string]allowedToolSpec, bool) {
	if toolMap == nil {
		toolMap = make(map[string]allowedToolSpec)
	}
	registered := false

	if hasStore && !deniedTools[ToolPluginSearchStore] {
		toolMap[ToolPluginSearchStore] = allowedToolSpec{
			ServerID: PluginServerID,
			ToolName: "search_store",
			Policy:   "allow",
		}
		ollamaTools = append(ollamaTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ToolPluginSearchStore,
				"description": "Search the Local Model Anywhere Plugin Store for existing skills, command plugins, or MCP servers that could help the user. Read-only: shows an inline suggestion card so the user can review and click Install without leaving chat.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{
							"type":        "string",
							"description": "Keywords describing the capability or integration needed (e.g. 'kubernetes', 'slides', 'postgres', 'gpu').",
						},
						"kind": map[string]any{
							"type":        "string",
							"enum":        []string{"", "skill", "command", "mcp"},
							"description": "Optional filter by plugin kind.",
						},
						"tag": map[string]any{
							"type":        "string",
							"description": "Optional tag filter (e.g. 'readonly', 'homelab', 'dev').",
						},
						"limit": map[string]any{
							"type":        "integer",
							"description": "Maximum results to return (default 6, max 10).",
						},
					},
				},
			},
		})
		registered = true
	}

	if !deniedTools[ToolPluginDraft] {
		toolMap[ToolPluginDraft] = allowedToolSpec{
			ServerID: PluginServerID,
			ToolName: "draft",
			Policy:   "allow",
		}
		ollamaTools = append(ollamaTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        ToolPluginDraft,
				"description": "Draft and validate a custom LMA plugin or skill YAML manifest so the user can inspect, download, or test it directly in chat without leaving. Never executes host code or installs automatically. Prefer `kind: skill` for prompt/workflow guidance, or `kind: command` with `execution_target: sandbox` and `sandbox_network: false` for safe in-chat sandbox testing.",
				"parameters": map[string]any{
					"type":     "object",
					"required": []string{"slug", "description", "yaml_manifest"},
					"properties": map[string]any{
						"slug": map[string]any{
							"type":        "string",
							"description": "Lowercase slug (3-64 chars, letters, digits, hyphens, e.g. 'csv-inspector').",
						},
						"name": map[string]any{
							"type":        "string",
							"description": "Human-readable display name.",
						},
						"description": map[string]any{
							"type":        "string",
							"description": "Short description of what the plugin does (at least 8 chars).",
						},
						"yaml_manifest": map[string]any{
							"type":        "string",
							"description": "Complete LMA plugin YAML manifest (version: 1, id, name, description, kind: skill|command|mcp, plus kind-specific fields). Do not invoke shells (sh/bash) directly in command plugins; use direct binaries with typed parameters and execution_target: sandbox when possible.",
						},
						"tags": map[string]any{
							"type":        "array",
							"items":       map[string]any{"type": "string"},
							"description": "Optional lowercase tags.",
						},
						"test_tool_name": map[string]any{
							"type":        "string",
							"description": "For sandboxed command plugins, optional tool name to pre-select in the in-chat tester.",
						},
						"test_args": map[string]any{
							"type":        "object",
							"description": "Optional sample arguments to pre-fill in the in-chat sandbox tester.",
						},
					},
				},
			},
		})
		registered = true
	}

	return ollamaTools, toolMap, registered
}

// sanitizeEphemeralSkills enforces bounded count and instruction sizes for session-scoped skill testing.
func sanitizeEphemeralSkills(raw []EphemeralSkill) []EphemeralSkill {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]EphemeralSkill, 0, len(raw))
	for _, sk := range raw {
		slug := strings.ToLower(strings.TrimSpace(sk.Slug))
		inst := strings.TrimSpace(sk.Instructions)
		if slug == "" || inst == "" || seen[slug] {
			continue
		}
		if len(inst) > plugins.MaxSkillInstructionsBytes {
			inst = inst[:plugins.MaxSkillInstructionsBytes]
		}
		name := strings.TrimSpace(sk.Name)
		if name == "" {
			name = slug
		}
		desc := strings.TrimSpace(sk.Description)
		if desc == "" {
			desc = "Ephemeral test skill"
		}
		seen[slug] = true
		out = append(out, EphemeralSkill{
			Slug:         slug,
			Name:         name,
			Description:  desc,
			Instructions: inst,
		})
		if len(out) >= maxEphemeralSkills {
			break
		}
	}
	return out
}

// AnalyzePluginDraft validates a drafted plugin manifest and computes risk level,
// safety warnings, and allowed in-chat test mode.
func AnalyzePluginDraft(slug, name, description, rawYAML string, tags []string, testToolName string, testArgs map[string]any) PluginDraftPayload {
	cleanSlug := strings.ToLower(strings.TrimSpace(slug))
	cleanName := strings.TrimSpace(name)
	cleanDesc := strings.TrimSpace(description)

	if len(rawYAML) > maxDraftYAMLBytes {
		return PluginDraftPayload{
			Slug:         cleanSlug,
			Name:         cleanName,
			Description:  cleanDesc,
			YAMLManifest: rawYAML[:maxDraftYAMLBytes],
			Verification: plugins.VerifyReport{
				OK: false,
				Checks: []plugins.VerifyCheck{{
					Name:    "Manifest size",
					Passed:  false,
					Message: fmt.Sprintf("Manifest exceeds maximum size (%d bytes)", maxDraftYAMLBytes),
				}},
			},
			RiskLevel: "high",
			TestMode:  "download_only",
		}
	}

	report := plugins.VerifyManifest(cleanSlug, cleanDesc, rawYAML)
	payload := PluginDraftPayload{
		Slug:         cleanSlug,
		Name:         cleanName,
		Description:  cleanDesc,
		Kind:         report.Kind,
		Tags:         plugins.NormalizeTags(tags),
		YAMLManifest: rawYAML,
		Verification: report,
		RiskLevel:    "high",
		TestMode:     "download_only",
		TestToolName: strings.TrimSpace(testToolName),
		TestArgs:     testArgs,
	}

	parsed, err := plugins.ParseYAML(rawYAML)
	if err != nil {
		return payload
	}
	if payload.Name == "" {
		payload.Name = parsed.DisplayName()
	}
	if payload.Description == "" {
		payload.Description = parsed.Description
	}
	payload.Kind = strings.ToLower(strings.TrimSpace(parsed.Kind))
	payload.ExamplePrompts = parsed.ExamplePrompts

	switch payload.Kind {
	case "skill":
		payload.RiskLevel = "low"
		payload.Instructions = parsed.Instructions
		if report.OK {
			payload.TestMode = "ephemeral_skill"
		}
	case "command":
		allSandbox := len(parsed.Tools) > 0
		anyNetwork := false
		anyUnconfirmedWrite := false
		for _, t := range parsed.Tools {
			target := strings.ToLower(strings.TrimSpace(t.ExecutionTarget))
			if target == "" {
				target = "host"
			}
			if target != "sandbox" {
				allSandbox = false
			}
			if t.SandboxNetwork {
				anyNetwork = true
			}
			if !t.ReadOnly && !t.RequireConfirmation {
				anyUnconfirmedWrite = true
			}
			params := make([]PluginDraftParamPreview, 0, len(t.Parameters))
			for pname, pspec := range t.Parameters {
				params = append(params, PluginDraftParamPreview{
					Name:        pname,
					Type:        pspec.Type,
					Description: pspec.Description,
					Required:    pspec.Required,
					Default:     pspec.Default,
					Enum:        pspec.Enum,
				})
			}
			payload.Tools = append(payload.Tools, PluginDraftToolPreview{
				Name:                t.Name,
				Description:         t.Description,
				Command:             t.Command,
				ExecutionTarget:     target,
				SandboxImage:        t.SandboxImage,
				SandboxNetwork:      t.SandboxNetwork,
				ReadOnly:            t.ReadOnly,
				RequireConfirmation: t.RequireConfirmation,
				Parameters:          params,
			})
		}
		if allSandbox {
			if anyNetwork {
				payload.RiskLevel = "medium"
				payload.Warnings = append(payload.Warnings, "Manifest requests sandbox_network: true; in-chat ephemeral tests always run offline (--network=none).")
			} else {
				payload.RiskLevel = "medium"
			}
			if report.OK {
				payload.TestMode = "sandbox_command"
			}
		} else {
			payload.RiskLevel = "high"
			payload.TestMode = "download_only"
			payload.Warnings = append(payload.Warnings, "Uses host execution (not sandboxed). Inspect command, args, and env carefully before installing on a connector.")
		}
		if anyUnconfirmedWrite {
			payload.Warnings = append(payload.Warnings, "One or more non-read-only tools do not set require_confirmation: true.")
		}
	case "mcp":
		payload.RiskLevel = "high"
		payload.TestMode = "download_only"
		payload.Warnings = append(payload.Warnings, "External MCP servers execute outside the chat sandbox. Download the YAML and review command/URL/env before installing.")
	}

	return payload
}

func (s *Service) invokePluginTool(
	ctx context.Context,
	userID string,
	userSkills []SkillSummary,
	spec allowedToolSpec,
	args map[string]any,
) (string, *pluginToolEvent, bool, error) {
	if spec.ServerID != PluginServerID {
		return "", nil, false, nil
	}

	switch spec.ToolName {
	case "search_store":
		if s.PluginStore == nil {
			return "The LMA Plugin Store is not enabled on this server.", nil, true, nil
		}
		query, _ := args["query"].(string)
		kind, _ := args["kind"].(string)
		tag, _ := args["tag"].(string)
		limit := 6
		if rawLim, ok := args["limit"].(float64); ok && int(rawLim) > 0 {
			limit = int(rawLim)
		}
		if limit > maxPluginSearchResults {
			limit = maxPluginSearchResults
		}
		items, err := s.PluginStore.SearchPlugins(ctx, strings.TrimSpace(query), strings.TrimSpace(kind), strings.TrimSpace(tag), limit)
		if err != nil {
			return "", nil, true, err
		}

		// Annotate installed status from user's skills and owned online connectors.
		installedSkills := make(map[string]bool, len(userSkills))
		for _, sk := range userSkills {
			installedSkills[strings.ToLower(sk.Slug)] = true
		}
		installedOnConn := make(map[string]string)
		if s.Connectors.DB != nil && userID != "" {
			if conns, cerr := s.Connectors.ListByOwner(ctx, userID); cerr == nil {
				for _, c := range conns {
					if c.Capabilities.Plugins == nil {
						continue
					}
					for _, inst := range c.Capabilities.Plugins.Installed {
						if inst.Enabled {
							installedOnConn[strings.ToLower(inst.ID)] = c.DeviceName
						}
					}
				}
			}
		}
		for i := range items {
			slugKey := strings.ToLower(items[i].Slug)
			if items[i].Kind == "skill" && installedSkills[slugKey] {
				items[i].Installed = true
				items[i].InstalledWhere = "account"
			} else if dev, ok := installedOnConn[slugKey]; ok {
				items[i].Installed = true
				items[i].InstalledWhere = dev
			}
			// Parse YAML for example_prompts and dependency names (best-effort).
			if items[i].YAMLManifest != "" {
				if parsed, perr := plugins.ParseYAML(items[i].YAMLManifest); perr == nil {
					items[i].ExamplePrompts = parsed.ExamplePrompts
					for _, dep := range parsed.Dependencies {
						items[i].Dependencies = append(items[i].Dependencies, dep.Name)
					}
				}
			}
		}

		if len(items) == 0 {
			return fmt.Sprintf("No plugins found in the LMA Plugin Store matching query=%q kind=%q tag=%q. You may offer to draft a custom plugin with `lma_plugins__draft`.", query, kind, tag), nil, true, nil
		}

		ev := &pluginToolEvent{
			Event: "plugin_suggestions",
			Payload: map[string]any{
				"query":   strings.TrimSpace(query),
				"plugins": items,
			},
		}

		var sb strings.Builder
		fmt.Fprintf(&sb, "Found %d plugin(s) in the LMA Plugin Store (rendered as an inline suggestion card for the user to review and click Install — do NOT claim you installed them):\n", len(items))
		for _, it := range items {
			status := "not installed"
			if it.Installed {
				status = "already installed (" + it.InstalledWhere + ")"
			}
			fmt.Fprintf(&sb, "- %s (`%s`, kind=%s, trust=%s, %s): %s\n", it.Name, it.Slug, it.Kind, it.TrustTier, status, it.Description)
		}
		return sb.String(), ev, true, nil

	case "draft":
		slug, _ := args["slug"].(string)
		name, _ := args["name"].(string)
		description, _ := args["description"].(string)
		rawYAML, _ := args["yaml_manifest"].(string)
		tags := stringSliceArg(args, "tags")
		testTool, _ := args["test_tool_name"].(string)
		testArgs, _ := args["test_args"].(map[string]any)

		if strings.TrimSpace(rawYAML) == "" {
			return "", nil, true, errors.New("yaml_manifest is required")
		}

		draft := AnalyzePluginDraft(slug, name, description, rawYAML, tags, testTool, testArgs)
		ev := &pluginToolEvent{
			Event: "plugin_draft",
			Payload: map[string]any{
				"draft": draft,
			},
		}

		var sb strings.Builder
		if draft.Verification.OK {
			fmt.Fprintf(&sb, "Draft plugin %q (%s, kind=%s, risk=%s, test_mode=%s) passed automated validation. It is a draft; it has NOT been installed or saved to My Skills. The chat UI displays an interactive Draft Card.\n",
				draft.Name, draft.Slug, draft.Kind, draft.RiskLevel, draft.TestMode)
			switch draft.TestMode {
			case "ephemeral_skill":
				sb.WriteString("The user can click 'Test in this chat' to try this skill immediately in the current session, download the YAML, or save it to My Skills.\n")
			case "sandbox_command":
				sb.WriteString("The user can click 'Test in Sandbox' on the card to run an offline Docker test, or download the YAML.\n")
			default:
				sb.WriteString("The user can review and download the YAML manifest from the card.\n")
			}
		} else {
			fmt.Fprintf(&sb, "Draft plugin %q failed validation. Fix the issues below and call `lma_plugins__draft` again:\n", draft.Slug)
			for _, chk := range draft.Verification.Checks {
				if !chk.Passed {
					fmt.Fprintf(&sb, "- FAILED [%s]: %s\n", chk.Name, chk.Message)
				}
			}
		}
		if len(draft.Warnings) > 0 {
			sb.WriteString("Warnings:\n")
			for _, w := range draft.Warnings {
				sb.WriteString("- " + w + "\n")
			}
		}
		return sb.String(), ev, true, nil

	default:
		return "", nil, true, fmt.Errorf("unknown plugin tool %q", spec.ToolName)
	}
}

// HandleTestPluginDraft handles POST /v1/chat/plugins/test-draft.
// It allows an authenticated user to test a drafted `kind: command` plugin whose
// tool has `execution_target: "sandbox"` inside an offline ephemeral Docker container.
// Host commands and MCP plugins are strictly rejected.
func (s *Service) HandleTestPluginDraft(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	if s.Files == nil {
		writeErr(w, http.StatusServiceUnavailable, "sandbox_unavailable", "sandbox execution service is not configured")
		return
	}

	var req struct {
		ConnectorID  string         `json:"connector_id"`
		YAMLManifest string         `json:"yaml_manifest"`
		ToolName     string         `json:"tool_name"`
		Args         map[string]any `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json", "invalid request body")
		return
	}
	req.ConnectorID = strings.TrimSpace(req.ConnectorID)
	req.ToolName = strings.TrimSpace(req.ToolName)
	if req.ConnectorID == "" || strings.TrimSpace(req.YAMLManifest) == "" || req.ToolName == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request", "connector_id, yaml_manifest, and tool_name are required")
		return
	}
	if len(req.YAMLManifest) > maxDraftYAMLBytes {
		writeErr(w, http.StatusBadRequest, "manifest_too_large", "manifest exceeds maximum size")
		return
	}

	p, err := plugins.ParseYAML(req.YAMLManifest)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_manifest", err.Error())
		return
	}
	report := plugins.VerifyManifest(strings.ToLower(p.ID), p.Description, req.YAMLManifest)
	if !report.OK {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":        "draft failed manifest verification",
			"verification": report,
		})
		return
	}
	if !strings.EqualFold(strings.TrimSpace(p.Kind), "command") {
		writeErr(w, http.StatusBadRequest, "unsupported_kind", "only kind: command plugins with execution_target: sandbox can be sandbox-tested")
		return
	}

	var targetTool *plugins.CommandToolSpec
	for i := range p.Tools {
		if p.Tools[i].Name == req.ToolName {
			targetTool = &p.Tools[i]
			break
		}
	}
	if targetTool == nil {
		writeErr(w, http.StatusBadRequest, "tool_not_found", fmt.Sprintf("tool %q not found in manifest", req.ToolName))
		return
	}
	if !strings.EqualFold(strings.TrimSpace(targetTool.ExecutionTarget), "sandbox") {
		writeErr(w, http.StatusForbidden, "sandbox_required", "ephemeral chat testing only permits tools with execution_target: sandbox")
		return
	}

	renderedArgs, err := plugins.RenderCommandToolArgs(*targetTool, req.Args)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_args", err.Error())
		return
	}

	img := strings.TrimSpace(targetTool.SandboxImage)
	if img == "" {
		img = "alpine:3.20"
	}
	cmd := append([]string{targetTool.Command}, renderedArgs...)

	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	execRes, err := s.Files.ExecuteForTool(r.Context(), actor, req.ConnectorID, files.ExecuteRequest{
		ApprovalToken: "plugin-draft-test-" + uuid.NewString(),
		Image:         img,
		Command:       cmd,
		AllowNetwork:  false, // Ephemeral draft tests ALWAYS run offline.
		Actor: files.ActorContext{
			UserID:      userID,
			ConnectorID: req.ConnectorID,
			ToolName:    "lma_plugins__test_draft:" + targetTool.Name,
		},
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "sandbox_exec_failed", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          execRes.ExitCode == 0 && !execRes.TimedOut,
		"job_id":      execRes.JobID,
		"image":       img,
		"command":     cmd,
		"exit_code":   execRes.ExitCode,
		"duration_ms": execRes.DurationMs,
		"timed_out":   execRes.TimedOut,
		"stdout":      execRes.Stdout,
		"stderr":      execRes.Stderr,
	})
}
