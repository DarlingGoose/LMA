package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

// guardSingleLoadedModel holds the device's inference lock through the entire
// streamed response. Ordinary requests use a read lock, so enabling the policy
// waits for any already-running inference before unloading another model.
func guardSingleLoadedModel(ctx context.Context, mu *sync.RWMutex, client *http.Client, base string, env tunnel.StreamEnvelope, body []byte) (func(), error) {
	if !env.SingleModelPerDevice {
		mu.RLock()
		if err := ctx.Err(); err != nil {
			mu.RUnlock()
			return nil, err
		}
		return mu.RUnlock, nil
	}
	mu.Lock()
	if err := ctx.Err(); err != nil {
		mu.Unlock()
		return nil, err
	}
	var payload struct {
		Model     string          `json:"model"`
		KeepAlive json.RawMessage `json:"keep_alive"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || strings.TrimSpace(payload.Model) == "" {
		mu.Unlock()
		return nil, fmt.Errorf("single-model mode requires an inference request with a model name")
	}
	// Ollama's unload request contains just model and keep_alive=0. It must not
	// evict an unrelated model or cause the target to load before unloading it.
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(body, &fields)
	if len(fields) == 2 && isZeroKeepAlive(payload.KeepAlive) {
		return mu.Unlock, nil
	}
	if err := unloadOtherOllamaModels(ctx, client, base, payload.Model); err != nil {
		mu.Unlock()
		return nil, err
	}
	return mu.Unlock, nil
}

func isZeroKeepAlive(raw json.RawMessage) bool {
	return string(raw) == "0" || string(raw) == `"0"`
}

func unloadOtherOllamaModels(ctx context.Context, client *http.Client, base, requested string) error {
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, strings.TrimRight(base, "/")+"/api/ps", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("check loaded Ollama models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("check loaded Ollama models: HTTP %d", resp.StatusCode)
	}
	var running struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&running); err != nil {
		return fmt.Errorf("decode loaded Ollama models: %w", err)
	}
	var other []string
	for _, m := range running.Models {
		if m.Name != "" && canonicalModelName(m.Name) != canonicalModelName(requested) {
			other = append(other, m.Name)
		}
	}
	if len(other) == 0 {
		return nil
	}
	_, err = UnloadOllamaModels(ctx, client, base, other)
	if err != nil {
		return fmt.Errorf("unload other Ollama models: %w", err)
	}
	return nil
}

func canonicalModelName(name string) string {
	name = strings.TrimSpace(name)
	if !strings.Contains(name, ":") {
		name += ":latest"
	}
	return name
}
