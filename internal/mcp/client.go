package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// Pinned MCP protocol version negotiated at initialize.
const (
	PinnedProtocolVersion = "2025-03-26"
	UIProtocolVersion     = "2025-11-25"
)

var compatibleProtocolVersions = map[string]bool{
	"2025-03-26": true,
	"2025-11-25": true,
	"2024-11-05": true,
}

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      *int64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type jsonRPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type initializeResult struct {
	ProtocolVersion string `json:"protocolVersion"`
	Capabilities    struct {
		Prompts json.RawMessage `json:"prompts,omitempty"`
	} `json:"capabilities,omitempty"`
	ServerInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"serverInfo"`
}

type rawMCPTool struct {
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"inputSchema,omitempty"`
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	Meta         json.RawMessage `json:"_meta,omitempty"`
	Annotations  *struct {
		ReadOnlyHint    bool `json:"readOnlyHint,omitempty"`
		DestructiveHint bool `json:"destructiveHint,omitempty"`
	} `json:"annotations,omitempty"`
}

type listToolsResult struct {
	Tools      []rawMCPTool `json:"tools"`
	NextCursor string       `json:"nextCursor,omitempty"`
}

type rawMCPPromptArg struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

type rawMCPPrompt struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Arguments   []rawMCPPromptArg `json:"arguments,omitempty"`
}

type listPromptsResult struct {
	Prompts    []rawMCPPrompt `json:"prompts"`
	NextCursor string         `json:"nextCursor,omitempty"`
}

// PromptMessage represents one message returned by MCP prompts/get.
type PromptMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// GetPromptResult is the structured result returned by MCP prompts/get.
type GetPromptResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages,omitempty"`
}

// CallAuth carries an ephemeral per-call OAuth2 bearer token resolved by the
// LMA API (for caller-scoped or hosted-owner OAuth) or by the local `lma data`
// store (for offline/local owner OAuth). It is never logged or persisted on
// the connector host.
type CallAuth struct {
	AccessToken string `json:"access_token,omitempty"`
	TokenType   string `json:"token_type,omitempty"` // default "Bearer"
}

type callAuthCtxKey struct{}

func withCallAuth(ctx context.Context, auth *CallAuth) context.Context {
	if auth == nil || strings.TrimSpace(auth.AccessToken) == "" {
		return ctx
	}
	return context.WithValue(ctx, callAuthCtxKey{}, auth)
}

func callAuthFromContext(ctx context.Context) *CallAuth {
	if v, ok := ctx.Value(callAuthCtxKey{}).(*CallAuth); ok && v != nil && strings.TrimSpace(v.AccessToken) != "" {
		return v
	}
	return nil
}

// CallToolResult is the structured result returned by an MCP tool invocation.
type CallToolResult struct {
	Content           []map[string]any `json:"content,omitempty"`
	StructuredContent map[string]any   `json:"structuredContent,omitempty"`
	Meta              *struct {
		A2UI *struct {
			ResourceURI                json.RawMessage   `json:"resourceUri,omitempty"`
			StructuredContentSurfaceID string            `json:"structuredContentSurfaceId,omitempty"`
			Messages                   []json.RawMessage `json:"messages,omitempty"`
		} `json:"org.a2ui/ui,omitempty"`
	} `json:"_meta,omitempty"`
	IsError bool `json:"isError,omitempty"`
}

type ReadUIResourceResult struct {
	Contents []struct {
		URI      string `json:"uri"`
		MIMEType string `json:"mimeType"`
		Text     string `json:"text,omitempty"`
	} `json:"contents"`
}

func (c *Client) ReadUIResourceWithAuth(ctx context.Context, uri string, auth *CallAuth) (ReadUIResourceResult, error) {
	if !c.Healthy() {
		return ReadUIResourceResult{}, &tunnel.TunnelError{Code: tunnel.ErrCodeConnectionLost, Message: "mcp server is unavailable"}
	}
	callCtx, cancel := context.WithTimeout(withCallAuth(ctx, auth), c.cfg.EffectiveTimeout())
	defer cancel()
	var res ReadUIResourceResult
	if err := c.call(callCtx, "resources/read", map[string]string{"uri": uri}, &res); err != nil {
		return ReadUIResourceResult{}, err
	}
	if len(res.Contents) != 1 || res.Contents[0].URI != uri {
		return ReadUIResourceResult{}, &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "invalid MCP UI resource response"}
	}
	return res, nil
}

