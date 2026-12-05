// Package mcpplugin provides a minimal, zero-dependency Go SDK for building
// local stdio Model Context Protocol (MCP) plugins that attach to Local Model
// Anywhere (LMA) via ~/.config/lma/mcp.yaml and `lma connect`.
//
// Example:
//
//	srv := mcpplugin.New("home-cluster", "0.1.0")
//	mcpplugin.AddTypedTool(srv, "kubectl_get", "Read-only kubectl get for pods or nodes", schema, handler)
//	if err := srv.ServeStdio(ctx); err != nil {
//	    log.Fatal(err)
//	}
package mcpplugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
)

const ProtocolVersion = "2024-11-05"

// Tool describes one MCP tool exposed by a plugin.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema"`
	ReadOnly    bool           `json:"-"`
}

// ToolResult is returned by a tool handler.
type ToolResult struct {
	Content []ContentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

// ContentBlock represents one MCP content item (currently text).
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// TextResult creates a successful plain-text MCP tool result.
func TextResult(text string) ToolResult {
	return ToolResult{
		Content: []ContentBlock{{Type: "text", Text: text}},
	}
}

// ErrorResult creates an MCP tool error result without failing the JSON-RPC transport.
func ErrorResult(err error) ToolResult {
	msg := "tool error"
	if err != nil {
		msg = err.Error()
	}
	return ToolResult{
		Content: []ContentBlock{{Type: "text", Text: msg}},
		IsError: true,
	}
}

// Handler executes a tool call with raw JSON arguments.
type Handler func(ctx context.Context, rawArgs json.RawMessage) (ToolResult, error)

type registeredTool struct {
	meta    Tool
	handler Handler
}

// Server serves registered MCP tools over stdio (newline-delimited JSON-RPC 2.0).
type Server struct {
	name    string
	version string

	mu    sync.RWMutex
	tools map[string]registeredTool
}

// New creates a new MCP plugin server with the given name and version.
func New(name, version string) *Server {
	if strings.TrimSpace(name) == "" {
		name = "lma-mcp-plugin"
	}
	if strings.TrimSpace(version) == "" {
		version = "0.1.0"
	}
	return &Server{
		name:    strings.TrimSpace(name),
		version: strings.TrimSpace(version),
		tools:   make(map[string]registeredTool),
	}
}

// AddTool registers a tool with a raw JSON handler.
func (s *Server) AddTool(tool Tool, handler Handler) error {
	name := strings.TrimSpace(tool.Name)
	if name == "" {
		return errors.New("mcpplugin: tool name is required")
	}
	if handler == nil {
		return fmt.Errorf("mcpplugin: tool %q requires a non-nil handler", name)
	}
	tool.Name = name
	if tool.InputSchema == nil {
		tool.InputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	s.mu.Lock()
	s.tools[name] = registeredTool{meta: tool, handler: handler}
	s.mu.Unlock()
	return nil
}

// AddTypedTool registers a tool whose JSON arguments are automatically decoded
// into T before invoking fn. Returning an error produces a clean MCP tool error.
func AddTypedTool[T any](s *Server, tool Tool, fn func(ctx context.Context, args T) (string, error)) error {
	return s.AddTool(tool, func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		var args T
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &args); err != nil {
				return ErrorResult(fmt.Errorf("invalid arguments: %w", err)), nil
			}
		}
		out, err := fn(ctx, args)
		if err != nil {
			return ErrorResult(err), nil
		}
		return TextResult(out), nil
	})
}

// ServeStdio runs the MCP JSON-RPC 2.0 loop over os.Stdin / os.Stdout until EOF or ctx cancellation.
func (s *Server) ServeStdio(ctx context.Context) error {
	return s.Serve(ctx, os.Stdin, os.Stdout)
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve runs the newline-delimited JSON-RPC 2.0 MCP loop on r and w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)

	var writeMu sync.Mutex
	writeResp := func(resp rpcResponse) error {
		b, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = w.Write(b)
		return err
	}

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = writeResp(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}

		// Notifications have no id and expect no response.
		isNotification := len(req.ID) == 0 || string(req.ID) == "null"

		switch req.Method {
		case "initialize":
			if !isNotification {
				_ = writeResp(rpcResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Result: map[string]any{
						"protocolVersion": ProtocolVersion,
						"capabilities": map[string]any{
							"tools": map[string]any{},
						},
						"serverInfo": map[string]string{
							"name":    s.name,
							"version": s.version,
						},
					},
				})
			}
		case "notifications/initialized":
			// Handshake complete; no response required.
		case "ping":
			if !isNotification {
				_ = writeResp(rpcResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Result:  map[string]any{},
				})
			}
		case "tools/list":
			if !isNotification {
				s.mu.RLock()
				list := make([]map[string]any, 0, len(s.tools))
				names := make([]string, 0, len(s.tools))
				for name := range s.tools {
					names = append(names, name)
				}
				sort.Strings(names)
				for _, name := range names {
					t := s.tools[name].meta
					entry := map[string]any{
						"name":        t.Name,
						"description": t.Description,
						"inputSchema": t.InputSchema,
					}
					if t.ReadOnly {
						entry["annotations"] = map[string]any{
							"readOnlyHint": true,
						}
					}
					list = append(list, entry)
				}
				s.mu.RUnlock()
				_ = writeResp(rpcResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Result:  map[string]any{"tools": list},
				})
			}
		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
				if !isNotification {
					_ = writeResp(rpcResponse{
						JSONRPC: "2.0",
						ID:      req.ID,
						Error:   &rpcError{Code: -32602, Message: "tools/call requires a non-empty tool name"},
					})
				}
				continue
			}
			s.mu.RLock()
			reg, ok := s.tools[params.Name]
			s.mu.RUnlock()
			if !ok {
				if !isNotification {
					_ = writeResp(rpcResponse{
						JSONRPC: "2.0",
						ID:      req.ID,
						Error:   &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool %q", params.Name)},
					})
				}
				continue
			}
			res, err := reg.handler(ctx, params.Arguments)
			if err != nil {
				res = ErrorResult(err)
			}
			if !isNotification {
				_ = writeResp(rpcResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Result:  res,
				})
			}
		default:
			if !isNotification {
				_ = writeResp(rpcResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method %q not found", req.Method)},
				})
			}
		}
	}
	return scanner.Err()
}
