package apiserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type widgetEnvelope struct {
	Sequence  uint64    `json:"sequence"`
	Timestamp time.Time `json:"timestamp"`
	Status    string    `json:"status"`
	Data      any       `json:"data,omitempty"`
	Artifact  any       `json:"artifact,omitempty"`
	Error     string    `json:"error,omitempty"`
	Dropped   uint64    `json:"dropped,omitempty"`
	EventID   string    `json:"-"`
}

// A source adapter produces one normalized sample. The MCP adapter is used for
// manual reads and shared polling; providers with native push support can
// implement widgetEventProvider when their transport exposes events.
type widgetSourceProvider interface {
	Snapshot(context.Context, *widgetSubscription) widgetEnvelope
}

type widgetEventProvider interface {
	Subscribe(context.Context, *widgetSubscription, func(widgetEnvelope)) error
}

type widgetSnapshotFunc func(context.Context, *widgetSubscription) widgetEnvelope

func (f widgetSnapshotFunc) Snapshot(ctx context.Context, sub *widgetSubscription) widgetEnvelope {
	return f(ctx, sub)
}

type widgetTunnelEventProvider struct{ runtime *widgetRuntime }

func (p widgetTunnelEventProvider) Subscribe(ctx context.Context, sub *widgetSubscription, emit func(widgetEnvelope)) error {
	body, _ := json.Marshal(map[string]any{"plugin_id": sub.vars["pluginId"], "widget_id": sub.vars["widgetId"], "revision": sub.req.Revision, "source_id": sub.vars["sourceId"]})
	return p.runtime.mcp.Hub.RouteStream(ctx, tunnel.RouteRequest{
		ConnectorID: sub.vars["connectorId"],
		Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: sub.userID},
		Action:      authz.MCPCall, StreamType: tunnel.StreamWidgetEvent,
		Envelope: tunnel.StreamEnvelope{RequestID: uuid.NewString(), Service: "widget_event", TargetID: sub.vars["sourceId"], Method: http.MethodGet, MaxPayloadBytes: 4096},
		Body:     body,
	}, nil, func(chunk []byte) error {
		if len(chunk) > 20<<10 {
			return fmt.Errorf("event exceeds limit")
		}
		var frame struct {
			ID   string          `json:"id"`
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(chunk, &frame) != nil || len(frame.Data) == 0 || len(frame.Data) > 16<<10 {
			return fmt.Errorf("invalid event")
		}
		if len(frame.ID) > 128 {
			return fmt.Errorf("invalid event id")
		}
		if sub.source.Event != nil && len(sub.source.Event.Types) > 0 {
			allowed := false
			for _, eventType := range sub.source.Event.Types {
				if frame.Type == eventType {
					allowed = true
					break
				}
			}
			if !allowed {
				return fmt.Errorf("event type not allowed")
			}
		}
		if len(sub.source.OutputSchema) > 0 && sub.source.Event.Delivery != "snapshot" {
			schema, _ := json.Marshal(sub.source.OutputSchema)
			check, err := reliability.ValidateJSONAgainstSchema(schema, frame.Data, reliability.SchemaOptions{MaxPayloadBytes: 16 << 10})
			if err != nil || check.Status != reliability.StatusPassed {
				return fmt.Errorf("event failed output schema")
			}
		}
		if sub.source.Event.Delivery == "snapshot" {
			emit(widgetEnvelope{Status: "ready", Data: map[string]any{}, Timestamp: time.Now().UTC(), EventID: frame.ID})
			return nil
		}
		var data any
		if json.Unmarshal(frame.Data, &data) != nil {
			return fmt.Errorf("invalid event data")
		}
		emit(widgetEnvelope{Status: "ready", Data: data, Timestamp: time.Now().UTC(), EventID: frame.ID})
		return nil
	})
}

type widgetSubscription struct {
	id, userID, key string
	req             widgetRequest
	headers         http.Header
	vars            map[string]string
	lastSeen        time.Time
	source          plugins.WidgetSource
}

type widgetPollGroup struct {
	members      map[string]struct{}
	interval     time.Duration
	historyLimit int
	history      []widgetEnvelope
	historyBytes int
	latest       widgetEnvelope
	cancel       context.CancelFunc
	dropped      uint64
	watchers     map[chan widgetEnvelope]struct{}
}

