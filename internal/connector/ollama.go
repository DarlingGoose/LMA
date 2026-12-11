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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DarlingGoose/lma/internal/contextsize"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

const DefaultOllamaURL = "http://127.0.0.1:11434"

var (
	ErrAuthRejected = errors.New("device token was rejected or revoked; run 'lma auth login' to re-authenticate")
	ErrUnsupported  = errors.New("server rejected connector protocol version")
)

var allowedOllamaRoutes = map[string]map[string]bool{
	http.MethodGet: {
		"/api/version": true,
		"/api/tags":    true,
		"/api/ps":      true,
	},
	http.MethodPost: {
		"/api/show":       true,
		"/api/chat":       true,
		"/api/generate":   true,
		"/api/embed":      true,
		"/api/embeddings": true,
		"/api/pull":       true,
	},
	http.MethodDelete: {
		"/api/delete": true,
	},
}

// ValidateOllamaEndpoint enforces the strict Ollama path and method allowlist so
// the connector never acts as a general HTTP proxy.
func ValidateOllamaEndpoint(method, path string) error {
	m := strings.ToUpper(strings.TrimSpace(method))
	if path == "" || strings.Contains(path, "..") || strings.ContainsAny(path, "?# \t\r\n") {
		return fmt.Errorf("invalid ollama path %q", path)
	}
	routes, ok := allowedOllamaRoutes[m]
	if !ok || !routes[path] {
		return fmt.Errorf("ollama endpoint %s %s is not permitted", m, path)
	}
	return nil
}

// ValidateOllamaURL validates the local Ollama base URL. By default only loopback
// hosts are permitted unless allowRemote is explicitly true.
func ValidateOllamaURL(raw string, allowRemote bool) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		raw = DefaultOllamaURL
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("ollama-url must be an HTTP(S) base URL without credentials, query, or fragment")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("ollama-url must use http or https")
	}
	host := u.Hostname()
	isLoopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if !allowRemote && !isLoopback {
		return nil, errors.New("ollama-url must bind to loopback (localhost/127.0.0.1/::1) unless --allow-remote-ollama is set")
	}
	return u, nil
}

