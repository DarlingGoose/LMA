package mcpplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestServerInitializeListAndCall(t *testing.T) {
	srv := New("test-plugin", "0.1.0")
	type echoArgs struct {
		Text string `json:"text"`
	}
	if err := AddTypedTool(srv, Tool{
		Name:        "echo",
		Description: "Echo input text",
		ReadOnly:    true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string"},
			},
			"required": []string{"text"},
		},
	}, func(_ context.Context, args echoArgs) (string, error) {
		if args.Text == "fail" {
			return "", errors.New("intentional failure")
		}
		return "echo:" + args.Text, nil
	}); err != nil {
		t.Fatalf("AddTypedTool: %v", err)
	}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hello"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"text":"fail"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 responses (notification produces none), got %d:\n%s", len(lines), out.String())
	}

	var callResp struct {
		ID     int        `json:"id"`
		Result ToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &callResp); err != nil {
		t.Fatalf("unmarshal call resp: %v", err)
	}
	if callResp.ID != 3 || callResp.Result.IsError || len(callResp.Result.Content) != 1 || callResp.Result.Content[0].Text != "echo:hello" {
		t.Fatalf("unexpected call result: %+v", callResp)
	}

	var errResp struct {
		ID     int        `json:"id"`
		Result ToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &errResp); err != nil {
		t.Fatalf("unmarshal err resp: %v", err)
	}
	if errResp.ID != 4 || !errResp.Result.IsError || !strings.Contains(errResp.Result.Content[0].Text, "intentional failure") {
		t.Fatalf("unexpected error result: %+v", errResp)
	}
}
