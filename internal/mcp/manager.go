package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// CallRequest is the wire payload sent on StreamMCPCall (0x04) from the API to the CLI.
// It can only reference a preconfigured server_id and an advertised tool_name;
// it never carries commands, args, env, or URLs.
type CallRequest struct {
	ServerID           string         `json:"server_id"`
	ToolName           string         `json:"tool_name"`
	Arguments          map[string]any `json:"arguments,omitempty"`
	ExpectedSchemaHash string         `json:"expected_schema_hash,omitempty"`
	Auth               *CallAuth      `json:"auth,omitempty"`
	Sensitive          bool           `json:"sensitive,omitempty"`
}

// CallResponse is the wire response returned on StreamMCPCall (0x04) from the CLI to the API.
type CallResponse struct {
	ServerID        string         `json:"server_id"`
	ToolName        string         `json:"tool_name"`
	CatalogRevision int64          `json:"catalog_revision"`
	SchemaHash      string         `json:"schema_hash,omitempty"`
	Result          CallToolResult `json:"result"`
	Truncated       bool           `json:"truncated,omitempty"`
	// RawResponse is present only for projected HTTP plugin results. Chat stores
	// it with the tool artifact; widgets continue to consume Result.
	RawResponse string `json:"raw_response,omitempty"`
}

// PromptGetRequest is the wire payload sent on StreamMCPCall (method "prompts/get") from API to CLI.
type PromptGetRequest struct {
	ServerID   string            `json:"server_id"`
	PromptName string            `json:"prompt_name"`
	Arguments  map[string]string `json:"arguments,omitempty"`
}

// PromptGetResponse is the wire response returned for prompts/get.
type PromptGetResponse struct {
	ServerID   string          `json:"server_id"`
	PromptName string          `json:"prompt_name"`
	Result     GetPromptResult `json:"result"`
}

type UIResourceRequest struct {
	ServerID string    `json:"server_id"`
	ToolName string    `json:"tool_name"`
	Format   string    `json:"format"`
	Auth     *CallAuth `json:"auth,omitempty"`
}

type UIResourceResponse struct {
	ServerID string `json:"server_id"`
	ToolName string `json:"tool_name"`
	Format   string `json:"format"`
	URI      string `json:"uri"`
	MIMEType string `json:"mime_type"`
	Text     string `json:"text"`
}

const maxMCPUIResourceBytes = 512 << 10

func (m *Manager) ReadUIResource(ctx context.Context, req UIResourceRequest) (UIResourceResponse, error) {
	m.mu.RLock()
	ms := m.servers[req.ServerID]
	if ms == nil {
		m.mu.RUnlock()
		return UIResourceResponse{}, &tunnel.TunnelError{Code: tunnel.ErrCodeToolUnavailable, Message: "MCP server unavailable"}
	}
	tool, ok := ms.byName[req.ToolName]
	client, cfg, declared := ms.client, ms.cfg, ms.declared
	m.mu.RUnlock()
	if !ok || !cfg.ToolAllowed(req.ToolName) || tool.InternalOnly || tool.UI == nil {
		return UIResourceResponse{}, &tunnel.TunnelError{Code: tunnel.ErrCodeToolUnavailable, Message: "UI resource unavailable for tool"}
	}
	var uri, mime string
	switch req.Format {
	case "app":
		uri, mime = tool.UI.AppResourceURI, "text/html;profile=mcp-app"
	case "a2ui":
		uri, mime = tool.UI.A2UIResourceURI, "application/a2ui+json"
	default:
		return UIResourceResponse{}, &tunnel.TunnelError{Code: tunnel.ErrCodeForbidden, Message: "unsupported UI format"}
	}
	if uri == "" {
		return UIResourceResponse{}, &tunnel.TunnelError{Code: tunnel.ErrCodeToolUnavailable, Message: "UI resource unavailable for tool"}
	}
	if !client.Healthy() {
		if !declared || req.Auth == nil || req.Auth.AccessToken == "" {
			return UIResourceResponse{}, &tunnel.TunnelError{Code: tunnel.ErrCodeConnectionLost, Message: "MCP server unavailable"}
		}
		ephemeral := m.newClient(cfg)
		if err := ephemeral.Start(withCallAuth(ctx, req.Auth)); err != nil {
			_ = ephemeral.Close()
			return UIResourceResponse{}, err
		}
		defer ephemeral.Close()
		client = ephemeral
	}
	result, err := client.ReadUIResourceWithAuth(ctx, uri, req.Auth)
	if err != nil {
		return UIResourceResponse{}, err
	}
	entry := result.Contents[0]
	if entry.MIMEType != mime || len(entry.Text) == 0 || len(entry.Text) > maxMCPUIResourceBytes {
		return UIResourceResponse{}, &tunnel.TunnelError{Code: tunnel.ErrCodeUpstreamError, Message: "invalid or oversized MCP UI resource"}
	}
	return UIResourceResponse{ServerID: req.ServerID, ToolName: req.ToolName, Format: req.Format, URI: uri, MIMEType: mime, Text: entry.Text}, nil
}

