package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidateOllamaURL(t *testing.T) {
	for _, tc := range []struct {
		raw         string
		allowRemote bool
		wantOK      bool
	}{
		{"", false, true},
		{"http://127.0.0.1:11434", false, true},
		{"http://localhost:11434", false, true},
		{"http://[::1]:11434", false, true},
		{"http://192.168.1.50:11434", false, false},
		{"http://192.168.1.50:11434", true, true},
		{"https://ollama.internal:11434", true, true},
		{"ftp://127.0.0.1:11434", false, false},
		{"http://user:pass@127.0.0.1:11434", false, false},
		{"http://127.0.0.1:11434?x=1", false, false},
	} {
		_, err := ValidateOllamaURL(tc.raw, tc.allowRemote)
		if (err == nil) != tc.wantOK {
			t.Errorf("ValidateOllamaURL(%q, %t): err=%v, wantOK=%t", tc.raw, tc.allowRemote, err, tc.wantOK)
		}
	}
}

func TestValidateOllamaEndpointAllowlist(t *testing.T) {
	allowed := [][2]string{
		{"GET", "/api/version"},
		{"GET", "/api/tags"},
		{"GET", "/api/ps"},
		{"POST", "/api/show"},
		{"POST", "/api/chat"},
		{"POST", "/api/generate"},
		{"POST", "/api/embed"},
		{"POST", "/api/embeddings"},
		{"POST", "/api/pull"},
		{"DELETE", "/api/delete"},
	}
	for _, pair := range allowed {
		if err := ValidateOllamaEndpoint(pair[0], pair[1]); err != nil {
			t.Errorf("allowed %s %s rejected: %v", pair[0], pair[1], err)
		}
	}

	denied := [][2]string{
		{"GET", "/etc/passwd"},
		{"GET", "/api/tags?foo=bar"},
		{"POST", "/api/tags"},
		{"GET", "/api/chat"},
		{"POST", "/api/../../secret"},
		{"POST", "http://169.254.169.254/latest/meta-data"},
		{"PUT", "/api/chat"},
		{"DELETE", "/api/chat"},
	}
	for _, pair := range denied {
		if err := ValidateOllamaEndpoint(pair[0], pair[1]); err == nil {
			t.Errorf("denied %s %s was accepted", pair[0], pair[1])
		}
	}
}

func TestDiscoverOllamaAndHardwareProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.6.1"})
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "llama3.2:latest", "digest": "sha256:abc", "size": 2048},
				},
			})
		case "/api/ps":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "llama3.2:latest", "size": 2048, "size_vram": 1024, "context_length": 4096},
				},
			})
		case "/api/show":
			_ = json.NewEncoder(w).Encode(map[string]any{"model_info": map[string]any{"llama.context_length": 131072}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	capInfo, err := DiscoverOllama(context.Background(), srv.Client(), srv.URL, 2)
	if err != nil {
		t.Fatalf("DiscoverOllama: %v", err)
	}
	if !capInfo.Healthy || capInfo.Version != "0.6.1" || len(capInfo.Models) != 1 || capInfo.Models[0].Name != "llama3.2:latest" || len(capInfo.RunningModels) != 1 {
		t.Fatalf("unexpected OllamaCapability: %+v", capInfo)
	}
	if capInfo.Models[0].ContextLength != 4096 || capInfo.Models[0].MaxContextLength != 131072 {
		t.Fatalf("expected loaded allocation and supported limit separately, got %+v", capInfo.Models[0])
	}

	hw := ProbeHardware(context.Background())
	if hw == nil || hw.OS == "" || hw.Arch == "" || hw.CPUCores <= 0 {
		t.Fatalf("unexpected HardwareSummary: %+v", hw)
	}
}
