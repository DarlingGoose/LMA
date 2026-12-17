package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/DarlingGoose/lma/internal/mcp"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
)

func TestWidgetBindingResolution(t *testing.T) {
	req := widgetRequest{
		Parameters: map[string]any{"query": "music"},
		State:      map[string]any{"search": "track"},
		Event:      "speaker-1",
		Sources:    map[string]any{"outputs": map[string]any{"active": "speaker-2"}},
	}
	for path, want := range map[string]string{
		"$params.query": "music", "$state.search": "track", "$event.value": "speaker-1", "$sources.outputs.active": "speaker-2",
	} {
		got, err := resolveWidgetValue(path, req)
		if err != nil || got != want {
			t.Fatalf("%s: got %v, %v; want %q", path, got, err, want)
		}
	}
	if _, err := resolveWidgetValue("$item.token", req); err == nil {
		t.Fatal("client item binding must not enter a server action")
	}
	if _, err := resolveWidgetValue("$state.missing", req); err == nil {
		t.Fatal("missing state should fail")
	}
}

func TestWidgetReactiveStateNormalizationAndConditions(t *testing.T) {
	min, max := 1.0, 10.0
	definition := plugins.WidgetDefinition{
		Root:  plugins.WidgetNode{Type: "column", Children: []plugins.WidgetNode{{Type: "input", ID: "query"}, {Type: "input", ID: "limit"}}},
		State: map[string]plugins.ParamSpec{"query": {Type: "string", MaxLength: 5}, "limit": {Type: "integer", Minimum: &min, Maximum: &max}},
	}
	req := widgetRequest{State: map[string]any{"query": "song", "limit": "3"}}
	w := httptest.NewRecorder()
	if !normalizeWidgetRequest(w, definition, &req) {
		t.Fatalf("valid state rejected: %s", w.Body.String())
	}
	if got := req.State["limit"]; got != int64(3) {
		t.Fatalf("numeric state lost type: %T %v", got, got)
	}
	for _, value := range []map[string]any{{"limit": 11}, {"query": "longer"}, {"secret": "x"}} {
		check := httptest.NewRecorder()
		if normalizeWidgetRequest(check, definition, &widgetRequest{State: value}) {
			t.Fatalf("accepted invalid state: %v", value)
		}
		if check.Code != http.StatusBadRequest {
			t.Fatalf("unexpected status %d", check.Code)
		}
	}
	for _, value := range []any{nil, false, "", "  ", float64(0)} {
		if widgetCondition(value) {
			t.Fatalf("accepted false condition %v", value)
		}
	}
	for _, value := range []any{true, "song", float64(1)} {
		if !widgetCondition(value) {
			t.Fatalf("rejected true condition %v", value)
		}
	}
}

func TestWidgetActionEventTypes(t *testing.T) {
	root := plugins.WidgetNode{Type: "column", Children: []plugins.WidgetNode{
		{Type: "select", ActionID: "choose"},
		{Type: "slider", ActionID: "volume"},
		{Type: "toggle", ActionID: "enabled"},
		{Type: "button", ActionID: "refresh"},
		{Type: "list", ActionID: "open", ItemKey: "id", Detail: &plugins.WidgetNode{Type: "button", ActionID: "detail"}},
		{Type: "form", ActionID: "submit"},
		{Type: "date", ActionID: "day"},
	}}
	for _, tc := range []struct {
		id    string
		event any
		valid bool
	}{
		{"choose", "speaker-1", true}, {"choose", map[string]any{"id": "speaker-1"}, false},
		{"volume", float64(50), true}, {"volume", float64(101), false},
		{"enabled", true, true}, {"enabled", "true", false},
		{"refresh", nil, true}, {"refresh", "forged", false},
		{"open", "book-1", true}, {"open", map[string]any{"id": "book-1"}, false},
		{"detail", nil, true}, {"detail", "book-1", false},
		{"submit", nil, true}, {"submit", "forged", false},
		{"day", "2026-12-14", true}, {"day", "2026-99-99", false}, {"day", "bad", false},
		{"missing", nil, false},
	} {
		if got := actionEventAllowed(root, tc.id, tc.event); got != tc.valid {
			t.Errorf("%s %v: got %v, want %v", tc.id, tc.event, got, tc.valid)
		}
	}
}

