package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/google/uuid"
)

const (
	ToolSandboxRunGo     = "lma_sandbox__run_go"
	ToolSandboxRunPython = "lma_sandbox__run_python"
)

// registerSandboxExecTools advertises ephemeral Go and Python (uv) Docker sandbox
// tools ONLY when the connector explicitly enables `files.allow_execute`, always
// enforcing per-call user approval (`Policy: "ask"`).
func registerSandboxExecTools(
	ollamaTools []map[string]any,
	toolMap map[string]allowedToolSpec,
	connectorID string,
) ([]map[string]any, map[string]allowedToolSpec) {
	if toolMap == nil {
		toolMap = make(map[string]allowedToolSpec)
	}
	toolMap[ToolSandboxRunGo] = allowedToolSpec{
		ServerID:    "lma_sandbox",
		ToolName:    "run_go",
		ConnectorID: connectorID,
		Policy:      "ask",
	}
	ollamaTools = append(ollamaTools, map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        ToolSandboxRunGo,
			"description": "Run Go code or commands (e.g. `go run`, `go test`, `go mod vendor`) inside an ephemeral hardened Docker container with copies of selected sandboxed files. Requires per-run user approval.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"code":          map[string]any{"type": "string", "description": "Optional inline Go main.go source to run in /scratch"},
					"command":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional command args (default: ['go','run','main.go'] or ['go','test','./...'])"},
					"input_files":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Relative paths of sandboxed files to copy into /scratch and /inputs"},
					"packages":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional Go modules to `go get` (requires allow_network=true)"},
					"allow_network": map[string]any{"type": "boolean", "description": "Set true only when downloading Go modules; defaults to false (offline)"},
				},
			},
		},
	})

	toolMap[ToolSandboxRunPython] = allowedToolSpec{
		ServerID:    "lma_sandbox",
		ToolName:    "run_python",
		ConnectorID: connectorID,
		Policy:      "ask",
	}
	ollamaTools = append(ollamaTools, map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        ToolSandboxRunPython,
			"description": "Run Python code via `uv` inside an ephemeral hardened Docker container with copies of selected sandboxed files. Requires per-run user approval.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"code":          map[string]any{"type": "string", "description": "Optional inline Python script.py source to run in /scratch"},
					"command":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional command passed to `uv run` (e.g. ['python','script.py'])"},
					"input_files":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Relative paths of sandboxed files to copy into /scratch and /inputs"},
					"packages":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional PyPI packages passed via `uv run --with` (requires allow_network=true)"},
					"allow_network": map[string]any{"type": "boolean", "description": "Set true only when downloading Python packages via uv; defaults to false (offline)"},
				},
			},
		},
	})

	return ollamaTools, toolMap
}

func stringSliceArg(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func (s *Service) invokeSandboxExecTool(
	ctx context.Context,
	actor authz.Principal,
	convID string,
	spec allowedToolSpec,
	args map[string]any,
) (string, bool, error) {
	if spec.ServerID != "lma_sandbox" {
		return "", false, nil
	}
	if s.Files == nil {
		return "", true, errors.New("file sandbox service is not available")
	}
	runtimeName := ""
	switch spec.ToolName {
	case "run_go":
		runtimeName = "go"
	case "run_python":
		runtimeName = "python_uv"
	default:
		return "", false, nil
	}

	code, _ := args["code"].(string)
	allowNet, _ := args["allow_network"].(bool)
	req := files.ExecuteRequest{
		ApprovalToken: "chat-approved-" + uuid.NewString(),
		Runtime:       runtimeName,
		Code:          code,
		Command:       stringSliceArg(args, "command"),
		InputFiles:    stringSliceArg(args, "input_files"),
		Packages:      stringSliceArg(args, "packages"),
		AllowNetwork:  allowNet,
		Actor: files.ActorContext{
			UserID:         actor.UserID,
			ConnectorID:    spec.ConnectorID,
			ConversationID: convID,
			ToolName:       "lma_sandbox__" + spec.ToolName,
		},
	}

	res, err := s.Files.ExecuteForTool(ctx, actor, spec.ConnectorID, req)
	if err != nil {
		return "", true, err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Ephemeral %s sandbox (job=%s, exit_code=%d, duration=%dms):\n", runtimeName, res.JobID[:8], res.ExitCode, res.DurationMs)
	if res.TimedOut {
		sb.WriteString("[TIMED OUT]\n")
	}
	if strings.TrimSpace(res.Stdout) != "" {
		sb.WriteString("STDOUT:\n" + res.Stdout + "\n")
	}
	if strings.TrimSpace(res.Stderr) != "" {
		sb.WriteString("STDERR:\n" + res.Stderr + "\n")
	}
	return sb.String(), true, nil
}
