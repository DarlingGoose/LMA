package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/opencode"
)

const (
	OpenCodeServerID       = "lma_opencode"
	ToolOpenCodeListFiles  = "lma_opencode__list_files"
	ToolOpenCodeReadFile   = "lma_opencode__read_file"
	ToolOpenCodeSearch     = "lma_opencode__search_files"
	ToolOpenCodePropose    = "lma_opencode__propose_edit"
	ToolOpenCodeRunCmd     = "lma_opencode__run_command"
	ToolOpenCodeRequestCmd = "lma_opencode__request_command"
)

type openCodeSessionRef struct {
	ConnectorID string `json:"connector_id"`
	SessionID   string `json:"session_id"`
	RepoLabel   string `json:"repo_label,omitempty"`
}

type openCodeContextCacheEntry struct {
	text      string
	expiresAt time.Time
}

var openCodeContextCache struct {
	mu      sync.Mutex
	entries map[string]openCodeContextCacheEntry
}

func (s *Service) buildOpenCodeProjectContext(ctx context.Context, actor authz.Principal, ref openCodeSessionRef) string {
	if s.OpenCode == nil || strings.TrimSpace(ref.ConnectorID) == "" || strings.TrimSpace(ref.SessionID) == "" {
		return ""
	}
	cacheKey := actor.UserID + "|" + ref.ConnectorID + "|" + ref.SessionID
	now := time.Now()
	openCodeContextCache.mu.Lock()
	if entry, ok := openCodeContextCache.entries[cacheKey]; ok && now.Before(entry.expiresAt) {
		openCodeContextCache.mu.Unlock()
		return entry.text
	}
	openCodeContextCache.mu.Unlock()

	snapCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	listResp, err := s.OpenCode.InvokeRPC(snapCtx, actor, ref.ConnectorID, opencode.RPCRequest{
		Op:        "list_files",
		SessionID: ref.SessionID,
	})
	if err != nil || len(listResp.Files) == 0 {
		return ""
	}

	topDirs := map[string]int{}
	topFiles := make([]string, 0, 32)
	fileSet := map[string]string{} // lowercase relpath -> actual relpath
	for _, f := range listResp.Files {
		norm := strings.TrimPrefix(strings.TrimSpace(f), "./")
		if norm == "" {
			continue
		}
		fileSet[strings.ToLower(norm)] = norm
		if idx := strings.IndexByte(norm, '/'); idx > 0 {
			topDirs[norm[:idx]]++
		} else {
			topFiles = append(topFiles, norm)
		}
	}
	sort.Strings(topFiles)
	dirNames := make([]string, 0, len(topDirs))
	for d := range topDirs {
		dirNames = append(dirNames, d)
	}
	sort.Strings(dirNames)

	var sb strings.Builder
	sb.WriteString("Repository snapshot (auto-loaded from the active OpenCode session):\n")
	if len(dirNames) > 0 {
		if len(dirNames) > 20 {
			dirNames = dirNames[:20]
		}
		dirParts := make([]string, 0, len(dirNames))
		for _, d := range dirNames {
			dirParts = append(dirParts, fmt.Sprintf("%s/ (%d)", d, topDirs[d]))
		}
		sb.WriteString("- Top-level directories: " + strings.Join(dirParts, ", ") + "\n")
	}
	if len(topFiles) > 0 {
		shown := topFiles
		if len(shown) > 25 {
			shown = shown[:25]
		}
		sb.WriteString("- Top-level files: " + strings.Join(shown, ", ") + "\n")
	}
	sb.WriteString(fmt.Sprintf("- Total non-ignored files indexed: %d\n", len(listResp.Files)))

	// Read a small bounded set of high-signal overview/manifest files so the agent
	// immediately understands what the project is and how it builds/deploys.
	candidates := []struct {
		names    []string
		maxChars int
	}{
		{names: []string{"agents.md", "claude.md"}, maxChars: 1200},
		{names: []string{"readme.md", "readme.txt", "readme"}, maxChars: 1400},
		{names: []string{"go.mod", "package.json", "pyproject.toml", "cargo.toml", "makefile", "docker-compose.yml", "docker-compose.yaml"}, maxChars: 900},
	}
	const totalSnippetBudget = 3600
	usedBudget := 0
	for _, group := range candidates {
		if usedBudget >= totalSnippetBudget {
			break
		}
		for _, candidate := range group.names {
			actual, ok := fileSet[candidate]
			if !ok {
				continue
			}
			readResp, rerr := s.OpenCode.InvokeRPC(snapCtx, actor, ref.ConnectorID, opencode.RPCRequest{
				Op:        "read_file",
				SessionID: ref.SessionID,
				RelPath:   actual,
			})
			if rerr != nil {
				continue
			}
			content := strings.TrimSpace(readResp.Content)
			if content == "" {
				continue
			}
			limit := group.maxChars
			if remaining := totalSnippetBudget - usedBudget; remaining < limit {
				limit = remaining
			}
			if len(content) > limit {
				content = content[:limit] + "\n...[truncated]"
			}
			usedBudget += len(content)
			sb.WriteString(fmt.Sprintf("\n--- %s ---\n%s\n", path.Clean(actual), content))
			break
		}
	}

	result := strings.TrimSpace(sb.String())
	openCodeContextCache.mu.Lock()
	if openCodeContextCache.entries == nil {
		openCodeContextCache.entries = make(map[string]openCodeContextCacheEntry)
	}
	openCodeContextCache.entries[cacheKey] = openCodeContextCacheEntry{
		text:      result,
		expiresAt: now.Add(60 * time.Second),
	}
	openCodeContextCache.mu.Unlock()
	return result
}

