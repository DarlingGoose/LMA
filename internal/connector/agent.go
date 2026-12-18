package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DarlingGoose/lma/internal/contextsize"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/opencode"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/selfupdate"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/webmcp"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

// ErrRestartRequested is returned by Agent.Run when a remote self-update has
// installed a new binary and requested an in-place restart of the CLI command.
var ErrRestartRequested = errors.New("connector restart requested after self-update")

// AgentConfig configures a multi-service connector agent that can advertise
// a local model server, MCP servers, and other services over one outbound tunnel.
type AgentConfig struct {
	ServerURL   string
	ConnectorID string
	Token       string
	// TokenProvider is called before each tunnel dial. It permits a projected
	// Secret to rotate without retaining a stale token across reconnects.
	TokenProvider     func() (string, error)
	DeviceName        string
	ClientVersion     string
	Capacity          int
	HeartbeatInterval time.Duration
	ReconnectMin      time.Duration
	ReconnectMax      time.Duration
	Logger            *slog.Logger
	HardwareProbe     func(context.Context) *tunnel.HardwareSummary
	OnConnected       func(generation int64)

	// Optional local model service. The shared model capability keeps existing
	// server routing compatible while Provider identifies the actual backend.
	EnableOllama               bool
	ModelProvider              string // ollama (default) or strata
	OllamaURL                  string
	StrataURL                  string
	StrataAPIKey               string
	AllowRemoteStrata          bool
	AllowRemoteOllama          bool
	MaxRAMPercent              int  // 1..100 ceiling; 0 = unlimited
	MaxVRAMPercent             int  // 1..100 ceiling; 0 = unlimited
	DisableAutoUnloadOnGPUBusy bool // when false (default), auto-unloads idle Ollama models when external GPU pressure is detected

	// Optional MCP service.
	MCPManager *mcp.Manager

	// Optional personal private data store service.
	DataStore *datastore.LocalStore

	// Optional sandboxed local file connector service.
	FileSandbox *files.Sandbox

	// Optional isolated OpenCode remote coding workspace.
	OpenCodeWorkspace *opencode.WorkspaceManager

	// Optional local web search & fetch MCP server (direct or local FlareSolverr).
	WebMCP *webmcp.Server

	// Optional local YAML command plugins (~/.config/lma/plugins/*.yaml) and
	// local SKILL.md directories (~/.config/lma/skills/*/SKILL.md).
	PluginRunner             *plugins.CommandRunner
	PluginsDir               string
	SkillsDir                string
	AllowRemotePluginInstall bool
	DisableRemotePluginEdit  bool
	AllowRemoteConfigEdit    bool
	FilesConfigPath          string
	OpenCodeConfigPath       string
	WebConfigPath            string
	DisableRemoteUpdate      bool
}

// Agent maintains one outbound tunnel to LMA and multiplexes configured local
// services over yamux streams.
type Agent struct {
	cfg       AgentConfig
	ollamaURL *url.URL
	wsURL     string
	log       *slog.Logger
	client    *http.Client
	probeHTTP *http.Client

	active           atomic.Int64
	inferenceMu      sync.RWMutex
	seq              atomic.Uint64
	updating         atomic.Bool
	restartRequested atomic.Bool

	mu         sync.RWMutex
	tasks      map[string]tunnel.TaskSummary
	activeSess *yamux.Session
	activeGen  int64
	runCancel  context.CancelFunc
	hbNow      chan struct{}
}

func NewAgent(cfg AgentConfig) (*Agent, error) {
	if strings.TrimSpace(cfg.ServerURL) == "" {
		return nil, errors.New("server URL is required")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("device token is required; run 'lma auth login' first")
	}
	if !cfg.EnableOllama && cfg.MCPManager == nil && cfg.DataStore == nil && cfg.FileSandbox == nil && cfg.OpenCodeWorkspace == nil && cfg.WebMCP == nil && (cfg.PluginRunner == nil || cfg.PluginRunner.Count() == 0) {
		return nil, errors.New("at least one local service (Ollama, MCP, Plugins, Web, Data, Files, or OpenCode) must be enabled")
	}
	var ollamaURL *url.URL
	if cfg.EnableOllama {
		var err error
		if cfg.ModelProvider == "" {
			cfg.ModelProvider = "ollama"
		}
		switch cfg.ModelProvider {
		case "ollama":
			ollamaURL, err = ValidateOllamaURL(cfg.OllamaURL, cfg.AllowRemoteOllama)
		case "strata":
			ollamaURL, err = ValidateStrataURL(cfg.StrataURL, cfg.AllowRemoteStrata)
		default:
			return nil, fmt.Errorf("unsupported model provider %q", cfg.ModelProvider)
		}
		if err != nil {
			return nil, err
		}
	}
	srvURL, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/"))
	if err != nil || srvURL == nil || srvURL.Host == "" {
		return nil, errors.New("invalid server URL")
	}
	wsScheme := "wss"
	if srvURL.Scheme == "http" {
		wsScheme = "ws"
	} else if srvURL.Scheme != "https" {
		return nil, errors.New("server URL must use https (or http for loopback)")
	}
	wsURL := wsScheme + "://" + srvURL.Host + srvURL.Path + "/v1/connectors/tunnel"

	if strings.TrimSpace(cfg.DeviceName) == "" {
		host, _ := os.Hostname()
		if host == "" {
			host = "lma-device"
		}
		cfg.DeviceName = host
	}
	if cfg.Capacity <= 0 {
		cfg.Capacity = tunnel.DefaultMaxConcurrent
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = tunnel.DefaultHeartbeatInterval
	}
	if cfg.ReconnectMin <= 0 {
		cfg.ReconnectMin = 1 * time.Second
	}
	if cfg.ReconnectMax <= 0 {
		cfg.ReconnectMax = 30 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.HardwareProbe == nil {
		cfg.HardwareProbe = ProbeHardware
	}
	if !cfg.DisableRemoteUpdate {
		if v := strings.TrimSpace(os.Getenv("LMA_DISABLE_REMOTE_UPDATE")); strings.EqualFold(v, "1") || strings.EqualFold(v, "true") {
			cfg.DisableRemoteUpdate = true
		}
	}
	a := &Agent{
		cfg:       cfg,
		ollamaURL: ollamaURL,
		wsURL:     wsURL,
		log:       cfg.Logger,
		client:    &http.Client{},
		probeHTTP: &http.Client{Timeout: 5 * time.Second},
		tasks:     map[string]tunnel.TaskSummary{},
		hbNow:     make(chan struct{}, 1),
	}
	if cfg.MCPManager != nil {
		cfg.MCPManager.SetOnCatalogUpdated(func(_ *tunnel.MCPCapability) {
			a.pushCatalogUpdate()
		})
	}
	return a, nil
}

func (a *Agent) fileSandbox() *files.Sandbox {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.FileSandbox
}

// SetFileSandbox hot-swaps the active file sandbox and triggers an immediate capability heartbeat.
// Returns the previous sandbox (if any) so the caller can close it after in-flight requests drain.
func (a *Agent) SetFileSandbox(sb *files.Sandbox) *files.Sandbox {
	a.mu.Lock()
	prev := a.cfg.FileSandbox
	a.cfg.FileSandbox = sb
	a.mu.Unlock()
	a.TriggerHeartbeat()
	return prev
}

func (a *Agent) openCodeWorkspace() *opencode.WorkspaceManager {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.OpenCodeWorkspace
}

// SetOpenCodeWorkspace hot-swaps the active OpenCode workspace manager and triggers an immediate capability heartbeat.
// Returns the previous manager (if any) so the caller can close it after in-flight requests drain.
func (a *Agent) SetOpenCodeWorkspace(mgr *opencode.WorkspaceManager) *opencode.WorkspaceManager {
	a.mu.Lock()
	prev := a.cfg.OpenCodeWorkspace
	a.cfg.OpenCodeWorkspace = mgr
	a.mu.Unlock()
	a.TriggerHeartbeat()
	return prev
}

func (a *Agent) webMCP() *webmcp.Server {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.WebMCP
}

// SetWebMCP hot-swaps the active WebMCP server and triggers an immediate capability heartbeat.
func (a *Agent) SetWebMCP(srv *webmcp.Server) {
	a.mu.Lock()
	a.cfg.WebMCP = srv
	a.mu.Unlock()
	a.TriggerHeartbeat()
}

// TriggerHeartbeat nudges the active heartbeat loop to push updated capabilities immediately.
func (a *Agent) TriggerHeartbeat() {
	if a.hbNow == nil {
		return
	}
	select {
	case a.hbNow <- struct{}{}:
	default:
	}
}

// Run maintains the outbound tunnel with exponential backoff and jitter until ctx
// is canceled, the server permanently rejects authentication/protocol, or a
// remote self-update requests an in-place process restart (ErrRestartRequested).
func (a *Agent) Run(ctx context.Context) error {
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	a.mu.Lock()
	a.runCancel = runCancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.runCancel = nil
		a.mu.Unlock()
	}()

	backoff := a.cfg.ReconnectMin
	for {
		if a.restartRequested.Load() {
			return ErrRestartRequested
		}
		if runCtx.Err() != nil {
			if a.restartRequested.Load() {
				return ErrRestartRequested
			}
			return nil
		}
		token := a.cfg.Token
		if a.cfg.TokenProvider != nil {
			var err error
			token, err = a.cfg.TokenProvider()
			if err != nil {
				return fmt.Errorf("reload connector credential: %w", err)
			}
		}
		connected, err := a.connectOnce(runCtx, token)
		if a.restartRequested.Load() {
			return ErrRestartRequested
		}
		if runCtx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrAuthRejected) || errors.Is(err, ErrUnsupported) {
			return err
		}
		if connected {
			backoff = a.cfg.ReconnectMin
		}
		jitter := time.Duration(rand.Int64N(int64(backoff/4) + 1))
		wait := backoff + jitter
		a.log.Warn("connector disconnected; scheduling reconnect", "retry_in", wait.String(), "reason", err)
		select {
		case <-runCtx.Done():
			if a.restartRequested.Load() {
				return ErrRestartRequested
			}
			return nil
		case <-time.After(wait):
		}
		backoff *= 2
		if backoff > a.cfg.ReconnectMax {
			backoff = a.cfg.ReconnectMax
		}
	}
}