func TestWidgetPlaybackProgressEvent(t *testing.T) {
	root := plugins.WidgetNode{Type: "column", Detail: &plugins.WidgetNode{Type: "video", ProgressActionID: "save-progress"}}
	valid := map[string]any{
		"item_id": "video-1", "position_seconds": float64(12),
		"duration_seconds": float64(30), "finished": false, "event": "pause",
	}
	if !actionEventAllowed(root, "save-progress", valid) {
		t.Fatal("valid progress event rejected")
	}
	for key, value := range map[string]any{
		"item_id": "", "position_seconds": float64(-1),
		"duration_seconds": float64(-1), "finished": true, "event": "unknown",
	} {
		invalid := make(map[string]any, len(valid))
		for k, v := range valid {
			invalid[k] = v
		}
		invalid[key] = value
		if actionEventAllowed(root, "save-progress", invalid) {
			t.Errorf("accepted invalid %s", key)
		}
	}
	if actionEventAllowed(root, "save-progress", nil) || actionEventAllowed(root, "other", valid) {
		t.Fatal("accepted a missing event or unrelated action")
	}
	args, err := widgetArguments(map[string]any{
		"id": "$event.item_id", "position_seconds": "$event.position_seconds",
		"legacy": "$event.value",
	}, widgetRequest{Event: valid})
	if err != nil || args["id"] != "video-1" || args["position_seconds"] != float64(12) {
		t.Fatalf("progress bindings failed: %v, %v", args, err)
	}
	if legacy, ok := args["legacy"].(map[string]any); !ok || legacy["item_id"] != "video-1" {
		t.Fatalf("legacy event binding failed: %v", args["legacy"])
	}
}

func TestAudioVolumeSafetyParsing(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
		fail bool
	}{
		{"Volume: front-left: 65536 / 100% / 0 dB, front-right: 9830 / 15% / -48 dB", 100, false},
		{"Volume: mono: 6553 / 10% / -60 dB", 10, false},
		{"no volume", 0, true},
		{"Volume: mono: 999999 / 999%", 0, true},
	} {
		got, err := maxAudioVolume(tc.raw)
		if got != tc.want || (err != nil) != tc.fail {
			t.Errorf("%q: got %d, %v", tc.raw, got, err)
		}
	}
}

func TestWidgetDocumentActionSnapshotValidation(t *testing.T) {
	action := plugins.WidgetAction{ID: "inspect", HostButton: true, DocumentInput: true}
	document := map[string]any{"content": "before edit", "language": "go", "title": "main.go"}
	if err := validateWidgetDocument(action, document); err != nil {
		t.Fatal(err)
	}
	value, err := resolveWidgetValue("$document.content", widgetRequest{Document: document})
	if err != nil || value != "before edit" {
		t.Fatalf("resolved document = %v, %v", value, err)
	}
	for _, invalid := range []map[string]any{
		{"content": "x", "language": "go"},
		{"content": 1, "language": "go", "title": "main.go"},
		{"content": strings.Repeat("x", 12001), "language": "go", "title": "main.go"},
		{"content": "x", "language": "go", "title": "main.go", "secret": "oops"},
	} {
		if err := validateWidgetDocument(action, invalid); err == nil {
			t.Errorf("accepted invalid document: %#v", invalid)
		}
	}
	if err := validateWidgetDocument(action, nil); err == nil {
		t.Fatal("accepted missing document")
	}
	if err := validateWidgetDocument(plugins.WidgetAction{ID: "other"}, document); err == nil {
		t.Fatal("accepted context on undeclared action")
	}
}