// Client manages one local MCP server connection (stdio or streamable_http).
type Client struct {
	cfg           ServerConfig
	clientVersion string
	log           *slog.Logger
	secrets       []string
	onToolsChange func(serverID string)

	nextID atomic.Int64

	mu              sync.RWMutex
	protocolVersion string
	supportsPrompts bool
	healthy         bool
	closed          bool

	// stdio transport state
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[int64]chan jsonRPCMessage
	doneCh    chan struct{}

	// streamable_http transport state
	httpClient    *http.Client
	sessionID     string
	tokenProvider func(ctx context.Context) (CallAuth, error)
}

// SetTokenProvider registers a local OAuth2 token resolver (for example backed
// by the user's offline `lma data` store) used when no per-call CallAuth is
// supplied in the request.
func (c *Client) SetTokenProvider(fn func(ctx context.Context) (CallAuth, error)) {
	c.mu.Lock()
	c.tokenProvider = fn
	c.mu.Unlock()
}

// NewClient constructs a Client for a validated ServerConfig.
func NewClient(cfg ServerConfig, clientVersion string, logger *slog.Logger, onToolsChange func(serverID string)) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	if clientVersion == "" {
		clientVersion = "dev"
	}
	return &Client{
		cfg:           cfg,
		clientVersion: clientVersion,
		log:           logger,
		secrets:       cfg.SecretValues(),
		onToolsChange: onToolsChange,
		pending:       map[int64]chan jsonRPCMessage{},
		httpClient:    &http.Client{},
	}
}

// Start launches the local stdio process (if stdio) and runs MCP initialize +
// notifications/initialized handshake.
func (c *Client) Start(ctx context.Context) error {
	switch c.cfg.Transport {
	case TransportStdio:
		if err := c.startStdio(); err != nil {
			return err
		}
	case TransportStreamableHTTP:
		// HTTP transport is stateless until initialize sets an optional Mcp-Session-Id.
	default:
		return fmt.Errorf("unsupported transport %q", c.cfg.Transport)
	}

	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var res initializeResult
	requestedVersion := PinnedProtocolVersion
	capabilities := map[string]any{}
	if os.Getenv("LMA_MCP_UI_ENABLED") == "1" {
		requestedVersion = UIProtocolVersion
		capabilities["extensions"] = map[string]any{
			"io.modelcontextprotocol/ui": map[string]any{"mimeTypes": []string{"text/html;profile=mcp-app"}},
			"org.a2ui/ui":                map[string]any{},
		}
	}
	err := c.call(initCtx, "initialize", map[string]any{
		"protocolVersion": requestedVersion,
		"capabilities":    capabilities,
		"clientInfo": map[string]any{
			"name":    "lma",
			"version": c.clientVersion,
		},
	}, &res)
	if err != nil {
		_ = c.Close()
		return fmt.Errorf("mcp initialize %q: %w", c.cfg.ID, err)
	}
	if !compatibleProtocolVersions[res.ProtocolVersion] {
		_ = c.Close()
		return &tunnel.TunnelError{
			Code:    tunnel.ErrCodeProtocolUnsupported,
			Message: fmt.Sprintf("mcp server %q returned unsupported protocol version %q", c.cfg.ID, SanitizeText(res.ProtocolVersion, 64)),
		}
	}

	// Send notifications/initialized (best-effort notification; no response expected).
	_ = c.notify(initCtx, "notifications/initialized", map[string]any{})

	rawPromptsCap := bytes.TrimSpace(res.Capabilities.Prompts)
	supportsPrompts := len(rawPromptsCap) > 0 && string(rawPromptsCap) != "null"

	c.mu.Lock()
	c.protocolVersion = res.ProtocolVersion
	c.supportsPrompts = supportsPrompts
	c.healthy = true
	c.mu.Unlock()
	return nil
}

