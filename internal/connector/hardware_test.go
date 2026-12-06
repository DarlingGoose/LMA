package connector

import (
	"os"
	"path/filepath"
	"testing"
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