type managedServer struct {
	cfg      ServerConfig
	client   *Client
	revision int64
	tools    []tunnel.MCPToolSummary
	prompts  []tunnel.MCPPromptSummary
	byName   map[string]tunnel.MCPToolSummary
	// declared is set when the catalog came from manifest-declared tools because
	// the live catalog requires end-user credentials.
	declared bool
}

// Manager supervises locally configured MCP servers on the CLI machine.
type Manager struct {
	cfg           Config
	clientVersion string
	log           *slog.Logger

	// syncMu serializes catalog reconciliation (start/stop of servers) so a
	// hot reload cannot race the initial Start.
	syncMu sync.Mutex

	mu               sync.RWMutex
	servers          map[string]*managedServer
	dynamicIDs       map[string]string // runtime-added server id -> config fingerprint
	onCatalogUpdated func(*tunnel.MCPCapability)
	tokenProvider    func(ctx context.Context, serverID, provider string) (CallAuth, error)
	staticProvider   func(ctx context.Context, serverID, key, kind, origin string) (CallAuth, error)
}

// SetTokenProvider registers a local OAuth2 token resolver (e.g. backed by the
// user's offline `lma data` store) for managed MCP servers configured with
// auth.type == "oauth2".
func (m *Manager) SetTokenProvider(fn func(ctx context.Context, serverID, provider string) (CallAuth, error)) {
	m.mu.Lock()
	m.tokenProvider = fn
	for _, ms := range m.servers {
		if ms.cfg.Auth != nil && ms.cfg.Auth.Type == "oauth2" && fn != nil {
			serverID := ms.cfg.ID
			provider := ms.cfg.Auth.Provider
			if ms.cfg.Auth.CredentialKey != "" {
				provider = ms.cfg.Auth.CredentialKey
			}
			if provider == "" {
				provider = serverID
			}
			ms.client.SetTokenProvider(func(ctx context.Context) (CallAuth, error) {
				return fn(ctx, serverID, provider)
			})
		}
	}
	m.mu.Unlock()
}

func (m *Manager) SetStaticCredentialProvider(fn func(ctx context.Context, serverID, key, kind, origin string) (CallAuth, error)) {
	m.mu.Lock()
	m.staticProvider = fn
	for _, ms := range m.servers {
		if ms.cfg.Auth == nil || !isStaticAuthType(ms.cfg.Auth.Type) || fn == nil {
			continue
		}
		serverID, key, kind, origin := ms.cfg.ID, ms.cfg.Auth.CredentialKey, ms.cfg.Auth.Type, ms.cfg.URL
		ms.client.SetTokenProvider(func(ctx context.Context) (CallAuth, error) { return fn(ctx, serverID, key, kind, origin) })
	}
	m.mu.Unlock()
}

func isStaticAuthType(kind string) bool {
	return kind == "api_key" || kind == "bearer" || kind == "basic"
}

func NewManager(cfg Config, clientVersion string, logger *slog.Logger) (*Manager, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		cfg:           cfg,
		clientVersion: clientVersion,
		log:           logger,
		servers:       map[string]*managedServer{},
		dynamicIDs:    map[string]string{},
	}, nil
}

// SetOnCatalogUpdated registers a callback fired whenever any server's catalog
// changes (for example via notifications/tools/list_changed).
func (m *Manager) SetOnCatalogUpdated(fn func(*tunnel.MCPCapability)) {
	m.mu.Lock()
	m.onCatalogUpdated = fn
	m.mu.Unlock()
}

// Start initializes all enabled configured MCP servers and discovers their initial tool catalogs.
// Individual server failures are logged and reported as unhealthy rather than crashing other servers.
func (m *Manager) Start(ctx context.Context) error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()

	for _, sc := range m.cfg.Servers {
		if !sc.IsEnabled() {
			continue
		}
		ms := m.startManagedServer(ctx, sc)
		m.mu.Lock()
		m.servers[sc.ID] = ms
		m.mu.Unlock()
	}
	return nil
}