func formatOpenCodeSystemPrompt(ref openCodeSessionRef, projectSnapshot string) string {
	label := strings.TrimSpace(ref.RepoLabel)
	if label == "" {
		label = "configured repository"
	}
	base := fmt.Sprintf(
		"You are acting as a remote coding agent connected to an isolated OpenCode session for repository %q (session %s). "+
			"You have direct access to `lma_opencode__list_files`, `lma_opencode__search_files` (grep/regex with optional path and file_glob filters), and `lma_opencode__read_file` to inspect the codebase. "+
			"Before changing code, locate and read the relevant existing files. Update those files in place; create a new file only when the requested feature needs one. Reuse established names and directories instead of generating numbered or random script files. "+
			"When you want to edit or create a file, call `lma_opencode__propose_edit` with the complete updated file content — this stages a reviewable diff for the user to approve and apply. "+
			"When you want to run tests, builds, scripts, or shell commands in the sandbox, call `lma_opencode__run_command` with an executable and separate arguments (e.g. command \"go\", args [\"test\", \"./...\"] or command \"ls\", args [\"-la\"]). Check the command against the repository and use a shell only when a pipeline or shell expansion is actually needed. LMA will prompt the user to approve the command inline and return its output directly to you. "+
			"Never claim an edit is applied until the user applies the diff.",
		label, ref.SessionID,
	)
	if strings.TrimSpace(projectSnapshot) != "" {
		return base + "\n\n" + strings.TrimSpace(projectSnapshot)
	}
	return base
}