func (c *Client) startStdio() error {
	if c.cfg.Auth != nil && c.cfg.Auth.Type != "none" && c.cfg.Auth.Type != "local_ref" {
		return errors.New("per-call credentials are not supported by persistent stdio MCP servers; use streamable_http or a connector-local secret reference")
	}
	// Execute command directly without a shell wrapper so arguments cannot be shell-interpreted.
	cmd := exec.Command(c.cfg.Command, c.cfg.Args...)
	// Controlled environment: start with minimal safe base env, then apply explicit config env.
	env := minimalBaseEnv()
	for k, v := range c.cfg.Env {
		env = append(env, k+"="+v)
	}
	if c.cfg.Auth != nil && c.cfg.Auth.Type == "local_ref" {
		secret := os.Getenv(c.cfg.Auth.LocalRef)
		if len(secret) < 4 {
			return errors.New("connector-local secret reference is missing")
		}
		env = append(env, c.cfg.Auth.EnvVar+"="+secret)
		c.secrets = append(c.secrets, secret)
	}
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdio stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("stdio stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("stdio stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start stdio mcp server %q: %w", c.cfg.ID, err)
	}

	c.mu.Lock()
	c.cmd = cmd
	c.stdin = stdin
	c.doneCh = make(chan struct{})
	c.mu.Unlock()

	go c.drainStderr(stderr)
	go c.readStdioLoop(stdout, cmd)
	return nil
}

func minimalBaseEnv() []string {
	allow := []string{"PATH", "HOME", "USER", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL", "SYSTEMROOT", "WINDIR"}
	out := make([]string, 0, len(allow))
	for _, k := range allow {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func (c *Client) drainStderr(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 64*1024)
	for sc.Scan() {
		line := SanitizeText(RedactSecrets(sc.Text(), c.secrets), 512)
		if line != "" {
			c.log.Debug("mcp server stderr", "server_id", c.cfg.ID, "line", line)
		}
	}
}

func (c *Client) readStdioLoop(stdout io.Reader, cmd *exec.Cmd) {
	defer func() {
		_ = cmd.Wait()
		c.mu.Lock()
		c.healthy = false
		doneCh := c.doneCh
		c.mu.Unlock()

		// Fail all in-flight RPC calls cleanly on process exit/crash.
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()

		if doneCh != nil {
			select {
			case <-doneCh:
			default:
				close(doneCh)
			}
		}
	}()

	maxLine := c.cfg.EffectiveMaxOutputBytes() + 64*1024
	if maxLine < 512*1024 {
		maxLine = 512 * 1024
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 16*1024), maxLine)

	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg jsonRPCMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			c.log.Warn("ignoring malformed JSON-RPC frame from MCP server", "server_id", c.cfg.ID)
			continue
		}
		// Server-initiated notification (no ID).
		if len(msg.ID) == 0 || string(msg.ID) == "null" {
			if msg.Method == "notifications/tools/list_changed" && c.onToolsChange != nil {
				go c.onToolsChange(c.cfg.ID)
			}
			continue
		}
		var id int64
		if err := json.Unmarshal(msg.ID, &id); err != nil {
			continue
		}
		c.pendingMu.Lock()
		ch := c.pending[id]
		if ch != nil {
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
		if ch != nil {
			ch <- msg
			close(ch)
		}
	}
}

// Close shuts down the stdio child process cleanly (closing stdin, then killing
// after a brief grace period) and marks the client closed.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.healthy = false
	stdin := c.stdin
	cmd := c.cmd
	doneCh := c.doneCh
	c.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		select {
		case <-doneCh:
		case <-time.After(500 * time.Millisecond):
			_ = cmd.Process.Kill()
			if doneCh != nil {
				<-doneCh
			}
		}
	}
	return nil
}

// Healthy reports whether the MCP server connection is currently alive and initialized.
func (c *Client) Healthy() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.healthy && !c.closed
}

// ProtocolVersion returns the negotiated MCP protocol version.
func (c *Client) ProtocolVersion() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.protocolVersion
}