func widgetSubscriptionID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func (s *widgetRuntime) initPoll() {
	if s.groups == nil {
		s.groups = make(map[string]*widgetPollGroup)
	}
	if s.subs == nil {
		s.subs = make(map[string]*widgetSubscription)
	}
	if s.pollSlots == nil {
		s.pollSlots = make(chan struct{}, 8)
	}
}

func (s *widgetRuntime) HandleSubscribe(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeWidgetRequest(w, r)
	if !ok {
		return
	}
	definition, connectorID, status, err := s.resolve(r, req)
	if err != nil {
		widgetError(w, status, err.Error())
		return
	}
	if !normalizeWidgetRequest(w, definition, &req) {
		return
	}
	sourceID := mux.Vars(r)["sourceId"]
	var source *plugins.WidgetSource
	for i := range definition.Sources {
		if definition.Sources[i].ID == sourceID {
			source = &definition.Sources[i]
			break
		}
	}
	if source == nil || (source.Refresh != "polling" && source.Refresh != "event" && source.Refresh != "stream") {
		widgetError(w, http.StatusBadRequest, "subscribable source not found")
		return
	}
	req.State, req.Event, req.ApprovalID = nil, nil, ""
	args, err := widgetArguments(source.Arguments, req)
	if err != nil {
		widgetError(w, http.StatusBadRequest, err.Error())
		return
	}
	encoded, err := json.Marshal([]any{connectorID, mux.Vars(r)["pluginId"], definition.ID, definition.Revision, sourceID, args})
	if err != nil {
		widgetError(w, http.StatusBadRequest, "invalid source arguments")
		return
	}
	principal, err := s.mcp.SessionUser(r)
	if err != nil || principal == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	keyHash := sha256.Sum256(encoded)
	key := principal.UserID + ":" + hex.EncodeToString(keyHash[:])
	id, err := widgetSubscriptionID()
	if err != nil {
		widgetError(w, http.StatusInternalServerError, "subscription unavailable")
		return
	}
	vars := map[string]string{}
	for name, value := range mux.Vars(r) {
		vars[name] = value
	}
	sub := &widgetSubscription{id: id, userID: principal.UserID, key: key, req: req, headers: r.Header.Clone(), vars: vars, lastSeen: time.Now(), source: *source}
	// A successful subscription must have passed the same read authorization and
	// schema checks as a direct snapshot, including any tool grant or policy.
	body, _ := json.Marshal(req)
	preflight := r.Clone(r.Context())
	preflight.Body = io.NopCloser(bytes.NewReader(body))
	check := httptest.NewRecorder()
	s.HandleSnapshot(check, preflight)
	if check.Code != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(check.Code)
		_, _ = w.Write(check.Body.Bytes())
		return
	}
	var initial widgetEnvelope
	if json.Unmarshal(check.Body.Bytes(), &initial) != nil {
		widgetError(w, http.StatusBadGateway, "invalid source snapshot")
		return
	}
	s.mu.Lock()
	s.initPoll()
	if len(s.subs) >= 256 {
		s.mu.Unlock()
		widgetError(w, http.StatusTooManyRequests, "subscription limit reached")
		return
	}
	count := 0
	for _, existing := range s.subs {
		if existing.userID == principal.UserID {
			count++
		}
	}
	if count >= 32 {
		s.mu.Unlock()
		widgetError(w, http.StatusTooManyRequests, "subscription limit reached")
		return
	}
	group := s.groups[key]
	created := false
	var groupCtx context.Context
	if group == nil {
		ctx, cancel := context.WithCancel(context.Background())
		groupCtx = ctx
		limit := source.HistoryLimit
		if limit < 1 {
			limit = 20
		}
		group = &widgetPollGroup{
			members:      map[string]struct{}{},
			interval:     time.Duration(source.IntervalSeconds) * time.Second,
			historyLimit: limit,
			cancel:       cancel,
			latest:       initial,
		}

		appendWidgetHistory(group, initial)
		s.groups[key] = group
		created = true
	}
	group.members[id] = struct{}{}
	s.subs[id] = sub
	latest := group.latest
	if created {
		if source.Refresh == "polling" {
			go s.pollWidget(groupCtx, key)
		} else {
			go s.streamWidgetEvents(groupCtx, key)
		}
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"subscription_id": id, "snapshot": latest})
}

