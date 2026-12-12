package widgetdata

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestReferenceParsers(t *testing.T) {
	first, ok := parseCPU([]byte("cpu  100 0 100 300 50 0 0 0\n"))
	if !ok || first.total != 550 || first.busy != 200 {
		t.Fatalf("cpu ticks: %+v %v", first, ok)
	}
	guest, ok := parseCPU([]byte("cpu  100 0 100 300 50 0 0 0 20 10\n"))
	if !ok || guest != first {
		t.Fatalf("guest ticks counted twice: %+v %v", guest, ok)
	}
	gpus := parseNvidiaCSV([]byte("0, GPU-1, Example GPU, 42, 1024, 8192, 61, N/A\n1, GPU-2, Second GPU, N/A, N/A, 4096, N/A, 10\n"))
	if len(gpus) != 2 || gpus[0]["utilization"] != 0.42 || gpus[0]["memory_used_bytes"] != int64(1073741824) || gpus[1]["utilization"] != nil || gpus[1]["temperature_c"] != nil {
		t.Fatalf("gpu parse: %+v", gpus)
	}
	if len(parseJSONLines([]byte("{\"Name\":\"one\"}\n{\"Name\":\"two\"}\n"), 1)) != 1 {
		t.Fatal("unbounded list")
	}
	if _, e := Collect(context.Background(), "unknown"); e == nil {
		t.Fatal("unknown collector accepted")
	}
	if _, ok := percent("1500%"); ok {
		t.Fatal("malformed sink volume accepted")
	}
}
func TestMCPFixtureProtocol(t *testing.T) {
	input := strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\"}\n{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"sample_metrics\"}}\n")
	var out bytes.Buffer
	if e := ServeMCPFixture(input, &out); e != nil {
		t.Fatal(e)
	}
	lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte{'\n'})
	if len(lines) != 3 {
		t.Fatalf("responses = %d", len(lines))
	}
	var response struct {
		Result map[string]any `json:"result"`
	}
	if e := json.Unmarshal(lines[2], &response); e != nil || response.Result["structuredContent"] == nil {
		t.Fatalf("tool response: %v %+v", e, response)
	}
}
