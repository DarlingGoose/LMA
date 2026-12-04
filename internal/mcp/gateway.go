package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// GatewayConfig configures the local MCP gateway (`lma mcp serve`), which acts
// as an MCP server to local desktop apps and an authenticated LMA API client
// upstream. All scope and server bindings are immutable for the gateway's lifetime.
type GatewayConfig struct {
	ServerURL     string
	AccessToken   string
	Scope         string // optional fixed scope (e.g. "user:<id>" or "workspace:<id>")
	ConnectorID   string // optional fixed connector ID filter
	ClientVersion string
	Timeout       time.Duration
	HTTPClient    *http.Client
	Logger        *slog.Logger
}

type remoteToolRef struct {
	LocalName   string
	ConnectorID string
	ServerID    string
	ToolName    string
	SchemaHash  string
	View        APIToolView
}

// Gateway mediates between a local MCP client (over stdio or explicit
// authenticated loopback HTTP) and the LMA API's /v1/mcp/* endpoints.
type Gateway struct {
	cfg     GatewayConfig
	client  *http.Client
	logger  *slog.Logger
	secrets []string

	mu       sync.RWMutex
	tools    map[string]remoteToolRef
	inflight map[string]context.CancelFunc
}

// NewGateway validates immutable server/scope bindings and constructs a Gateway.
func NewGateway(cfg GatewayConfig) (*Gateway, error) {
	cfg.ServerURL = strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	if cfg.ServerURL == "" {
		return nil, errors.New("server URL is required")
	}
	u, err := url.Parse(cfg.ServerURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid server URL %q", cfg.ServerURL)
	}
	cfg.AccessToken = strings.TrimSpace(cfg.AccessToken)
	if cfg.AccessToken == "" {
		return nil, errors.New("access token is required")
	}
	cfg.Scope = strings.TrimSpace(cfg.Scope)
	cfg.ConnectorID = strings.TrimSpace(cfg.ConnectorID)
	if cfg.ClientVersion == "" {
		cfg.ClientVersion = "0.1.0"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultCallTimeout
	}
	if cfg.Timeout > MaxCallTimeout {
		cfg.Timeout = MaxCallTimeout
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Gateway{
		cfg:      cfg,
		client:   hc,
		logger:   logger,
		secrets:  []string{cfg.AccessToken},
		tools:    map[string]remoteToolRef{},
		inflight: map[string]context.CancelFunc{},
	}, nil
}

type gatewayRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type gatewayRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError       `json:"error,omitempty"`
}

func canonicalIDKey(raw json.RawMessage) string {
	return string(bytes.TrimSpace(raw))
}

func isNullOrEmptyID(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	return len(b) == 0 || bytes.Equal(b, []byte("null"))
}

// ServeStdio runs the MCP JSON-RPC 2.0 server over newline-delimited stdio.
// Diagnostic logs must be directed to stderr; stdout carries only JSON-RPC frames.
func (g *Gateway) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	serveCtx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()

	var writeMu sync.Mutex
	writeResp := func(resp *gatewayRPCResponse) {
		if resp == nil {
			return
		}
		b, err := json.Marshal(resp)
		if err != nil {
			return
		}
		b = append(b, '\n')
		writeMu.Lock()
		_, _ = w.Write(b)
		writeMu.Unlock()
	}

	var wg sync.WaitGroup
	defer func() {
		cancelAll()
		wg.Wait()
	}()

	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var req gatewayRPCRequest
				if jerr := json.Unmarshal(trimmed, &req); jerr != nil {
					writeResp(&gatewayRPCResponse{
						JSONRPC: "2.0",
						Error:   &jsonRPCError{Code: -32700, Message: "parse error"},
					})
				} else if req.Method == "notifications/cancelled" {
					g.handleCancelNotification(req.Params)
				} else if isNullOrEmptyID(req.ID) {
					// Other JSON-RPC notifications (e.g. notifications/initialized): no response.
					g.handleNotification(req.Method)
				} else {
					reqCopy := req
					wg.Add(1)
					go func() {
						defer wg.Done()
						resp := g.handleRequest(serveCtx, reqCopy)
						writeResp(resp)
					}()
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) || serveCtx.Err() != nil {
				return nil
			}
			return err
		}
	}
}