func (s *widgetRuntime) pollWidget(ctx context.Context, key string) {
	backoff := time.Duration(0)
	for {
		s.mu.Lock()
		group := s.groups[key]
		if group == nil || len(group.members) == 0 {
			s.mu.Unlock()
			return
		}
		ttl := 2*group.interval + 30*time.Second
		for id := range group.members {
			if member := s.subs[id]; member == nil || time.Since(member.lastSeen) > ttl {
				delete(group.members, id)
				delete(s.subs, id)
			}
		}
		if len(group.members) == 0 {
			group.cancel()
			delete(s.groups, key)
			s.mu.Unlock()
			return
		}
		var sub *widgetSubscription
		for id := range group.members {
			sub = s.subs[id]
			if sub != nil {
				break
			}
		}
		interval := group.interval
		s.mu.Unlock()
		if sub == nil {
			return
		}
		select {
		case s.pollSlots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		provider := s.provider
		if provider == nil {
			provider = widgetSnapshotFunc(s.fetchWidget)
		}
		envelope := provider.Snapshot(ctx, sub)
		<-s.pollSlots
		s.mu.Lock()
		if current := s.groups[key]; current != nil {
			if envelope.Status == "denied" {
				for id := range current.members {
					delete(s.subs, id)
				}
				current.cancel()
				delete(s.groups, key)
				s.mu.Unlock()
				return
			}
			if envelope.Status != "ready" && current.latest.Data != nil {
				envelope.Data = current.latest.Data
				envelope.Status = "stale"
			}
			current.latest = envelope
			for watcher := range current.watchers {
				select {
				case watcher <- envelope:
				default:
					// A slow browser receives the newest sample, not an unbounded queue.
					select {
					case <-watcher:
					default:
					}
					watcher <- envelope
				}
			}
			appendWidgetHistory(current, envelope)
		}
		s.mu.Unlock()
		if envelope.Status == "ready" {
			backoff = 0
		} else if backoff == 0 {
			backoff = interval
		} else if backoff < 60*time.Second {
			backoff *= 2
		}
		wait := interval
		if backoff > wait {
			wait = backoff
		}
		if wait > 60*time.Second {
			wait = 60 * time.Second
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return
		}
	}
}

// Event groups exist only while explicit browser subscriptions are present.
// Stream errors retain the last good value, then reconnect with bounded backoff.
func (s *widgetRuntime) streamWidgetEvents(ctx context.Context, key string) {
	backoff := 2 * time.Second
	lastEventID := ""
	for {
		s.mu.Lock()
		group := s.groups[key]
		if group == nil {
			s.mu.Unlock()
			return
		}
		for id := range group.members {
			if member := s.subs[id]; member == nil || time.Since(member.lastSeen) > 2*group.interval+30*time.Second {
				delete(group.members, id)
				delete(s.subs, id)
			}
		}
		if len(group.members) == 0 {
			group.cancel()
			delete(s.groups, key)
			s.mu.Unlock()
			return
		}
		var sub *widgetSubscription
		for id := range group.members {
			sub = s.subs[id]
			if sub != nil {
				break
			}
		}
		s.mu.Unlock()
		if sub == nil {
			return
		}
		minBackoff, maxBackoff := 2*time.Second, time.Minute
		if sub.source.Event != nil {
			if sub.source.Event.ReconnectMinSeconds > 0 {
				minBackoff = time.Duration(sub.source.Event.ReconnectMinSeconds) * time.Second
			}
			if sub.source.Event.ReconnectMaxSeconds > 0 {
				maxBackoff = time.Duration(sub.source.Event.ReconnectMaxSeconds) * time.Second
			}
			if maxBackoff < minBackoff {
				maxBackoff = minBackoff
			}
		}
		if backoff < minBackoff {
			backoff = minBackoff
		}
		provider, ok := s.provider.(widgetEventProvider)
		if !ok {
			provider = widgetTunnelEventProvider{runtime: s}
		}
		connectedAt := time.Now()
		sawEvent := false
		lastEmitAt := time.Time{}
		streamCtx, stop := context.WithCancel(ctx)
		var lastEventAt atomic.Int64
		lastEventAt.Store(time.Now().UnixNano())
		// Recheck grants, revision, and connector health while upstream is open.
		go func() {
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-streamCtx.Done():
					return
				case <-ticker.C:
					s.mu.Lock()
					current := s.groups[key]
					if current == nil {
						s.mu.Unlock()
						stop()
						return
					}
					for id := range current.members {
						if member := s.subs[id]; member == nil || time.Since(member.lastSeen) > 2*current.interval+30*time.Second {
							delete(current.members, id)
							delete(s.subs, id)
						}
					}
					if len(current.members) == 0 {
						current.cancel()
						delete(s.groups, key)
						s.mu.Unlock()
						stop()
						return
					}
					s.mu.Unlock()
					check := httptest.NewRecorder()
					r := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(streamCtx)
					r.Header = sub.headers.Clone()
					r = mux.SetURLVars(r, map[string]string{"subscriptionId": sub.id})
					if _, _, valid := s.subscriptionAccess(check, r); !valid {
						stop()
						return
					}
					threshold := 2 * sub.source.IntervalSeconds
					if threshold < 15 {
						threshold = 15
					}
					if time.Since(time.Unix(0, lastEventAt.Load())) > time.Duration(threshold)*time.Second {
						fallback := s.provider
						if fallback == nil {
							fallback = widgetSnapshotFunc(s.fetchWidget)
						}
						fresh := fallback.Snapshot(streamCtx, sub)
						if fresh.Status == "denied" {
							stop()
							return
						}
						s.mu.Lock()
						if current := s.groups[key]; current != nil {
							if fresh.Status != "ready" && current.latest.Data != nil {
								fresh.Data = current.latest.Data
								fresh.Status = "stale"
							}
							s.publishWidgetSampleLocked(current, fresh)
						}
						s.mu.Unlock()
					}
				}
			}
		}()
		err := provider.Subscribe(streamCtx, sub, func(envelope widgetEnvelope) {
			if envelope.Status != "ready" {
				return
			}
			if sub.source.Event != nil && sub.source.Event.Delivery == "snapshot" && time.Since(lastEmitAt) < time.Second {
				return
			}
			if envelope.EventID != "" && envelope.EventID == lastEventID {
				return
			}
			if previous, parseErr := strconv.ParseUint(lastEventID, 10, 64); parseErr == nil {
				if current, currentErr := strconv.ParseUint(envelope.EventID, 10, 64); currentErr == nil && current <= previous {
					return
				}
			}
			if envelope.EventID != "" {
				lastEventID = envelope.EventID
			}
			if sub.source.Event != nil && sub.source.Event.Delivery == "snapshot" {
				fallback := s.provider
				if fallback == nil {
					fallback = widgetSnapshotFunc(s.fetchWidget)
				}
				envelope = fallback.Snapshot(streamCtx, sub)
				if envelope.Status != "ready" {
					return
				}
			}
			sawEvent = true
			lastEmitAt = time.Now()
			lastEventAt.Store(time.Now().UnixNano())
			envelope.Sequence = s.sequence.Add(1)
			if envelope.Timestamp.IsZero() {
				envelope.Timestamp = time.Now().UTC()
			}
			s.mu.Lock()
			if current := s.groups[key]; current != nil {
				s.publishWidgetSampleLocked(current, envelope)
			}
			s.mu.Unlock()
		})
		stop()
		lastEventID = "" // upstream IDs may restart after a connector reconnect
		if ctx.Err() != nil {
			return
		}
		// An explicit fallback snapshot also detects revoked tool grants.
		fallback := s.provider
		if fallback == nil {
			fallback = widgetSnapshotFunc(s.fetchWidget)
		}
		fresh := fallback.Snapshot(ctx, sub)
		s.mu.Lock()
		if current := s.groups[key]; current != nil {
			if fresh.Status == "denied" {
				for id := range current.members {
					delete(s.subs, id)
				}
				current.cancel()
				delete(s.groups, key)
				s.mu.Unlock()
				return
			}
			if sawEvent && current.latest.Data != nil {
				// A disconnected event stream may have newer data than the
				// snapshot endpoint. Keep that value while reconnecting.
				fresh.Data = current.latest.Data
				fresh.Status = "stale"
				fresh.Error = "event source disconnected"
			} else if fresh.Status != "ready" && current.latest.Data != nil {
				fresh.Data = current.latest.Data
				fresh.Status = "stale"
			}
			if err != nil && fresh.Status == "ready" {
				fresh.Status = "stale"
				fresh.Error = "event source disconnected"
			}
			s.publishWidgetSampleLocked(current, fresh)
		}
		s.mu.Unlock()
		if time.Since(connectedAt) > 45*time.Second {
			backoff = minBackoff
		} else if backoff < maxBackoff {
			backoff *= 2
		}
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

func (s *widgetRuntime) publishWidgetSampleLocked(group *widgetPollGroup, envelope widgetEnvelope) {
	group.latest = envelope
	for watcher := range group.watchers {
		select {
		case watcher <- envelope:
		default:
			select {
			case <-watcher:
			default:
			}
			watcher <- envelope
		}
	}
	appendWidgetHistory(group, envelope)
}

// HandleSubscriptionEvents streams the already-authorized polling group. It
// does not start a second connector read loop or grant access to another user.
func (s *widgetRuntime) HandleSubscriptionEvents(w http.ResponseWriter, r *http.Request) {
	sub, _, ok := s.subscriptionAccess(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		widgetError(w, http.StatusInternalServerError, "streaming unavailable")
		return
	}
	updates := make(chan widgetEnvelope, 1)
	s.mu.Lock()
	group := s.groups[sub.key]
	if group == nil {
		s.mu.Unlock()
		widgetError(w, http.StatusNotFound, "subscription not found")
		return
	}
	if group.watchers == nil {
		group.watchers = make(map[chan widgetEnvelope]struct{})
	}
	group.watchers[updates] = struct{}{}
	initial := group.latest
	resume := r.Header.Get("Last-Event-ID")
	var replay []widgetEnvelope
	if resume != "" {
		if sequence, err := strconv.ParseUint(resume, 10, 64); err == nil {
			found := false
			for _, item := range group.history {
				if item.Sequence == sequence {
					found = true
				}
				if item.Sequence > sequence {
					replay = append(replay, item)
				}
			}
			if !found {
				replay = nil
			} else if len(replay) == 0 {
				replay = append(replay, initial)
			}
		}
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if group := s.groups[sub.key]; group != nil {
			delete(group.watchers, updates)
		}
		s.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	write := func(envelope widgetEnvelope) bool {
		payload, err := encodeWidgetEnvelope(envelope)
		if err != nil {
			return false
		}

		if _, err = fmt.Fprintf(
			w,
			"id: %d\nevent: snapshot\ndata: %s\n\n",
			envelope.Sequence,
			payload,
		); err != nil {
			return false
		}

		flusher.Flush()
		return true
	}
	if len(replay) == 0 {
		replay = []widgetEnvelope{initial}
	}
	for _, item := range replay {
		if !write(item) {
			return
		}
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case envelope := <-updates:
			if !write(envelope) {
				return
			}
		case <-heartbeat.C:
			check := httptest.NewRecorder()
			if _, _, ok := s.subscriptionAccess(check, r); !ok {
				return
			}
			s.mu.Lock()
			if current := s.subs[sub.id]; current != nil {
				current.lastSeen = time.Now()
			}
			s.mu.Unlock()
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func appendWidgetHistory(
	group *widgetPollGroup,
	envelope widgetEnvelope,
) {
	encoded, err := encodeWidgetEnvelope(envelope)
	if err != nil {
		return
	}

	group.history = append(group.history, envelope)
	group.historyBytes += len(encoded)

	for len(group.history) > 0 &&
		(len(group.history) > group.historyLimit ||
			group.historyBytes > widgetMaxHistoryBytes) {

		old, _ := json.Marshal(group.history[0])
		group.historyBytes -= len(old)

		// Release references to evicted data.
		group.history[0] = widgetEnvelope{}
		group.history = group.history[1:]
		group.dropped++
	}
}

func encodeWidgetEnvelope(envelope widgetEnvelope) ([]byte, error) {
	payload, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("encode widget envelope: %w", err)
	}

	if len(payload) > widgetMaxEnvelopeBytes {
		return nil, fmt.Errorf(
			"widget envelope exceeds %d bytes",
			widgetMaxEnvelopeBytes,
		)
	}

	return payload, nil
}
func (s *widgetRuntime) fetchWidget(ctx context.Context, sub *widgetSubscription) widgetEnvelope {
	envelope := widgetEnvelope{Sequence: s.sequence.Add(1), Timestamp: time.Now().UTC(), Status: "error"}
	body, err := json.Marshal(sub.req)
	if err != nil {
		envelope.Error = "invalid subscription"
		return envelope
	}
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)).WithContext(ctx)
	r.Header = sub.headers.Clone()
	r = mux.SetURLVars(r, sub.vars)
	w := httptest.NewRecorder()
	s.HandleSnapshot(w, r)
	response := w.Result()
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusNotFound {
			envelope.Status = "denied"
		}
		envelope.Error = fmt.Sprintf("source unavailable (%d)", response.StatusCode)
		return envelope
	}
	var result widgetEnvelope
	if json.NewDecoder(response.Body).Decode(&result) != nil {
		envelope.Error = "invalid source response"
		return envelope
	}
	return result
}