func (a *Agent) snapshotCapabilities(ctx context.Context) (tunnel.Capabilities, bool) {
	var services []string
	var ollamaCap *tunnel.OllamaCapability
	var mcpCap *tunnel.MCPCapability
	var dataCap *tunnel.DataCapability
	var filesCap *tunnel.FilesCapability
	healthy := true

	if a.cfg.EnableOllama {
		services = append(services, a.cfg.ModelProvider)
		var oc *tunnel.OllamaCapability
		var err error
		if a.cfg.ModelProvider == "strata" {
			oc, err = DiscoverStrata(ctx, a.probeHTTP, a.ollamaURL.String(), a.cfg.StrataAPIKey, a.cfg.Capacity)
		} else {
			oc, err = DiscoverOllama(ctx, a.probeHTTP, a.ollamaURL.String(), a.cfg.Capacity)
		}
		if oc == nil {
			oc = &tunnel.OllamaCapability{Healthy: false, Capacity: a.cfg.Capacity}
		}
		ollamaCap = oc
		ollamaCap.Provider = a.cfg.ModelProvider
		if err != nil || !oc.Healthy {
			healthy = false
		}
	}
	if a.cfg.MCPManager != nil {
		services = append(services, "mcp")
		mc, mcpHealthy := a.cfg.MCPManager.Snapshot()
		mcpCap = mc
		if !mcpHealthy && !a.cfg.EnableOllama && a.cfg.DataStore == nil {
			healthy = false
		}
	}
	webSrv := a.webMCP()
	if webSrv != nil {
		if a.cfg.MCPManager == nil {
			services = append(services, "mcp")
		}
		services = append(services, "web")
		if mcpCap == nil {
			mcpCap = &tunnel.MCPCapability{}
		}
		mcpCap.Servers = append(mcpCap.Servers, webSrv.MCPSummary())
	}
	if a.cfg.PluginRunner != nil && a.cfg.PluginRunner.Count() > 0 {
		if a.cfg.MCPManager == nil && webSrv == nil {
			services = append(services, "mcp")
		}
		services = append(services, "plugins")
		if mcpCap == nil {
			mcpCap = &tunnel.MCPCapability{}
		}
		mcpCap.Servers = append(mcpCap.Servers, a.cfg.PluginRunner.MCPSummaries()...)
	}
	if a.cfg.DataStore != nil {
		services = append(services, "data")
		dataCap = &tunnel.DataCapability{
			Healthy:          true,
			SchemaVersion:    a.cfg.DataStore.SchemaVersion(),
			EncryptedAtRest:  a.cfg.DataStore.Encrypted(),
			WriterGeneration: a.cfg.DataStore.WriterGeneration(),
		}
	}
	if sb := a.fileSandbox(); sb != nil {
		services = append(services, "files")
		filesCap = sb.Capability()
	}
	var openCodeCap *tunnel.OpenCodeCapability
	if ocMgr := a.openCodeWorkspace(); ocMgr != nil {
		services = append(services, "opencode")
		openCodeCap = &tunnel.OpenCodeCapability{
			Enabled:     true,
			Repos:       ocMgr.RepoLabels(),
			ExecuteMode: ocMgr.ExecuteMode(),
		}
	}

	var pluginsCap *tunnel.PluginsCapability
	if strings.TrimSpace(a.cfg.PluginsDir) != "" || strings.TrimSpace(a.cfg.SkillsDir) != "" || a.cfg.AllowRemoteConfigEdit {
		pluginsCap = &tunnel.PluginsCapability{
			Enabled:               true,
			AllowRemoteInstall:    a.cfg.AllowRemotePluginInstall,
			AllowRemoteEdit:       !a.cfg.DisableRemotePluginEdit,
			AllowRemoteConfigEdit: a.cfg.AllowRemoteConfigEdit,
			Installed:             plugins.ListInstalledSummaries(a.cfg.PluginsDir),
			Widgets:               a.cfg.PluginRunner.WidgetSummaries(),
			Skills:                plugins.CollectLocalSkills(a.cfg.PluginsDir, a.cfg.SkillsDir, a.log),
		}
		if a.cfg.MCPManager != nil && strings.TrimSpace(a.cfg.PluginsDir) != "" {
			// Capability snapshots run on every heartbeat. Validation diagnostics
			// below remain visible without repeating the normal load summary.
			installed := plugins.LoadDir(a.cfg.PluginsDir, nil)
			widgets, diagnostics := plugins.MCPWidgetSummariesWithDiagnostics(installed.Plugins, mcpCap)
			pluginsCap.Widgets = append(pluginsCap.Widgets, widgets...)
			for _, diagnostic := range diagnostics {
				a.log.Warn("MCP widget not advertised", "plugin_id", diagnostic.PluginID, "widget_id", diagnostic.WidgetID, "property", diagnostic.Property, "reason", diagnostic.Reason)
			}
		}
		expanded, diagnostics := plugins.ExpandWidgetSummariesWithDiagnostics(a.cfg.PluginsDir, pluginsCap.Widgets)
		pluginsCap.Widgets = expanded
		for _, diagnostic := range diagnostics {
			a.log.Warn("widget not advertised after component expansion", "plugin_id", diagnostic.PluginID, "widget_id", diagnostic.WidgetID, "property", diagnostic.Property, "reason", diagnostic.Reason)
		}
	}

	var hw *tunnel.HardwareSummary
	if a.cfg.EnableOllama {
		hw = a.cfg.HardwareProbe(ctx)
		if a.cfg.ModelProvider != "strata" {
			activeReqs := int(a.active.Load())
			EvaluateExternalGPUPressure(hw, ollamaCap, activeReqs)
			if hw != nil && hw.ExternalGPUBusy && activeReqs == 0 && ollamaCap != nil && len(ollamaCap.RunningModels) > 0 && !a.cfg.DisableAutoUnloadOnGPUBusy {
				names := make([]string, 0, len(ollamaCap.RunningModels))
				for _, rm := range ollamaCap.RunningModels {
					names = append(names, rm.Name)
				}
				if unloaded, uerr := UnloadOllamaModels(ctx, a.probeHTTP, a.ollamaURL.String(), names); unloaded > 0 {
					a.log.Info("auto-unloaded idle Ollama models due to external GPU pressure",
						"reason", hw.ExternalGPUBusyReason,
						"unloaded", unloaded,
					)
					// Refresh running models + hardware snapshot so heartbeat reflects freed VRAM.
					if refreshed, rerr := DiscoverOllama(ctx, a.probeHTTP, a.ollamaURL.String(), a.cfg.Capacity); rerr == nil && refreshed != nil {
						ollamaCap = refreshed
					}
					hw = a.cfg.HardwareProbe(ctx)
					EvaluateExternalGPUPressure(hw, ollamaCap, 0)
				} else if uerr != nil {
					a.log.Warn("failed to auto-unload idle Ollama models on GPU pressure", "err", uerr)
				}
			}
		}
	}
	contextsize.AnnotateModels(ollamaCap, hw)
	if mcpCap != nil {
		mcpCap.SensitiveExecutionVersion =
			tunnel.SensitiveExecutionVersion
	}
	return tunnel.Capabilities{
		Services: services,
		Ollama:   ollamaCap,
		MCP:      mcpCap,
		Files:    filesCap,
		Data:     dataCap,
		Plugins:  pluginsCap,
		OpenCode: openCodeCap,
		RemoteUpdate: &tunnel.RemoteUpdateCapability{
			Supported: true,
			Enabled:   !a.cfg.DisableRemoteUpdate,
			OS:        runtime.GOOS,
			Arch:      runtime.GOARCH,
		},
		Hardware: hw,
	}, healthy
}