func TestWidgetSourceRejectsMalformedAndOversizedOutput(t *testing.T) {
	source := plugins.WidgetSource{Decoder: "json", OutputSchema: map[string]any{"type": "object", "required": []any{"items"}}}
	for _, tc := range []struct {
		result mcp.CallToolResult
		valid  bool
	}{
		{mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": `{"items":[]}`}}}, true},
		{mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": `{broken`}}}, false},
		{mcp.CallToolResult{StructuredContent: map[string]any{"other": 1}}, false},
		{mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": strings.Repeat("x", 33<<10)}}}, false},
	} {
		_, err := decodeWidgetSourceResult(tc.result, source)
		if (err == nil) != tc.valid {
			t.Errorf("source result valid=%v, err=%v", tc.valid, err)
		}
	}
}

func TestWidgetSourceLargeResultUsesArtifactBudget(t *testing.T) {
	source := plugins.WidgetSource{Decoder: "json"}
	large := mcp.CallToolResult{StructuredContent: map[string]any{"items": []any{map[string]any{"id": "exact-id", "details": strings.Repeat("x", 40<<10)}}}}
	if _, err := decodeWidgetSourceResult(large, source); err == nil {
		t.Fatal("legacy inline limit accepted large data")
	}
	data, err := decodeWidgetSourceResultLimit(large, source, 256<<10)
	if err != nil {
		t.Fatalf("artifact budget rejected large data: %v", err)
	}
	preview := widgetDataPreview(data)
	encoded, _ := json.Marshal(preview)
	if len(encoded) > 16<<10 || !bytes.Contains(encoded, []byte("exact-id")) {
		t.Fatalf("preview lost ID or exceeded bound: %d %s", len(encoded), encoded)
	}
	tooLarge := mcp.CallToolResult{StructuredContent: map[string]any{"data": strings.Repeat("x", 257<<10)}}
	if _, err := decodeWidgetSourceResultLimit(tooLarge, source, 256<<10); err == nil {
		t.Fatal("artifact budget accepted oversized data")
	}
}

func TestWidgetSourceUsesOriginalResponseAfterProjection(t *testing.T) {
	projected := mcp.CallToolResult{StructuredContent: map[string]any{"items": []any{map[string]any{"id": "song-1"}}}}
	raw := `{"player":{"track":{"id":"song-1"}}}`
	source := plugins.WidgetSource{Decoder: "json", OutputSchema: map[string]any{"type": "object", "required": []any{"player"}}}
	data, err := decodeWidgetSourceResult(widgetSourceResult(projected, raw, source), source)
	if err != nil || data.(map[string]any)["player"] == nil {
		t.Fatalf("raw widget binding failed: %v, %#v", err, data)
	}
	source.ResponseView = "projected"
	if _, err := decodeWidgetSourceResult(widgetSourceResult(projected, raw, source), source); err == nil {
		t.Fatal("projected view unexpectedly satisfied raw response schema")
	}
}

func TestAudioGuardPreservesLowerVolumeAndAbortsOnFailedReduction(t *testing.T) {
	lowered := 0
	if err := ensureSafeAudioVolume(func() (int, error) { return 10, nil }, func() error { lowered++; return nil }); err != nil || lowered != 0 {
		t.Fatalf("lower volume should be preserved: lowered=%d err=%v", lowered, err)
	}
	current := 80
	if err := ensureSafeAudioVolume(func() (int, error) { return current, nil }, func() error { lowered++; current = 15; return nil }); err != nil || lowered != 1 {
		t.Fatalf("high volume should be reduced and verified: lowered=%d err=%v", lowered, err)
	}
	current = 80
	if err := ensureSafeAudioVolume(func() (int, error) { return current, nil }, func() error { lowered++; return nil }); err == nil {
		t.Fatal("routing must abort when volume remains high")
	}
}

func TestWidgetRequestRejectsUnknownAndTrailingData(t *testing.T) {
	for _, body := range []string{`{"revision":1,"tool":"delete"}`, `{"revision":1}{"revision":2}`} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		w := httptest.NewRecorder()
		if _, ok := decodeWidgetRequest(w, r); ok || w.Code != http.StatusBadRequest {
			t.Fatalf("accepted invalid request %q: %d", body, w.Code)
		}
	}
}

func TestWidgetPollStopsAfterCancellationAndBoundsHistory(t *testing.T) {
	s := &widgetRuntime{provider: widgetSnapshotFunc(func(context.Context, *widgetSubscription) widgetEnvelope {
		return widgetEnvelope{Status: "ready", Timestamp: time.Now(), Data: map[string]any{"sample": 1}}
	})}
	s.mu.Lock()
	s.initPoll()
	ctx, cancel := context.WithCancel(context.Background())
	s.groups["same-user:same-source"] = &widgetPollGroup{
		members: map[string]struct{}{"a": {}, "b": {}}, interval: time.Millisecond, historyLimit: 1, cancel: cancel,
	}
	s.subs["a"] = &widgetSubscription{id: "a", key: "same-user:same-source", lastSeen: time.Now()}
	s.subs["b"] = &widgetSubscription{id: "b", key: "same-user:same-source", lastSeen: time.Now()}
	s.mu.Unlock()
	// A malformed local request returns promptly. The poller records one bounded
	// error envelope and then waits; cancelling the shared group stops it.
	done := make(chan struct{})
	go func() { s.pollWidget(ctx, "same-user:same-source"); close(done) }()
	deadline := time.After(time.Second)
	for {
		s.mu.Lock()
		count := s.groups["same-user:same-source"].dropped
		s.mu.Unlock()
		if count > 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("poll did not bound history")
		case <-time.After(time.Millisecond):
		}
	}
	s.mu.Lock()
	delete(s.groups["same-user:same-source"].members, "a")
	if len(s.groups["same-user:same-source"].members) != 1 {
		t.Fatal("one subscriber should keep the group alive")
	}
	if len(s.groups["same-user:same-source"].history) != 1 {
		t.Fatal("history limit was not enforced")
	}
	delete(s.groups["same-user:same-source"].members, "b")
	cancel()
	delete(s.groups, "same-user:same-source")
	s.mu.Unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("poll did not stop")
	}
}