func registerOpenCodeTools(tools []map[string]any, toolMap map[string]allowedToolSpec, ref openCodeSessionRef) ([]map[string]any, map[string]allowedToolSpec) {
	if strings.TrimSpace(ref.ConnectorID) == "" || strings.TrimSpace(ref.SessionID) == "" {
		return tools, toolMap
	}
	if toolMap == nil {
		toolMap = make(map[string]allowedToolSpec)
	}
	add := func(alias, toolName, policy, desc string, props map[string]any, required []string) {
		if _, exists := toolMap[alias]; exists {
			return
		}
		if policy == "" {
			policy = "allow"
		}
		toolMap[alias] = allowedToolSpec{
			ServerID:    OpenCodeServerID,
			ToolName:    toolName,
			ConnectorID: ref.ConnectorID,
			Policy:      policy,
		}
		params := map[string]any{
			"type":       "object",
			"properties": props,
		}
		if len(required) > 0 {
			params["required"] = required
		}
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        alias,
				"description": desc,
				"parameters":  params,
			},
		})
	}

	add(ToolOpenCodeListFiles, "list_files", "allow",
		"List non-ignored files in the active OpenCode repository. Supports optional subdirectory `path`, filename/path `pattern` filter (substring or glob like '*.sh'), `max_depth`, and `limit` (default 80) to keep context compact.",
		map[string]any{
			"path":      map[string]any{"type": "string", "description": "Optional relative subdirectory path (leave empty for repo root)."},
			"pattern":   map[string]any{"type": "string", "description": "Optional filename or path filter (case-insensitive substring or glob like '*.sh', '*update*', '*.yaml')."},
			"max_depth": map[string]any{"type": "integer", "description": "Optional max directory depth relative to path (e.g. 1 for top-level files only)."},
			"limit":     map[string]any{"type": "integer", "description": "Maximum number of file paths to return (default 80, max 200)."},
		},
		nil,
	)
	add(ToolOpenCodeReadFile, "read_file", "allow",
		"Read the contents of a file from the active OpenCode repository.",
		map[string]any{
			"rel_path": map[string]any{"type": "string", "description": "Relative path of the file inside the repository (e.g. 'cmd/root.go')."},
		},
		[]string{"rel_path"},
	)
	add(ToolOpenCodeSearch, "search_files", "allow",
		"Search (grep) across non-ignored text files in the active OpenCode repository. Supports substring or regular expression matching, plus optional subdirectory and filename glob filters.",
		map[string]any{
			"query":     map[string]any{"type": "string", "description": "Case-insensitive substring or regular expression to search for across repository files."},
			"path":      map[string]any{"type": "string", "description": "Optional relative subdirectory to restrict the search to (e.g. 'deploy' or 'internal/chat')."},
			"file_glob": map[string]any{"type": "string", "description": "Optional filename glob filter (e.g. '*.sh', '*.yaml', '*.go')."},
			"regex":     map[string]any{"type": "boolean", "description": "Set to true to treat query as a regular expression."},
		},
		[]string{"query"},
	)
	add(ToolOpenCodePropose, "propose_edit", "allow",
		"Propose a reviewable file edit in the active OpenCode session. Inspect and reuse an existing path when changing existing behavior; create a new file only when needed. The user must review and click Apply Diff before it is written to disk.",
		map[string]any{
			"rel_path":    map[string]any{"type": "string", "description": "Relative path of the file to edit or create."},
			"new_content": map[string]any{"type": "string", "description": "Complete new file content."},
		},
		[]string{"rel_path", "new_content"},
	)
	add(ToolOpenCodeRunCmd, "run_command", "ask",
		"Run a sandboxed command in the active OpenCode session. Supply the executable as command and each argument separately in args. Check the repository before selecting a build or test command. Prompts the user inline for approval and returns the command output.",
		map[string]any{
			"command": map[string]any{"type": "string", "description": "Executable name only, not a command line (e.g. 'go', 'python3', 'npm', 'pytest')."},
			"args": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Command arguments (e.g. ['test', './...']).",
			},
		},
		[]string{"command"},
	)

	return tools, toolMap
}