// ListTools queries tools/list (following pagination cursors), filters against
// local allowlist/denylist, sanitizes metadata, and computes schema hashes.
func (c *Client) ListTools(ctx context.Context) ([]tunnel.MCPToolSummary, error) {
	if !c.Healthy() {
		return nil, &tunnel.TunnelError{Code: tunnel.ErrCodeConnectionLost, Message: "mcp server is not running"}
	}
	var tools []tunnel.MCPToolSummary
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res listToolsResult
		if err := c.call(ctx, "tools/list", params, &res); err != nil {
			return nil, err
		}
		for _, t := range res.Tools {
			name := SanitizeText(t.Name, MaxToolNameBytes)
			if name == "" || !c.cfg.ToolAllowed(name) {
				continue
			}
			inSchema := t.InputSchema
			if len(bytes.TrimSpace(inSchema)) == 0 {
				inSchema = json.RawMessage(`{"type":"object"}`)
			}
			desc := SanitizeText(RedactSecrets(t.Description, c.secrets), MaxToolDescBytes)
			readOnly := false
			destructive := false
			if t.Annotations != nil {
				readOnly = t.Annotations.ReadOnlyHint
				destructive = t.Annotations.DestructiveHint
			}
			reqConfirm := c.cfg.ToolRequiresConfirmation(name) || destructive
			tools = append(tools, tunnel.MCPToolSummary{
				Name:                name,
				Description:         desc,
				InputSchema:         inSchema,
				OutputSchema:        t.OutputSchema,
				SchemaHash:          ComputeSchemaHash(inSchema, t.OutputSchema),
				RequireConfirmation: reqConfirm,
				ReadOnlyHint:        readOnly,
				DestructiveHint:     destructive,
				UI:                  parseMCPUIReference(t.Meta),
				AppOnly:             appOnlyMCPTool(t.Name, t.Meta),
			})
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return tools, nil
}

// ListPrompts queries prompts/list (following pagination cursors) and returns
// sanitized prompt summaries. If the MCP server does not implement prompts,
// it returns an empty slice and nil error.
func (c *Client) ListPrompts(ctx context.Context) ([]tunnel.MCPPromptSummary, error) {
	if !c.Healthy() {
		return nil, &tunnel.TunnelError{Code: tunnel.ErrCodeConnectionLost, Message: "mcp server is not running"}
	}
	c.mu.RLock()
	hasPrompts := c.supportsPrompts
	c.mu.RUnlock()
	if !hasPrompts {
		return nil, nil
	}
	listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var prompts []tunnel.MCPPromptSummary
	cursor := ""
	for page := 0; page < 10; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res listPromptsResult
		if err := c.call(listCtx, "prompts/list", params, &res); err != nil {
			// Many MCP servers only expose tools and return "Method not found" (-32601)
			// or "not supported" for prompts/list. Treat that gracefully as zero prompts.
			lower := strings.ToLower(err.Error())
			if strings.Contains(lower, "method not found") || strings.Contains(lower, "-32601") || strings.Contains(lower, "not supported") || strings.Contains(lower, "not implemented") {
				return nil, nil
			}
			return nil, err
		}
		for _, p := range res.Prompts {
			name := SanitizeText(p.Name, MaxToolNameBytes)
			if name == "" {
				continue
			}
			args := make([]tunnel.MCPPromptArgument, 0, len(p.Arguments))
			for _, a := range p.Arguments {
				aname := SanitizeText(a.Name, MaxToolNameBytes)
				if aname == "" {
					continue
				}
				args = append(args, tunnel.MCPPromptArgument{
					Name:        aname,
					Description: SanitizeText(RedactSecrets(a.Description, c.secrets), MaxToolDescBytes),
					Required:    a.Required,
				})
			}
			prompts = append(prompts, tunnel.MCPPromptSummary{
				Name:        name,
				Description: SanitizeText(RedactSecrets(p.Description, c.secrets), MaxToolDescBytes),
				Arguments:   args,
			})
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return prompts, nil
}

// GetPrompt invokes MCP prompts/get with bounded timeout and secret redaction.
func (c *Client) GetPrompt(ctx context.Context, name string, args map[string]string) (GetPromptResult, error) {
	if !c.Healthy() {
		return GetPromptResult{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeConnectionLost,
			Message: fmt.Sprintf("mcp server %q is unavailable", c.cfg.ID),
		}
	}
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	}
	callCtx, cancel := context.WithTimeout(ctx, c.cfg.EffectiveTimeout())
	defer cancel()

	var res GetPromptResult
	if err := c.call(callCtx, "prompts/get", params, &res); err != nil {
		return GetPromptResult{}, err
	}
	res.Description = SanitizeText(RedactSecrets(res.Description, c.secrets), MaxToolDescBytes)
	return res, nil
}

// CallTool invokes a specific tool with bounded timeout, bounded output,
// cancellation propagation, and secret redaction.
func (c *Client) CallTool(ctx context.Context, toolName string, args map[string]any) (CallToolResult, error) {
	return c.CallToolWithAuth(ctx, toolName, args, nil)
}

// CallToolWithAuth invokes a specific tool with optional ephemeral per-call
// OAuth2 credentials, redacting the token from any error or tool output.
func (c *Client) CallToolWithAuth(ctx context.Context, toolName string, args map[string]any, auth *CallAuth) (CallToolResult, error) {
	if !c.Healthy() {
		return CallToolResult{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeConnectionLost,
			Message: fmt.Sprintf("mcp server %q is unavailable", c.cfg.ID),
		}
	}
	if !c.cfg.ToolAllowed(toolName) {
		return CallToolResult{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeForbidden,
			Message: fmt.Sprintf("tool %q is not permitted by local connector policy", toolName),
		}
	}
	if args == nil {
		args = map[string]any{}
	}

	timeout := c.cfg.EffectiveTimeout()
	callCtx, cancel := context.WithTimeout(withCallAuth(ctx, auth), timeout)
	defer cancel()

	var rawResult json.RawMessage
	if err := c.call(callCtx, "tools/call", map[string]any{
		"name":      toolName,
		"arguments": args,
	}, &rawResult); err != nil {
		return CallToolResult{}, err
	}

	maxOut := c.cfg.EffectiveMaxOutputBytes()
	if len(rawResult) > maxOut {
		return CallToolResult{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeUpstreamError,
			Message: fmt.Sprintf("tool %q output exceeded %d byte limit", toolName, maxOut),
		}
	}

	var decoded any
	if err := json.Unmarshal(rawResult, &decoded); err != nil {
		return CallToolResult{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeUpstreamError,
			Message: "mcp server returned invalid tool result JSON",
		}
	}
	secrets := c.secrets
	if auth != nil && len(auth.AccessToken) >= 4 {
		secrets = append(append([]string(nil), c.secrets...), auth.AccessToken)
	}
	// Sensitive calls are accepted only for internal, read-only tools after the
	// manager and tunnel have checked the protocol version and tool visibility.
	// Their structured result is consumed by the API's server-side resource
	// resolver. Redacting its bearer capability here makes private playback
	// impossible; the public API path never permits this execution mode.
	redacted := decoded
	if !isSensitiveCall(ctx) {
		redacted = RedactValue(decoded, secrets)
	}
	redactedBytes, err := json.Marshal(redacted)
	if err != nil {
		return CallToolResult{}, &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "failed to encode tool result"}
	}
	var out CallToolResult
	if err := json.Unmarshal(redactedBytes, &out); err != nil {
		return CallToolResult{}, &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "invalid tool result structure"}
	}
	return out, nil
}

