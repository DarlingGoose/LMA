package widgetdata

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// ServeMCPFixture is a small deterministic stdio MCP provider for the reference widget.
func ServeMCPFixture(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	var sequence int
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || len(request.ID) == 0 {
			continue
		}
		var result any
		var rpcError any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "lma-widget-fixture", "version": "1.0"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "sample_metrics", "description": "Read one bounded fixture sample", "inputSchema": map[string]any{"type": "object", "additionalProperties": false}, "annotations": map[string]any{"readOnlyHint": true}}}}
		case "tools/call":
			if request.Params.Name != "sample_metrics" {
				rpcError = map[string]any{"code": -32602, "message": "unknown tool"}
				break
			}
			sequence++
			sample := map[string]any{"value": sequence % 100, "timestamp": time.Now().UTC().Format(time.RFC3339Nano)}
			encoded, _ := json.Marshal(sample)
			result = map[string]any{"structuredContent": sample, "content": []any{map[string]any{"type": "text", "text": string(encoded)}}}
		case "ping":
			result = map[string]any{}
		default:
			rpcError = map[string]any{"code": -32601, "message": "method not found"}
		}
		response := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		if rpcError != nil {
			response["error"] = rpcError
		} else {
			response["result"] = result
		}
		encoded, err := json.Marshal(response)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintln(w, string(encoded)); err != nil {
			return err
		}
	}
	return scanner.Err()
}
