package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/DarlingGoose/lma/internal/tunnel"
)

func TestProbeAMDSysfsVRAMBytes(t *testing.T) {
	root := t.TempDir()
	device := filepath.Join(root, "card0", "device")
	if err := os.MkdirAll(device, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"vendor": "0x1002\n", "mem_info_vram_total": "17179869184\n", "mem_info_vram_used": "4294967296\n",
	} {
		if err := os.WriteFile(filepath.Join(device, name), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	total, available, ok := probeAMDSysfsVRAMBytes(root)
	if !ok || total != 16<<30 || available != 12<<30 {
		t.Fatalf("got total=%d available=%d ok=%v", total, available, ok)
	}
}

func TestEvaluateExternalGPUPressure(t *testing.T) {
	i64 := func(v int64) *int64 { return &v }
	i32 := func(v int) *int { return &v }

	t.Run("Ollama using VRAM alone does not trigger external GPU busy", func(t *testing.T) {
		hw := &tunnel.HardwareSummary{
			VRAMTotalBytes:     i64(16 << 30),
			VRAMAvailableBytes: i64(6 << 30), // 10 GiB used
			GPUUtilizationPct:  i32(5),
		}
		ollama := &tunnel.OllamaCapability{
			RunningModels: []tunnel.RunningModel{{Name: "llama3:8b", SizeVRAM: 9500 << 20}},
		}
		EvaluateExternalGPUPressure(hw, ollama, 0)
		if hw.ExternalGPUBusy {
			t.Fatalf("expected ExternalGPUBusy=false when VRAM is used by Ollama, reason=%q", hw.ExternalGPUBusyReason)
		}
	})

	t.Run("External game using >30% VRAM triggers external GPU busy", func(t *testing.T) {
		hw := &tunnel.HardwareSummary{
			VRAMTotalBytes:     i64(16 << 30),
			VRAMAvailableBytes: i64(8 << 30), // 8 GiB used, 0 by Ollama => 50% external
		}
		EvaluateExternalGPUPressure(hw, &tunnel.OllamaCapability{}, 0)
		if !hw.ExternalGPUBusy || hw.ExternalVRAMUsedBytes == nil || *hw.ExternalVRAMUsedBytes != 8<<30 {
			t.Fatalf("expected ExternalGPUBusy=true with 8GiB external VRAM, got %+v", hw)
		}
	})

	t.Run("High GPU utilization while LMA is idle triggers external GPU busy", func(t *testing.T) {
		hw := &tunnel.HardwareSummary{
			GPUUtilizationPct: i32(78),
		}
		EvaluateExternalGPUPressure(hw, nil, 0)
		if !hw.ExternalGPUBusy {
			t.Fatalf("expected ExternalGPUBusy=true when GPU util is 78%% and LMA is idle")
		}
	})

	t.Run("High GPU utilization while LMA is actively running inference is not external", func(t *testing.T) {
		hw := &tunnel.HardwareSummary{
			GPUUtilizationPct: i32(95),
		}
		EvaluateExternalGPUPressure(hw, nil, 1)
		if hw.ExternalGPUBusy {
			t.Fatalf("expected ExternalGPUBusy=false while LMA has active inference requests")
		}
	})
}

func TestUnloadOllamaModels(t *testing.T) {
	var unloaded []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		var body struct {
			Model     string `json:"model"`
			KeepAlive int    `json:"keep_alive"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.KeepAlive != 0 {
			t.Fatalf("expected keep_alive=0, got %d", body.KeepAlive)
		}
		unloaded = append(unloaded, body.Model)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"done":true}`))
	}))
	defer srv.Close()

	n, err := UnloadOllamaModels(context.Background(), srv.Client(), srv.URL, []string{"llama3.1:8b", "qwen2.5:14b"})
	if err != nil || n != 2 || len(unloaded) != 2 {
		t.Fatalf("got n=%d err=%v unloaded=%v", n, err, unloaded)
	}
}
