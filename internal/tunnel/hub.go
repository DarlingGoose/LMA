package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/peerauth"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

const (
	PeerForwardPath = "/internal/peer/tunnel/forward"
	headerPeerHop   = "X-LMA-Peer-Hop"
)

type HubConfig struct {
	PodID              string
	PeerURL            string
	PeerSecret         string
	HeartbeatInterval  time.Duration
	LeaseTTL           time.Duration
	RequirePrivatePeer bool
	PeerHTTPClient     *http.Client
	Logger             *slog.Logger
}

func (c *HubConfig) withDefaults() HubConfig {
	out := *c
	if strings.TrimSpace(out.PodID) == "" {
		host, _ := os.Hostname()
		if host == "" {
			host = "pod"
		}
		out.PodID = host + "-" + uuid.NewString()[:8]
	}
	out.PeerURL = strings.TrimRight(strings.TrimSpace(out.PeerURL), "/")
	if out.HeartbeatInterval <= 0 {
		out.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if out.LeaseTTL <= 0 {
		out.LeaseTTL = DefaultUnhealthyAfter
	}
	if out.PeerHTTPClient == nil {
		out.PeerHTTPClient = &http.Client{
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 64,
				IdleConnTimeout:     90 * time.Second,
			},
		}
	}
	if out.Logger == nil {
		out.Logger = slog.Default()
	}
	return out
}

type liveSession struct {
	connectorID string
	ownerUserID string
	generation  int64
	capacity    int64
	active      atomic.Int64
	eventActive atomic.Int64
	draining    atomic.Bool
	lastSeq     atomic.Uint64

	mu    sync.RWMutex
	tasks map[string]TaskSummary

	yamux  *yamux.Session
	ws     *websocket.Conn
	cancel context.CancelFunc
}

func (s *liveSession) tryAcquire() bool {
	if s.draining.Load() {
		return false
	}
	for {
		cur := s.active.Load()
		if cur >= s.capacity {
			return false
		}
		if s.active.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (s *liveSession) release() {
	s.active.Add(-1)
}

func (s *liveSession) tryAcquireEvent() bool {
	for {
		current := s.eventActive.Load()
		if current >= 8 {
			return false
		}
		if s.eventActive.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

func (s *liveSession) releaseEvent() { s.eventActive.Add(-1) }

func (s *liveSession) addTask(t TaskSummary) []TaskSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks == nil {
		s.tasks = map[string]TaskSummary{}
	}
	s.tasks[t.ID] = t
	return s.snapshotTasksLocked()
}

func (s *liveSession) removeTask(id string) []TaskSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tasks, id)
	return s.snapshotTasksLocked()
}

func (s *liveSession) snapshotTasksLocked() []TaskSummary {
	out := make([]TaskSummary, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, t)
	}
	return out
}

func (s *liveSession) close() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.yamux != nil {
		_ = s.yamux.Close()
	}
	if s.ws != nil {
		_ = s.ws.Close()
	}
}

// RouteRequest describes an authorized request to be routed to a connector stream.
type RouteRequest struct {
	ConnectorID string
	Actor       authz.Principal
	Action      authz.Action
	StreamType  byte
	Envelope    StreamEnvelope
	Body        []byte
}

// peerForwardPayload is sent between API pods over the authenticated peer endpoint.
type peerForwardPayload struct {
	ConnectorID        string          `json:"connector_id"`
	ExpectedGeneration int64           `json:"expected_generation"`
	OwnerUserID        string          `json:"owner_user_id"`
	Actor              authz.Principal `json:"actor"`
	Action             authz.Action    `json:"action"`
	StreamType         byte            `json:"stream_type"`
	Envelope           StreamEnvelope  `json:"envelope"`
	Body               []byte          `json:"body,omitempty"`
}

// Hub manages live WebSocket+yamux connector sessions, shared MySQL presence,
// authenticated cross-pod request forwarding, and sanitized SSE status updates.
type Hub struct {
	cfg         HubConfig
	store       Store
	authToken   func(ctx context.Context, rawToken string) (connectorID, userID string, err error)
	sessionUser func(r *http.Request) (*session.UserSessionData, error)
	policy      authz.Policy
	signer      peerauth.Signer
	verifier    peerauth.Verifier

	mu       sync.RWMutex
	sessions map[string]*liveSession

	subMu       sync.RWMutex
	subscribers map[string]map[chan struct{}]struct{}

	// Optional lifecycle hooks invoked on capability registration/updates,
	// disconnect/revocation, and stale-lease sweeps.
	OnCapabilitiesSync func(ctx context.Context, connectorID, ownerUserID string, caps Capabilities, leaseExpiresAt time.Time)
	OnConnectorOffline func(ctx context.Context, connectorID string)
	OnSweepStale       func(ctx context.Context)
	TargetCLIVersion   func() string

	upgrader websocket.Upgrader
}

