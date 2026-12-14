package chat

import (
	"encoding/json"
	"strings"
)

// toolResultEnvelope describes stored output without copying its potentially
// large content into an inspect response. All fields are observations, not
// claims that the tool's returned data is valid or trustworthy.
func toolResultEnvelope(content string) map[string]any {
	format := toolResultContentFormat(content)
	result := map[string]any{
		"version":   1,
		"kind":      format,
		"untrusted": true,
	}
	if format != "mcp_result" {
		return result
	}
	var outer map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &outer); err != nil {
		return result
	}
	var callResult map[string]json.RawMessage
	if err := json.Unmarshal(outer["result"], &callResult); err != nil {
		return result
	}
	result["kind"] = "tool_call"
	result["structured_content_available"] = len(callResult["structuredContent"]) > 0 && string(callResult["structuredContent"]) != "null"
	result["original_response_available"] = nonemptyJSONString(outer["raw_response"])
	result["source_truncated"] = toolResultSourceTruncated(content)
	var appError bool
	_ = json.Unmarshal(callResult["isError"], &appError)
	result["application_error"] = appError
	var blocks []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(callResult["content"], &blocks) == nil {
		result["content_blocks"] = len(blocks)
		types := make([]string, 0, min(len(blocks), 8))
		seen := map[string]bool{}
		for _, block := range blocks {
			kind := strings.TrimSpace(block.Type)
			if runes := []rune(kind); len(runes) > 32 {
				kind = string(runes[:32])
			}
			if kind == "" || seen[kind] {
				continue
			}
			seen[kind] = true
			types = append(types, kind)
			if len(types) == 8 {
				break
			}
		}
		result["content_types"] = types
	}
	return result
}

func nonemptyJSONString(raw json.RawMessage) bool {
	var value string
	return json.Unmarshal(raw, &value) == nil && value != ""
}

func toolResultSourceTruncated(content string) bool {
	var response struct {
		Truncated bool                       `json:"truncated"`
		Result    map[string]json.RawMessage `json:"result"`
	}
	return json.Unmarshal([]byte(content), &response) == nil && response.Truncated &&
		(response.Result["content"] != nil || response.Result["structuredContent"] != nil || response.Result["isError"] != nil)
}