func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	id := c.nextID.Add(1)
	req := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      &id,
		Method:  method,
		Params:  params,
	}
	switch c.cfg.Transport {
	case TransportStdio:
		return c.callStdio(ctx, id, req, out)
	case TransportStreamableHTTP:
		return c.callHTTP(ctx, req, out)
	default:
		return fmt.Errorf("unsupported transport %q", c.cfg.Transport)
	}
}

func (c *Client) notify(ctx context.Context, method string, params any) error {
	req := jsonRPCRequest{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	switch c.cfg.Transport {
	case TransportStdio:
		return c.writeStdio(req)
	case TransportStreamableHTTP:
		return c.notifyHTTP(ctx, req)
	default:
		return nil
	}
}

func (c *Client) writeStdio(req jsonRPCRequest) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.RLock()
	stdin := c.stdin
	c.mu.RUnlock()
	if stdin == nil {
		return &tunnel.TunnelError{Code: tunnel.ErrCodeConnectionLost, Message: "mcp server stdio closed"}
	}
	if _, err := stdin.Write(payload); err != nil {
		return &tunnel.TunnelError{Code: tunnel.ErrCodeConnectionLost, Message: "mcp server stdio write failed"}
	}
	return nil
}

func (c *Client) callStdio(ctx context.Context, id int64, req jsonRPCRequest, out any) error {
	ch := make(chan jsonRPCMessage, 1)
	c.pendingMu.Lock()
	c.pending[id] = ch
	c.pendingMu.Unlock()

	if err := c.writeStdio(req); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return err
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return &tunnel.TunnelError{
				Code:    tunnel.ErrCodeConnectionLost,
				Message: fmt.Sprintf("mcp server %q exited while handling %s", c.cfg.ID, req.Method),
			}
		}
		return decodeRPCResult(msg, out, c.secrets)
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		// Best-effort MCP cancellation notification.
		_ = c.writeStdio(jsonRPCRequest{
			JSONRPC: "2.0",
			Method:  "notifications/cancelled",
			Params: map[string]any{
				"requestId": id,
				"reason":    ctx.Err().Error(),
			},
		})
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &tunnel.TunnelError{
				Code:    tunnel.ErrCodeDeadlineExceeded,
				Message: fmt.Sprintf("mcp call timed out on server %q", c.cfg.ID),
			}
		}
		return &tunnel.TunnelError{
			Code:    tunnel.ErrCodeCancelled,
			Message: "mcp call was cancelled",
		}
	}
}