func NewHub(
	cfg HubConfig,
	store Store,
	authToken func(ctx context.Context, rawToken string) (string, string, error),
	sessionUser func(r *http.Request) (*session.UserSessionData, error),
	policy authz.Policy,
	nonces peerauth.NonceStore,
) *Hub {
	c := cfg.withDefaults()
	secret := []byte(c.PeerSecret)
	return &Hub{
		cfg:         c,
		store:       store,
		authToken:   authToken,
		sessionUser: sessionUser,
		policy:      policy,
		signer: peerauth.Signer{
			PodID:  c.PodID,
			Secret: secret,
		},
		verifier: peerauth.Verifier{
			Secret:         secret,
			Nonces:         nonces,
			RequirePrivate: c.RequirePrivatePeer,
		},
		sessions:    map[string]*liveSession{},
		subscribers: map[string]map[chan struct{}]struct{}{},
		upgrader: websocket.Upgrader{
			ReadBufferSize:  32 * 1024,
			WriteBufferSize: 32 * 1024,
			CheckOrigin:     func(*http.Request) bool { return true },
		},
	}
}

func (h *Hub) PodID() string { return h.cfg.PodID }

func (h *Hub) notifyUser(userID string) {
	h.subMu.RLock()
	subs := h.subscribers[userID]
	for ch := range subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	h.subMu.RUnlock()
}

func (h *Hub) subscribe(userID string) (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.subMu.Lock()
	if h.subscribers[userID] == nil {
		h.subscribers[userID] = map[chan struct{}]struct{}{}
	}
	h.subscribers[userID][ch] = struct{}{}
	h.subMu.Unlock()
	return ch, func() {
		h.subMu.Lock()
		delete(h.subscribers[userID], ch)
		if len(h.subscribers[userID]) == 0 {
			delete(h.subscribers, userID)
		}
		h.subMu.Unlock()
	}
}

// StartSweeper periodically cleans up expired connector leases in the shared DB.
func (h *Hub) StartSweeper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = h.cfg.HeartbeatInterval
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = h.store.CleanupStale(ctx)
				if h.OnSweepStale != nil {
					h.OnSweepStale(ctx)
				}
			}
		}
	}()
}

// Shutdown marks all locally owned connectors draining, stops new admission,
// closes live yamux sessions, and clears their connected state.
func (h *Hub) Shutdown(ctx context.Context) {
	_ = h.store.MarkPodDraining(ctx, h.cfg.PodID)

	h.mu.Lock()
	local := make([]*liveSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		s.draining.Store(true)
		local = append(local, s)
	}
	h.sessions = map[string]*liveSession{}
	h.mu.Unlock()

	for _, s := range local {
		s.close()
		_ = h.store.MarkDisconnected(ctx, s.connectorID, h.cfg.PodID, s.generation)
		if h.OnConnectorOffline != nil {
			h.OnConnectorOffline(ctx, s.connectorID)
		}
		h.notifyUser(s.ownerUserID)
	}
}

// RevokeConnector marks a connector revoked in the shared database and closes
// any live session owned by this pod immediately.
func (h *Hub) RevokeConnector(ctx context.Context, connectorID string) error {
	if err := h.store.MarkRevoked(ctx, connectorID); err != nil {
		return err
	}
	h.mu.Lock()
	s := h.sessions[connectorID]
	if s != nil {
		delete(h.sessions, connectorID)
	}
	h.mu.Unlock()
	if s != nil {
		s.draining.Store(true)
		s.close()
		h.notifyUser(s.ownerUserID)
	}
	if h.OnConnectorOffline != nil {
		h.OnConnectorOffline(ctx, connectorID)
	}
	return nil
}

