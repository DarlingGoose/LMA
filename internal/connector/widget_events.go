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
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/DarlingGoose/lma/internal/tunnel"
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
		if candidate.ID == req.PluginID && candidate.Enabled && candidate.Kind == "http" {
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
	if source == nil || (source.Refresh != "event" && source.Refresh != "stream") || source.Event == nil || source.Event.Adapter != "http_sse" {
		fail(tunnel.ErrCodeNotFound, "event source unavailable")
		return
	}
	base, err := url.Parse(strings.TrimRight(plugin.BaseURL, "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		fail(tunnel.ErrCodeForbidden, "event endpoint unavailable")
		return
	}
	endpoint, err := url.Parse(base.String() + source.Event.Path)
	if err != nil || endpoint.Scheme != base.Scheme || endpoint.Host != base.Host {
		fail(tunnel.ErrCodeForbidden, "event endpoint unavailable")
		return
	}
	// Reopen periodically so manifest changes and local credential revocation
	// take effect even when the upstream emits no events.
	runCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(runCtx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		fail(tunnel.ErrCodeUpstreamError, "event endpoint unavailable")
		return
	}
	request.Header.Set("Accept", "text/event-stream")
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
		request.Header.Set(name, raw)
	}
	if plugin.Auth != nil && plugin.Auth.Type == "local_ref" {
		secret := os.Getenv(plugin.Auth.LocalRef)
		if secret == "" || strings.ContainsAny(secret, "\r\n") {
			fail(tunnel.ErrCodeAuthRequired, "event credential unavailable")
			return
		}
		if plugin.Auth.Inject == "header" {
			request.Header.Set(plugin.Auth.Header, secret)
		} else {
			request.Header.Set("Authorization", "Bearer "+secret)
		}
		if len(secret) >= 4 {
			secrets = append(secrets, secret)
		}
	}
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
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamWidgetEvent, tunnel.StreamEnvelope{RequestID: env.RequestID, ConnectorGeneration: gen, StatusCode: http.StatusOK, Service: "widget_event", ContentType: "application/x-ndjson"}); err != nil {
		return
	}
	_ = readWidgetSSE(runCtx, response.Body, source.Event.Types, func(frame widgetEventFrame) error {
		for _, secret := range secrets {
			if bytes.Contains(frame.Data, []byte(secret)) {
				return errors.New("event contains credential")
			}
		}
		encoded, _ := json.Marshal(frame)
		return tunnel.WriteChunk(stream, encoded)
	})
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
