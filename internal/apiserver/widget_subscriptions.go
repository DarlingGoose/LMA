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
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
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

type widgetSubscription struct {
	id, userID, key string
	req             widgetRequest
	headers         http.Header
	vars            map[string]string
	lastSeen        time.Time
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
	if source == nil || source.Refresh != "polling" {
		widgetError(w, http.StatusBadRequest, "polling source not found")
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
	sub := &widgetSubscription{id: id, userID: principal.UserID, key: key, req: req, headers: r.Header.Clone(), vars: vars, lastSeen: time.Now()}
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
	if group == nil {
		ctx, cancel := context.WithCancel(context.Background())
		limit := source.HistoryLimit
		if limit < 1 {
			limit = 20
		}
		group = &widgetPollGroup{members: map[string]struct{}{}, interval: time.Duration(source.IntervalSeconds) * time.Second, historyLimit: limit, cancel: cancel, latest: initial, history: []widgetEnvelope{initial}}
		group.historyBytes = check.Body.Len()
		s.groups[key] = group
		go s.pollWidget(ctx, key)
	}
	group.members[id] = struct{}{}
	s.subs[id] = sub
	latest := group.latest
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
			current.history = append(current.history, envelope)
			encoded, _ := json.Marshal(envelope)
			current.historyBytes += len(encoded)
			for len(current.history) > current.historyLimit || current.historyBytes > 128<<10 {
				old, _ := json.Marshal(current.history[0])
				current.historyBytes -= len(old)
				current.history = current.history[1:]
				current.dropped++
			}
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
		payload, err := json.Marshal(envelope)
		if err != nil || len(payload) > 32<<10 {
			return false
		}
		if _, err = fmt.Fprintf(w, "id: %d\nevent: snapshot\ndata: %s\n\n", envelope.Sequence, payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	if !write(initial) {
		return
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