// HandleTunnelWS accepts GET /v1/connectors/tunnel WebSocket connections from the CLI.
func (h *Hub) HandleTunnelWS(w http.ResponseWriter, r *http.Request) {
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	connectorID, userID, err := h.authToken(r.Context(), parts[1])
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	principal := authz.Principal{Kind: authz.ConnectorPrincipal, UserID: userID, ConnectorID: connectorID}
	resource := authz.Resource{ScopeKind: authz.UserScope, ScopeID: userID, ConnectorID: connectorID}
	if err := h.policy.Check(r.Context(), principal, resource, authz.ConnectorConnect); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	ws, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(int64(MaxEnvelopeBytes))
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))

	msgType, raw, err := ws.ReadMessage()
	if err != nil || msgType != websocket.TextMessage {
		_ = ws.WriteJSON(RegisterResponse{Type: "error", ErrorCode: ErrCodeUnauthenticated, ErrorMessage: "expected JSON register message"})
		_ = ws.Close()
		return
	}
	var reg RegisterRequest
	if err := json.Unmarshal(raw, &reg); err != nil || reg.Type != "register" {
		_ = ws.WriteJSON(RegisterResponse{Type: "error", ErrorCode: ErrCodeUnauthenticated, ErrorMessage: "invalid register handshake"})
		_ = ws.Close()
		return
	}
	if reg.ConnectorID != "" && reg.ConnectorID != connectorID {
		_ = ws.WriteJSON(RegisterResponse{Type: "error", ErrorCode: ErrCodeForbidden, ErrorMessage: "connector_id does not match token"})
		_ = ws.Close()
		return
	}
	reg.ConnectorID = connectorID

	version, ok := NegotiateVersion(reg, []int{ProtocolVersion})
	if !ok {
		_ = ws.WriteJSON(RegisterResponse{
			Type:         "error",
			ErrorCode:    ErrCodeProtocolUnsupported,
			ErrorMessage: fmt.Sprintf("unsupported protocol version %d; server supports v%d", reg.ProtocolVersion, ProtocolVersion),
		})
		_ = ws.Close()
		return
	}

	gen, err := h.store.RegisterConnection(r.Context(), connectorID, userID, h.cfg.PodID, h.cfg.PeerURL, reg, version, h.cfg.LeaseTTL)
	if err != nil {
		code := ErrCodeUpstreamError
		if te, ok := err.(*TunnelError); ok {
			code = te.Code
		}
		_ = ws.WriteJSON(RegisterResponse{Type: "error", ErrorCode: code, ErrorMessage: err.Error()})
		_ = ws.Close()
		return
	}

	if h.OnCapabilitiesSync != nil {
		h.OnCapabilitiesSync(r.Context(), connectorID, userID, reg.Capabilities, time.Now().UTC().Add(h.cfg.LeaseTTL))
	}

	if err := ws.WriteJSON(RegisterResponse{
		Type:                "registered",
		ProtocolVersion:     version,
		ConnectorGeneration: gen,
		HeartbeatIntervalMS: h.cfg.HeartbeatInterval.Milliseconds(),
		MaxFrameBytes:       MaxChunkBytes,
	}); err != nil {
		_ = h.store.MarkDisconnected(context.Background(), connectorID, h.cfg.PodID, gen)
		_ = ws.Close()
		return
	}

	// Clear handshake deadline and switch WebSocket to yamux binary multiplexing.
	_ = ws.SetReadDeadline(time.Time{})
	ws.SetReadLimit(int64(MaxChunkBytes) + 64*1024)

	ycfg := yamux.DefaultConfig()
	ycfg.EnableKeepAlive = true
	ycfg.KeepAliveInterval = 15 * time.Second
	ycfg.LogOutput = io.Discard
	ysess, err := yamux.Server(NewWSConn(ws), ycfg)
	if err != nil {
		_ = h.store.MarkDisconnected(context.Background(), connectorID, h.cfg.PodID, gen)
		_ = ws.Close()
		return
	}

	capVal := reg.Capacity
	if capVal <= 0 {
		capVal = DefaultMaxConcurrent
	}
	sessCtx, cancel := context.WithCancel(context.Background())
	ls := &liveSession{
		connectorID: connectorID,
		ownerUserID: userID,
		generation:  gen,
		capacity:    int64(capVal),
		tasks:       map[string]TaskSummary{},
		yamux:       ysess,
		ws:          ws,
		cancel:      cancel,
	}

	// Replace any older local session for this connector cleanly.
	h.mu.Lock()
	prev := h.sessions[connectorID]
	h.sessions[connectorID] = ls
	h.mu.Unlock()
	if prev != nil {
		prev.draining.Store(true)
		prev.close()
	}
	h.notifyUser(userID)
	// A tunnel may outlive its credential. Recheck while connected so expiry,
	// rotation, and policy changes do not leave an authenticated session open.
	go func(token string) {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-sessCtx.Done():
				return
			case <-ticker.C:
				checkCtx, stop := context.WithTimeout(sessCtx, 5*time.Second)
				id, owner, err := h.authToken(checkCtx, token)
				stop()
				if err != nil || id != connectorID || owner != userID {
					ls.close()
					return
				}
			}
		}
	}(parts[1])

	defer func() {
		ls.close()
		h.mu.Lock()
		if h.sessions[connectorID] == ls {
			delete(h.sessions, connectorID)
		}
		h.mu.Unlock()
		_ = h.store.MarkDisconnected(context.Background(), connectorID, h.cfg.PodID, gen)
		if h.OnConnectorOffline != nil {
			h.OnConnectorOffline(context.Background(), connectorID)
		}
		h.notifyUser(userID)
	}()

	h.acceptControlStreams(sessCtx, ls)
}