func (a *Agent) pushCatalogUpdate() {
	a.mu.RLock()
	ysess := a.activeSess
	gen := a.activeGen
	a.mu.RUnlock()
	if ysess == nil || gen == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	caps, healthy := a.snapshotCapabilities(ctx)
	payload := tunnel.HeartbeatPayload{
		ConnectorGeneration: gen,
		Sequence:            a.seq.Add(1),
		Timestamp:           time.Now().UTC(),
		Healthy:             healthy,
		ActiveCount:         int(a.active.Load()),
		Tasks:               a.snapshotTasks(),
		Capabilities:        &caps,
	}
	_ = sendControlStream(ysess, tunnel.StreamMCPCatalog, gen, payload)
}

func (a *Agent) connectOnce(ctx context.Context, token string) (bool, error) {
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+token)

	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	ws, resp, err := dialer.DialContext(ctx, a.wsURL, hdr)
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return false, ErrAuthRejected
		}
		return false, err
	}
	defer ws.Close()

	caps, _ := a.snapshotCapabilities(ctx)
	reg := tunnel.RegisterRequest{
		Type:              "register",
		ProtocolVersion:   tunnel.ProtocolVersion,
		SupportedVersions: []int{tunnel.ProtocolVersion},
		ConnectorID:       a.cfg.ConnectorID,
		InstanceNonce:     uuid.NewString(),
		ClientVersion:     a.cfg.ClientVersion,
		DeviceName:        a.cfg.DeviceName,
		Capacity:          a.cfg.Capacity,
		Capabilities:      caps,
	}
	_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := ws.WriteJSON(reg); err != nil {
		return false, err
	}
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var ack tunnel.RegisterResponse
	if err := ws.ReadJSON(&ack); err != nil {
		return false, err
	}
	if ack.Type != "registered" {
		switch ack.ErrorCode {
		case tunnel.ErrCodeUnauthenticated, tunnel.ErrCodeForbidden:
			return false, fmt.Errorf("%w: %s", ErrAuthRejected, ack.ErrorMessage)
		case tunnel.ErrCodeProtocolUnsupported:
			return false, fmt.Errorf("%w: %s", ErrUnsupported, ack.ErrorMessage)
		default:
			return false, fmt.Errorf("registration failed (%s): %s", ack.ErrorCode, ack.ErrorMessage)
		}
	}
	_ = ws.SetReadDeadline(time.Time{})
	_ = ws.SetWriteDeadline(time.Time{})

	ycfg := yamux.DefaultConfig()
	ycfg.EnableKeepAlive = true
	ycfg.KeepAliveInterval = 15 * time.Second
	ycfg.LogOutput = io.Discard
	ysess, err := yamux.Client(tunnel.NewWSConn(ws), ycfg)
	if err != nil {
		return false, err
	}
	defer ysess.Close()

	a.seq.Store(0)
	a.mu.Lock()
	a.activeSess = ysess
	a.activeGen = ack.ConnectorGeneration
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.activeSess == ysess {
			a.activeSess = nil
			a.activeGen = 0
		}
		a.mu.Unlock()
	}()

	a.log.Info("connector connected",
		"connector_id", a.cfg.ConnectorID,
		"device_name", a.cfg.DeviceName,
		"generation", ack.ConnectorGeneration,
		"services", caps.Services,
	)
	if a.cfg.OnConnected != nil {
		a.cfg.OnConnected(ack.ConnectorGeneration)
	}

	sessCtx, sessCancel := context.WithCancel(ctx)
	defer sessCancel()

	go func() {
		<-sessCtx.Done()
		_ = ysess.Close()
		_ = ws.Close()
	}()

	hbInterval := a.cfg.HeartbeatInterval
	if ack.HeartbeatIntervalMS > 0 {
		serverInterval := time.Duration(ack.HeartbeatIntervalMS) * time.Millisecond
		if serverInterval < hbInterval {
			hbInterval = serverInterval
		}
	}
	go a.heartbeatLoop(sessCtx, ysess, ack.ConnectorGeneration, hbInterval)

	for {
		stream, err := ysess.AcceptStream()
		if err != nil {
			return true, err
		}
		go a.handleStream(sessCtx, stream, ack.ConnectorGeneration)
	}
}

