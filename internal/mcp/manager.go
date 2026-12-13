package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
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

type managedServer struct {
	cfg      ServerConfig
	client   *Client
	revision int64
	tools    []tunnel.MCPToolSummary
	prompts  []tunnel.MCPPromptSummary
	byName   map[string]tunnel.MCPToolSummary
}

// Manager supervises locally configured MCP servers on the CLI machine.
type Manager struct {
	cfg           Config
	clientVersion string
	log           *slog.Logger

	mu               sync.RWMutex
	servers          map[string]*managedServer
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
	for _, sc := range m.cfg.Servers {
		if !sc.IsEnabled() {
			continue
		}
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
		ms := &managedServer{
			cfg:    sc,
			client: client,
			byName: map[string]tunnel.MCPToolSummary{},
		}
		if err := client.Start(ctx); err != nil {
			m.log.Warn("failed to start local MCP server", "server_id", sc.ID, "error", SanitizeText(RedactSecrets(err.Error(), sc.SecretValues()), 256))
		} else {
			tools, err := client.ListTools(ctx)
			if err != nil {
				m.log.Warn("failed initial MCP tools/list", "server_id", sc.ID, "error", SanitizeText(RedactSecrets(err.Error(), sc.SecretValues()), 256))
			} else {
				ms.revision = 1
				ms.tools = tools
				for _, t := range tools {
					ms.byName[t.Name] = t
				}
			}
			if prompts, perr := client.ListPrompts(ctx); perr == nil && len(prompts) > 0 {
				ms.prompts = prompts
			}
		}
		m.mu.Lock()
		m.servers[sc.ID] = ms
		m.mu.Unlock()
	}
	return nil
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
	m.mu.RUnlock()

	if !ok {
		return CallResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeToolUnavailable,
			Message: fmt.Sprintf("tool %q is not advertised by mcp server %q", SanitizeText(req.ToolName, 64), ms.cfg.ID),
		}
	}
	if !client.Healthy() {
		return CallResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeConnectionLost,
			Message: fmt.Sprintf("mcp server %q is not healthy", ms.cfg.ID),
		}
	}
	if req.ExpectedSchemaHash != "" && req.ExpectedSchemaHash != tool.SchemaHash {
		return CallResponse{}, &tunnel.TunnelError{
			Code:    tunnel.ErrCodeSchemaChanged,
			Message: fmt.Sprintf("schema for tool %q on server %q changed since last approval", tool.Name, ms.cfg.ID),
		}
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
