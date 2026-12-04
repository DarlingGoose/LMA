package cmd

import (
	"bytes"
	"strings"
	"testing"
)

func TestMCPAndUnifiedConnectCLI(t *testing.T) {
	for _, args := range [][]string{
		{"mcp", "--help"},
		{"mcp", "connect", "--help"},
		{"mcp", "status", "--help"},
		{"connect", "--help"},
	} {
		var out, errOut bytes.Buffer
		if err := ExecuteWithIO(args, &out, &errOut); err != nil {
			t.Fatalf("lma %v failed: %v", args, err)
		}
		if out.Len() == 0 {
			t.Fatalf("lma %v produced empty help output", args)
		}
	}

	var out, errOut bytes.Buffer
	err := ExecuteWithIO([]string{"mcp", "connect"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "mcp-config") {
		t.Fatalf("expected missing --mcp-config error, got: %v", err)
	}
}