// startManagedServer creates the client for one server, wires local token
// providers, performs initialize/tools/list, and returns the managed entry.
func (m *Manager) startManagedServer(ctx context.Context, sc ServerConfig) *managedServer {
	client := m.newClient(sc)
	ms := &managedServer{
		cfg:    sc,
		client: client,
		byName: map[string]tunnel.MCPToolSummary{},
	}
	if err := client.Start(ctx); err != nil {
		m.log.Warn("failed to start local MCP server", "server_id", sc.ID, "error", SanitizeText(RedactSecrets(err.Error(), sc.SecretValues()), 256))
		// An OAuth2 server cannot be listed before the caller signs in. Advertise
		// the manifest-declared catalog instead of an empty server so tools and
		// widgets are discoverable and grants can be approved.
		if tunnel.IsCode(err, tunnel.ErrCodeAuthRequired) || hasOAuthAuth(sc) {
			m.applyDeclaredTools(ms)
		}
		return ms
	}
	tools, err := client.ListTools(ctx)
	if err != nil {
		m.log.Warn("failed initial MCP tools/list", "server_id", sc.ID, "error", SanitizeText(RedactSecrets(err.Error(), sc.SecretValues()), 256))
	} else {
		tools = applyDeclaredToolRestrictions(sc, tools)
		ms.revision = 1
		ms.tools = tools
		for _, t := range tools {
			ms.byName[t.Name] = t
		}
	}
	if prompts, perr := client.ListPrompts(ctx); perr == nil && len(prompts) > 0 {
		ms.prompts = prompts
	}
	if len(ms.tools) == 0 && hasOAuthAuth(sc) {
		m.applyDeclaredTools(ms)
	}
	return ms
}

func hasOAuthAuth(sc ServerConfig) bool {
	return sc.Auth != nil && sc.Auth.Type == "oauth2"
}

// newClient builds an MCP client for a server and wires the manager's local
// credential providers so offline `lma data` tokens can be used.
func (m *Manager) newClient(sc ServerConfig) *Client {
	client := NewClient(sc, m.clientVersion, m.log, func(serverID string) {
		_ = m.RefreshServer(context.Background(), serverID)
	})
	m.mu.RLock()
	tp := m.tokenProvider
	sp := m.staticProvider
	m.mu.RUnlock()
	if sc.Auth != nil && sc.Auth.Type == "oauth2" && tp != nil {
		serverID := sc.ID
		provider := sc.Auth.Provider
		if sc.Auth.CredentialKey != "" {
			provider = sc.Auth.CredentialKey
		}
		if provider == "" {
			provider = serverID
		}
		client.SetTokenProvider(func(ctx context.Context) (CallAuth, error) {
			return tp(ctx, serverID, provider)
		})
	}
	if sc.Auth != nil && isStaticAuthType(sc.Auth.Type) && sp != nil {
		serverID, key, kind, origin := sc.ID, sc.Auth.CredentialKey, sc.Auth.Type, sc.URL
		client.SetTokenProvider(func(ctx context.Context) (CallAuth, error) { return sp(ctx, serverID, key, kind, origin) })
	}
	return client
}

// applyDeclaredTools advertises manifest-declared tools when the live catalog is
// unavailable (typically because the server requires per-caller OAuth2).
func (m *Manager) applyDeclaredTools(ms *managedServer) {
	sc := ms.cfg
	if len(sc.DeclaredTools) == 0 {
		return
	}
	ms.declared = true
	ms.revision = 1
	ms.tools = nil
	ms.byName = map[string]tunnel.MCPToolSummary{}
	for _, dt := range sc.DeclaredTools {
		if !sc.ToolAllowed(dt.Name) {
			continue
		}
		schema := dt.InputSchema
		if len(strings.TrimSpace(string(schema))) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		summary := tunnel.MCPToolSummary{
			Name:                SanitizeText(dt.Name, MaxToolNameBytes),
			Description:         SanitizeText(dt.Description, MaxToolDescBytes),
			InputSchema:         schema,
			SchemaHash:          ComputeSchemaHash(schema, nil),
			ReadOnlyHint:        dt.ReadOnlyHint && !dt.DestructiveHint,
			DestructiveHint:     dt.DestructiveHint,
			InternalOnly:        dt.InternalOnly,
			RequireConfirmation: dt.RequireConfirmation || dt.DestructiveHint || declaresConfirmation(sc.RequireConfirmation, dt.Name),
		}
		if summary.Name == "" {
			continue
		}
		ms.tools = append(ms.tools, summary)
		ms.byName[summary.Name] = summary
	}
	m.log.Info("advertising manifest-declared mcp tools", "server_id", sc.ID, "tools", len(ms.tools))
}