func (s *widgetRuntime) subscriptionAccess(w http.ResponseWriter, r *http.Request) (*widgetSubscription, *widgetPollGroup, bool) {
	if s.mcp.SessionUser == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return nil, nil, false
	}
	principal, err := s.mcp.SessionUser(r)
	if err != nil || principal == nil {
		widgetError(w, http.StatusUnauthorized, "authentication required")
		return nil, nil, false
	}
	s.mu.Lock()
	sub := s.subs[mux.Vars(r)["subscriptionId"]]
	if sub == nil || sub.userID != principal.UserID {
		s.mu.Unlock()
		widgetError(w, http.StatusNotFound, "subscription not found")
		return nil, nil, false
	}
	group := s.groups[sub.key]
	s.mu.Unlock()
	if group == nil {
		widgetError(w, http.StatusNotFound, "subscription not found")
		return nil, nil, false
	}
	check := mux.SetURLVars(r, sub.vars)
	definition, connectorID, status, err := s.resolve(check, sub.req)
	if err != nil && status != http.StatusServiceUnavailable {
		widgetError(w, status, err.Error())
		return nil, nil, false
	}
	if err == nil {
		var source *plugins.WidgetSource
		for i := range definition.Sources {
			if definition.Sources[i].ID == sub.vars["sourceId"] {
				source = &definition.Sources[i]
				break
			}
		}
		if source == nil {
			widgetError(w, http.StatusNotFound, "source not found")
			return nil, nil, false
		}
		server, serverErr := s.mcp.Store.GetServer(r.Context(), connectorID, sub.vars["pluginId"])
		tool, toolErr := s.mcp.Store.GetTool(r.Context(), connectorID, sub.vars["pluginId"], source.Tool)
		policy, policyErr := s.mcp.Store.GetToolPolicy(r.Context(), connectorID, sub.vars["pluginId"], source.Tool)
		if serverErr != nil || toolErr != nil || policyErr != nil {
			widgetError(w, http.StatusServiceUnavailable, "source authorization unavailable")
			return nil, nil, false
		}
		if server == nil || !server.Enabled || tool == nil || !tool.ReadOnlyHint || tool.DestructiveHint || (policy != nil && !policy.Allowed) {
			widgetError(w, http.StatusForbidden, "source is no longer authorized")
			return nil, nil, false
		}
	}
	return sub, group, true
}

func (s *widgetRuntime) HandleSubscription(w http.ResponseWriter, r *http.Request) {
	sub, _, ok := s.subscriptionAccess(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodDelete {
		s.mu.Lock()
		delete(s.subs, sub.id)
		if group := s.groups[sub.key]; group != nil {
			delete(group.members, sub.id)
			if len(group.members) == 0 {
				group.cancel()
				delete(s.groups, sub.key)
			}
		}
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mu.Lock()
	group := s.groups[sub.key]
	if group == nil {
		s.mu.Unlock()
		widgetError(w, http.StatusNotFound, "subscription not found")
		return
	}
	sub.lastSeen = time.Now()
	latest := group.latest
	latest.Dropped = group.dropped
	if latest.Sequence == 0 {
		latest.Status = "loading"
	}
	var history []widgetEnvelope
	if r.URL.Query().Get("history") == "1" {
		history = append(history, group.history...)
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"snapshot": latest, "history": history})
}