type widgetEventFixtureProvider struct{ sent chan struct{} }

func (p widgetEventFixtureProvider) Snapshot(context.Context, *widgetSubscription) widgetEnvelope {
	return widgetEnvelope{Status: "ready", Data: "fallback"}
}
func (p widgetEventFixtureProvider) Subscribe(ctx context.Context, _ *widgetSubscription, emit func(widgetEnvelope)) error {
	for _, id := range []string{"2", "2", "1", "3"} {
		emit(widgetEnvelope{Status: "ready", EventID: id, Data: id})
	}
	close(p.sent)
	<-ctx.Done()
	return ctx.Err()
}

func TestWidgetEventOrderingAndCancellation(t *testing.T) {
	provider := widgetEventFixtureProvider{sent: make(chan struct{})}
	s := &widgetRuntime{provider: provider}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.initPoll()
	s.groups["event"] = &widgetPollGroup{members: map[string]struct{}{"one": {}}, interval: 2 * time.Second, historyLimit: 2, cancel: cancel}
	s.subs["one"] = &widgetSubscription{id: "one", key: "event", lastSeen: time.Now()}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.streamWidgetEvents(ctx, "event"); close(done) }()
	select {
	case <-provider.sent:
	case <-time.After(time.Second):
		t.Fatal("event provider did not start")
	}
	s.mu.Lock()
	group := s.groups["event"]
	latest, count, dropped := group.latest, len(group.history), group.dropped
	s.mu.Unlock()
	if latest.Data != "3" || latest.Sequence != 2 || count != 2 || dropped != 0 {
		t.Fatalf("event ordering/history: %+v, %d, %d", latest, count, dropped)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("event provider did not cancel")
	}
}

func TestWidgetEventStormKeepsBoundedLatestSample(t *testing.T) {
	s := &widgetRuntime{}
	group := &widgetPollGroup{historyLimit: 5, watchers: map[chan widgetEnvelope]struct{}{make(chan widgetEnvelope, 1): {}}}
	for i := 0; i < 1000; i++ {
		s.publishWidgetSampleLocked(group, widgetEnvelope{Sequence: uint64(i + 1), Status: "ready", Data: map[string]any{"value": i}})
	}
	if len(group.history) != 5 || group.latest.Sequence != 1000 || group.dropped != 995 || group.historyBytes > 128<<10 {
		t.Fatalf("unbounded event storm: history=%d latest=%d dropped=%d bytes=%d", len(group.history), group.latest.Sequence, group.dropped, group.historyBytes)
	}
	for watcher := range group.watchers {
		if len(watcher) != 1 || (<-watcher).Sequence != 1000 {
			t.Fatal("slow watcher did not receive newest sample")
		}
	}
}

