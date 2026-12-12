package widgetdata

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAudioGuardLowersAndVerifiesBeforeRouting(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "volume")
	log := filepath.Join(dir, "calls")
	script := `#!/bin/sh
if [ "$1" = "-f" ] && [ "$4" = "sinks" ]; then
  volume=$(cat "$TEST_VOLUME")
  printf '[{"index":7,"name":"raop_sink.test","description":"Test speaker","volume":{"front-left":{"value_percent":"%s"}}}]\n' "$volume"
  exit 0
fi
if [ "$1" = "set-sink-volume" ]; then
  printf '%s\n' "$*" >> "$TEST_CALLS"
  printf '%s\n' "$3" > "$TEST_VOLUME"
  exit 0
fi
if [ "$1" = "set-default-sink" ]; then
  printf '%s\n' "$*" >> "$TEST_CALLS"
  exit 0
fi
exit 1
`
	if e := os.WriteFile(filepath.Join(dir, "pactl"), []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("TEST_VOLUME", state)
	t.Setenv("TEST_CALLS", log)
	if e := os.WriteFile(state, []byte("20%"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := audioSetDefault(context.Background(), "7"); e != nil {
		t.Fatal(e)
	}
	calls, e := os.ReadFile(log)
	if e != nil {
		t.Fatal(e)
	}
	if string(calls) != "set-sink-volume raop_sink.test 15%\nset-default-sink raop_sink.test\n" {
		t.Fatalf("unsafe call order: %s", calls)
	}
	if e = os.WriteFile(state, []byte("10%"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(log, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = audioSetDefault(context.Background(), "7"); e != nil {
		t.Fatal(e)
	}
	calls, _ = os.ReadFile(log)
	if string(calls) != "set-default-sink raop_sink.test\n" {
		t.Fatalf("lower volume changed: %s", calls)
	}
	if e = os.WriteFile(state, []byte("unknown"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(log, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = audioSetDefault(context.Background(), "7"); e == nil {
		t.Fatal("missing volume allowed routing")
	}
	calls, _ = os.ReadFile(log)
	if strings.Contains(string(calls), "set-default-sink") {
		t.Fatalf("routed despite unknown volume: %s", calls)
	}
}