// DiscoverOllama queries /api/version, /api/tags, and /api/ps on the local Ollama server.
func DiscoverOllama(ctx context.Context, client *http.Client, baseURL string, capacity int) (*tunnel.OllamaCapability, error) {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	base := strings.TrimRight(baseURL, "/")
	capInfo := &tunnel.OllamaCapability{
		Capacity: capacity,
	}

	// /api/version
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/version", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return capInfo, fmt.Errorf("connect local Ollama at %s: %w", base, err)
	}
	var ver struct {
		Version string `json:"version"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&ver)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return capInfo, fmt.Errorf("local Ollama /api/version returned HTTP %d", resp.StatusCode)
	}
	capInfo.Version = ver.Version
	capInfo.Healthy = true

	// /api/tags
	tagsReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/tags", nil)
	if tagsResp, err := client.Do(tagsReq); err == nil {
		var tags struct {
			Models []struct {
				Name       string    `json:"name"`
				Digest     string    `json:"digest"`
				Size       int64     `json:"size"`
				ModifiedAt time.Time `json:"modified_at"`
				Details    struct {
					Family            string `json:"family"`
					ParameterSize     string `json:"parameter_size"`
					QuantizationLevel string `json:"quantization_level"`
				} `json:"details"`
			} `json:"models"`
		}
		if tagsResp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(tagsResp.Body, 4<<20)).Decode(&tags) == nil {
			for _, m := range tags.Models {
				capInfo.Models = append(capInfo.Models, tunnel.ModelInfo{
					Name:          m.Name,
					Digest:        m.Digest,
					Size:          m.Size,
					ModifiedAt:    m.ModifiedAt,
					Family:        m.Details.Family,
					ParameterSize: m.Details.ParameterSize,
					Quantization:  m.Details.QuantizationLevel,
				})
			}
		}
		tagsResp.Body.Close()
	}

	// /api/ps
	runningCtx := make(map[string]int)
	psReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/ps", nil)
	if psResp, err := client.Do(psReq); err == nil {
		var ps struct {
			Models []struct {
				Name          string    `json:"name"`
				Size          int64     `json:"size"`
				SizeVRAM      int64     `json:"size_vram"`
				ContextLength int       `json:"context_length"`
				ExpiresAt     time.Time `json:"expires_at"`
			} `json:"models"`
		}
		if psResp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(psResp.Body, 1<<20)).Decode(&ps) == nil {
			for _, m := range ps.Models {
				if m.ContextLength > 0 {
					runningCtx[m.Name] = m.ContextLength
				}
				capInfo.RunningModels = append(capInfo.RunningModels, tunnel.RunningModel{
					Name:          m.Name,
					Size:          m.Size,
					SizeVRAM:      m.SizeVRAM,
					ContextLength: m.ContextLength,
					ExpiresAt:     m.ExpiresAt,
				})
			}
		}
		psResp.Body.Close()
	}

	// Report both the loaded allocation and the model's advertised capacity.
	for i := range capInfo.Models {
		m := &capInfo.Models[i]
		configured, supported := lookupModelContextLengths(ctx, client, base, m.Name, m.Digest)
		m.MaxContextLength = supported
		if cl := runningCtx[m.Name]; cl > 0 {
			m.ContextLength = cl
			continue
		}
		if configured > 0 {
			m.ContextLength = configured
		}
	}

	return capInfo, nil
}

type modelContextLengths struct {
	configured int
	supported  int
}

var modelContextCache sync.Map // key: base+"|"+name+"|"+digest -> modelContextLengths

func lookupModelContextLengths(ctx context.Context, client *http.Client, base, name, digest string) (int, int) {
	if name == "" {
		return 0, 0
	}
	cacheKey := base + "|" + name + "|" + digest
	if v, ok := modelContextCache.Load(cacheKey); ok {
		if lengths, ok := v.(modelContextLengths); ok {
			return lengths.configured, lengths.supported
		}
	}
	body, _ := json.Marshal(map[string]string{"name": name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/show", bytes.NewReader(body))
	if err != nil {
		return 0, 0
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0
	}
	var show struct {
		Parameters string         `json:"parameters"`
		ModelInfo  map[string]any `json:"model_info"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&show); err != nil {
		return 0, 0
	}
	ctxLen := 0
	// Check explicit num_ctx override in Modelfile parameters first.
	for _, line := range strings.Split(show.Parameters, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "num_ctx") {
			var parsed int
			if _, err := fmt.Sscanf(fields[1], "%d", &parsed); err == nil && parsed > 0 {
				ctxLen = parsed
				break
			}
		}
	}
	// The architecture limit can be larger than the active allocation.
	supported := 0
	for k, v := range show.ModelInfo {
		if strings.HasSuffix(strings.ToLower(k), ".context_length") || strings.EqualFold(k, "context_length") {
			switch n := v.(type) {
			case float64:
				if int(n) > supported {
					supported = int(n)
				}
			case int:
				if n > supported {
					supported = n
				}
			}
		}
	}
	modelContextCache.Store(cacheKey, modelContextLengths{configured: ctxLen, supported: supported})
	return ctxLen, supported
}

// UnloadOllamaModels sends keep_alive=0 to local Ollama for each named model to
// immediately release VRAM (e.g. when a game or external GPU workload starts).
func UnloadOllamaModels(ctx context.Context, client *http.Client, baseURL string, modelNames []string) (int, error) {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultOllamaURL
	}
	unloaded := 0
	var lastErr error
	for _, name := range modelNames {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		payload, _ := json.Marshal(map[string]any{
			"model":      name,
			"keep_alive": 0,
		})
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/api/generate", bytes.NewReader(payload))
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			unloaded++
		} else {
			lastErr = fmt.Errorf("ollama unload %s returned HTTP %d", name, resp.StatusCode)
		}
	}
	return unloaded, lastErr
}

type OllamaAgentConfig struct {
	ServerURL         string
	ConnectorID       string
	Token             string
	DeviceName        string
	ClientVersion     string
	OllamaURL         string
	AllowRemoteOllama bool
	Capacity          int
	HeartbeatInterval time.Duration
	ReconnectMin      time.Duration
	ReconnectMax      time.Duration
	Logger            *slog.Logger
	HardwareProbe     func(context.Context) *tunnel.HardwareSummary
	OnConnected       func(generation int64)
}