func (h *Hub) acceptControlStreams(ctx context.Context, ls *liveSession) {
	for {
		stream, err := ls.yamux.AcceptStream()
		if err != nil {
			return
		}
		go h.handleControlStream(ctx, ls, stream)
	}
}

func (h *Hub) handleControlStream(ctx context.Context, ls *liveSession, stream *yamux.Stream) {
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	streamType, env, err := ReadStreamHeader(stream)
	if err != nil {
		return
	}
	switch streamType {
	case StreamHeartbeat, StreamMCPCatalog:
		payload, err := ReadChunk(stream, MaxEnvelopeBytes)
		if err != nil {
			return
		}
		var hb HeartbeatPayload
		if err := json.Unmarshal(payload, &hb); err != nil {
			return
		}
		if hb.ConnectorGeneration != ls.generation {
			_ = WriteStreamHeader(stream, streamType, StreamEnvelope{
				RequestID:           env.RequestID,
				ConnectorGeneration: ls.generation,
				ErrorCode:           ErrCodeForbidden,
				ErrorMessage:        "stale connector generation",
			})
			_ = WriteEOF(stream)
			return
		}
		if hb.Sequence > 0 {
			for {
				prev := ls.lastSeq.Load()
				if hb.Sequence <= prev {
					// Ignore out-of-order/replayed heartbeat.
					return
				}
				if ls.lastSeq.CompareAndSwap(prev, hb.Sequence) {
					break
				}
			}
		}
		// Check device revocation and update lease atomically.
		rec, err := h.store.GetConnector(ctx, ls.connectorID)
		if err != nil || rec.RevokedAt != nil || rec.Generation != ls.generation {
			ls.close()
			return
		}
		ok, err := h.store.UpdateHeartbeat(ctx, ls.connectorID, h.cfg.PodID, ls.generation, hb.Healthy, int(ls.active.Load()), hb.Tasks, hb.Capabilities, h.cfg.LeaseTTL)
		if err != nil || !ok {
			ls.close()
			return
		}
		if h.OnCapabilitiesSync != nil && hb.Capabilities != nil {
			h.OnCapabilitiesSync(ctx, ls.connectorID, ls.ownerUserID, *hb.Capabilities, time.Now().UTC().Add(h.cfg.LeaseTTL))
		}
		h.notifyUser(ls.ownerUserID)
		_ = WriteStreamHeader(stream, streamType, StreamEnvelope{
			RequestID:           env.RequestID,
			ConnectorGeneration: ls.generation,
			StatusCode:          http.StatusOK,
		})
		_ = WriteEOF(stream)
	default:
		// Unknown stream type fails only this stream without crashing the session.
		_ = WriteStreamHeader(stream, streamType, StreamEnvelope{
			RequestID:           env.RequestID,
			ConnectorGeneration: ls.generation,
			ErrorCode:           ErrCodeProtocolUnsupported,
			ErrorMessage:        fmt.Sprintf("unsupported stream type 0x%02x", streamType),
		})
		_ = WriteEOF(stream)
	}
}