func (a *Agent) heartbeatLoop(ctx context.Context, ysess *yamux.Session, gen int64, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	sendOne := func() bool {
		caps, healthy := a.snapshotCapabilities(ctx)
		payload := tunnel.HeartbeatPayload{
			ConnectorGeneration: gen,
			Sequence:            a.seq.Add(1),
			Timestamp:           time.Now().UTC(),
			Healthy:             healthy,
			ActiveCount:         int(a.active.Load()),
			Tasks:               a.snapshotTasks(),
			Capabilities:        &caps,
		}
		if err := sendControlStream(ysess, tunnel.StreamHeartbeat, gen, payload); err != nil {
			_ = ysess.Close()
			return false
		}
		return true
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !sendOne() {
				return
			}
		case <-a.hbNow:
			if !sendOne() {
				return
			}
		}
	}
}

func sendControlStream(ysess *yamux.Session, streamType byte, gen int64, hb tunnel.HeartbeatPayload) error {
	stream, err := ysess.OpenStream()
	if err != nil {
		return err
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
		RequestID:           uuid.NewString(),
		ConnectorGeneration: gen,
	}); err != nil {
		return err
	}
	raw, err := json.Marshal(hb)
	if err != nil {
		return err
	}
	if err := tunnel.WriteChunk(stream, raw); err != nil {
		return err
	}
	if err := tunnel.WriteEOF(stream); err != nil {
		return err
	}
	_, respEnv, err := tunnel.ReadStreamHeader(stream)
	if err != nil {
		return err
	}
	if respEnv.ErrorCode != "" {
		return fmt.Errorf("control stream rejected: %s", respEnv.ErrorCode)
	}
	return nil
}

func (a *Agent) tryAcquire() bool {
	capVal := int64(a.cfg.Capacity)
	for {
		cur := a.active.Load()
		if cur >= capVal {
			return false
		}
		if a.active.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (a *Agent) addTask(t tunnel.TaskSummary) {
	a.mu.Lock()
	a.tasks[t.ID] = t
	a.mu.Unlock()
}

func (a *Agent) removeTask(id string) {
	a.mu.Lock()
	delete(a.tasks, id)
	a.mu.Unlock()
}

func (a *Agent) snapshotTasks() []tunnel.TaskSummary {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]tunnel.TaskSummary, 0, len(a.tasks))
	for _, t := range a.tasks {
		out = append(out, t)
	}
	return out
}

func (a *Agent) handleStream(parentCtx context.Context, stream *yamux.Stream, gen int64) {
	defer stream.Close()
	streamType, env, err := tunnel.ReadStreamHeader(stream)
	if err != nil {
		return
	}

	// Read bounded request payload.
	var bodyBuf bytes.Buffer
	maxReq := int64(4 << 20)
	if env.MaxPayloadBytes > 0 && env.MaxPayloadBytes < maxReq {
		maxReq = env.MaxPayloadBytes
	}
	for {
		chunk, err := tunnel.ReadChunk(stream, tunnel.MaxChunkBytes)
		if err == io.EOF {
			break
		}
		if err != nil {
			return
		}
		if int64(bodyBuf.Len()+len(chunk)) > maxReq {
			writeStreamErr(stream, streamType, env.RequestID, gen, tunnel.ErrCodeForbidden, "request payload exceeds limit")
			return
		}
		bodyBuf.Write(chunk)
	}

	switch streamType {
	case tunnel.StreamModel:
		if !a.cfg.EnableOllama {
			writeStreamErr(stream, streamType, env.RequestID, gen, tunnel.ErrCodeProtocolUnsupported, "ollama service is not enabled on this connector")
			return
		}
		if a.cfg.ModelProvider == "strata" {
			a.handleStrataStream(parentCtx, stream, env, gen, bodyBuf.Bytes())
		} else {
			a.handleOllamaStream(parentCtx, stream, env, gen, bodyBuf.Bytes())
		}
	case tunnel.StreamMCPCall:
		if a.cfg.MCPManager == nil && a.webMCP() == nil && (a.cfg.PluginRunner == nil || a.cfg.PluginRunner.Count() == 0) {
			writeStreamErr(stream, streamType, env.RequestID, gen, tunnel.ErrCodeProtocolUnsupported, "mcp service is not enabled on this connector")
			return
		}
		a.handleMCPCallStream(parentCtx, stream, env, gen, bodyBuf.Bytes())
	case tunnel.StreamData:
		if a.cfg.DataStore == nil {
			writeStreamErr(stream, streamType, env.RequestID, gen, tunnel.ErrCodeProtocolUnsupported, "data store service is not enabled on this connector")
			return
		}
		a.handleDataStream(parentCtx, stream, env, gen, bodyBuf.Bytes())
	case tunnel.StreamFile:
		sb := a.fileSandbox()
		if sb == nil {
			writeStreamErr(stream, streamType, env.RequestID, gen, tunnel.ErrCodeProtocolUnsupported, "file connector service is not enabled on this connector")
			return
		}
		reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
		defer stop()
		sb.HandleFileStream(reqCtx, stream, env, gen, bodyBuf.Bytes())
	case tunnel.StreamExecute:
		if env.Service == "opencode" {
			ocMgr := a.openCodeWorkspace()
			if ocMgr == nil {
				writeStreamErr(stream, streamType, env.RequestID, gen, tunnel.ErrCodeProtocolUnsupported, "opencode workspace is not enabled on this connector")
				return
			}
			reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
			defer stop()
			ocMgr.HandleTunnelStream(reqCtx, stream, env, gen, bodyBuf.Bytes())
			return
		}
		sb := a.fileSandbox()
		if sb == nil {
			writeStreamErr(stream, streamType, env.RequestID, gen, tunnel.ErrCodeProtocolUnsupported, "file execution service is not enabled on this connector")
			return
		}
		reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
		defer stop()
		sb.HandleExecuteStream(reqCtx, stream, env, gen, bodyBuf.Bytes())
	case tunnel.StreamPluginManage:
		a.handlePluginManageStream(parentCtx, stream, env, gen, bodyBuf.Bytes())
	case tunnel.StreamWidgetAsset:
		a.handleWidgetAssetStream(stream, env, gen, bodyBuf.Bytes())
	case tunnel.StreamWidgetEvent:
		reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
		defer stop()
		a.handleWidgetEventStream(reqCtx, stream, env, gen, bodyBuf.Bytes())
	case tunnel.StreamSelfUpdate:
		a.handleSelfUpdateStream(parentCtx, stream, env, gen, bodyBuf.Bytes())
	default:
		writeStreamErr(stream, streamType, env.RequestID, gen, tunnel.ErrCodeProtocolUnsupported, fmt.Sprintf("unsupported stream type 0x%02x", streamType))
	}
}

func (a *Agent) handleDataStream(parentCtx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
	defer stop()
	if !env.Deadline.IsZero() {
		var cancelDeadline context.CancelFunc
		reqCtx, cancelDeadline = context.WithDeadline(reqCtx, env.Deadline)
		defer cancelDeadline()
	}
	respBytes := datastore.HandleLocalRPC(reqCtx, a.cfg.DataStore, body)
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamData, tunnel.StreamEnvelope{
		RequestID:           env.RequestID,
		ConnectorGeneration: gen,
		Service:             "data",
		ContentType:         "application/json",
		StatusCode:          http.StatusOK,
	}); err != nil {
		return
	}
	_ = tunnel.WriteChunk(stream, respBytes)
	_ = tunnel.WriteEOF(stream)
}

func writeStreamErr(stream *yamux.Stream, streamType byte, reqID string, gen int64, code, msg string) {
	_ = tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
		RequestID:           reqID,
		ConnectorGeneration: gen,
		ErrorCode:           code,
		ErrorMessage:        mcp.SanitizeText(msg, mcp.MaxErrorBytes),
	})
	_ = tunnel.WriteEOF(stream)
}

