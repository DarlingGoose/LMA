package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

func formatOpenCodeSystemPrompt(ref openCodeSessionRef) string {
	label := strings.TrimSpace(ref.RepoLabel)
	if label == "" {
		label = "configured repository"
	}
	return fmt.Sprintf(
		"You are acting as a remote coding agent connected to an isolated OpenCode session for repository %q (session %s). "+
			"You have direct access to `lma_opencode__list_files`, `lma_opencode__search_files`, and `lma_opencode__read_file` to inspect the codebase. "+
			"When you want to edit or create a file, call `lma_opencode__propose_edit` with the complete updated file content — this stages a reviewable diff for the user to approve and apply. "+
			"When you want to run tests, builds, scripts, or shell commands in the sandbox, call `lma_opencode__run_command` (e.g. command \"go\", args [\"test\", \"./...\"] or command \"sh\", args [\"-c\", \"ls -la\"]) — LMA will prompt the user to approve the command inline and return its output directly to you. "+
			"Never claim an edit is applied until the user applies the diff.",
		label, ref.SessionID,
	)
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
		"List non-ignored files in the active OpenCode repository (optionally under a relative subdirectory).",
		map[string]any{
			"path": map[string]any{"type": "string", "description": "Optional relative subdirectory path (leave empty for repo root)."},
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
		"Search for a substring or symbol across non-ignored text files in the active OpenCode repository.",
		map[string]any{
			"query": map[string]any{"type": "string", "description": "Case-insensitive substring to search for across repository files."},
		},
		[]string{"query"},
	)
	add(ToolOpenCodePropose, "propose_edit", "allow",
		"Propose a reviewable file edit or new file in the active OpenCode session. The user must review and click Apply Diff before it is written to disk.",
		map[string]any{
			"rel_path":    map[string]any{"type": "string", "description": "Relative path of the file to edit or create."},
			"new_content": map[string]any{"type": "string", "description": "Complete new file content."},
		},
		[]string{"rel_path", "new_content"},
	)
	add(ToolOpenCodeRunCmd, "run_command", "ask",
		"Run a sandboxed command (e.g. go test ./..., pytest, npm test, sh -c '...') inside the active OpenCode session. Prompts the user inline for approval and returns the command output.",
		map[string]any{
			"command": map[string]any{"type": "string", "description": "Executable name (e.g. 'go', 'python3', 'npm', 'pytest', 'sh')."},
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
		resp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:        "list_files",
			SessionID: ref.SessionID,
			RelPath:   strArg("path", "rel_path"),
		})
		if err != nil {
			return "", err
		}
		if len(resp.Files) == 0 {
			return "No files found.", nil
		}
		return strings.Join(resp.Files, "\n"), nil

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
		q := strArg("query", "q")
		if q == "" {
			return "", errors.New("query is required")
		}
		resp, err := s.OpenCode.InvokeRPC(ctx, actor, ref.ConnectorID, opencode.RPCRequest{
			Op:        "search_files",
			SessionID: ref.SessionID,
			Query:     q,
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