func applyDeclaredToolRestrictions(
	cfg ServerConfig,
	tools []tunnel.MCPToolSummary,
) []tunnel.MCPToolSummary {
	declared := make(map[string]DeclaredTool, len(cfg.DeclaredTools))

	for _, tool := range cfg.DeclaredTools {
		declared[tool.Name] = tool
	}

	for i := range tools {
		dt, ok := declared[tools[i].Name]
		if !ok {
			continue
		}

		tools[i].InternalOnly =
			tools[i].InternalOnly || dt.InternalOnly

		tools[i].DestructiveHint =
			tools[i].DestructiveHint || dt.DestructiveHint

		tools[i].RequireConfirmation =
			tools[i].RequireConfirmation ||
				dt.RequireConfirmation ||
				dt.DestructiveHint

		if !dt.ReadOnlyHint || tools[i].DestructiveHint {
			tools[i].ReadOnlyHint = false
		}
	}

	return tools
}

func declaresConfirmation(patterns []string, tool string) bool {
	for _, pattern := range patterns {
		if pattern == "*" || pattern == tool {
			return true
		}
	}
	return false
}

// SyncDynamicServers reconciles servers supplied at runtime (for example the
// MCP servers declared by installed plugin manifests) with the manager.
// Servers declared in the local CLI config are never replaced or removed.
// Removed or disabled entries are closed; new or changed entries are started.
// Invalid entries are skipped with a warning instead of failing the catalog.
func (m *Manager) SyncDynamicServers(ctx context.Context, cfgs []ServerConfig) error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()

	static := make(map[string]bool, len(m.cfg.Servers))
	for _, sc := range m.cfg.Servers {
		static[strings.ToLower(sc.ID)] = true
	}

	desired := make(map[string]ServerConfig, len(cfgs))
	for i := range cfgs {
		sc := cfgs[i]
		if err := sc.NormalizeAndValidate(); err != nil {
			m.log.Warn("skipping invalid runtime mcp server", "server_id", SanitizeText(sc.ID, 64), "error", SanitizeText(err.Error(), 256))
			continue
		}
		if static[strings.ToLower(sc.ID)] {
			m.log.Warn("mcp server from a plugin collides with an mcp.yaml server; skipping", "server_id", sc.ID)
			continue
		}
		if !sc.IsEnabled() {
			continue
		}
		desired[sc.ID] = sc
	}

	var closing []*managedServer
	var starting []ServerConfig

	m.mu.Lock()
	for id := range m.dynamicIDs {
		if _, keep := desired[id]; keep {
			continue
		}
		if ms := m.servers[id]; ms != nil {
			closing = append(closing, ms)
			delete(m.servers, id)
		}
		delete(m.dynamicIDs, id)
	}
	for id, sc := range desired {
		fingerprint := serverFingerprint(sc)
		if prev, ok := m.dynamicIDs[id]; ok && prev == fingerprint {
			if ms := m.servers[id]; ms != nil {
				continue
			}
		}
		if ms := m.servers[id]; ms != nil {
			closing = append(closing, ms)
			delete(m.servers, id)
		}
		m.dynamicIDs[id] = fingerprint
		starting = append(starting, sc)
	}
	m.mu.Unlock()

	for _, ms := range closing {
		_ = ms.client.Close()
	}
	for _, sc := range starting {
		ms := m.startManagedServer(ctx, sc)
		m.mu.Lock()
		m.servers[sc.ID] = ms
		m.mu.Unlock()
	}

	if len(closing) > 0 || len(starting) > 0 {
		m.mu.RLock()
		cb := m.onCatalogUpdated
		m.mu.RUnlock()
		if cb != nil {
			if snap, _ := m.Snapshot(); snap != nil {
				cb(snap)
			}
		}
	}
	return nil
}