func (a *Agent) handleOllamaStream(parentCtx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	if err := ValidateOllamaEndpoint(env.Method, env.TargetID); err != nil {
		writeStreamErr(stream, tunnel.StreamModel, env.RequestID, gen, tunnel.ErrCodeForbidden, err.Error())
		return
	}
	if err := a.checkMemoryLimits(parentCtx, env.TargetID); err != nil {
		writeStreamErr(stream, tunnel.StreamModel, env.RequestID, gen, tunnel.ErrCodeConnectorBusy, err.Error())
		return
	}
	if !a.tryAcquire() {
		writeStreamErr(stream, tunnel.StreamModel, env.RequestID, gen, tunnel.ErrCodeConnectorBusy, "connector is at local concurrency limit")
		return
	}
	reqID := env.RequestID
	if reqID == "" {
		reqID = uuid.NewString()
	}
	a.addTask(tunnel.TaskSummary{
		ID:        reqID,
		Service:   "ollama",
		Kind:      env.Method + " " + env.TargetID,
		TargetID:  env.TargetID,
		StartedAt: time.Now().UTC(),
	})
	defer func() {
		a.active.Add(-1)
		a.removeTask(reqID)
	}()

	reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
	defer stop()
	if !env.Deadline.IsZero() {
		var cancelDeadline context.CancelFunc
		reqCtx, cancelDeadline = context.WithDeadline(reqCtx, env.Deadline)
		defer cancelDeadline()
	}
	if isInferenceEndpoint(env.TargetID) {
		release, err := guardSingleLoadedModel(reqCtx, &a.inferenceMu, a.client, a.ollamaURL.String(), env, body)
		if err != nil {
			writeStreamErr(stream, tunnel.StreamModel, reqID, gen, tunnel.ErrCodeUpstreamError, err.Error())
			return
		}
		defer release()
	}

	targetURL := a.ollamaURL.String() + env.TargetID
	httpReq, err := http.NewRequestWithContext(reqCtx, strings.ToUpper(env.Method), targetURL, bytes.NewReader(body))
	if err != nil {
		writeStreamErr(stream, tunnel.StreamModel, reqID, gen, tunnel.ErrCodeUpstreamError, "failed to build local Ollama request")
		return
	}
	if env.ContentType != "" {
		httpReq.Header.Set("Content-Type", env.ContentType)
	} else if len(body) > 0 {
		httpReq.Header.Set("Content-Type", "application/json")
	}

	resp, err := a.client.Do(httpReq)
	if err != nil {
		code := tunnel.ErrCodeUpstreamError
		if errors.Is(reqCtx.Err(), context.Canceled) {
			code = tunnel.ErrCodeCancelled
		} else if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			code = tunnel.ErrCodeDeadlineExceeded
		}
		writeStreamErr(stream, tunnel.StreamModel, reqID, gen, code, "local Ollama request failed")
		return
	}
	defer resp.Body.Close()

	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamModel, tunnel.StreamEnvelope{
		RequestID:           reqID,
		ConnectorGeneration: gen,
		StatusCode:          resp.StatusCode,
		ContentType:         resp.Header.Get("Content-Type"),
	}); err != nil {
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, resp.Body, 16*1024)
}

func (a *Agent) handleMCPCallStream(parentCtx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	if env.Method == "prompts/get" {
		a.handleMCPPromptGetStream(parentCtx, stream, env, gen, body)
		return
	}
	if env.Method == "resources/read" {
		a.handleMCPUIResourceReadStream(parentCtx, stream, env, gen, body)
		return
	}
	var callReq mcp.CallRequest
	if err := json.Unmarshal(body, &callReq); err != nil || callReq.ServerID == "" || callReq.ToolName == "" {
		writeStreamErr(stream, tunnel.StreamMCPCall, env.RequestID, gen, tunnel.ErrCodeForbidden, "invalid MCP call request")
		return
	}
	required := env.RequiredSensitiveExecutionVersion

	if (callReq.Sensitive &&
		required != tunnel.SensitiveExecutionVersion) ||
		(!callReq.Sensitive && required != 0) {
		writeStreamErr(
			stream,
			tunnel.StreamMCPCall,
			env.RequestID,
			gen,
			tunnel.ErrCodeForbidden,
			"sensitive execution protocol mismatch",
		)
		return
	}
	if !a.tryAcquire() {
		writeStreamErr(stream, tunnel.StreamMCPCall, env.RequestID, gen, tunnel.ErrCodeConnectorBusy, "connector is at local concurrency limit")
		return
	}
	reqID := env.RequestID
	if reqID == "" {
		reqID = uuid.NewString()
	}
	// Task summary contains only safe IDs, never tool arguments.
	a.addTask(tunnel.TaskSummary{
		ID:        reqID,
		Service:   "mcp",
		Kind:      "tools/call",
		TargetID:  callReq.ServerID + "/" + callReq.ToolName,
		StartedAt: time.Now().UTC(),
	})
	defer func() {
		a.active.Add(-1)
		a.removeTask(reqID)
	}()

	reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
	defer stop()
	if !env.Deadline.IsZero() {
		var cancelDeadline context.CancelFunc
		reqCtx, cancelDeadline = context.WithDeadline(reqCtx, env.Deadline)
		defer cancelDeadline()
	}

	var (
		callResp mcp.CallResponse
		err      error
	)
	if webSrv := a.webMCP(); callReq.ServerID == webmcp.MCPServerID && webSrv != nil {
		if callReq.Sensitive {
			writeStreamErr(
				stream,
				tunnel.StreamMCPCall,
				reqID,
				gen,
				tunnel.ErrCodeForbidden,
				"web tools do not support sensitive execution",
			)
			return
		}

		callResp, err = webSrv.CallMCP(reqCtx, a.cfg.ConnectorID, callReq.ToolName, callReq.Arguments)
	} else if a.cfg.PluginRunner != nil && a.cfg.PluginRunner.Handles(callReq.ServerID) {
		if callReq.Sensitive {
			reqCtx = mcp.WithSensitiveCall(reqCtx)
		}

		callResp, err = a.cfg.PluginRunner.CallMCPWithAuth(
			reqCtx,
			callReq.ServerID,
			callReq.ToolName,
			callReq.Arguments,
			callReq.Auth,
		)
	} else if a.cfg.MCPManager != nil {
		callResp, err = a.cfg.MCPManager.Call(reqCtx, callReq)
	} else {
		err = errors.New("requested MCP server is not enabled on this connector")
	}
	if err != nil {
		code := tunnel.ErrCodeUpstreamError
		msg := err.Error()
		var te *tunnel.TunnelError
		if errors.As(err, &te) {
			code = te.Code
			msg = te.Message
		}
		if callReq.Sensitive {
			msg = "internal tool execution failed"
		}
		writeStreamErr(stream, tunnel.StreamMCPCall, reqID, gen, code, msg)
		return
	}

	raw, err := json.Marshal(callResp)
	if err != nil {
		writeStreamErr(stream, tunnel.StreamMCPCall, reqID, gen, tunnel.ErrCodeUpstreamError, "failed to encode MCP tool result")
		return
	}
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamMCPCall, tunnel.StreamEnvelope{
		RequestID:           reqID,
		ConnectorGeneration: gen,
		StatusCode:          http.StatusOK,
		ContentType:         "application/json",
	}); err != nil {
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, bytes.NewReader(raw), 16*1024)
}