type widgetEventDisconnectProvider struct{}

func (widgetEventDisconnectProvider) Snapshot(context.Context, *widgetSubscription) widgetEnvelope {
	return widgetEnvelope{Status: "error", Error: "offline"}
}
func (widgetEventDisconnectProvider) Subscribe(_ context.Context, _ *widgetSubscription, emit func(widgetEnvelope)) error {
	emit(widgetEnvelope{Status: "ready", Data: "last known", EventID: "1"})
	return errors.New("disconnect")
}

func TestWidgetEventDisconnectRetainsStaleValue(t *testing.T) {
	s := &widgetRuntime{provider: widgetEventDisconnectProvider{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.mu.Lock()
	s.initPoll()
	s.groups["event"] = &widgetPollGroup{members: map[string]struct{}{"one": {}}, interval: 2 * time.Second, historyLimit: 8, cancel: cancel}
	s.subs["one"] = &widgetSubscription{id: "one", key: "event", lastSeen: time.Now()}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.streamWidgetEvents(ctx, "event"); close(done) }()
	deadline := time.After(time.Second)
	for {
		s.mu.Lock()
		latest := s.groups["event"].latest
		s.mu.Unlock()
		if latest.Status == "stale" {
			if latest.Data != "last known" {
				t.Fatalf("stale data lost: %+v", latest)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatalf("disconnect did not mark stale: %+v", latest)
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel did not stop reconnect")
	}
}

func TestWidgetPollStaleRecoveryAndRevocation(t *testing.T) {
	var calls atomic.Int32
	thirdStarted := make(chan struct{})
	resumeThird := make(chan struct{})
	fourthStarted := make(chan struct{})
	resumeFourth := make(chan struct{})
	s := &widgetRuntime{provider: widgetSnapshotFunc(func(context.Context, *widgetSubscription) widgetEnvelope {
		switch calls.Add(1) {
		case 1:
			return widgetEnvelope{Status: "ready", Data: "first"}
		case 2:
			return widgetEnvelope{Status: "error", Error: "timeout"}
		case 3:
			close(thirdStarted)
			<-resumeThird
			return widgetEnvelope{Status: "ready", Data: "reconnected"}
		default:
			close(fourthStarted)
			<-resumeFourth
			return widgetEnvelope{Status: "denied", Error: "permission revoked"}
		}
	})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.mu.Lock()
	s.initPoll()
	s.groups["scope"] = &widgetPollGroup{members: map[string]struct{}{"one": {}}, interval: time.Millisecond, historyLimit: 8, cancel: cancel}
	s.subs["one"] = &widgetSubscription{id: "one", key: "scope", lastSeen: time.Now()}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.pollWidget(ctx, "scope"); close(done) }()
	select {
	case <-thirdStarted:
	case <-time.After(time.Second):
		t.Fatal("poll did not retry after timeout")
	}
	s.mu.Lock()
	stale := s.groups["scope"].latest
	s.mu.Unlock()
	if stale.Status != "stale" || stale.Data != "first" {
		t.Fatalf("want retained stale data, got %+v", stale)
	}
	close(resumeThird)
	select {
	case <-fourthStarted:
	case <-time.After(time.Second):
		t.Fatal("poll did not recover")
	}
	s.mu.Lock()
	recovered := s.groups["scope"].latest
	s.mu.Unlock()
	if recovered.Status != "ready" || recovered.Data != "reconnected" {
		t.Fatalf("want fresh data after recovery, got %+v", recovered)
	}
	close(resumeFourth)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("revoked subscription did not stop")
	}
	s.mu.Lock()
	_, groupExists := s.groups["scope"]
	_, subExists := s.subs["one"]
	s.mu.Unlock()
	if groupExists || subExists || calls.Load() != 4 {
		t.Fatalf("revocation did not clear subscription: group=%v sub=%v calls=%d", groupExists, subExists, calls.Load())
	}
}