// serverFingerprint is a deterministic hash of the config fields that require a
// restart when changed. Map fields are sorted so repeated syncs are stable.
func serverFingerprint(sc ServerConfig) string {
	h := sha256.New()
	write := func(parts ...string) {
		for _, part := range parts {
			_, _ = h.Write([]byte(part))
			_, _ = h.Write([]byte{0})
		}
	}
	write(sc.ID, sc.Name, sc.Transport, sc.Command, sc.URL, sc.OwnerScope)
	write(strconv.FormatBool(sc.AllowRemoteHTTP), strconv.FormatBool(sc.IsEnabled()))
	write(strconv.FormatInt(int64(sc.Timeout), 10), strconv.Itoa(sc.MaxOutputBytes))
	write(strings.Join(sc.Args, "\x00"))
	write(strings.Join(sc.AllowTools, "\x00"))
	write(strings.Join(sc.DenyTools, "\x00"))
	write(strings.Join(sc.RequireConfirmation, "\x00"))
	for _, key := range sortedKeys(sc.Env) {
		write("env", key, sc.Env[key])
	}
	for _, key := range sortedKeys(sc.Headers) {
		write("header", key, sc.Headers[key])
	}
	if sc.Auth != nil {
		a := sc.Auth
		write("auth", strconv.Itoa(a.Version), a.Type, a.CredentialScope, a.CredentialKey, a.Provider, a.Inject, a.Header, a.EnvVar, a.LocalRef, a.AuthURL, a.TokenURL, a.ResourceURL, a.ClientID, a.ClientSecret)
		write(strings.Join(a.Scopes, "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Close shuts down all managed MCP server clients cleanly.
func (m *Manager) Close() error {
	m.mu.Lock()
	list := make([]*managedServer, 0, len(m.servers))
	for _, s := range m.servers {
		list = append(list, s)
	}
	m.servers = map[string]*managedServer{}
	m.mu.Unlock()

	for _, s := range list {
		_ = s.client.Close()
	}
	return nil
}

// RefreshServer re-queries tools/list for one server, atomically replaces its
// catalog with an incremented revision, and notifies listeners.
func (m *Manager) RefreshServer(ctx context.Context, serverID string) error {
	m.mu.RLock()
	ms := m.servers[serverID]
	m.mu.RUnlock()
	if ms == nil {
		return &tunnel.TunnelError{Code: tunnel.ErrCodeNotFound, Message: "unknown mcp server"}
	}
	tools, err := ms.client.ListTools(ctx)
	if err != nil {
		return err
	}
	tools = applyDeclaredToolRestrictions(ms.cfg, tools)
	byName := make(map[string]tunnel.MCPToolSummary, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
	}

	prompts, _ := ms.client.ListPrompts(ctx)

	m.mu.Lock()
	ms.revision++
	ms.tools = tools
	ms.prompts = prompts
	ms.byName = byName
	// A live catalog supersedes any manifest-declared bootstrap catalog.
	ms.declared = false
	cb := m.onCatalogUpdated
	m.mu.Unlock()

	if cb != nil {
		capSnap, _ := m.Snapshot()
		cb(capSnap)
	}
	return nil
}

// Snapshot returns the sanitized MCPCapability for tunnel registration/heartbeats
// and a boolean indicating whether at least one configured enabled server is healthy.
func (m *Manager) Snapshot() (*tunnel.MCPCapability, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ids := make([]string, 0, len(m.servers))
	for id := range m.servers {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	servers := make([]tunnel.MCPServerSummary, 0, len(ids))
	anyHealthy := false
	for _, id := range ids {
		ms := m.servers[id]
		healthy := ms.client.Healthy()
		// A manifest-declared catalog is servable as soon as the caller supplies
		// credentials, so do not report the server as broken just because the
		// unauthenticated catalog probe failed.
		if !healthy && ms.declared && len(ms.tools) > 0 {
			healthy = true
		}
		if healthy {
			anyHealthy = true
		}
		toolsCopy := make([]tunnel.MCPToolSummary, len(ms.tools))
		copy(toolsCopy, ms.tools)
		promptsCopy := make([]tunnel.MCPPromptSummary, len(ms.prompts))
		copy(promptsCopy, ms.prompts)
		servers = append(servers, tunnel.MCPServerSummary{
			ID:              ms.cfg.ID,
			Name:            ms.cfg.Name,
			Transport:       ms.cfg.Transport,
			OwnerScope:      ms.cfg.OwnerScope,
			ProtocolVersion: ms.client.ProtocolVersion(),
			CatalogRevision: ms.revision,
			Healthy:         healthy,
			Auth:            ms.cfg.AuthMetadata(),
			Tools:           toolsCopy,
			Prompts:         promptsCopy,
		})
	}
	return &tunnel.MCPCapability{Servers: servers}, anyHealthy || len(servers) == 0
}

// Call executes a permitted tool call against a configured local MCP server.
func (m *Manager) Call(ctx context.Context, req CallRequest) (CallResponse, error) {
	m.mu.RLock()
	ms := m.servers[req.ServerID]
	if ms == nil {
		m.mu.RUnlock()
		return CallResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeToolUnavailable,
			Message: fmt.Sprintf("mcp server %q is not configured or enabled on this connector", SanitizeText(req.ServerID, 64)),
		}
	}
	if !ms.cfg.ToolAllowed(req.ToolName) {
		m.mu.RUnlock()
		return CallResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeForbidden,
			Message: fmt.Sprintf("tool %q is forbidden by local connector policy", SanitizeText(req.ToolName, 64)),
		}
	}
	tool, ok := ms.byName[req.ToolName]
	rev := ms.revision
	client := ms.client
	declared := ms.declared
	cfg := ms.cfg
	m.mu.RUnlock()

	if !ok {
		return CallResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeToolUnavailable,
			Message: fmt.Sprintf("tool %q is not advertised by mcp server %q", SanitizeText(req.ToolName, 64), ms.cfg.ID),
		}
	}
	if err := ValidateToolExecution(
		tool.InternalOnly,
		req.Sensitive,
		tool.ReadOnlyHint,
		tool.DestructiveHint,
		tool.RequireConfirmation,
	); err != nil {
		return CallResponse{}, err
	}
	if !client.Healthy() {
		if !declared || len(cfg.DeclaredTools) == 0 {
			return CallResponse{}, &tunnel.TunnelError{
				Code:    tunnel.ErrCodeConnectionLost,
				Message: fmt.Sprintf("mcp server %q is not healthy", ms.cfg.ID),
			}
		}
		if req.Auth == nil || strings.TrimSpace(req.Auth.AccessToken) == "" {
			return CallResponse{}, &tunnel.TunnelError{
				Code:    tunnel.ErrCodeAuthRequired,
				Message: fmt.Sprintf("mcp server %q requires per-caller authentication before tools can be called", ms.cfg.ID),
			}
		}
		// The live catalog could not be listed without credentials, so use a
		// short-lived client that initializes with this caller's token. The token
		// (and any session) is never reused across callers.
		ephemeral := m.newClient(cfg)
		if err := ephemeral.Start(withCallAuth(ctx, req.Auth)); err != nil {
			_ = ephemeral.Close()
			return CallResponse{}, err
		}
		defer ephemeral.Close()
		client = ephemeral
	}
	if req.ExpectedSchemaHash != "" && req.ExpectedSchemaHash != tool.SchemaHash {
		return CallResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeSchemaChanged,
			Message: fmt.Sprintf("schema for tool %q on server %q changed since last approval", tool.Name, ms.cfg.ID),
		}
	}

	if req.Sensitive {
		ctx = WithSensitiveCall(ctx)
	}
	res, err := client.CallToolWithAuth(ctx, tool.Name, req.Arguments, req.Auth)
	if err != nil {
		return CallResponse{}, err
	}
	return CallResponse{
		ServerID:        ms.cfg.ID,
		ToolName:        tool.Name,
		CatalogRevision: rev,
		SchemaHash:      tool.SchemaHash,
		Result:          res,
	}, nil
}

// GetPrompt resolves an MCP prompt on a configured local MCP server.
func (m *Manager) GetPrompt(ctx context.Context, req PromptGetRequest) (PromptGetResponse, error) {
	m.mu.RLock()
	ms := m.servers[req.ServerID]
	if ms == nil {
		m.mu.RUnlock()
		return PromptGetResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeToolUnavailable,
			Message: fmt.Sprintf("mcp server %q is not configured or enabled on this connector", SanitizeText(req.ServerID, 64)),
		}
	}
	client := ms.client
	serverID := ms.cfg.ID
	m.mu.RUnlock()

	if !client.Healthy() {
		return PromptGetResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeConnectionLost,
			Message: fmt.Sprintf("mcp server %q is not healthy", serverID),
		}
	}
	res, err := client.GetPrompt(ctx, req.PromptName, req.Arguments)
	if err != nil {
		return PromptGetResponse{}, err
	}
	return PromptGetResponse{
		ServerID:   serverID,
		PromptName: req.PromptName,
		Result:     res,
	}, nil
}