func (a *Agent) handleMCPPromptGetStream(parentCtx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	var promptReq mcp.PromptGetRequest
	if err := json.Unmarshal(body, &promptReq); err != nil || promptReq.ServerID == "" || promptReq.PromptName == "" {
		writeStreamErr(stream, tunnel.StreamMCPCall, env.RequestID, gen, tunnel.ErrCodeForbidden, "invalid MCP prompt request")
		return
	}
	reqID := env.RequestID
	if reqID == "" {
		reqID = uuid.NewString()
	}
	reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
	defer stop()
	if !env.Deadline.IsZero() {
		var cancelDeadline context.CancelFunc
		reqCtx, cancelDeadline = context.WithDeadline(reqCtx, env.Deadline)
		defer cancelDeadline()
	}
	if a.cfg.MCPManager == nil {
		writeStreamErr(stream, tunnel.StreamMCPCall, reqID, gen, tunnel.ErrCodeToolUnavailable, "mcp manager is not enabled on this connector")
		return
	}
	resp, err := a.cfg.MCPManager.GetPrompt(reqCtx, promptReq)
	if err != nil {
		code := tunnel.ErrCodeUpstreamError
		var te *tunnel.TunnelError
		if errors.As(err, &te) && te.Code != "" {
			code = te.Code
		}
		writeStreamErr(stream, tunnel.StreamMCPCall, reqID, gen, code, mcp.SanitizeText(err.Error(), mcp.MaxErrorBytes))
		return
	}
	payload, err := json.Marshal(resp)
	if err != nil {
		writeStreamErr(stream, tunnel.StreamMCPCall, reqID, gen, tunnel.ErrCodeUpstreamError, "failed to encode MCP prompt response")
		return
	}
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamMCPCall, tunnel.StreamEnvelope{
		RequestID:           reqID,
		ConnectorGeneration: gen,
		StatusCode:          http.StatusOK,
		ContentType:         "application/json",
	}); err != nil {
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, bytes.NewReader(payload), 16*1024)
}

func (a *Agent) handleMCPUIResourceReadStream(parentCtx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	var readReq mcp.UIResourceRequest
	if json.Unmarshal(body, &readReq) != nil || readReq.ServerID == "" || readReq.ToolName == "" || (readReq.Format != "app" && readReq.Format != "a2ui") {
		writeStreamErr(stream, tunnel.StreamMCPCall, env.RequestID, gen, tunnel.ErrCodeForbidden, "invalid MCP UI resource request")
		return
	}
	if a.cfg.MCPManager == nil {
		writeStreamErr(stream, tunnel.StreamMCPCall, env.RequestID, gen, tunnel.ErrCodeToolUnavailable, "mcp manager is not enabled on this connector")
		return
	}
	reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
	defer stop()
	if !env.Deadline.IsZero() {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithDeadline(reqCtx, env.Deadline)
		defer cancel()
	}
	resp, err := a.cfg.MCPManager.ReadUIResource(reqCtx, readReq)
	if err != nil {
		code := tunnel.ErrCodeUpstreamError
		var te *tunnel.TunnelError
		if errors.As(err, &te) && te.Code != "" {
			code = te.Code
		}
		writeStreamErr(stream, tunnel.StreamMCPCall, env.RequestID, gen, code, "MCP UI resource unavailable")
		return
	}
	payload, err := json.Marshal(resp)
	if err != nil {
		writeStreamErr(stream, tunnel.StreamMCPCall, env.RequestID, gen, tunnel.ErrCodeUpstreamError, "failed to encode MCP UI resource")
		return
	}
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamMCPCall, tunnel.StreamEnvelope{RequestID: env.RequestID, ConnectorGeneration: gen, StatusCode: http.StatusOK, ContentType: "application/json"}); err != nil {
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, bytes.NewReader(payload), 16*1024)
}

func atomicWriteConfigYAML(destPath, content string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return err
	}
	tmp := destPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, destPath)
}

func (a *Agent) resolveConfigPath(kind string) (string, string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "web":
		p := strings.TrimSpace(a.cfg.WebConfigPath)
		if p == "" {
			var err error
			p, err = webmcp.DefaultConfigPath()
			if err != nil {
				return "", "", err
			}
		}
		return p, "web.yaml", nil
	case "files":
		p := strings.TrimSpace(a.cfg.FilesConfigPath)
		if p == "" {
			var err error
			p, err = files.DefaultConfigPath()
			if err != nil {
				return "", "", err
			}
		}
		return p, "files.yaml", nil
	case "opencode":
		p := strings.TrimSpace(a.cfg.OpenCodeConfigPath)
		if p == "" {
			var err error
			p, err = opencode.DefaultConfigPath()
			if err != nil {
				return "", "", err
			}
		}
		return p, "opencode.yaml", nil
	default:
		return "", "", fmt.Errorf("unsupported config kind %q", kind)
	}
}