// RouteStream routes an authorized request from any API pod to the owning pod
// and streams the response header and payload chunks back to the caller.
func (h *Hub) RouteStream(
	ctx context.Context,
	req RouteRequest,
	onHeader func(StreamEnvelope) error,
	onChunk func([]byte) error,
) error {
	rec, err := h.store.GetConnector(ctx, req.ConnectorID)
	if err != nil {
		return err
	}
	if rec.RevokedAt != nil {
		return &TunnelError{Code: ErrCodeForbidden, Message: "connector has been revoked"}
	}
	if err := h.policy.Check(
		ctx,
		req.Actor,
		authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID},
		req.Action,
	); err != nil {
		return &TunnelError{Code: ErrCodeForbidden, Message: "forbidden"}
	}
	if !rec.IsRoutable(time.Now()) {
		return &TunnelError{Code: ErrCodeConnectorOffline, Message: "connector is offline or unhealthy"}
	}
	if err := validateSensitiveRoute(rec, req); err != nil {
		return err
	}
	if rec.OwnerPodID == h.cfg.PodID {
		return h.executeLocal(ctx, rec, req, onHeader, onChunk)
	}
	return h.forwardToPeer(ctx, rec, req, onHeader, onChunk)
}

func (h *Hub) executeLocal(
	ctx context.Context,
	rec ConnectorRecord,
	req RouteRequest,
	onHeader func(StreamEnvelope) error,
	onChunk func([]byte) error,
) error {
	if err := validateSensitiveRoute(rec, req); err != nil {
		return err
	}
	h.mu.RLock()
	ls := h.sessions[rec.ID]
	h.mu.RUnlock()
	if ls == nil || ls.generation != rec.Generation || ls.draining.Load() {
		return &TunnelError{Code: ErrCodeConnectorOffline, Message: "connector session unavailable"}
	}
	acquire := ls.tryAcquire
	release := ls.release
	if req.StreamType == StreamWidgetEvent {
		acquire = ls.tryAcquireEvent
		release = ls.releaseEvent
	}
	if !acquire() {
		return &TunnelError{Code: ErrCodeConnectorBusy, Message: "connector is at capacity"}
	}
	reqID := req.Envelope.RequestID
	if reqID == "" {
		reqID = uuid.NewString()
	}
	task := TaskSummary{
		ID:        reqID,
		Service:   req.Envelope.Service,
		Kind:      string(req.Action),
		TargetID:  req.Envelope.TargetID,
		StartedAt: time.Now().UTC(),
	}
	tasks := ls.addTask(task)
	_ = h.store.UpdateTasks(ctx, ls.connectorID, h.cfg.PodID, ls.generation, int(ls.active.Load()), tasks)
	h.notifyUser(ls.ownerUserID)
	defer func() {
		release()
		remaining := ls.removeTask(reqID)
		_ = h.store.UpdateTasks(context.Background(), ls.connectorID, h.cfg.PodID, ls.generation, int(ls.active.Load()), remaining)
		h.notifyUser(ls.ownerUserID)
	}()

	stream, err := ls.yamux.OpenStream()
	if err != nil {
		return &TunnelError{Code: ErrCodeConnectionLost, Message: "failed to open connector stream"}
	}
	defer stream.Close()

	// Propagate context cancellation or deadline directly to the yamux stream.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = stream.Close()
		case <-done:
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		_ = stream.SetDeadline(deadline)
	}

	env := req.Envelope
	env.RequestID = reqID
	env.ConnectorGeneration = ls.generation
	if req.StreamType == StreamModel {
		env.SingleModelPerDevice = rec.SingleModelPerDevice
	}
	if err := WriteStreamHeader(stream, req.StreamType, env); err != nil {
		return mapStreamErr(ctx, err)
	}
	if err := StreamBodyToChunks(stream, bytes.NewReader(req.Body), 32*1024); err != nil {
		return mapStreamErr(ctx, err)
	}

	_, respEnv, err := ReadStreamHeader(stream)
	if err != nil {
		return mapStreamErr(ctx, err)
	}
	if respEnv.ErrorCode != "" {
		return &TunnelError{Code: respEnv.ErrorCode, Message: respEnv.ErrorMessage}
	}
	if onHeader != nil {
		if err := onHeader(respEnv); err != nil {
			return err
		}
	}
	for {
		chunk, err := ReadChunk(stream, MaxChunkBytes)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return mapStreamErr(ctx, err)
		}
		if onChunk != nil {
			if err := onChunk(chunk); err != nil {
				return err
			}
		}
	}
}

