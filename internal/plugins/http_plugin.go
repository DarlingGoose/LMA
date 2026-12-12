package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/mcp"
)

var envPlaceholder = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func validateHTTPPlugin(p Plugin) error {
	base, err := url.Parse(strings.TrimSpace(p.BaseURL))
	if err != nil || base == nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return fmt.Errorf("http plugin requires a fixed http(s) base_url without credentials, query, or fragment")
	}
	if len(p.Tools) == 0 {
		return fmt.Errorf("http plugin must define at least one tool")
	}
	seen := map[string]bool{}
	for _, tool := range p.Tools {
		if !reToolName.MatchString(tool.Name) || seen[strings.ToLower(tool.Name)] {
			return fmt.Errorf("invalid or duplicate http tool name %q", tool.Name)
		}
		seen[strings.ToLower(tool.Name)] = true
		method := strings.ToUpper(strings.TrimSpace(tool.Method))
		switch method {
		case "GET", "POST", "PUT", "PATCH", "DELETE":
		default:
			return fmt.Errorf("http tool %q has unsupported method %q", tool.Name, tool.Method)
		}
		if method == "GET" && !tool.ReadOnly {
			return fmt.Errorf("http GET tool %q must declare read_only: true", tool.Name)
		}
		if tool.ReadOnly && method != "GET" {
			return fmt.Errorf("http tool %q may declare read_only only for GET", tool.Name)
		}
		if !strings.HasPrefix(tool.Path, "/") || strings.Contains(tool.Path, "?") || strings.Contains(tool.Path, "#") || strings.Contains(tool.Path, "..") || strings.Contains(tool.Path, "://") {
			return fmt.Errorf("http tool %q requires a fixed absolute path without query or traversal", tool.Name)
		}
		if tool.TimeoutSeconds < 0 || tool.TimeoutSeconds > MaxTimeoutSeconds {
			return fmt.Errorf("http tool %q timeout_seconds must be between 1 and %d", tool.Name, MaxTimeoutSeconds)
		}
		for name, spec := range tool.Parameters {
			if !reToolName.MatchString(name) {
				return fmt.Errorf("http tool %q has invalid parameter %q", tool.Name, name)
			}
			switch strings.ToLower(spec.Type) {
			case "", "string", "number", "integer", "boolean":
			default:
				return fmt.Errorf("http tool %q parameter %q has invalid type %q", tool.Name, name, spec.Type)
			}
		}
		for _, match := range reArgToken.FindAllStringSubmatch(tool.Path, -1) {
			if _, ok := tool.Parameters[match[1]]; !ok {
				return fmt.Errorf("http tool %q path references undeclared parameter %q", tool.Name, match[1])
			}
		}
		if err := validateHTTPBodyBindings(tool.Body, tool.Parameters); err != nil {
			return fmt.Errorf("http tool %q: %w", tool.Name, err)
		}
	}
	return nil
}