func (s *Service) invokeOpenCodeTool(ctx context.Context, actor authz.Principal, ref *openCodeSessionRef, spec allowedToolSpec, args map[string]any) (string, error) {
	if s.OpenCode == nil || ref == nil || strings.TrimSpace(ref.ConnectorID) == "" || strings.TrimSpace(ref.SessionID) == "" {
		return "", errors.New("no active OpenCode session connected to this chat")
	}
	strArg := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
				return v
			}
		}
		return ""
	}
	strSliceArg := func(key string) []string {
		raw, ok := args[key]
		if !ok || raw == nil {
			return nil
		}
		if ss, ok := raw.([]string); ok {
			return ss
		}
		if list, ok := raw.([]any); ok {
			out := make([]string, 0, len(list))
			for _, item := range list {
				if s, ok := item.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
		return nil
	}

	switch spec.ToolName {
	case "list_files":
		subPath := strArg("path", "rel_path")
		pattern := strArg("pattern", "search", "query", "glob")
		maxDepth := 0
		if rawD, ok := args["max_depth"]; ok {
			switch v := rawD.(type) {
			case float64:
				maxDepth = int(v)
			case int:
				maxDepth = v
			}
		}
		limit := 80
		if rawL, ok := args["limit"]; ok {
			switch v := rawL.(type) {
			case float64:
				limit = int(v)
			case int:
				limit = v
			}
		}
		if limit <= 0 {
			limit = 80
		}
		if limit > 200 {
			limit = 200
		}
		resp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:        "list_files",
			SessionID: ref.SessionID,
			RelPath:   subPath,
		})
		if err != nil {
			return "", err
		}
		patLower := strings.ToLower(strings.TrimSpace(pattern))
		prefixTrim := strings.Trim(strings.TrimSpace(subPath), "/")
		filtered := make([]string, 0, len(resp.Files))
		for _, f := range resp.Files {
			if maxDepth > 0 {
				rel := f
				if prefixTrim != "" && strings.HasPrefix(rel, prefixTrim+"/") {
					rel = strings.TrimPrefix(rel, prefixTrim+"/")
				}
				if strings.Count(rel, "/")+1 > maxDepth {
					continue
				}
			}
			if patLower != "" {
				fLower := strings.ToLower(f)
				baseLower := strings.ToLower(path.Base(f))
				baseMatch, _ := path.Match(patLower, baseLower)
				fullMatch, _ := path.Match(patLower, fLower)
				if !baseMatch && !fullMatch && !strings.Contains(fLower, patLower) {
					continue
				}
			}
			filtered = append(filtered, f)
		}
		if len(filtered) == 0 {
			if patLower != "" {
				return fmt.Sprintf("No files matching %q found.", pattern), nil
			}
			return "No files found.", nil
		}
		if len(filtered) > limit {
			shown := filtered[:limit]
			return strings.Join(shown, "\n") + fmt.Sprintf(
				"\n...(showing %d of %d matching files; pass 'path', 'pattern' (e.g. '*.sh'), or 'max_depth' to narrow results)",
				limit, len(filtered),
			), nil
		}
		return strings.Join(filtered, "\n"), nil

	case "read_file":
		rel := strArg("rel_path", "path")
		if rel == "" {
			return "", errors.New("rel_path is required")
		}
		resp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:        "read_file",
			SessionID: ref.SessionID,
			RelPath:   rel,
		})
		if err != nil {
			return "", err
		}
		return resp.Content, nil

	case "search_files":
		q := strArg("query", "q", "pattern")
		if q == "" {
			return "", errors.New("query is required")
		}
		isRegex, _ := args["regex"].(bool)
		resp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:        "search_files",
			SessionID: ref.SessionID,
			Query:     q,
			RelPath:   strArg("path", "rel_path"),
			FileGlob:  strArg("file_glob", "glob"),
			Regex:     isRegex,
		})
		if err != nil {
			return "", err
		}
		if len(resp.Matches) == 0 {
			return fmt.Sprintf("No matches found for %q.", q), nil
		}
		return strings.Join(resp.Matches, "\n"), nil

	case "propose_edit":
		rel := strArg("rel_path", "path")
		newContent, _ := args["new_content"].(string)
		if rel == "" {
			return "", errors.New("rel_path is required")
		}
		resp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:         "propose_edit",
			SessionID:  ref.SessionID,
			RelPath:    rel,
			NewContent: newContent,
		})
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{
			"status":   "proposed",
			"edit_id":  resp.Edit.ID,
			"rel_path": resp.Edit.RelPath,
			"message":  "Edit staged as a proposed diff in the OpenCode session. Ask the user to review and click Apply Diff.",
		})
		return string(b), nil

	case "run_command":
		cmd := strArg("command")
		if cmd == "" {
			return "", errors.New("command is required")
		}
		cmdArgs := strSliceArg("args")
		reqResp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:        "request_cmd",
			SessionID: ref.SessionID,
			Command:   cmd,
			Args:      cmdArgs,
		})
		if err != nil {
			return "", err
		}
		execResp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:        "respond_cmd",
			SessionID: ref.SessionID,
			CmdID:     reqResp.Command.ID,
			AllowOnce: true,
		})
		if err != nil {
			if execResp.Command != nil && strings.TrimSpace(execResp.Command.Output) != "" {
				return fmt.Sprintf("Command failed (%v):\n%s", err, execResp.Command.Output), nil
			}
			return "", err
		}
		out := ""
		if execResp.Command != nil {
			out = execResp.Command.Output
		}
		if strings.TrimSpace(out) == "" {
			out = "(command completed with no output)"
		}
		return out, nil

	case "request_command":
		cmd := strArg("command")
		if cmd == "" {
			return "", errors.New("command is required")
		}
		cmdArgs := strSliceArg("args")
		resp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:        "request_cmd",
			SessionID: ref.SessionID,
			Command:   cmd,
			Args:      cmdArgs,
		})
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{
			"status":  "pending_approval",
			"cmd_id":  resp.Command.ID,
			"command": resp.Command.Command,
			"args":    resp.Command.Args,
			"message": "Command queued for single-use user approval in the OpenCode session. Ask the user to click Allow once to run it in the sandbox.",
		})
		return string(b), nil

	default:
		return "", fmt.Errorf("unknown opencode tool %q", spec.ToolName)
	}
}