func (a *Agent) handlePluginManageStream(ctx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	reqID := env.RequestID
	if reqID == "" {
		reqID = uuid.NewString()
	}
	var req plugins.RemoteManageRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeStreamErr(stream, tunnel.StreamPluginManage, reqID, gen, tunnel.ErrCodeForbidden, "invalid plugin management request")
		return
	}

	dir := a.cfg.PluginsDir
	action := strings.ToLower(strings.TrimSpace(req.Action))

	switch action {
	case "get_plugin", "save_plugin":
		if a.cfg.DisableRemotePluginEdit || strings.TrimSpace(dir) == "" {
			writeStreamErr(stream, tunnel.StreamPluginManage, reqID, gen, tunnel.ErrCodeForbidden, "remote plugin YAML editing is disabled on this connector")
			return
		}
	case "get_config", "save_config":
		if !a.cfg.AllowRemoteConfigEdit {
			writeStreamErr(stream, tunnel.StreamPluginManage, reqID, gen, tunnel.ErrCodeForbidden, "remote config editing is disabled on this connector; opt in with 'allow_remote_config_edit: true' in ~/.config/lma/config.yaml or 'lma connect --allow-remote-config-edit'")
			return
		}
	default:
		if !a.cfg.AllowRemotePluginInstall || strings.TrimSpace(dir) == "" {
			writeStreamErr(stream, tunnel.StreamPluginManage, reqID, gen, tunnel.ErrCodeForbidden, "remote plugin install is disabled on this connector; start with 'lma connect --allow-remote-plugin-install' to opt in")
			return
		}
	}

	var targetID string
	var respYAML string
	var respConfigKind, respConfigName string
	var componentPreview *plugins.ComponentInstallPreview
	var componentLock *plugins.ComponentLock
	var opErr error
	reloadPlugins := false

	switch action {
	case "install", "preview_install":
		if strings.TrimSpace(req.ExpectedSHA256) != "" {
			if actual := plugins.ManifestSHA256(req.YAMLManifest); !strings.EqualFold(actual, strings.TrimSpace(req.ExpectedSHA256)) {
				opErr = errors.New("manifest SHA-256 mismatch")
				break
			}
		}
		p, err := plugins.ParseYAML(req.YAMLManifest)
		if err != nil {
			opErr = err
			break
		}
		if missing := plugins.CheckDependencies(p); len(missing) > 0 {
			opErr = plugins.FormatMissingDependenciesError(missing)
			break
		}
		targetID = p.ID
		destPath := filepath.Join(dir, p.ID+".yaml")
		if p.ComponentContractVersion == 1 {
			catalog, err := plugins.LoadComponentBundles(dir)
			if err != nil {
				opErr = err
				break
			}
			for _, remote := range req.ComponentBundles {
				if remote.ManifestSHA256 == "" || plugins.ManifestSHA256(remote.YAMLManifest) != remote.ManifestSHA256 {
					opErr = errors.New("component dependency manifest hash mismatch")
					break
				}
				dep, err := plugins.ParseYAML(remote.YAMLManifest)
				if err != nil {
					opErr = err
					break
				}
				catalog = append(catalog, plugins.ComponentBundle{Candidate: plugins.PackageCandidate{Plugin: dep, Manifest: []byte(remote.YAMLManifest), ManifestSHA256: remote.ManifestSHA256, Origin: remote.Origin, Trust: remote.Trust}, WidgetPackages: remote.WidgetPackages})
			}
			if opErr != nil {
				break
			}
			root := plugins.ComponentBundle{Candidate: plugins.PackageCandidate{Plugin: p, Manifest: []byte(req.YAMLManifest), ManifestSHA256: req.ExpectedSHA256, Origin: req.Origin, Trust: req.Trust}, WidgetPackages: req.WidgetPackages}
			preview, err := plugins.PreviewComponentInstall(dir, root, catalog)
			if err != nil {
				opErr = err
				break
			}
			componentPreview = &preview
			if action == "preview_install" {
				break
			}
			if req.ApprovedLockSHA256 == "" || req.ApprovedLockSHA256 != preview.Lock.SHA256 {
				opErr = errors.New("component dependency plan changed or was not approved; preview again")
				break
			}
			_, opErr = plugins.InstallComponentBundle(dir, root, catalog)
			reloadPlugins = opErr == nil
			break
		}
		if action == "preview_install" {
			break
		}
		if err := plugins.InstallWidgetPackageAssets(dir, p, req.WidgetPackages); err != nil {
			opErr = err
			break
		}
		opErr = plugins.SaveFile(destPath, p)
		reloadPlugins = opErr == nil

	case "get_plugin":
		targetID = strings.TrimSpace(req.ID)
		if targetID == "" || strings.ContainsAny(targetID, "/\\..") {
			opErr = errors.New("invalid plugin id")
			break
		}
		path := filepath.Join(dir, targetID+".yaml")
		if _, statErr := os.Stat(path); statErr != nil {
			path = filepath.Join(dir, targetID+".yml")
		}
		rawBytes, rerr := os.ReadFile(path)
		if rerr != nil {
			opErr = fmt.Errorf("read plugin %q: %w", targetID, rerr)
			break
		}
		respYAML = string(rawBytes)

	case "inspect_components":
		targetID = strings.TrimSpace(req.ID)
		lock, err := plugins.ReadComponentLock(dir, targetID)
		if err != nil {
			opErr = err
			break
		}
		componentLock = &lock

	case "save_plugin":
		targetID = strings.TrimSpace(req.ID)
		if targetID == "" || strings.ContainsAny(targetID, "/\\..") {
			opErr = errors.New("invalid plugin id")
			break
		}
		if _, err := plugins.ReadComponentLock(dir, targetID); err == nil {
			opErr = errors.New("component plugin changes require a reviewed install plan")
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			opErr = err
			break
		}
		val := plugins.ValidateRemoteYAML("plugin", targetID, req.YAMLManifest)
		if !val.OK {
			opErr = errors.New(strings.Join(val.Errors, "; "))
			break
		}
		p, err := plugins.ParseYAML(req.YAMLManifest)
		if err != nil {
			opErr = err
			break
		}
		if p.ComponentContractVersion == 1 {
			opErr = errors.New("component plugin changes require a reviewed install plan")
			break
		}
		if missing := plugins.CheckDependencies(p); len(missing) > 0 {
			opErr = plugins.FormatMissingDependenciesError(missing)
			break
		}
		path := filepath.Join(dir, targetID+".yaml")
		if _, statErr := os.Stat(filepath.Join(dir, targetID+".yml")); statErr == nil {
			if _, statYaml := os.Stat(path); statYaml != nil {
				path = filepath.Join(dir, targetID+".yml")
			}
		}
		opErr = atomicWriteConfigYAML(path, req.YAMLManifest)
		reloadPlugins = opErr == nil

	case "get_config":
		cfgPath, cfgName, perr := a.resolveConfigPath(req.ConfigKind)
		if perr != nil {
			opErr = perr
			break
		}
		respConfigKind = strings.ToLower(strings.TrimSpace(req.ConfigKind))
		respConfigName = cfgName
		rawBytes, rerr := os.ReadFile(cfgPath)
		if rerr != nil {
			if os.IsNotExist(rerr) {
				respYAML = ""
			} else {
				opErr = rerr
			}
			break
		}
		respYAML = string(rawBytes)

	case "save_config":
		cfgKind := strings.ToLower(strings.TrimSpace(req.ConfigKind))
		cfgPath, cfgName, perr := a.resolveConfigPath(cfgKind)
		if perr != nil {
			opErr = perr
			break
		}
		respConfigKind = cfgKind
		respConfigName = cfgName
		val := plugins.ValidateRemoteYAML(cfgKind, "", req.YAMLManifest)
		if !val.OK {
			opErr = errors.New(strings.Join(val.Errors, "; "))
			break
		}
		// Write to a temporary file and test-load locally before replacing the real config!
		tmpPath := cfgPath + ".validate.tmp"
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
			opErr = err
			break
		}
		if err := os.WriteFile(tmpPath, []byte(req.YAMLManifest), 0o600); err != nil {
			opErr = err
			break
		}
		switch cfgKind {
		case "web":
			wcfg, lerr := webmcp.LoadConfig(tmpPath)
			if lerr != nil {
				_ = os.Remove(tmpPath)
				opErr = lerr
				break
			}
			var srv *webmcp.Server
			if wcfg.Enabled {
				var serr error
				srv, serr = webmcp.NewServer(wcfg, nil, nil)
				if serr != nil {
					_ = os.Remove(tmpPath)
					opErr = serr
					break
				}
			}
			if err := os.Rename(tmpPath, cfgPath); err != nil {
				_ = os.Remove(tmpPath)
				opErr = err
				break
			}
			a.SetWebMCP(srv)
		case "files":
			fcfg, _, lerr := files.LoadEffectiveConfig(tmpPath, files.FlagOverrides{}, os.Getenv)
			if lerr != nil {
				_ = os.Remove(tmpPath)
				opErr = lerr
				break
			}
			sb, serr := files.NewSandbox(fcfg, nil)
			if serr != nil {
				_ = os.Remove(tmpPath)
				opErr = serr
				break
			}
			if err := os.Rename(tmpPath, cfgPath); err != nil {
				_ = sb.Close()
				_ = os.Remove(tmpPath)
				opErr = err
				break
			}
			if prev := a.SetFileSandbox(sb); prev != nil {
				time.AfterFunc(15*time.Second, func() { _ = prev.Close() })
			}
		case "opencode":
			ocfg, lerr := opencode.LoadConfig(tmpPath)
			if lerr != nil {
				_ = os.Remove(tmpPath)
				opErr = lerr
				break
			}
			mgr, merr := opencode.NewWorkspaceManager(ocfg)
			if merr != nil {
				_ = os.Remove(tmpPath)
				opErr = merr
				break
			}
			if err := os.Rename(tmpPath, cfgPath); err != nil {
				_ = mgr.Close()
				_ = os.Remove(tmpPath)
				opErr = err
				break
			}
			if prev := a.SetOpenCodeWorkspace(mgr); prev != nil {
				time.AfterFunc(15*time.Second, func() { _ = prev.Close() })
			}
		}

	case "enable", "disable":
		targetID = strings.TrimSpace(req.ID)
		if targetID == "" || strings.ContainsAny(targetID, "/\\..") {
			opErr = errors.New("invalid plugin id")
			break
		}
		path := filepath.Join(dir, targetID+".yaml")
		if _, statErr := os.Stat(path); statErr != nil {
			path = filepath.Join(dir, targetID+".yml")
		}
		p, err := plugins.LoadFile(path)
		if err != nil {
			opErr = err
			break
		}
		p.Enabled = action == "enable"
		if p.ComponentContractVersion == 1 {
			catalog, err := plugins.LoadComponentBundles(dir)
			if err != nil {
				opErr = err
				break
			}
			var root plugins.ComponentBundle
			found := false
			installed := make([]plugins.ComponentBundle, 0, len(catalog))
			for _, bundle := range catalog {
				if bundle.Candidate.Origin != "installed" {
					continue
				}
				if bundle.Candidate.Plugin.ID == p.ID {
					root = bundle
					found = true
				}
				installed = append(installed, bundle)
			}
			if !found {
				opErr = fmt.Errorf("component package %q is not installed", p.ID)
				break
			}
			root.Candidate.Plugin = p
			root.Candidate.Manifest = nil
			root.Candidate.ManifestSHA256 = ""
			_, opErr = plugins.InstallComponentBundle(dir, root, installed)
			reloadPlugins = opErr == nil
			break
		}
		opErr = plugins.SaveFile(path, p)
		reloadPlugins = opErr == nil

	case "uninstall":
		targetID = strings.TrimSpace(req.ID)
		if targetID == "" || strings.ContainsAny(targetID, "/\\..") {
			opErr = errors.New("invalid plugin id")
			break
		}
		if err := plugins.CheckComponentRemoval(dir, targetID); err != nil {
			opErr = err
			break
		}
		if _, err := plugins.ReadComponentLock(dir, targetID); err == nil {
			opErr = plugins.UninstallComponentBundle(dir, targetID)
			reloadPlugins = opErr == nil
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			opErr = err
			break
		}
		removed := false
		for _, ext := range []string{".yaml", ".yml"} {
			if err := os.Remove(filepath.Join(dir, targetID+ext)); err == nil {
				removed = true
			}
		}
		if !removed {
			opErr = fmt.Errorf("plugin %q not found", targetID)
		}
		reloadPlugins = opErr == nil

	default:
		opErr = fmt.Errorf("unsupported plugin action %q", req.Action)
	}

	if opErr != nil {
		writeStreamErr(stream, tunnel.StreamPluginManage, reqID, gen, tunnel.ErrCodeUpstreamError, opErr.Error())
		return
	}

	if reloadPlugins && strings.TrimSpace(dir) != "" {
		res := plugins.LoadDir(dir, a.log)
		if a.cfg.PluginRunner != nil {
			a.cfg.PluginRunner.Reload(res.CommandPlugins())
		}
		// MCP servers declared by plugin manifests are reconciled in place so a
		// freshly installed or removed MCP plugin becomes available without a
		// connector restart.
		pluginMCPs := res.MCPConfigs()
		if a.cfg.MCPManager != nil {
			if err := a.cfg.MCPManager.SyncDynamicServers(ctx, pluginMCPs); err != nil {
				a.log.Warn("failed to reconcile plugin mcp servers", "error", err)
			}
		} else if len(pluginMCPs) > 0 {
			a.log.Warn("installed plugin declares mcp servers but mcp is disabled on this connector; start with 'lma connect --mcp' to run them", "servers", len(pluginMCPs))
		}
		go a.pushCatalogUpdate()
		a.log.Info("remote plugin action applied", "action", action, "plugin_id", targetID, "loaded", len(res.Plugins), "attempted", res.Total)
	}

	respPayload := plugins.RemoteManageResponse{
		OK:               true,
		PluginID:         targetID,
		ConfigKind:       respConfigKind,
		ConfigName:       respConfigName,
		YAMLManifest:     respYAML,
		Action:           action,
		Installed:        plugins.ListInstalledSummaries(dir),
		ComponentPreview: componentPreview,
		ComponentLock:    componentLock,
	}
	raw, _ := json.Marshal(respPayload)
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamPluginManage, tunnel.StreamEnvelope{
		RequestID:           reqID,
		ConnectorGeneration: gen,
		StatusCode:          http.StatusOK,
		ContentType:         "application/json",
	}); err != nil {
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, bytes.NewReader(raw), 16*1024)
}