func validateHTTPBodyBindings(value any, params map[string]ParamSpec) error {
	switch v := value.(type) {
	case map[string]any:
		for _, item := range v {
			if err := validateHTTPBodyBindings(item, params); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range v {
			if err := validateHTTPBodyBindings(item, params); err != nil {
				return err
			}
		}
	case string:
		for _, match := range reArgToken.FindAllStringSubmatch(v, -1) {
			if _, ok := params[match[1]]; !ok {
				return fmt.Errorf("body references undeclared parameter %q", match[1])
			}
		}
	}
	return nil
}

func callHTTPPlugin(ctx context.Context, p Plugin, tool CommandToolSpec, args map[string]any) (mcp.CallResponse, error) {
	if err := validateHTTPPlugin(p); err != nil {
		return mcp.CallResponse{}, err
	}
	values := make(map[string]string, len(tool.Parameters))
	for name, spec := range tool.Parameters {
		value, err := validateParamValue(name, spec, args[name])
		if err != nil {
			return mcp.CallResponse{}, err
		}
		values[name] = value
	}
	for name := range args {
		if _, ok := tool.Parameters[name]; !ok {
			return mcp.CallResponse{}, fmt.Errorf("unknown parameter %q", name)
		}
	}
	path := reArgToken.ReplaceAllStringFunc(tool.Path, func(token string) string { return url.PathEscape(values[token[2:len(token)-2]]) })
	if strings.Contains(path, "..") {
		return mcp.CallResponse{}, fmt.Errorf("http path contains traversal")
	}
	base, _ := url.Parse(strings.TrimRight(p.BaseURL, "/"))
	endpoint, err := url.Parse(base.String() + path)
	if err != nil || endpoint.Scheme != base.Scheme || endpoint.Host != base.Host {
		return mcp.CallResponse{}, fmt.Errorf("http endpoint changed origin")
	}
	var body io.Reader
	if tool.Body != nil {
		data, err := json.Marshal(renderHTTPBody(tool.Body, values, tool.Parameters))
		if err != nil {
			return mcp.CallResponse{}, err
		}
		body = bytes.NewReader(data)
	}
	timeout := tool.TimeoutSeconds
	if timeout <= 0 {
		timeout = DefaultTimeoutSeconds
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(runCtx, strings.ToUpper(tool.Method), endpoint.String(), body)
	if err != nil {
		return mcp.CallResponse{}, err
	}
	if tool.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	secrets := []string{}
	for name, raw := range p.Headers {
		var missing string
		value := envPlaceholder.ReplaceAllStringFunc(raw, func(token string) string {
			key := token[2 : len(token)-1]
			found := os.Getenv(key)
			if found == "" {
				missing = key
			} else if len(found) >= 4 {
				secrets = append(secrets, found)
			}
			return found
		})
		if missing != "" {
			return mcp.CallResponse{}, fmt.Errorf("environment variable %s is required for HTTP plugin", missing)
		}
		if strings.ContainsAny(value, "\r\n") {
			return mcp.CallResponse{}, fmt.Errorf("invalid HTTP header %q", name)
		}
		if len(value) >= 4 && !strings.EqualFold(name, "Content-Type") && !strings.EqualFold(name, "Accept") {
			secrets = append(secrets, value)
		}
		req.Header.Set(name, value)
	}
	client := &http.Client{Timeout: time.Duration(timeout) * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return mcp.CallResponse{}, fmt.Errorf("http plugin request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mcp.CallResponse{}, fmt.Errorf("http plugin returned status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxCommandOutputBytes+1))
	if err != nil {
		return mcp.CallResponse{}, err
	}
	if len(raw) > MaxCommandOutputBytes {
		return mcp.CallResponse{}, fmt.Errorf("http plugin response exceeds %d bytes", MaxCommandOutputBytes)
	}
	text := mcp.RedactSecrets(string(raw), secrets)
	result := mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": text}}}
	if strings.Contains(resp.Header.Get("Content-Type"), "json") {
		var structured map[string]any
		if json.Unmarshal([]byte(text), &structured) == nil {
			result.StructuredContent = structured
		}
	}
	return mcp.CallResponse{ServerID: p.ID, ToolName: tool.Name, CatalogRevision: 1, Result: result}, nil
}

func renderHTTPBody(value any, values map[string]string, params map[string]ParamSpec) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = renderHTTPBody(item, values, params)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = renderHTTPBody(item, values, params)
		}
		return out
	case string:
		if match := reArgToken.FindStringSubmatch(v); len(match) == 2 && match[0] == v {
			name := match[1]
			switch params[name].Type {
			case "number":
				n, _ := strconv.ParseFloat(values[name], 64)
				return n
			case "integer":
				n, _ := strconv.ParseInt(values[name], 10, 64)
				return n
			case "boolean":
				return values[name] == "true"
			default:
				return values[name]
			}
		}
		return reArgToken.ReplaceAllStringFunc(v, func(token string) string { return values[token[2:len(token)-2]] })
	default:
		return v
	}
}