func (c *Client) callHTTP(ctx context.Context, req jsonRPCRequest, out any) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	extraSecrets, err := c.applyHTTPHeaders(ctx, httpReq)
	if err != nil {
		return err
	}
	c.mu.RLock()
	sid := c.sessionID
	c.mu.RUnlock()
	if sid != "" {
		httpReq.Header.Set("Mcp-Session-Id", sid)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &tunnel.TunnelError{Code: tunnel.ErrCodeDeadlineExceeded, Message: "mcp http call timed out"}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return &tunnel.TunnelError{Code: tunnel.ErrCodeCancelled, Message: "mcp http call cancelled"}
		}
		return &tunnel.TunnelError{Code: tunnel.ErrCodeConnectionLost, Message: "local mcp http server unreachable"}
	}
	defer resp.Body.Close()

	if newSID := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); newSID != "" {
		c.mu.Lock()
		c.sessionID = newSID
		c.mu.Unlock()
	}

	maxBytes := int64(c.cfg.EffectiveMaxOutputBytes()) + 64*1024
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return &tunnel.TunnelError{Code: tunnel.ErrCodeConnectionLost, Message: "failed reading mcp http response"}
	}
	if int64(len(raw)) > maxBytes {
		return &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "mcp http response exceeded output limit"}
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return &tunnel.TunnelError{
			Code:    tunnel.ErrCodeAuthRequired,
			Message: fmt.Sprintf("mcp http server %q requires OAuth2 authentication (HTTP 401)", c.cfg.ID),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &tunnel.TunnelError{
			Code:    tunnel.ErrCodeUpstreamError,
			Message: fmt.Sprintf("local mcp http server returned HTTP %d", resp.StatusCode),
		}
	}

	var msg jsonRPCMessage
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		var found bool
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "" {
				continue
			}
			var candidate jsonRPCMessage
			if json.Unmarshal([]byte(data), &candidate) == nil && (len(candidate.Result) > 0 || candidate.Error != nil) {
				msg = candidate
				found = true
				break
			}
		}
		if !found {
			return &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "no JSON-RPC result in SSE response"}
		}
	} else {
		if err := json.Unmarshal(raw, &msg); err != nil {
			return &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "invalid JSON-RPC response from local mcp server"}
		}
	}
	secrets := c.secrets
	if len(extraSecrets) > 0 {
		secrets = append(append([]string(nil), c.secrets...), extraSecrets...)
	}
	return decodeRPCResult(msg, out, secrets)
}