func mapStreamErr(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return &TunnelError{Code: ErrCodeCancelled, Message: "request cancelled"}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &TunnelError{Code: ErrCodeDeadlineExceeded, Message: "request deadline exceeded"}
	}
	return &TunnelError{Code: ErrCodeConnectionLost, Message: err.Error()}
}

func (h *Hub) forwardToPeer(
	ctx context.Context,
	rec ConnectorRecord,
	req RouteRequest,
	onHeader func(StreamEnvelope) error,
	onChunk func([]byte) error,
) error {
	if rec.OwnerPeerURL == "" {
		return &TunnelError{Code: ErrCodeConnectorOffline, Message: "connector owner peer address unavailable"}
	}
	fwd := peerForwardPayload{
		ConnectorID:        rec.ID,
		ExpectedGeneration: rec.Generation,
		OwnerUserID:        rec.OwnerUserID,
		Actor:              req.Actor,
		Action:             req.Action,
		StreamType:         req.StreamType,
		Envelope:           req.Envelope,
		Body:               req.Body,
	}
	bodyBytes, err := json.Marshal(fwd)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, rec.OwnerPeerURL+PeerForwardPath, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(headerPeerHop, "1")
	if err := h.signer.Sign(httpReq, bodyBytes); err != nil {
		return fmt.Errorf("sign peer request: %w", err)
	}

	resp, err := h.cfg.PeerHTTPClient.Do(httpReq)
	if err != nil {
		return mapStreamErr(ctx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var te TunnelError
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&te) == nil && te.Code != "" {
			return &te
		}
		return &TunnelError{Code: ErrCodeUpstreamError, Message: fmt.Sprintf("peer forward failed: HTTP %d", resp.StatusCode)}
	}

	_, respEnv, err := ReadStreamHeader(resp.Body)
	if err != nil {
		return mapStreamErr(ctx, err)
	}
	if respEnv.ErrorCode != "" {
		return &TunnelError{Code: respEnv.ErrorCode, Message: respEnv.ErrorMessage}
	}
	if onHeader != nil {
		if err := onHeader(respEnv); err != nil {
			return err
		}
	}
	for {
		chunk, err := ReadChunk(resp.Body, MaxChunkBytes)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return mapStreamErr(ctx, err)
		}
		if onChunk != nil {
			if err := onChunk(chunk); err != nil {
				return err
			}
		}
	}
}