type OllamaAgent struct {
	cfg       OllamaAgentConfig
	ollamaURL *url.URL
	wsURL     string
	log       *slog.Logger
	client    *http.Client
	probeHTTP *http.Client

	active      atomic.Int64
	inferenceMu sync.RWMutex
	mu          sync.RWMutex
	tasks       map[string]tunnel.TaskSummary
}

func NewOllamaAgent(cfg OllamaAgentConfig) (*OllamaAgent, error) {
	if strings.TrimSpace(cfg.ServerURL) == "" {
		return nil, errors.New("server URL is required")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("device token is required; run 'lma auth login' first")
	}
	ollamaURL, err := ValidateOllamaURL(cfg.OllamaURL, cfg.AllowRemoteOllama)
	if err != nil {
		return nil, err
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
	return &OllamaAgent{
		cfg:       cfg,
		ollamaURL: ollamaURL,
		wsURL:     wsURL,
		log:       cfg.Logger,
		client:    &http.Client{}, // streaming model calls can run for minutes
		probeHTTP: &http.Client{Timeout: 5 * time.Second},
		tasks:     map[string]tunnel.TaskSummary{},
	}, nil
}

// Run maintains an outbound tunnel to the LMA API with exponential backoff and
// jitter until ctx is canceled or the server permanently rejects authentication.
func (a *OllamaAgent) Run(ctx context.Context) error {
	backoff := a.cfg.ReconnectMin
	for {
		if ctx.Err() != nil {
			return nil
		}
		connected, err := a.connectOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrAuthRejected) || errors.Is(err, ErrUnsupported) {
			return err
		}
		if connected {
			backoff = a.cfg.ReconnectMin
		}
		// Apply 0..25% jitter.
		jitter := time.Duration(rand.Int64N(int64(backoff/4) + 1))
		wait := backoff + jitter
		a.log.Warn("connector disconnected; scheduling reconnect", "retry_in", wait.String(), "reason", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		backoff *= 2
		if backoff > a.cfg.ReconnectMax {
			backoff = a.cfg.ReconnectMax
		}
	}
}

func (a *OllamaAgent) snapshotCapabilities(ctx context.Context) (tunnel.Capabilities, bool) {
	ollamaCap, err := DiscoverOllama(ctx, a.probeHTTP, a.ollamaURL.String(), a.cfg.Capacity)
	healthy := err == nil && ollamaCap != nil && ollamaCap.Healthy
	if ollamaCap == nil {
		ollamaCap = &tunnel.OllamaCapability{Healthy: false, Capacity: a.cfg.Capacity}
	}
	hw := a.cfg.HardwareProbe(ctx)
	contextsize.AnnotateModels(ollamaCap, hw)
	return tunnel.Capabilities{
		Services: []string{"ollama"},
		Ollama:   ollamaCap,
		Hardware: hw,
	}, healthy
}

func (a *OllamaAgent) connectOnce(ctx context.Context) (bool, error) {
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+a.cfg.Token)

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

	a.log.Info("connector connected",
		"connector_id", a.cfg.ConnectorID,
		"device_name", a.cfg.DeviceName,
		"generation", ack.ConnectorGeneration,
		"models", len(caps.Ollama.Models),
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

	// Periodic capability & health heartbeat goroutine.
	go a.heartbeatLoop(sessCtx, ysess, ack.ConnectorGeneration, hbInterval)

	for {
		stream, err := ysess.AcceptStream()
		if err != nil {
			return true, err
		}
		go a.handleStream(sessCtx, stream, ack.ConnectorGeneration)
	}
}

func (a *OllamaAgent) heartbeatLoop(ctx context.Context, ysess *yamux.Session, gen int64, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			seq++
			caps, healthy := a.snapshotCapabilities(ctx)
			payload := tunnel.HeartbeatPayload{
				ConnectorGeneration: gen,
				Sequence:            seq,
				Timestamp:           time.Now().UTC(),
				Healthy:             healthy,
				ActiveCount:         int(a.active.Load()),
				Tasks:               a.snapshotTasks(),
				Capabilities:        &caps,
			}
			if err := sendHeartbeat(ysess, gen, payload); err != nil {
				_ = ysess.Close()
				return
			}
		}
	}
}

