package connector

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

func TestReadWidgetSSEBoundsAndEventFiltering(t *testing.T) {
	var frames []widgetEventFrame
	input := ": heartbeat\n\nid: 7\nevent: state\ndata: {\"playing\":true}\n\nid: 8\nevent: ignored\ndata: {\"secret\":true}\n\ndata: not-json\n\n"
	err := readWidgetSSE(context.Background(), strings.NewReader(input), []string{"state"}, func(frame widgetEventFrame) error { frames = append(frames, frame); return nil })
	if err != nil || len(frames) != 1 || frames[0].ID != "7" || string(frames[0].Data) != `{"playing":true}` {
		t.Fatalf("unexpected frames: %#v, %v", frames, err)
	}
	if err := readWidgetSSE(context.Background(), strings.NewReader("data: "+strings.Repeat("x", 33<<10)+"\n\n"), nil, func(widgetEventFrame) error { t.Fatal("oversized frame forwarded"); return nil }); err == nil {
		t.Fatal("oversized event should fail closed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := readWidgetSSE(ctx, strings.NewReader(input), nil, func(widgetEventFrame) error { return nil }); err == nil {
		t.Fatal("cancelled reader accepted")
	}
}

func TestWidgetSocketIOConnectorUsesLocalCredentialsAndManifest(t *testing.T) {
	t.Setenv("CIDER_TOKEN", "fixture-secret")
	upgrader := websocket.Upgrader{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/socket.io/" || r.URL.Query().Get("EIO") != "4" || r.URL.Query().Get("transport") != "websocket" || r.Header.Get("Apptoken") != "fixture-secret" {
			http.Error(w, "invalid event request", http.StatusForbidden)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`0{"sid":"fixture","pingInterval":25000,"pingTimeout":20000}`))
		_, connect, err := conn.ReadMessage()
		if err != nil || string(connect) != "40" {
			t.Errorf("Socket.IO connect packet: %q %v", connect, err)
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`40`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`42["API:Playback",{"name":"Song","currentPlaybackTime":12}]`))
	}))
	defer upstream.Close()
	dir := t.TempDir()
	manifest := `version: 1
id: cider
name: Cider
kind: http
enabled: true
base_url: ` + upstream.URL + `/api/v1
headers:
  apptoken: "${CIDER_TOKEN}"
tools:
  - {name: now_playing, method: GET, path: /playback/now-playing, read_only: true}
widgets:
  - id: player
    name: Player
    revision: 1
    sources:
      - id: current
        tool: now_playing
        decoder: json
        refresh: event
        interval_seconds: 5
        event: {version: 1, adapter: socketio, path: /socket.io/, types: ["API:Playback"], delivery: snapshot}
    root: {type: text, value: $sources.current.name}
`
	if err := os.WriteFile(filepath.Join(dir, "cider.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	clientConn, serverConn := net.Pipe()
	clientSession, err := yamux.Client(clientConn, nil)
	if err != nil {
		t.Fatal(err)
	}
	serverSession, err := yamux.Server(serverConn, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()
	defer serverSession.Close()
	clientStream, err := clientSession.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer clientStream.Close()
	_ = clientStream.SetDeadline(time.Now().Add(3 * time.Second))
	serverStream, err := serverSession.AcceptStream()
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(widgetEventRequest{PluginID: "cider", WidgetID: "player", Revision: 1, SourceID: "current"})
	go func() {
		defer serverStream.Close()
		(&Agent{cfg: AgentConfig{PluginsDir: dir}}).handleWidgetEventStream(context.Background(), serverStream, tunnel.StreamEnvelope{RequestID: "fixture"}, 1, request)
	}()
	_, header, err := tunnel.ReadStreamHeader(clientStream)
	if err != nil || header.StatusCode != http.StatusOK {
		t.Fatalf("stream header: %+v, %v", header, err)
	}
	chunk, err := tunnel.ReadChunk(clientStream, 20<<10)
	if err != nil {
		t.Fatal(err)
	}
	var frame widgetEventFrame
	if json.Unmarshal(chunk, &frame) != nil || frame.Type != "API:Playback" || !strings.Contains(string(frame.Data), `"Song"`) {
		t.Fatalf("invalid Socket.IO frame: %s", chunk)
	}
}

func TestWidgetMetricSamplerProducesBoundedSamples(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var first widgetEventFrame
	err := streamWidgetMetrics(ctx, "system", 2*time.Second, func(frame widgetEventFrame) error {
		first = frame
		cancel()
		return nil
	})
	if err == nil || first.Type != "system" || first.ID != "1" || len(first.Data) == 0 || len(first.Data) > 16<<10 {
		t.Fatalf("metric frame = %+v, err = %v", first, err)
	}
	if err := streamWidgetMetrics(context.Background(), "private", time.Second, func(widgetEventFrame) error { return nil }); err == nil {
		t.Fatal("invalid metric sampler accepted")
	}
}

func TestWidgetJSONWebSocketFiltersAndBoundsEvents(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ignored","data":{"value":0}}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"id":"7","type":"sample","data":{"value":2}}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"sample","data":"`+strings.Repeat("x", 21<<10)+`"}`))
	}))
	defer server.Close()
	dialer := websocket.Dialer{}
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var frames []widgetEventFrame
	err = readWidgetWebSocket(context.Background(), conn, "websocket_json", []string{"sample"}, func(frame widgetEventFrame) error { frames = append(frames, frame); return nil })
	if err == nil || len(frames) != 1 || frames[0].ID != "7" || string(frames[0].Data) != `{"value":2}` {
		t.Fatalf("WebSocket bounds/filtering: frames=%+v err=%v", frames, err)
	}
}

func TestWidgetEventConnectorUsesInstalledManifest(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/snapshot" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"value":1}`))
			return
		}
		if r.URL.Path != "/events" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("id: 1\nevent: sample\ndata: {\"value\":2}\n\n"))
	}))
	defer upstream.Close()
	dir := t.TempDir()
	raw, err := os.ReadFile("../../configs/plugins/widget-sse.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.Replace(string(raw), "http://127.0.0.1:18080", upstream.URL, 1))
	if err := os.WriteFile(filepath.Join(dir, "telemetry.yaml"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	clientConn, serverConn := net.Pipe()
	clientSession, err := yamux.Client(clientConn, nil)
	if err != nil {
		t.Fatal(err)
	}
	serverSession, err := yamux.Server(serverConn, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()
	defer serverSession.Close()
	clientStream, err := clientSession.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer clientStream.Close()
	_ = clientStream.SetDeadline(time.Now().Add(2 * time.Second))
	serverStream, err := serverSession.AcceptStream()
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(widgetEventRequest{PluginID: "telemetry_example", WidgetID: "live", Revision: 1, SourceID: "sample"})
	go func() {
		defer serverStream.Close()
		(&Agent{cfg: AgentConfig{PluginsDir: dir}}).handleWidgetEventStream(context.Background(), serverStream, tunnel.StreamEnvelope{RequestID: "fixture"}, 1, request)
	}()
	_, header, err := tunnel.ReadStreamHeader(clientStream)
	if err != nil || header.StatusCode != http.StatusOK {
		t.Fatalf("stream header: %+v, %v", header, err)
	}
	chunk, err := tunnel.ReadChunk(clientStream, 20<<10)
	if err != nil {
		t.Fatal(err)
	}
	var frame widgetEventFrame
	if json.Unmarshal(chunk, &frame) != nil || frame.ID != "1" || string(frame.Data) != `{"value":2}` {
		t.Fatalf("invalid event frame: %s", chunk)
	}
}
