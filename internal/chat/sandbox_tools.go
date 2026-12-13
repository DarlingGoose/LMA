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
			"description": "Run Go code or commands (e.g. `go run`, `go test`, `go mod vendor`) inside an ephemeral hardened Docker container. Chat-attached files are automatically staged into /inputs and /scratch; you can also discover any previously uploaded or existing sandboxed files via `lma_files__list` and request attaching them via `input_files`. Requires per-run user approval.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"code":          map[string]any{"type": "string", "description": "Optional inline Go main.go source to run in /scratch"},
					"command":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional command args (default: ['go','run','main.go'] or ['go','test','./...'])"},
					"input_files":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Relative paths of any previously uploaded or existing sandboxed files (from `lma_files__list`) to request attaching into /inputs (read-only) and /scratch (writable). Chat-attached files are included automatically."},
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
			"description": "Run Python code via `uv` inside an ephemeral hardened Docker container. Chat-attached files are automatically staged into /inputs and /scratch; you can also discover any previously uploaded or existing sandboxed files via `lma_files__list` and request attaching them via `input_files`. For plots/charts (e.g. matplotlib), save to a file in /scratch like `plt.savefig('chart.png')` instead of `plt.show()` — newly generated images/files are automatically exported to sandboxed storage and returned so you can embed them in Markdown as `![caption](path)`. Requires per-run user approval.",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"code":          map[string]any{"type": "string", "description": "Optional inline Python script.py source to run in /scratch"},
					"command":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional command passed to `uv run` (e.g. ['python','script.py'])"},
					"input_files":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Relative paths of any previously uploaded or existing sandboxed files (from `lma_files__list`) to request attaching into /inputs (read-only) and /scratch (writable). Chat-attached files are included automatically."},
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

func mergeSandboxInputFiles(autoFiles, requestedFiles []string) []string {
	const maxStaged = 24
	seen := make(map[string]bool, len(autoFiles)+len(requestedFiles))
	out := make([]string, 0, len(autoFiles)+len(requestedFiles))
	add := func(list []string) {
		for _, raw := range list {
			p := strings.TrimSpace(raw)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
			if len(out) >= maxStaged {
				return
			}
		}
	}
	add(autoFiles)
	add(requestedFiles)
	return out
}

func (s *Service) invokeSandboxExecTool(
	ctx context.Context,
	actor authz.Principal,
	convID string,
	spec allowedToolSpec,
	args map[string]any,
	autoInputFiles []string,
	defaultOutputDir string,
	callID string,
	emit func(string, map[string]any),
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
	stagedFiles := mergeSandboxInputFiles(autoInputFiles, stringSliceArg(args, "input_files"))
	req := files.ExecuteRequest{
		ApprovalToken: "chat-approved-" + uuid.NewString(),
		Runtime:       runtimeName,
		Code:          code,
		Command:       stringSliceArg(args, "command"),
		InputFiles:    stagedFiles,
		OutputDir:     strings.TrimSpace(defaultOutputDir),
		Packages:      stringSliceArg(args, "packages"),
		AllowNetwork:  allowNet,
		Actor: files.ActorContext{
			UserID:         actor.UserID,
			ConnectorID:    spec.ConnectorID,
			ConversationID: convID,
			ToolName:       "lma_sandbox__" + spec.ToolName,
		},
	}

	if emit != nil {
		emit("sandbox_run", map[string]any{"call_id": callID, "state": "preparing", "runtime": runtimeName, "code": code, "command": req.Command, "connector_id": spec.ConnectorID})
	}
	res, err := s.Files.ExecuteForToolEvents(ctx, actor, spec.ConnectorID, req, func(event files.ExecuteEvent) {
		if emit == nil {
			return
		}
		payload := map[string]any{"call_id": callID, "state": event.Type, "job_id": event.JobID}
		if event.Data != "" {
			payload["data"] = event.Data
		}
		if event.SourceFile != "" {
			payload["source_file"] = event.SourceFile
		}
		if event.Result != nil {
			payload["exit_code"] = event.Result.ExitCode
			payload["saved_files"] = event.Result.SavedFiles
			payload["source_file"] = event.Result.SourceFile
		}
		emit("sandbox_run", payload)
	})
	if err != nil {
		if emit != nil {
			emit("sandbox_run", map[string]any{"call_id": callID, "state": "error", "data": err.Error()})
		}
		return "", true, err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Ephemeral %s sandbox (job=%s, exit_code=%d, duration=%dms):\n", runtimeName, res.JobID[:8], res.ExitCode, res.DurationMs)
	if len(stagedFiles) > 0 {
		sb.WriteString("Staged files (/inputs & /scratch): " + strings.Join(stagedFiles, ", ") + "\n")
	}
	if res.SourceFile != "" {
		sb.WriteString("Saved source file: " + res.SourceFile + "\n")
	}
	if len(res.SavedFiles) > 0 {
		sb.WriteString("Saved output files (exported to sandboxed files; embed images in Markdown as ![description](path)): " + strings.Join(res.SavedFiles, ", ") + "\n")
	}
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