func sendHeartbeat(ysess *yamux.Session, gen int64, hb tunnel.HeartbeatPayload) error {
	stream, err := ysess.OpenStream()
	if err != nil {
		return err
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamHeartbeat, tunnel.StreamEnvelope{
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
		return fmt.Errorf("heartbeat rejected: %s", respEnv.ErrorCode)
	}
	return nil
}

func (a *OllamaAgent) tryAcquire() bool {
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

func (a *OllamaAgent) addTask(t tunnel.TaskSummary) {
	a.mu.Lock()
	a.tasks[t.ID] = t
	a.mu.Unlock()
}

func (a *OllamaAgent) removeTask(id string) {
	a.mu.Lock()
	delete(a.tasks, id)
	a.mu.Unlock()
}

func (a *OllamaAgent) snapshotTasks() []tunnel.TaskSummary {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]tunnel.TaskSummary, 0, len(a.tasks))
	for _, t := range a.tasks {
		out = append(out, t)
	}
	return out
}

func (a *OllamaAgent) handleStream(parentCtx context.Context, stream *yamux.Stream, gen int64) {
	defer stream.Close()
	streamType, env, err := tunnel.ReadStreamHeader(stream)
	if err != nil {
		return
	}
	if streamType != tunnel.StreamModel {
		_ = tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
			RequestID:           env.RequestID,
			ConnectorGeneration: gen,
			ErrorCode:           tunnel.ErrCodeProtocolUnsupported,
			ErrorMessage:        fmt.Sprintf("ollama connector does not support stream type 0x%02x", streamType),
		})
		_ = tunnel.WriteEOF(stream)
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
			_ = tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
				RequestID:           env.RequestID,
				ConnectorGeneration: gen,
				ErrorCode:           tunnel.ErrCodeForbidden,
				ErrorMessage:        "request payload exceeds limit",
			})
			_ = tunnel.WriteEOF(stream)
			return
		}
		bodyBuf.Write(chunk)
	}

	if err := ValidateOllamaEndpoint(env.Method, env.TargetID); err != nil {
		_ = tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
			RequestID:           env.RequestID,
			ConnectorGeneration: gen,
			ErrorCode:           tunnel.ErrCodeForbidden,
			ErrorMessage:        err.Error(),
		})
		_ = tunnel.WriteEOF(stream)
		return
	}
	if !a.tryAcquire() {
		_ = tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
			RequestID:           env.RequestID,
			ConnectorGeneration: gen,
			ErrorCode:           tunnel.ErrCodeConnectorBusy,
			ErrorMessage:        "connector is at local concurrency limit",
		})
		_ = tunnel.WriteEOF(stream)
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
		release, err := guardSingleLoadedModel(reqCtx, &a.inferenceMu, a.client, a.ollamaURL.String(), env, bodyBuf.Bytes())
		if err != nil {
			writeStreamErr(stream, tunnel.StreamModel, reqID, gen, tunnel.ErrCodeUpstreamError, err.Error())
			return
		}
		defer release()
	}

	targetURL := a.ollamaURL.String() + env.TargetID
	httpReq, err := http.NewRequestWithContext(reqCtx, strings.ToUpper(env.Method), targetURL, bytes.NewReader(bodyBuf.Bytes()))
	if err != nil {
		_ = tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
			RequestID:           reqID,
			ConnectorGeneration: gen,
			ErrorCode:           tunnel.ErrCodeUpstreamError,
			ErrorMessage:        "failed to build local Ollama request",
		})
		_ = tunnel.WriteEOF(stream)
		return
	}
	if env.ContentType != "" {
		httpReq.Header.Set("Content-Type", env.ContentType)
	} else if bodyBuf.Len() > 0 {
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
		_ = tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
			RequestID:           reqID,
			ConnectorGeneration: gen,
			ErrorCode:           code,
			ErrorMessage:        "local Ollama request failed",
		})
		_ = tunnel.WriteEOF(stream)
		return
	}
	defer resp.Body.Close()

	if err := tunnel.WriteStreamHeader(stream, streamType, tunnel.StreamEnvelope{
		RequestID:           reqID,
		ConnectorGeneration: gen,
		StatusCode:          resp.StatusCode,
		ContentType:         resp.Header.Get("Content-Type"),
	}); err != nil {
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, resp.Body, 16*1024)
}
