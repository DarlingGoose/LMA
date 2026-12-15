package connector

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/DarlingGoose/lma/internal/widgetdata"
	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

type widgetEventRequest struct {
	PluginID string `json:"plugin_id"`
	WidgetID string `json:"widget_id"`
	Revision int    `json:"revision"`
	SourceID string `json:"source_id"`
}

type widgetEventFrame struct {
	ID   string          `json:"id,omitempty"`
	Type string          `json:"type,omitempty"`
	Data json.RawMessage `json:"data"`
}

// The connector resolves the endpoint from its installed manifest. The API
// never supplies an arbitrary URL, header, or credential to this stream.
func (a *Agent) handleWidgetEventStream(ctx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	fail := func(code, message string) {
		writeStreamErr(stream, tunnel.StreamWidgetEvent, env.RequestID, gen, code, message)
	}
	var req widgetEventRequest
	if len(body) > 4096 || json.Unmarshal(body, &req) != nil || req.PluginID == "" || req.SourceID == "" || a.cfg.PluginsDir == "" {
		fail(tunnel.ErrCodeForbidden, "invalid widget event request")
		return
	}
	var plugin *plugins.Plugin
	for _, candidate := range plugins.LoadDir(a.cfg.PluginsDir, nil).Plugins {
		if candidate.ID == req.PluginID && candidate.Enabled && (candidate.Kind == "http" || candidate.Kind == "command") {
			copy := candidate
			plugin = &copy
			break
		}
	}
	if plugin == nil {
		fail(tunnel.ErrCodeNotFound, "event plugin unavailable")
		return
	}
	var source *plugins.WidgetSource
	for _, widget := range plugin.Widgets {
		if widget.ID != req.WidgetID || widget.Revision != req.Revision {
			continue
		}
		for i := range widget.Sources {
			if widget.Sources[i].ID == req.SourceID {
				source = &widget.Sources[i]
				break
			}
		}
	}
	if source == nil || (source.Refresh != "event" && source.Refresh != "stream") || source.Event == nil {
		fail(tunnel.ErrCodeNotFound, "event source unavailable")
		return
	}
	writeHeader := func() error {
		return tunnel.WriteStreamHeader(stream, tunnel.StreamWidgetEvent, tunnel.StreamEnvelope{RequestID: env.RequestID, ConnectorGeneration: gen, StatusCode: http.StatusOK, Service: "widget_event", ContentType: "application/x-ndjson"})
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if source.Event.Adapter == "metric_sampler" {
		if err := writeHeader(); err != nil {
			return
		}
		_ = streamWidgetMetrics(runCtx, source.Event.Metric, time.Duration(source.IntervalSeconds)*time.Second, func(frame widgetEventFrame) error {
			encoded, _ := json.Marshal(frame)
			return tunnel.WriteChunk(stream, encoded)
		})
		return
	}
	if plugin.Kind != "http" {
		fail(tunnel.ErrCodeNotFound, "event source unavailable")
		return
	}
	base, err := url.Parse(strings.TrimRight(plugin.BaseURL, "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		fail(tunnel.ErrCodeForbidden, "event endpoint unavailable")
		return
	}
	endpoint, err := base.Parse(source.Event.Path)
	if err != nil || endpoint.Scheme != base.Scheme || endpoint.Host != base.Host {
		fail(tunnel.ErrCodeForbidden, "event endpoint unavailable")
		return
	}
	// Reopen periodically so manifest changes and local credential revocation
	// take effect even when the upstream emits no events.
	headers := http.Header{}
	secrets := []string{}
	for name, raw := range plugin.Headers {
		if strings.Contains(raw, "${") {
			key := strings.TrimSuffix(strings.TrimPrefix(raw, "${"), "}")
			if "${"+key+"}" != raw || os.Getenv(key) == "" {
				fail(tunnel.ErrCodeAuthRequired, "event credential unavailable")
				return
			}
			raw = os.Getenv(key)
			if len(raw) >= 4 {
				secrets = append(secrets, raw)
			}
		}
		if strings.ContainsAny(raw, "\r\n") {
			fail(tunnel.ErrCodeForbidden, "invalid event header")
			return
		}
		headers.Set(name, raw)
	}
	if plugin.Auth != nil && plugin.Auth.Type == "local_ref" {
		secret := os.Getenv(plugin.Auth.LocalRef)
		if secret == "" || strings.ContainsAny(secret, "\r\n") {
			fail(tunnel.ErrCodeAuthRequired, "event credential unavailable")
			return
		}
		if plugin.Auth.Inject == "header" {
			headers.Set(plugin.Auth.Header, secret)
		} else {
			headers.Set("Authorization", "Bearer "+secret)
		}
		if len(secret) >= 4 {
			secrets = append(secrets, secret)
		}
	}
	forward := func(frame widgetEventFrame) error {
		encoded, _ := json.Marshal(frame)
		for _, secret := range secrets {
			if bytes.Contains(encoded, []byte(secret)) {
				return errors.New("event contains credential")
			}
		}
		return tunnel.WriteChunk(stream, encoded)
	}
	if source.Event.Adapter == "websocket_json" || source.Event.Adapter == "socketio" {
		wsURL := *endpoint
		if wsURL.Scheme == "https" {
			wsURL.Scheme = "wss"
		} else {
			wsURL.Scheme = "ws"
		}
		if source.Event.Adapter == "socketio" {
			version := source.Event.EngineIO
			if version == 0 {
				version = 4
			}
			query := wsURL.Query()
			query.Set("EIO", strconv.Itoa(version))
			query.Set("transport", "websocket")
			wsURL.RawQuery = query.Encode()
		}
		dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
		conn, response, err := dialer.DialContext(runCtx, wsURL.String(), headers)
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		if err != nil {
			fail(tunnel.ErrCodeUpstreamError, "event websocket unavailable")
			return
		}
		defer conn.Close()
		if err := writeHeader(); err != nil {
			return
		}
		_ = readWidgetWebSocket(runCtx, conn, source.Event.Adapter, source.Event.Types, forward)
		return
	}
	if source.Event.Adapter != "http_sse" {
		fail(tunnel.ErrCodeNotFound, "event adapter unavailable")
		return
	}
	request, err := http.NewRequestWithContext(runCtx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		fail(tunnel.ErrCodeUpstreamError, "event endpoint unavailable")
		return
	}
	request.Header = headers
	request.Header.Set("Accept", "text/event-stream")
	client := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		fail(tunnel.ErrCodeUpstreamError, "event endpoint unavailable")
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
		fail(tunnel.ErrCodeUpstreamError, "event endpoint returned an invalid response")
		return
	}
	if err := writeHeader(); err != nil {
		return
	}
	_ = readWidgetSSE(runCtx, response.Body, source.Event.Types, forward)
}

func readWidgetSSE(ctx context.Context, input io.Reader, types []string, emit func(widgetEventFrame) error) error {
	allowed := map[string]bool{}
	for _, name := range types {
		allowed[name] = true
	}
	reader := bufio.NewReaderSize(input, 32<<10)
	frame := widgetEventFrame{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) || len(line) > 32<<10 {
			return errors.New("event line exceeds limit")
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		line = []byte(strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r"))
		if len(line) == 0 {
			if len(frame.Data) > 0 && (len(allowed) == 0 || allowed[frame.Type]) && json.Valid(frame.Data) && len(frame.Data) <= 16<<10 {
				if emit(frame) != nil {
					return errors.New("event delivery stopped")
				}
			}
			frame = widgetEventFrame{}
		} else if line[0] != ':' {
			name, value, found := strings.Cut(string(line), ":")
			if found {
				value = strings.TrimPrefix(value, " ")
				switch name {
				case "id":
					if len(value) <= 128 && !strings.ContainsRune(value, 0) {
						frame.ID = value
					}
				case "event":
					if len(value) <= 64 {
						frame.Type = value
					}
				case "data":
					if len(frame.Data) == 0 {
						frame.Data = []byte(value)
					} else {
						frame.Data = append(append(frame.Data, '\n'), value...)
					}
					if len(frame.Data) > 16<<10 {
						return errors.New("event exceeds limit")
					}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}

// readWidgetWebSocket accepts only bounded JSON messages or Socket.IO event
// packets. Socket.IO control packets are handled locally and never reach LMA.
func readWidgetWebSocket(ctx context.Context, conn *websocket.Conn, adapter string, types []string, emit func(widgetEventFrame) error) error {
	allowed := map[string]bool{}
	for _, name := range types {
		allowed[name] = true
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stop:
		}
	}()
	conn.SetReadLimit(20 << 10)
	for {
		if err := conn.SetReadDeadline(time.Now().Add(65 * time.Second)); err != nil {
			return err
		}
		kind, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if kind != websocket.TextMessage || len(raw) > 20<<10 {
			return errors.New("invalid websocket event")
		}
		var frame widgetEventFrame
		if adapter == "socketio" {
			message := string(raw)
			switch {
			case strings.HasPrefix(message, "0"):
				if err := conn.WriteMessage(websocket.TextMessage, []byte("40")); err != nil {
					return err
				}
				continue
			case message == "2":
				if err := conn.WriteMessage(websocket.TextMessage, []byte("3")); err != nil {
					return err
				}
				continue
			case strings.HasPrefix(message, "40") || message == "3":
				continue
			case strings.HasPrefix(message, "42"):
				var parts []json.RawMessage
				if json.Unmarshal(raw[2:], &parts) != nil || len(parts) < 2 || json.Unmarshal(parts[0], &frame.Type) != nil {
					return errors.New("invalid Socket.IO event")
				}
				frame.Data = parts[1]
			default:
				continue
			}
		} else if json.Unmarshal(raw, &frame) != nil {
			return errors.New("invalid websocket JSON event")
		}
		if len(frame.Type) > 64 || len(frame.ID) > 128 || len(frame.Data) == 0 || len(frame.Data) > 16<<10 || !json.Valid(frame.Data) {
			return errors.New("invalid websocket event")
		}
		if len(allowed) > 0 && !allowed[frame.Type] {
			continue
		}
		if err := emit(frame); err != nil {
			return err
		}
	}
}

func streamWidgetMetrics(ctx context.Context, kind string, interval time.Duration, emit func(widgetEventFrame) error) error {
	if (kind != "system" && kind != "gpu") || interval < 2*time.Second || interval > time.Hour {
		return errors.New("invalid metric sampler")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var id uint64
	for {
		data, err := widgetdata.Collect(ctx, kind)
		if err != nil {
			return err
		}
		if len(data) > 16<<10 {
			return errors.New("metric sample exceeds limit")
		}
		id++
		if err := emit(widgetEventFrame{ID: strconv.FormatUint(id, 10), Type: kind, Data: data}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
