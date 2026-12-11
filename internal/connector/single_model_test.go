package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestSingleModelUnloadsOtherModels(t *testing.T) {
	var mu sync.Mutex
	loaded := []string{"alpha:latest", "beta:latest"}
	var unloads []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/ps":
			models := make([]map[string]string, 0, len(loaded))
			for _, name := range loaded {
				models = append(models, map[string]string{"name": name})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": models})
		case "/api/generate":
			var req struct {
				Model     string `json:"model"`
				KeepAlive int    `json:"keep_alive"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.KeepAlive != 0 {
				t.Errorf("expected unload request")
			}
			unloads = append(unloads, req.Model)
			for i, name := range loaded {
				if name == req.Model {
					loaded = append(loaded[:i], loaded[i+1:]...)
					break
				}
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	var inferenceMu sync.RWMutex
	release, err := guardSingleLoadedModel(context.Background(), &inferenceMu, srv.Client(), srv.URL, tunnel.StreamEnvelope{SingleModelPerDevice: true}, []byte(`{"model":"alpha","prompt":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	release()
	mu.Lock()
	defer mu.Unlock()
	if len(unloads) != 1 || unloads[0] != "beta:latest" {
		t.Fatalf("unloaded %v, want beta", unloads)
	}
}

func TestSingleModelWaitsForActiveInference(t *testing.T) {
	var checked atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checked.Store(true)
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	defer srv.Close()
	var mu sync.RWMutex
	activeRelease, err := guardSingleLoadedModel(context.Background(), &mu, srv.Client(), srv.URL, tunnel.StreamEnvelope{}, []byte(`{"model":"alpha"}`))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		release, err := guardSingleLoadedModel(context.Background(), &mu, srv.Client(), srv.URL, tunnel.StreamEnvelope{SingleModelPerDevice: true}, []byte(`{"model":"beta","prompt":"hi"}`))
		if err == nil {
			release()
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("new request started while old inference active: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if checked.Load() {
		t.Fatal("loaded models checked before active inference ended")
	}
	activeRelease()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("new request did not proceed")
	}
}

func TestSingleModelUnloadRequestDoesNotEvict(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	var mu sync.RWMutex
	release, err := guardSingleLoadedModel(context.Background(), &mu, srv.Client(), srv.URL, tunnel.StreamEnvelope{SingleModelPerDevice: true}, []byte(`{"model":"alpha","keep_alive":0}`))
	if err != nil {
		t.Fatal(err)
	}
	release()
	if calls.Load() != 0 {
		t.Fatal("unload request unexpectedly queried Ollama")
	}
}