func (a *Agent) handleSelfUpdateStream(parentCtx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	reqID := env.RequestID
	if a.cfg.DisableRemoteUpdate {
		writeStreamErr(stream, tunnel.StreamSelfUpdate, reqID, gen, tunnel.ErrCodeForbidden, "remote self-update is disabled on this connector")
		return
	}
	if !a.updating.CompareAndSwap(false, true) {
		writeStreamErr(stream, tunnel.StreamSelfUpdate, reqID, gen, tunnel.ErrCodeConnectorBusy, "a self-update is already in progress on this connector")
		return
	}
	defer a.updating.Store(false)

	var req tunnel.RemoteUpdateRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeStreamErr(stream, tunnel.StreamSelfUpdate, reqID, gen, tunnel.ErrCodeUpstreamError, "invalid self-update request payload")
			return
		}
	}

	reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
	defer stop()
	if !env.Deadline.IsZero() {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithDeadline(reqCtx, env.Deadline)
		defer cancel()
	}

	a.log.Info("starting remote self-update", "target_version", req.TargetVersion, "current_version", a.cfg.ClientVersion, "restart", req.Restart)
	res, err := selfupdate.Update(reqCtx, selfupdate.Options{
		TargetVersion:  req.TargetVersion,
		CurrentVersion: a.cfg.ClientVersion,
	})
	resp := tunnel.RemoteUpdateResponse{
		OK:              err == nil,
		PreviousVersion: a.cfg.ClientVersion,
		TargetVersion:   res.TargetVersion,
		Method:          res.Method,
		Restarting:      err == nil && req.Restart,
		Message:         res.Message,
	}
	if err != nil {
		a.log.Error("remote self-update failed", "error", err)
		resp.Error = err.Error()
	} else {
		a.log.Info("remote self-update installed", "method", res.Method, "target_version", res.TargetVersion, "executable", res.ExecutablePath, "restarting", req.Restart)
	}

	raw, _ := json.Marshal(resp)
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamSelfUpdate, tunnel.StreamEnvelope{
		RequestID:           reqID,
		ConnectorGeneration: gen,
		Service:             "selfupdate",
		StatusCode:          http.StatusOK,
		ContentType:         "application/json",
	}); err != nil {
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, bytes.NewReader(raw), 16*1024)

	if err == nil && req.Restart {
		go func() {
			// Allow the yamux response frames to flush to the API server before
			// tearing down the tunnel and exec'ing the updated binary.
			time.Sleep(350 * time.Millisecond)
			a.triggerRestart()
		}()
	}
}

func (a *Agent) triggerRestart() {
	a.restartRequested.Store(true)
	a.mu.RLock()
	cancel := a.runCancel
	ysess := a.activeSess
	a.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
	if ysess != nil {
		_ = ysess.Close()
	}
}