// HandlePeerForward receives authenticated internal peer forwarding requests on
// the pod owning the connector, re-verifies authorization with both OwnerUserID
// and Actor preserved, and streams the yamux response back.
func (h *Hub) HandlePeerForward(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if hop, _ := strconv.Atoi(r.Header.Get(headerPeerHop)); hop > 1 {
		writeTunnelErrorHTTP(w, http.StatusBadGateway, ErrCodeUpstreamError, "peer forwarding loop detected")
		return
	}
	if _, err := h.verifier.VerifyRequest(r); err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, peerauth.ErrUntrustedNetwork) {
			status = http.StatusForbidden
		}
		writeTunnelErrorHTTP(w, status, ErrCodeUnauthenticated, "unauthorized peer request")
		return
	}

	var fwd peerForwardPayload
	if err := json.NewDecoder(r.Body).Decode(&fwd); err != nil {
		writeTunnelErrorHTTP(w, http.StatusBadRequest, ErrCodeUpstreamError, "invalid peer payload")
		return
	}

	rec, err := h.store.GetConnector(r.Context(), fwd.ConnectorID)
	if err != nil {
		writeTunnelErrorHTTP(w, http.StatusNotFound, ErrCodeNotFound, "connector not found")
		return
	}
	if rec.RevokedAt != nil {
		writeTunnelErrorHTTP(w, http.StatusForbidden, ErrCodeForbidden, "connector has been revoked")
		return
	}
	if rec.OwnerUserID != fwd.OwnerUserID {
		writeTunnelErrorHTTP(w, http.StatusForbidden, ErrCodeForbidden, "connector ownership mismatch")
		return
	}
	// Re-check authorization on the owning pod using the original acting user/app principal.
	if err := h.policy.Check(
		r.Context(),
		fwd.Actor,
		authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID},
		fwd.Action,
	); err != nil {
		writeTunnelErrorHTTP(w, http.StatusForbidden, ErrCodeForbidden, "forbidden")
		return
	}
	if rec.OwnerPodID != h.cfg.PodID || rec.Generation != fwd.ExpectedGeneration || !rec.IsRoutable(time.Now()) {
		writeTunnelErrorHTTP(w, http.StatusServiceUnavailable, ErrCodeConnectorOffline, "connector ownership changed or offline")
		return
	}

	flusher, _ := w.(http.Flusher)
	headerWritten := false
	err = h.executeLocal(
		r.Context(),
		rec,
		RouteRequest{
			ConnectorID: fwd.ConnectorID,
			Actor:       fwd.Actor,
			Action:      fwd.Action,
			StreamType:  fwd.StreamType,
			Envelope:    fwd.Envelope,
			Body:        fwd.Body,
		},
		func(env StreamEnvelope) error {
			headerWritten = true
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if err := WriteStreamHeader(w, fwd.StreamType, env); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		},
		func(chunk []byte) error {
			if err := WriteChunk(w, chunk); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		},
	)
	if err != nil {
		if !headerWritten {
			code := ErrCodeUpstreamError
			status := http.StatusBadGateway
			if te, ok := err.(*TunnelError); ok {
				code = te.Code
				switch te.Code {
				case ErrCodeConnectorBusy:
					status = http.StatusTooManyRequests
				case ErrCodeConnectorOffline:
					status = http.StatusServiceUnavailable
				case ErrCodeForbidden:
					status = http.StatusForbidden
				case ErrCodeCancelled:
					status = 499
				}
			}
			writeTunnelErrorHTTP(w, status, code, err.Error())
		}
		return
	}
	if headerWritten {
		_ = WriteEOF(w)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func writeTunnelErrorHTTP(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(TunnelError{Code: code, Message: msg})
}

func (h *Hub) requireBrowserUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return "", false
	}
	u, err := h.sessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return u.UserID, true
}

// HandleListConnectors serves GET /v1/connectors with sanitized connector views.
func (h *Hub) HandleListConnectors(w http.ResponseWriter, r *http.Request) {
	userID, ok := h.requireBrowserUser(w, r)
	if !ok {
		return
	}
	principal := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	if err := h.policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: userID}, authz.ConnectorRead); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	recs, err := h.store.ListByOwner(r.Context(), userID)
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	items := make([]SanitizedConnector, 0, len(recs))
	now := time.Now()
	for _, rec := range recs {
		if rec.Connected && !rec.IsRoutable(now) {
			rec.Connected = false
			rec.Healthy = false
		}
		items = append(items, rec.Sanitize())
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
}

// HandleGetConnector serves GET /v1/connectors/{connectorId} with sanitized status.
func (h *Hub) HandleGetConnector(w http.ResponseWriter, r *http.Request) {
	userID, ok := h.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connectorID := mux.Vars(r)["connectorId"]
	if _, err := uuid.Parse(connectorID); err != nil {
		http.Error(w, "invalid connector id", http.StatusBadRequest)
		return
	}
	rec, err := h.store.GetConnector(r.Context(), connectorID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	principal := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	if err := h.policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: rec.OwnerUserID, ConnectorID: rec.ID}, authz.ConnectorRead); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if rec.Connected && !rec.IsRoutable(time.Now()) {
		rec.Connected = false
		rec.Healthy = false
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rec.Sanitize())
}