func (c *Client) applyHTTPHeaders(ctx context.Context, httpReq *http.Request) ([]string, error) {
	for k, v := range c.cfg.Headers {
		if strings.TrimSpace(k) != "" {
			httpReq.Header.Set(k, v)
		}
	}
	var extraSecrets []string
	auth := callAuthFromContext(ctx)
	if auth == nil {
		c.mu.RLock()
		tp := c.tokenProvider
		c.mu.RUnlock()
		if tp != nil {
			if resolved, err := tp(ctx); err == nil && strings.TrimSpace(resolved.AccessToken) != "" {
				auth = &resolved
			}
		}
	}
	if auth == nil && c.cfg.Auth != nil && c.cfg.Auth.Type == "local_ref" {
		auth = &CallAuth{AccessToken: os.Getenv(c.cfg.Auth.LocalRef), TokenType: "Bearer"}
	}
	if c.cfg.Auth != nil && (isStaticAuthType(c.cfg.Auth.Type) || c.cfg.Auth.Type == "local_ref") && (auth == nil || len(auth.AccessToken) < 4) {
		return nil, errors.New("credential required for MCP HTTP server")
	}
	if auth != nil && strings.TrimSpace(auth.AccessToken) != "" {
		if strings.ContainsAny(auth.AccessToken, "\r\n") {
			return nil, errors.New("invalid credential value")
		}
		tt := strings.TrimSpace(auth.TokenType)
		if tt == "" {
			tt = "Bearer"
		}
		if c.cfg.Auth != nil && c.cfg.Auth.Inject == "header" {
			httpReq.Header.Set(c.cfg.Auth.Header, auth.AccessToken)
		} else {
			httpReq.Header.Set("Authorization", tt+" "+auth.AccessToken)
		}
		if len(auth.AccessToken) >= 4 {
			extraSecrets = append(extraSecrets, auth.AccessToken)
		}
		if strings.EqualFold(auth.TokenType, "Basic") {
			if decoded, err := base64.StdEncoding.DecodeString(auth.AccessToken); err == nil {
				extraSecrets = append(extraSecrets, string(decoded))
				if i := bytes.IndexByte(decoded, ':'); i >= 0 && len(decoded[i+1:]) >= 4 {
					extraSecrets = append(extraSecrets, string(decoded[i+1:]))
				}
			}
		}
	}
	return extraSecrets, nil
}

func (c *Client) notifyHTTP(ctx context.Context, req jsonRPCRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if _, err := c.applyHTTPHeaders(ctx, httpReq); err != nil {
		return err
	}
	c.mu.RLock()
	sid := c.sessionID
	c.mu.RUnlock()
	if sid != "" {
		httpReq.Header.Set("Mcp-Session-Id", sid)
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func decodeRPCResult(msg jsonRPCMessage, out any, secrets []string) error {
	if msg.Error != nil {
		safeMsg := SanitizeText(RedactSecrets(msg.Error.Message, secrets), MaxErrorBytes)
		if safeMsg == "" {
			safeMsg = "mcp tool error"
		}
		code := tunnel.ErrCodeUpstreamError
		if msg.Error.Code == -32601 {
			code = tunnel.ErrCodeToolUnavailable
		}
		return &tunnel.TunnelError{Code: code, Message: safeMsg}
	}
	if out == nil {
		return nil
	}
	if rawPtr, ok := out.(*json.RawMessage); ok {
		*rawPtr = append((*rawPtr)[:0], msg.Result...)
		return nil
	}
	if err := json.Unmarshal(msg.Result, out); err != nil {
		return &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "invalid JSON-RPC result payload"}
	}
	return nil
}