// ValidateLoopbackListen ensures an explicit HTTP listener address is strictly
// bound to a loopback interface (127.0.0.1, ::1, or localhost).
func ValidateLoopbackListen(addr string) error {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || port == "" {
		return fmt.Errorf("listen address %q must be host:port on loopback (e.g. 127.0.0.1:8765)", addr)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("refusing non-loopback listen address %q; only 127.0.0.1, ::1, or localhost are allowed", addr)
	}
	return nil
}

// GenerateLocalToken creates a 32-byte cryptographically random bearer token
// for protecting an explicit loopback HTTP MCP gateway.
func GenerateLocalToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// WritePrivateTokenFile writes a loopback gateway token atomically with 0600 permissions.
func WritePrivateTokenFile(path, token string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".lma-mcp-token-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteString(token + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// HTTPHandler builds a hardened loopback-only Streamable HTTP handler for /mcp.
// It requires Authorization: Bearer <localToken>, rejects any Origin header
// (preventing cross-site browser access), and rejects non-loopback Host headers
// (preventing DNS rebinding).
func (g *Gateway) HTTPHandler(localToken string) (http.Handler, error) {
	localToken = strings.TrimSpace(localToken)
	if len(localToken) < 16 {
		return nil, errors.New("local loopback bearer token must be at least 16 characters")
	}
	g.secrets = append(g.secrets, localToken)

	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		// Reject any browser Origin header to prevent cross-site requests to localhost.
		if r.Header.Get("Origin") != "" {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		// Reject non-loopback Host headers (DNS rebinding protection).
		if !isLoopbackHostHeader(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		// Require constant-time matching local bearer token.
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") ||
			subtle.ConstantTimeCompare([]byte(parts[1]), []byte(localToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="lma-mcp-gateway"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		var req gatewayRPCRequest
		if err := json.Unmarshal(body, &req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(gatewayRPCResponse{
				JSONRPC: "2.0",
				Error:   &jsonRPCError{Code: -32700, Message: "parse error"},
			})
			return
		}
		if req.Method == "notifications/cancelled" {
			g.handleCancelNotification(req.Params)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if isNullOrEmptyID(req.ID) {
			g.handleNotification(req.Method)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		resp := g.handleRequest(r.Context(), req)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	})
	return mux, nil
}

// ServeHTTP listens strictly on a loopback address and serves Streamable HTTP MCP.
func (g *Gateway) ServeHTTP(ctx context.Context, listenAddr, localToken string) error {
	if err := ValidateLoopbackListen(listenAddr); err != nil {
		return err
	}
	handler, err := g.HTTPHandler(localToken)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func isLoopbackHostHeader(hostHdr string) bool {
	h := strings.TrimSpace(hostHdr)
	if h == "" {
		return false
	}
	host := h
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (g *Gateway) handleNotification(method string) {
	switch method {
	case "notifications/initialized":
		g.logger.Debug("mcp client initialized")
	default:
		g.logger.Debug("ignored mcp notification", "method", SanitizeText(method, 64))
	}
}

func (g *Gateway) handleCancelNotification(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if err := json.Unmarshal(params, &p); err != nil || isNullOrEmptyID(p.RequestID) {
		return
	}
	key := canonicalIDKey(p.RequestID)
	g.mu.Lock()
	cancel, ok := g.inflight[key]
	g.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
}

func (g *Gateway) handleRequest(ctx context.Context, req gatewayRPCRequest) *gatewayRPCResponse {
	idKey := canonicalIDKey(req.ID)
	reqCtx, cancel := context.WithCancel(ctx)
	g.mu.Lock()
	g.inflight[idKey] = cancel
	g.mu.Unlock()
	defer func() {
		cancel()
		g.mu.Lock()
		delete(g.inflight, idKey)
		g.mu.Unlock()
	}()

	switch req.Method {
	case "initialize":
		return g.handleInitialize(req)
	case "ping":
		return &gatewayRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return g.handleToolsList(reqCtx, req)
	case "tools/call":
		return g.handleToolsCall(reqCtx, req)
	default:
		return &gatewayRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: fmt.Sprintf("method %q not found", SanitizeText(req.Method, 64))},
		}
	}
}

func (g *Gateway) handleInitialize(req gatewayRPCRequest) *gatewayRPCResponse {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(req.Params, &params)
	proto := PinnedProtocolVersion
	if params.ProtocolVersion == "2024-11-05" {
		proto = "2024-11-05"
	}
	return &gatewayRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"protocolVersion": proto,
			"capabilities": map[string]any{
				"tools": map[string]any{
					"listChanged": false,
				},
			},
			"serverInfo": map[string]any{
				"name":    "lma-mcp-gateway",
				"version": g.cfg.ClientVersion,
			},
		},
	}
}

func (g *Gateway) refreshCatalog(ctx context.Context) ([]remoteToolRef, *jsonRPCError) {
	u, err := url.Parse(g.cfg.ServerURL + "/v1/mcp/servers")
	if err != nil {
		return nil, &jsonRPCError{Code: -32000, Message: "invalid server URL"}
	}
	q := u.Query()
	if g.cfg.Scope != "" {
		q.Set("scope", g.cfg.Scope)
	}
	if g.cfg.ConnectorID != "" {
		q.Set("connector_id", g.cfg.ConnectorID)
	}
	u.RawQuery = q.Encode()

	callCtx, cancel := context.WithTimeout(ctx, g.cfg.Timeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, &jsonRPCError{Code: -32000, Message: "failed to construct discovery request"}
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.cfg.AccessToken)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := g.client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, &jsonRPCError{Code: -32800, Message: "request cancelled"}
		}
		return nil, &jsonRPCError{Code: -32000, Message: g.sanitizeErr(err)}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if resp.StatusCode != http.StatusOK {
		return nil, g.mapHTTPAPIError(resp.StatusCode, body)
	}

	var listResp struct {
		Items []APIServerView `json:"items"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		return nil, &jsonRPCError{Code: -32000, Message: "malformed catalog response from LMA API"}
	}

	// Count (serverID, toolName) occurrences so unique pairs get clean names
	// `<server>__<tool>` and multi-connector collisions get `<connPrefix>__<server>__<tool>`.
	type pair struct{ srv, tool string }
	counts := map[pair]int{}
	for _, srv := range listResp.Items {
		if !srv.Enabled || !srv.Healthy {
			continue
		}
		for _, t := range srv.Tools {
			if !t.Allowed {
				continue
			}
			counts[pair{srv.ID, t.Name}]++
		}
	}

	refs := make([]remoteToolRef, 0)
	nextMap := make(map[string]remoteToolRef)
	for _, srv := range listResp.Items {
		if !srv.Enabled || !srv.Healthy {
			continue
		}
		for _, t := range srv.Tools {
			if !t.Allowed {
				continue
			}
			localName := srv.ID + "__" + t.Name
			if counts[pair{srv.ID, t.Name}] > 1 {
				prefix := srv.ConnectorID
				if len(prefix) > 8 {
					prefix = prefix[:8]
				}
				localName = prefix + "__" + srv.ID + "__" + t.Name
				if _, exists := nextMap[localName]; exists {
					localName = srv.ConnectorID + "__" + srv.ID + "__" + t.Name
				}
			}
			ref := remoteToolRef{
				LocalName:   localName,
				ConnectorID: srv.ConnectorID,
				ServerID:    srv.ID,
				ToolName:    t.Name,
				SchemaHash:  t.SchemaHash,
				View:        t,
			}
			refs = append(refs, ref)
			nextMap[localName] = ref
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].LocalName < refs[j].LocalName })

	g.mu.Lock()
	g.tools = nextMap
	g.mu.Unlock()
	return refs, nil
}

func (g *Gateway) handleToolsList(ctx context.Context, req gatewayRPCRequest) *gatewayRPCResponse {
	refs, rpcErr := g.refreshCatalog(ctx)
	if rpcErr != nil {
		return &gatewayRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
	}
	mcpTools := make([]map[string]any, 0, len(refs))
	for _, ref := range refs {
		inSchema := ref.View.InputSchema
		if len(bytes.TrimSpace(inSchema)) == 0 {
			inSchema = json.RawMessage(`{"type":"object"}`)
		}
		item := map[string]any{
			"name":        ref.LocalName,
			"description": ref.View.Description,
			"inputSchema": inSchema,
		}
		if len(bytes.TrimSpace(ref.View.OutputSchema)) > 0 {
			item["outputSchema"] = ref.View.OutputSchema
		}
		if ref.View.ReadOnlyHint || ref.View.DestructiveHint {
			item["annotations"] = map[string]any{
				"readOnlyHint":    ref.View.ReadOnlyHint,
				"destructiveHint": ref.View.DestructiveHint,
			}
		}
		mcpTools = append(mcpTools, item)
	}
	return &gatewayRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  map[string]any{"tools": mcpTools},
	}
}

func (g *Gateway) handleToolsCall(ctx context.Context, req gatewayRPCRequest) *gatewayRPCResponse {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
		return &gatewayRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32602, Message: "tools/call requires a non-empty tool name"},
		}
	}
	if params.Arguments == nil {
		params.Arguments = map[string]any{}
	}

	g.mu.RLock()
	ref, ok := g.tools[params.Name]
	g.mu.RUnlock()
	if !ok {
		if _, rpcErr := g.refreshCatalog(ctx); rpcErr != nil {
			return &gatewayRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
		}
		g.mu.RLock()
		ref, ok = g.tools[params.Name]
		g.mu.RUnlock()
		if !ok {
			return &gatewayRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32602, Message: fmt.Sprintf("tool %q not found or not authorized in this scope", SanitizeText(params.Name, 128))},
			}
		}
	}

	callCtx, cancel := context.WithTimeout(ctx, g.cfg.Timeout)
	defer cancel()

	payload := map[string]any{
		"connector_id":         ref.ConnectorID,
		"arguments":            params.Arguments,
		"expected_schema_hash": ref.SchemaHash,
		"timeout_ms":           g.cfg.Timeout.Milliseconds(),
	}
	if strings.HasPrefix(g.cfg.Scope, "workspace:") {
		payload["workspace_id"] = strings.TrimPrefix(g.cfg.Scope, "workspace:")
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return &gatewayRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32602, Message: "failed to encode tool arguments"},
		}
	}

	endpoint := fmt.Sprintf(
		"%s/v1/mcp/servers/%s/tools/%s/call",
		g.cfg.ServerURL,
		url.PathEscape(ref.ServerID),
		url.PathEscape(ref.ToolName),
	)
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return &gatewayRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32000, Message: "failed to construct tool call request"},
		}
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.cfg.AccessToken)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Request-ID", uuid.NewString())

	resp, err := g.client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return &gatewayRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32800, Message: "request cancelled"},
			}
		}
		if callCtx.Err() != nil {
			return &gatewayRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32000, Message: "tool call timed out"},
			}
		}
		return &gatewayRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32000, Message: g.sanitizeErr(err)},
		}
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, HardMaxOutputBytes+64*1024))
	if resp.StatusCode != http.StatusOK {
		return &gatewayRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   g.mapHTTPAPIError(resp.StatusCode, respBody),
		}
	}

	var envelope struct {
		Result *CallToolResult `json:"result"`
	}
	if err := json.Unmarshal(respBody, &envelope); err == nil && envelope.Result != nil {
		return &gatewayRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  *envelope.Result,
		}
	}
	var result CallToolResult
	if err := json.Unmarshal(respBody, &result); err != nil {
		return &gatewayRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32000, Message: "malformed tool result from LMA API"},
		}
	}
	return &gatewayRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
	}
}

func (g *Gateway) mapHTTPAPIError(status int, body []byte) *jsonRPCError {
	var ae apiError
	_ = json.Unmarshal(body, &ae)
	msg := strings.TrimSpace(ae.Message)
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	msg = SanitizeText(RedactSecrets(msg, g.secrets), MaxErrorBytes)
	switch status {
	case http.StatusUnauthorized:
		return &jsonRPCError{Code: -32001, Message: "authentication failed or token revoked: " + msg}
	case http.StatusForbidden:
		return &jsonRPCError{Code: -32003, Message: "forbidden: " + msg}
	case http.StatusBadRequest:
		return &jsonRPCError{Code: -32602, Message: "invalid arguments: " + msg}
	case http.StatusConflict:
		return &jsonRPCError{Code: -32009, Message: "conflict: " + msg}
	case http.StatusTooManyRequests:
		return &jsonRPCError{Code: -32029, Message: "rate limited: " + msg}
	default:
		return &jsonRPCError{Code: -32000, Message: fmt.Sprintf("upstream error (%d): %s", status, msg)}
	}
}

func (g *Gateway) sanitizeErr(err error) string {
	return SanitizeText(RedactSecrets(err.Error(), g.secrets), MaxErrorBytes)
}
