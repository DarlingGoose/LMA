package connector

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestDiscoverStrataAndStreamTranslation(t *testing.T) {
	var request map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-key" {
			t.Errorf("Strata API key missing")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"strata-model","context_length":32768}]}`)
		case "/props":
			_, _ = io.WriteString(w, `{"chat_template_caps":{"supports_tools":true}}`)
		case "/v1/chat/completions":
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode request: %v", err)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"id\\\":\"}}]}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"1}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":5},\"choices\":[]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cap, err := DiscoverStrata(context.Background(), srv.Client(), srv.URL, "private-key", 2)
	if err != nil || !cap.Healthy || cap.Provider != "strata" || len(cap.Models) != 1 || cap.Models[0].ContextLength != 32768 {
		t.Fatalf("unexpected capability %+v, %v", cap, err)
	}
	agent, err := NewAgent(AgentConfig{ServerURL: "http://127.0.0.1:9", Token: "test", EnableOllama: true, ModelProvider: "strata", StrataURL: srv.URL, StrataAPIKey: "private-key", HardwareProbe: func(context.Context) *tunnel.HardwareSummary { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, healthy := agent.snapshotCapabilities(context.Background())
	if !healthy || len(snapshot.Services) != 1 || snapshot.Services[0] != "strata" || snapshot.Ollama == nil || snapshot.Ollama.Provider != "strata" || len(snapshot.Ollama.Models) != 1 {
		t.Fatalf("Strata connector did not advertise models: %+v", snapshot)
	}
	u, _ := ValidateStrataURL(srv.URL, true)
	a := &Agent{cfg: AgentConfig{StrataAPIKey: "private-key", Capacity: 2}, ollamaURL: u, client: srv.Client(), probeHTTP: srv.Client()}
	show, _, body, _, err := a.strataResponse(context.Background(), tunnel.StreamEnvelope{TargetID: "/api/show", Method: "POST"}, []byte(`{"name":"strata-model"}`))
	if err != nil || show != 200 {
		t.Fatalf("show: %d %v", show, err)
	}
	showBytes, _ := io.ReadAll(body)
	body.Close()
	if !bytes.Contains(showBytes, []byte(`"tools"`)) {
		t.Fatalf("tools capability missing: %s", showBytes)
	}

	incoming := map[string]any{
		"model": "strata-model", "stream": true,
		"messages": []map[string]any{
			{"role": "assistant", "content": "", "tool_calls": []map[string]any{{"function": map[string]any{"name": "lookup", "arguments": map[string]any{"id": 1}}}}},
			{"role": "tool", "content": "found"},
		},
		"tools": []map[string]any{{"type": "function", "function": map[string]any{"name": "lookup"}}},
	}
	encoded, _ := json.Marshal(incoming)
	status, _, response, streamed, err := a.strataResponse(context.Background(), tunnel.StreamEnvelope{TargetID: "/api/chat", Method: "POST"}, encoded)
	if err != nil || status != 200 || !streamed {
		t.Fatalf("chat: %d %t %v", status, streamed, err)
	}
	defer response.Close()
	msgs := request["messages"].([]any)
	assistant := msgs[0].(map[string]any)
	tool := msgs[1].(map[string]any)
	call := assistant["tool_calls"].([]any)[0].(map[string]any)
	if tool["tool_call_id"] != call["id"] {
		t.Fatalf("tool reply lost call ID: %+v", request)
	}
	if request["stream_options"] == nil {
		t.Fatalf("usage option missing: %+v", request)
	}
	var out bytes.Buffer
	if err := convertStrataSSE(response, func(chunk []byte) error { _, err := out.Write(chunk); return err }); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected thinking, text, final: %s", out.String())
	}
	var final struct {
		Done            bool `json:"done"`
		PromptEvalCount int  `json:"prompt_eval_count"`
		Message         struct {
			ToolCalls []struct {
				Function struct {
					Name      string         `json:"name"`
					Arguments map[string]any `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &final); err != nil {
		t.Fatal(err)
	}
	if !final.Done || final.PromptEvalCount != 12 || len(final.Message.ToolCalls) != 1 || final.Message.ToolCalls[0].Function.Name != "lookup" || final.Message.ToolCalls[0].Function.Arguments["id"] != float64(1) {
		t.Fatalf("bad translated final: %+v", final)
	}
}

func TestValidateStrataURL(t *testing.T) {
	if _, err := ValidateStrataURL("http://127.0.0.1:8080/v1", false); err == nil {
		t.Fatal("accepted /v1 as root")
	}
	if _, err := ValidateStrataURL("http://192.168.1.3:8080", false); err == nil {
		t.Fatal("accepted remote Strata without opt-in")
	}
	if _, err := ValidateStrataURL("", false); err != nil {
		t.Fatal(err)
	}
}

func TestConvertStrataVisionImage(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR"))
	messages, err := convertOllamaMessages([]any{map[string]any{"role": "user", "content": "describe", "images": []any{encoded}}})
	if err != nil {
		t.Fatal(err)
	}
	parts := messages[0]["content"].([]map[string]any)
	image := parts[1]["image_url"].(map[string]string)["url"]
	if !strings.HasPrefix(image, "data:image/png;base64,") {
		t.Fatalf("wrong image MIME: %s", image)
	}
}
