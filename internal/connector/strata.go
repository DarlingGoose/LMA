package connector

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/hashicorp/yamux"
)

const DefaultStrataURL = "http://127.0.0.1:8080"

// ValidateStrataURL keeps the model tunnel bound to one configured server.
func ValidateStrataURL(raw string, allowRemote bool) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		raw = DefaultStrataURL
	}
	u, err := ValidateOllamaURL(raw, allowRemote)
	if err != nil {
		return nil, fmt.Errorf("strata-url: %w", err)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("strata-url must be the server root, without /v1")
	}
	u.Path = ""
	return u, nil
}

type strataModel struct {
	ID               string `json:"id"`
	ContextLength    int    `json:"context_length"`
	MaxContextLength int    `json:"max_context_length"`
	MaxModelLen      int    `json:"max_model_len"`
	Meta             struct {
		NCtx int `json:"n_ctx"`
	} `json:"meta"`
}

func (m strataModel) contextLength() int {
	for _, n := range []int{m.ContextLength, m.MaxContextLength, m.MaxModelLen, m.Meta.NCtx} {
		if n > 0 {
			return n
		}
	}
	return 0
}

func strataGET(ctx context.Context, client *http.Client, base, key, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return client.Do(req)
}

// DiscoverStrata exposes Strata's loaded models through the existing model catalog.
func DiscoverStrata(ctx context.Context, client *http.Client, base, key string, capacity int) (*tunnel.OllamaCapability, error) {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	cap := &tunnel.OllamaCapability{Provider: "strata", Capacity: capacity}
	resp, err := strataGET(ctx, client, base, key, "/v1/models")
	if err != nil {
		return cap, fmt.Errorf("connect local Strata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return cap, fmt.Errorf("local Strata /v1/models returned HTTP %d", resp.StatusCode)
	}
	var catalog struct {
		Data []strataModel `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&catalog); err != nil {
		return cap, fmt.Errorf("decode Strata models: %w", err)
	}
	cap.Healthy = true
	for _, m := range catalog.Data {
		if strings.TrimSpace(m.ID) == "" {
			continue
		}
		ctxLen := m.contextLength()
		cap.Models = append(cap.Models, tunnel.ModelInfo{Name: m.ID, ContextLength: ctxLen, MaxContextLength: ctxLen})
		cap.RunningModels = append(cap.RunningModels, tunnel.RunningModel{Name: m.ID, ContextLength: ctxLen})
	}
	return cap, nil
}

func (a *Agent) handleStrataStream(parentCtx context.Context, stream *yamux.Stream, env tunnel.StreamEnvelope, gen int64, body []byte) {
	if err := ValidateOllamaEndpoint(env.Method, env.TargetID); err != nil {
		writeStreamErr(stream, tunnel.StreamModel, env.RequestID, gen, tunnel.ErrCodeForbidden, err.Error())
		return
	}
	switch env.TargetID {
	case "/api/version", "/api/tags", "/api/ps", "/api/show", "/api/chat":
	default:
		writeStreamErr(stream, tunnel.StreamModel, env.RequestID, gen, tunnel.ErrCodeProtocolUnsupported, "Strata model management and embeddings are controlled by Strata, not LMA")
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
	a.addTask(tunnel.TaskSummary{ID: reqID, Service: "strata", Kind: env.Method + " " + env.TargetID, TargetID: env.TargetID, StartedAt: time.Now().UTC()})
	defer func() { a.active.Add(-1); a.removeTask(reqID) }()
	reqCtx, stop := tunnel.ContextForStream(parentCtx, stream)
	defer stop()
	if !env.Deadline.IsZero() {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithDeadline(reqCtx, env.Deadline)
		defer cancel()
	}
	if env.TargetID == "/api/chat" {
		if err := a.checkMemoryLimits(reqCtx, env.TargetID); err != nil {
			writeStreamErr(stream, tunnel.StreamModel, reqID, gen, tunnel.ErrCodeConnectorBusy, err.Error())
			return
		}
	}
	status, contentType, response, streamBody, err := a.strataResponse(reqCtx, env, body)
	if err != nil {
		code := tunnel.ErrCodeUpstreamError
		if errors.Is(reqCtx.Err(), context.Canceled) {
			code = tunnel.ErrCodeCancelled
		}
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			code = tunnel.ErrCodeDeadlineExceeded
		}
		writeStreamErr(stream, tunnel.StreamModel, reqID, gen, code, "local Strata request failed: "+err.Error())
		return
	}
	defer response.Close()
	if streamBody && status == http.StatusOK && !strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		writeStreamErr(stream, tunnel.StreamModel, reqID, gen, tunnel.ErrCodeUpstreamError, "Strata returned a non-streaming response to a streaming chat request")
		return
	}
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamModel, tunnel.StreamEnvelope{RequestID: reqID, ConnectorGeneration: gen, StatusCode: status, ContentType: contentType}); err != nil {
		return
	}
	if streamBody && status == http.StatusOK {
		if err := convertStrataSSE(response, func(chunk []byte) error { return tunnel.WriteChunk(stream, chunk) }); err != nil {
			failure, _ := json.Marshal(map[string]string{"error": "Strata stream failed: " + err.Error()})
			_ = tunnel.WriteChunk(stream, append(failure, '\n'))
		}
		_ = tunnel.WriteEOF(stream)
		return
	}
	_ = tunnel.StreamBodyToChunks(stream, response, 16*1024)
}

func (a *Agent) strataResponse(ctx context.Context, env tunnel.StreamEnvelope, body []byte) (int, string, io.ReadCloser, bool, error) {
	jsonBody := func(status int, payload any) (int, string, io.ReadCloser, bool, error) {
		b, _ := json.Marshal(payload)
		return status, "application/json", io.NopCloser(bytes.NewReader(b)), false, nil
	}
	base := a.ollamaURL.String()
	key := a.cfg.StrataAPIKey
	switch env.TargetID {
	case "/api/version":
		return jsonBody(http.StatusOK, map[string]string{"version": "strata"})
	case "/api/tags", "/api/ps", "/api/show":
		cap, err := DiscoverStrata(ctx, a.probeHTTP, base, key, a.cfg.Capacity)
		if err != nil {
			return 0, "", nil, false, err
		}
		if env.TargetID == "/api/tags" {
			return jsonBody(http.StatusOK, map[string]any{"models": cap.Models})
		}
		if env.TargetID == "/api/ps" {
			return jsonBody(http.StatusOK, map[string]any{"models": cap.RunningModels})
		}
		var requested struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &requested)
		name := requested.Name
		if name == "" {
			name = requested.Model
		}
		for _, m := range cap.Models {
			if m.Name != name {
				continue
			}
			capabilities := []string{"completion"}
			if props, err := strataGET(ctx, a.probeHTTP, base, key, "/props"); err == nil {
				var data struct {
					ChatTemplateCaps struct {
						SupportsTools bool `json:"supports_tools"`
					} `json:"chat_template_caps"`
				}
				if props.StatusCode == http.StatusOK {
					_ = json.NewDecoder(io.LimitReader(props.Body, 1<<20)).Decode(&data)
				}
				props.Body.Close()
				if data.ChatTemplateCaps.SupportsTools {
					capabilities = append(capabilities, "tools")
				}
			}
			return jsonBody(http.StatusOK, map[string]any{"capabilities": capabilities, "model_info": map[string]any{"strata.context_length": m.ContextLength}})
		}
		return jsonBody(http.StatusNotFound, map[string]string{"error": "Strata model is not loaded"})
	case "/api/chat":
		var incoming map[string]any
		if err := json.Unmarshal(body, &incoming); err != nil {
			return jsonBody(http.StatusBadRequest, map[string]string{"error": "invalid model request"})
		}
		messages, err := convertOllamaMessages(incoming["messages"])
		if err != nil {
			return jsonBody(http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		request := map[string]any{"model": incoming["model"], "messages": messages, "stream": incoming["stream"]}
		request["stream_options"] = map[string]any{"include_usage": true}
		if tools, ok := incoming["tools"]; ok {
			request["tools"] = tools
		}
		if opts, ok := incoming["options"].(map[string]any); ok {
			if v, ok := opts["temperature"]; ok {
				request["temperature"] = v
			}
			if v, ok := opts["num_predict"]; ok {
				request["max_tokens"] = v
			}
		}
		if format, ok := incoming["format"]; ok {
			request["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "lma_response", "schema": format}}
		}
		requestBytes, _ := json.Marshal(request)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(requestBytes))
		if err != nil {
			return 0, "", nil, false, err
		}
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := a.client.Do(req)
		if err != nil {
			return 0, "", nil, false, err
		}
		return resp.StatusCode, resp.Header.Get("Content-Type"), resp.Body, incoming["stream"] == true, nil
	default:
		return jsonBody(http.StatusNotImplemented, map[string]string{"error": "this Ollama model management operation is unavailable for Strata; use strata launch"})
	}
}

func convertOllamaMessages(raw any) ([]map[string]any, error) {
	items, ok := raw.([]any)
	if !ok {
		return nil, errors.New("messages must be an array")
	}
	out := make([]map[string]any, 0, len(items))
	var pending []string
	serial := 0
	for _, item := range items {
		msg, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("invalid message")
		}
		converted := map[string]any{"role": msg["role"], "content": msg["content"]}
		if msg["role"] == "assistant" {
			if calls, ok := msg["tool_calls"].([]any); ok {
				translated := make([]map[string]any, 0, len(calls))
				pending = nil
				for _, rawCall := range calls {
					call, ok := rawCall.(map[string]any)
					if !ok {
						continue
					}
					fn, ok := call["function"].(map[string]any)
					if !ok {
						continue
					}
					serial++
					id := fmt.Sprintf("call_lma_%d", serial)
					pending = append(pending, id)
					args, _ := json.Marshal(fn["arguments"])
					translated = append(translated, map[string]any{"id": id, "type": "function", "function": map[string]any{"name": fn["name"], "arguments": string(args)}})
				}
				if len(translated) > 0 {
					converted["tool_calls"] = translated
				}
			}
		} else if msg["role"] == "tool" {
			if len(pending) == 0 {
				converted["role"] = "user"
			} else {
				converted["tool_call_id"] = pending[0]
				pending = pending[1:]
			}
		}
		if msg["role"] == "user" {
			if images, ok := msg["images"].([]any); ok && len(images) > 0 {
				parts := []map[string]any{{"type": "text", "text": msg["content"]}}
				for _, rawImage := range images {
					if encoded, ok := rawImage.(string); ok {
						decoded, err := base64.StdEncoding.DecodeString(encoded)
						if err != nil || len(decoded) == 0 {
							continue
						}
						mime := http.DetectContentType(decoded)
						if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
							continue
						}
						parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:" + mime + ";base64," + encoded}})
					}
				}
				converted["content"] = parts
			}
		}
		out = append(out, converted)
	}
	return out, nil
}

type strataToolCall struct {
	Name      string
	Arguments strings.Builder
}

// convertStrataSSE maps OpenAI streaming deltas to the Ollama NDJSON shape the
// existing LMA chat engine consumes. Tool argument fragments are joined by index.
func convertStrataSSE(source io.Reader, emit func([]byte) error) error {
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 16*1024), 4<<20)
	calls := map[int]*strataToolCall{}
	usage := struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	}{}
	finish := ""
	sawDone := false
	emitJSON := func(value any) error {
		b, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return emit(append(b, '\n'))
	}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			sawDone = true
			break
		}
		var event struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
					ToolCalls []struct {
						Index    int `json:"index"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			continue
		}
		if event.Usage.PromptTokens > 0 || event.Usage.CompletionTokens > 0 {
			usage = event.Usage
		}
		for _, choice := range event.Choices {
			if choice.FinishReason != "" {
				finish = choice.FinishReason
			}
			if choice.Delta.Content != "" || choice.Delta.Reasoning != "" {
				if err := emitJSON(map[string]any{"message": map[string]any{"content": choice.Delta.Content, "thinking": choice.Delta.Reasoning}, "done": false}); err != nil {
					return err
				}
			}
			for _, tc := range choice.Delta.ToolCalls {
				call := calls[tc.Index]
				if call == nil {
					call = &strataToolCall{}
					calls[tc.Index] = call
				}
				if tc.Function.Name != "" {
					call.Name = tc.Function.Name
				}
				call.Arguments.WriteString(tc.Function.Arguments)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !sawDone {
		return errors.New("Strata stream ended before [DONE]")
	}
	toolCalls := make([]map[string]any, 0, len(calls))
	for index := 0; index < len(calls); index++ {
		call := calls[index]
		if call == nil {
			continue
		}
		var args map[string]any
		if err := json.Unmarshal([]byte(call.Arguments.String()), &args); err != nil {
			return fmt.Errorf("invalid Strata tool arguments: %w", err)
		}
		toolCalls = append(toolCalls, map[string]any{"function": map[string]any{"name": call.Name, "arguments": args}})
	}
	doneReason := "stop"
	if finish == "length" {
		doneReason = "length"
	}
	return emitJSON(map[string]any{"message": map[string]any{"tool_calls": toolCalls}, "done": true, "done_reason": doneReason, "prompt_eval_count": usage.PromptTokens, "eval_count": usage.CompletionTokens})
}