// HandleRemoteUpdate serves POST /v1/connectors/{connectorId}/update.
// Strictly owner-only (browser session required): instructs the connected `lma`
// CLI to self-update to the server's advertised CLI version (or a validated
// target semver tag) and optionally restart in-place with its original command.
func (h *Hub) HandleRemoteUpdate(w http.ResponseWriter, r *http.Request) {
	userID, ok := h.requireBrowserUser(w, r)
	if !ok {
		return
	}
	connectorID := strings.TrimSpace(mux.Vars(r)["connectorId"])
	if _, err := uuid.Parse(connectorID); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid connector id"})
		return
	}
	rec, err := h.store.GetConnector(r.Context(), connectorID)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "connector not found"})
		return
	}
	// Strictly owner-only: shared recipients or apps can never update a device.
	if rec.OwnerUserID != userID {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "only the connector owner can update this device"})
		return
	}

	var bodyReq struct {
		TargetVersion string `json:"target_version"`
		Restart       *bool  `json:"restart"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&bodyReq); err != nil && !errors.Is(err, io.EOF) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid JSON body"})
			return
		}
	}
	restart := true
	if bodyReq.Restart != nil {
		restart = *bodyReq.Restart
	}
	targetVersion := strings.TrimSpace(bodyReq.TargetVersion)
	if targetVersion == "" && h.TargetCLIVersion != nil {
		targetVersion = strings.TrimSpace(h.TargetCLIVersion())
	}

	wireReq := RemoteUpdateRequest{
		TargetVersion: targetVersion,
		Restart:       restart,
	}
	wireBody, err := json.Marshal(wireReq)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "encode request failed"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	var respBuf bytes.Buffer
	var hdrErrCode, hdrErrMsg string
	actor := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	routeErr := h.RouteStream(ctx, RouteRequest{
		ConnectorID: connectorID,
		Actor:       actor,
		Action:      authz.ConnectorRevoke,
		StreamType:  StreamSelfUpdate,
		Envelope: StreamEnvelope{
			RequestID:   uuid.NewString(),
			Service:     "selfupdate",
			Method:      "update",
			ContentType: "application/json",
			Deadline:    time.Now().Add(3 * time.Minute),
		},
		Body: wireBody,
	}, func(hdr StreamEnvelope) error {
		hdrErrCode = hdr.ErrorCode
		hdrErrMsg = hdr.ErrorMessage
		return nil
	}, func(chunk []byte) error {
		if respBuf.Len()+len(chunk) <= 256<<10 {
			respBuf.Write(chunk)
		}
		return nil
	})
	if routeErr != nil {
		status := http.StatusBadGateway
		switch {
		case IsCode(routeErr, ErrCodeForbidden):
			status = http.StatusForbidden
		case IsCode(routeErr, ErrCodeConnectorOffline):
			status = http.StatusServiceUnavailable
		case IsCode(routeErr, ErrCodeProtocolUnsupported):
			status = http.StatusNotImplemented
		case IsCode(routeErr, ErrCodeDeadlineExceeded):
			status = http.StatusGatewayTimeout
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": routeErr.Error()})
		return
	}
	if hdrErrCode != "" {
		status := http.StatusBadGateway
		switch hdrErrCode {
		case ErrCodeForbidden:
			status = http.StatusForbidden
		case ErrCodeProtocolUnsupported:
			status = http.StatusNotImplemented
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": hdrErrMsg})
		return
	}

	var updateResp RemoteUpdateResponse
	if err := json.Unmarshal(respBuf.Bytes(), &updateResp); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid response from connector"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if !updateResp.OK {
		w.WriteHeader(http.StatusBadRequest)
	}
	_ = json.NewEncoder(w).Encode(updateResp)
}

// HandleConnectorEvents serves GET /v1/connectors/events as an SSE stream of
// sanitized connector snapshots for the signed-in user.
func (h *Hub) HandleConnectorEvents(w http.ResponseWriter, r *http.Request) {
	userID, ok := h.requireBrowserUser(w, r)
	if !ok {
		return
	}
	principal := authz.Principal{Kind: authz.BrowserPrincipal, UserID: userID}
	if err := h.policy.Check(r.Context(), principal, authz.Resource{ScopeKind: authz.UserScope, ScopeID: userID}, authz.ConnectorRead); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	sendSnapshot := func() error {
		recs, err := h.store.ListByOwner(r.Context(), userID)
		if err != nil {
			return err
		}
		now := time.Now()
		items := make([]SanitizedConnector, 0, len(recs))
		for _, rec := range recs {
			if rec.Connected && !rec.IsRoutable(now) {
				rec.Connected = false
				rec.Healthy = false
			}
			items = append(items, rec.Sanitize())
		}
		data, err := json.Marshal(map[string]any{"items": items})
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "event: connectors.snapshot\ndata: %s\n\n", data)
		if err == nil {
			flusher.Flush()
		}
		return err
	}

	ch, unsub := h.subscribe(userID)
	defer unsub()

	if err := sendSnapshot(); err != nil {
		return
	}
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			if err := sendSnapshot(); err != nil {
				return
			}
		case <-keepalive.C:
			_, err := fmt.Fprint(w, ": keepalive\n\n")
			if err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
