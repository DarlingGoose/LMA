package plugins

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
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
var httpBinding = regexp.MustCompile(`\{\{([A-Za-z_][A-Za-z0-9_]*)(\|urlquery)?\}\}`)
var httpPath = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)
var errHTTPResponsePathMissing = errors.New("response path is missing")

// HTTP responses may contain structured catalogs larger than command output.
// Keep the full response below the MCP tunnel's 1 MiB hard limit so chat can
// project or persist it before applying its model-context budget.
const MaxHTTPOutputBytes = 256 << 10

func resolveHTTPPluginAuth(cfg *mcp.AuthConfig, call *mcp.CallAuth) (string, error) {
	if cfg == nil || cfg.Type == "none" {
		return "", nil
	}
	var token string
	if cfg.Type == "local_ref" {
		token = os.Getenv(cfg.LocalRef)
	} else if call != nil {
		token = call.AccessToken
	}
	if len(token) < 4 {
		return "", errors.New("credential required for HTTP plugin")
	}
	if strings.ContainsAny(token, "\r\n") {
		return "", errors.New("invalid credential value")
	}
	if cfg.Inject == "header" {
		return token, nil
	}
	if cfg.Type == "basic" {
		return "Basic " + token, nil
	}
	return "Bearer " + token, nil
}

func validateHTTPPlugin(p Plugin) error {
	if err := p.Auth.Validate("http"); err != nil {
		return err
	}
	if p.Auth != nil && p.Auth.Type != "none" && p.BaseURL == "" {
		return errors.New("authenticated HTTP plugin requires a fixed plugin base_url")
	}
	if p.BaseURL != "" {
		if err := validateHTTPBase(p.BaseURL); err != nil {
			return err
		}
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
		if tool.ReadOnly && method != "GET" && !(method == "POST" && tool.TrustedReadOnlyPost) {
			return fmt.Errorf("http tool %q requires trusted_read_only_post: true for read-only POST", tool.Name)
		}
		if tool.TrustedReadOnlyPost && (method != "POST" || !tool.ReadOnly) {
			return fmt.Errorf("http tool %q trusted_read_only_post requires a read-only POST", tool.Name)
		}
		if tool.TrustedReadOnlyPost && tool.Dangerous {
			return fmt.Errorf("http tool %q cannot mark a dangerous POST read-only", tool.Name)
		}
		if tool.BaseURL == "" && p.BaseURL == "" {
			return fmt.Errorf("http tool %q requires base_url", tool.Name)
		}
		if tool.BaseURL != "" {
			if err := validateHTTPBase(tool.BaseURL); err != nil {
				return fmt.Errorf("http tool %q: %w", tool.Name, err)
			}
			if p.Auth != nil && p.Auth.Type != "none" {
				pluginURL, _ := url.Parse(p.BaseURL)
				toolURL, _ := url.Parse(tool.BaseURL)
				if pluginURL.Scheme != toolURL.Scheme || !strings.EqualFold(pluginURL.Host, toolURL.Host) {
					return fmt.Errorf("authenticated http tool %q changes credential origin", tool.Name)
				}
			}
		}
		if !strings.HasPrefix(tool.Path, "/") || strings.Contains(tool.Path, "?") || strings.Contains(tool.Path, "#") || strings.Contains(tool.Path, "..") || strings.Contains(tool.Path, "://") {
			return fmt.Errorf("http tool %q requires a fixed absolute path without query or traversal", tool.Name)
		}
		if err := validateHTTPBindings(tool.Path, tool.Parameters); err != nil {
			return fmt.Errorf("http tool %q path: %w", tool.Name, err)
		}
		if strings.Contains(tool.Path, "|urlquery") {
			return fmt.Errorf("http tool %q path cannot use urlquery; use query fields", tool.Name)
		}
		if tool.TimeoutSeconds < 0 || tool.TimeoutSeconds > MaxTimeoutSeconds {
			return fmt.Errorf("http tool %q timeout_seconds must be between 1 and %d", tool.Name, MaxTimeoutSeconds)
		}
		for name, spec := range tool.Parameters {
			if !reToolName.MatchString(name) {
				return fmt.Errorf("http tool %q has invalid parameter %q", tool.Name, name)
			}
			if err := validateParamSpec(spec); err != nil {
				return fmt.Errorf("http tool %q parameter %q: %w", tool.Name, name, err)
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
		for key, value := range tool.Query {
			if key == "" || strings.ContainsAny(key, "\r\n") {
				return fmt.Errorf("http tool %q has invalid query key", tool.Name)
			}
			if err := validateHTTPBindings(value, tool.Parameters); err != nil {
				return fmt.Errorf("http tool %q query %q: %w", tool.Name, key, err)
			}
		}
		if spec := tool.Response; spec != nil {
			if spec.Path != "" && !httpPath.MatchString(spec.Path) {
				return fmt.Errorf("http tool %q has invalid response path", tool.Name)
			}
			if spec.CursorPath != "" && !httpPath.MatchString(spec.CursorPath) {
				return fmt.Errorf("http tool %q has invalid response cursor path", tool.Name)
			}
			if spec.Limit < 0 || spec.Limit > 100 {
				return fmt.Errorf("http tool %q response limit must be 1-100", tool.Name)
			}
			for key, path := range spec.Fields {
				if !reToolName.MatchString(key) || !httpPath.MatchString(path) {
					return fmt.Errorf("http tool %q has invalid response field %q", tool.Name, key)
				}
			}
		}
	}
	for _, tool := range p.Tools {
		if tool.Safeguards == nil || tool.Safeguards.VolumeGuard == nil {
			continue
		}
		g := tool.Safeguards.VolumeGuard
		if tool.ReadOnly || g.ReadTool == tool.Name || g.SetTool == tool.Name || !(g.Maximum > 0 && g.Maximum <= 0.2) || math.IsNaN(g.Maximum) || !httpPath.MatchString(g.ValuePath) {
			return fmt.Errorf("http tool %q has invalid volume guard", tool.Name)
		}
		read, rok := findHTTPTool(p.Tools, g.ReadTool)
		set, sok := findHTTPTool(p.Tools, g.SetTool)
		if !rok || !sok || !read.ReadOnly || set.ReadOnly || set.Safeguards != nil || (set.Parameters[g.SetParameter].Type != "number" && set.Parameters[g.SetParameter].Type != "integer") {
			return fmt.Errorf("http tool %q volume guard requires read-only read tool and unguarded numeric set tool", tool.Name)
		}
		if len(read.Parameters) != 0 {
			return fmt.Errorf("http tool %q volume guard read tool must take no parameters", tool.Name)
		}
		for name, spec := range set.Parameters {
			if name != g.SetParameter && spec.Required && spec.Default == "" {
				return fmt.Errorf("http tool %q volume guard set tool has additional required parameters", tool.Name)
			}
		}
		if spec := set.Parameters[g.SetParameter]; spec.Minimum != nil && *spec.Minimum > g.Maximum {
			return fmt.Errorf("http tool %q volume guard maximum is below set tool minimum", tool.Name)
		}
		if g.WhenParameter != "" {
			if _, ok := tool.Parameters[g.WhenParameter]; !ok || (g.WhenValue == "" && len(g.WhenValues) == 0) || (g.WhenValue != "" && len(g.WhenValues) > 0) {
				return fmt.Errorf("http tool %q volume guard has invalid condition", tool.Name)
			}
			for _, value := range g.WhenValues {
				if value == "" {
					return fmt.Errorf("http tool %q volume guard has an empty condition", tool.Name)
				}
			}
		} else if g.WhenValue != "" || len(g.WhenValues) > 0 {
			return fmt.Errorf("http tool %q volume guard has invalid condition", tool.Name)
		}
	}
	return nil
}

func validateHTTPBase(raw string) error {
	base, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || base == nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || strings.ContainsAny(raw, "{}") {
		return fmt.Errorf("http plugin requires a fixed http(s) base_url without credentials, query, or fragment")
	}
	return nil
}

func findHTTPTool(tools []CommandToolSpec, name string) (CommandToolSpec, bool) {
	for _, tool := range tools {
		if tool.Name == name {
			return tool, true
		}
	}
	return CommandToolSpec{}, false
}

func validateHTTPBindings(value string, params map[string]ParamSpec) error {
	for _, match := range httpBinding.FindAllStringSubmatch(value, -1) {
		if _, ok := params[match[1]]; !ok {
			return fmt.Errorf("references undeclared parameter %q", match[1])
		}
	}
	left := httpBinding.ReplaceAllString(value, "")
	if strings.Contains(left, "{{") || strings.Contains(left, "}}") {
		return fmt.Errorf("has invalid binding")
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
		if err := validateHTTPBindings(v, params); err != nil {
			return fmt.Errorf("body %w", err)
		}
	}
	return nil
}

func callHTTPPlugin(ctx context.Context, p Plugin, tool CommandToolSpec, args map[string]any) (mcp.CallResponse, error) {
	return callHTTPPluginInternal(ctx, p, tool, args, false, nil)
}

func callHTTPPluginInternal(ctx context.Context, p Plugin, tool CommandToolSpec, args map[string]any, skipGuard bool, auth *mcp.CallAuth) (mcp.CallResponse, error) {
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
	if !skipGuard && tool.Safeguards != nil && tool.Safeguards.VolumeGuard != nil {
		g := *tool.Safeguards.VolumeGuard
		active := g.WhenParameter == "" || values[g.WhenParameter] == g.WhenValue
		if g.WhenParameter != "" && len(g.WhenValues) > 0 {
			active = false
			for _, value := range g.WhenValues {
				if values[g.WhenParameter] == value {
					active = true
					break
				}
			}
		}
		if active {
			if err := enforceHTTPVolumeGuard(ctx, p, g, auth); err != nil {
				return mcp.CallResponse{}, err
			}
		}
	}
	path := reArgToken.ReplaceAllStringFunc(tool.Path, func(token string) string { return url.PathEscape(values[token[2:len(token)-2]]) })
	if strings.Contains(path, "..") {
		return mcp.CallResponse{}, fmt.Errorf("http path contains traversal")
	}
	baseURL := p.BaseURL
	if tool.BaseURL != "" {
		baseURL = tool.BaseURL
	}
	base, _ := url.Parse(strings.TrimRight(baseURL, "/"))
	endpoint, err := url.Parse(base.String() + path)
	if err != nil || endpoint.Scheme != base.Scheme || endpoint.Host != base.Host {
		return mcp.CallResponse{}, fmt.Errorf("http endpoint changed origin")
	}
	if len(tool.Query) > 0 {
		query := endpoint.Query()
		for name, value := range tool.Query {
			query.Set(name, renderHTTPString(value, values))
		}
		endpoint.RawQuery = query.Encode()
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
		// A bodyless request must not advertise JSON. Fastify rejects an empty
		// POST with Content-Type: application/json before it reaches the handler.
		if tool.Body == nil && strings.EqualFold(name, "Content-Type") {
			continue
		}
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
	if p.Auth != nil && p.Auth.Type != "none" {
		credential, err := resolveHTTPPluginAuth(p.Auth, auth)
		if err != nil {
			return mcp.CallResponse{}, err
		}
		if p.Auth.Inject == "header" {
			req.Header.Set(p.Auth.Header, credential)
		} else {
			req.Header.Set("Authorization", credential)
		}
		if len(credential) >= 4 {
			secrets = append(secrets, credential)
		}
		if auth != nil && len(auth.AccessToken) >= 4 {
			secrets = append(secrets, auth.AccessToken)
		}
		if p.Auth.Type == "local_ref" {
			if value := os.Getenv(p.Auth.LocalRef); len(value) >= 4 {
				secrets = append(secrets, value)
			}
		}
		if p.Auth.Type == "basic" && auth != nil {
			if decoded, err := base64.StdEncoding.DecodeString(auth.AccessToken); err == nil {
				secrets = append(secrets, string(decoded))
				if i := bytes.IndexByte(decoded, ':'); i >= 0 && len(decoded[i+1:]) >= 4 {
					secrets = append(secrets, string(decoded[i+1:]))
				}
			}
		}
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
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxHTTPOutputBytes+1))
	if err != nil {
		return mcp.CallResponse{}, err
	}
	if len(raw) > MaxHTTPOutputBytes {
		return mcp.CallResponse{}, fmt.Errorf("http plugin response exceeds %d bytes", MaxHTTPOutputBytes)
	}
	text := mcp.RedactSecrets(string(raw), secrets)
	if tool.InternalOnly {
		if len(text) > 16<<10 {
			return mcp.CallResponse{},
				fmt.Errorf("internal HTTP response exceeds limit")
		}

		var structured map[string]any

		if err := json.Unmarshal(
			[]byte(text),
			&structured,
		); err != nil || structured == nil {
			return mcp.CallResponse{},
				fmt.Errorf("internal HTTP response is not a JSON object")
		}

		return mcp.CallResponse{
			ServerID:        p.ID,
			ToolName:        tool.Name,
			CatalogRevision: 1,
			Result: mcp.CallToolResult{
				StructuredContent: structured,
			},
		}, nil
	}
	rawResponse := ""
	if tool.Response != nil {
		rawResponse = text
		projected, err := projectHTTPResponse([]byte(text), *tool.Response)
		if err != nil {
			// Keep the redacted original available to the chat artifact store and
			// widget sources. A projection error is a failed call, not an empty hit.
			diagnostic := "HTTP response projection failed: " + err.Error()
			preview := []rune(text)
			if len(preview) > 2048 {
				preview = preview[:2048]
			}
			fallback, _ := json.Marshal(map[string]any{"status": "projection_failed", "error": diagnostic, "raw_preview": string(preview), "raw_truncated": len(preview) < len([]rune(text))})
			return mcp.CallResponse{ServerID: p.ID, ToolName: tool.Name, CatalogRevision: 1,
				Result:      mcp.CallToolResult{IsError: true, Content: []map[string]any{{"type": "text", "text": string(fallback)}}},
				RawResponse: rawResponse}, nil
		}
		data, err := json.Marshal(projected)
		if err != nil {
			return mcp.CallResponse{}, err
		}
		if len(data) > MaxCommandOutputBytes {
			return mcp.CallResponse{}, fmt.Errorf("projected HTTP response exceeds %d bytes", MaxCommandOutputBytes)
		}
		text = string(data)
	}
	result := mcp.CallToolResult{Content: []map[string]any{{"type": "text", "text": text}}}
	if len(text) <= MaxCommandOutputBytes && strings.Contains(resp.Header.Get("Content-Type"), "json") {
		var structured map[string]any
		if json.Unmarshal([]byte(text), &structured) == nil {
			result.StructuredContent = structured
		}
	}
	return mcp.CallResponse{ServerID: p.ID, ToolName: tool.Name, CatalogRevision: 1, Result: result, RawResponse: rawResponse}, nil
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
		return renderHTTPString(v, values)
	default:
		return v
	}
}

func renderHTTPString(value string, values map[string]string) string {
	return httpBinding.ReplaceAllStringFunc(value, func(token string) string {
		match := httpBinding.FindStringSubmatch(token)
		if match[2] == "|urlquery" {
			return url.QueryEscape(values[match[1]])
		}
		return values[match[1]]
	})
}

func httpValueAt(root any, path string) (any, error) {
	if path == "" {
		return root, nil
	}
	current := root
	for _, part := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("response path %q is not an object", path)
		}
		var found bool
		current, found = object[part]
		if !found {
			return nil, fmt.Errorf("%w: %q", errHTTPResponsePathMissing, path)
		}
	}
	return current, nil
}

func projectHTTPResponse(raw []byte, spec HTTPResponseSpec) (map[string]any, error) {
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("response projection requires JSON: %w", err)
	}
	value, err := httpValueAt(root, spec.Path)
	if err != nil {
		if spec.EmptyIfMissing && errors.Is(err, errHTTPResponsePathMissing) {
			return map[string]any{"items": []any{}}, nil
		}
		return nil, err
	}
	project := func(item any) (any, error) {
		if len(spec.Fields) == 0 {
			return item, nil
		}
		out := make(map[string]any, len(spec.Fields))
		for name, path := range spec.Fields {
			selected, err := httpValueAt(item, path)
			if err != nil {
				return nil, err
			}
			out[name] = selected
		}
		return out, nil
	}
	if items, ok := value.([]any); ok {
		if spec.Limit > 0 && len(items) > spec.Limit {
			items = items[:spec.Limit]
		}
		out := make([]any, 0, len(items))
		for _, item := range items {
			selected, err := project(item)
			if err != nil {
				return nil, err
			}
			out = append(out, selected)
		}
		result := map[string]any{"items": out}
		if spec.CursorPath != "" {
			if cursor, err := httpValueAt(root, spec.CursorPath); err == nil {
				if next, ok := cursor.(string); ok && len(next) <= 256 {
					result["next_cursor"] = next
				}
			}
		}
		return result, nil
	}
	selected, err := project(value)
	if err != nil {
		return nil, err
	}
	if object, ok := selected.(map[string]any); ok {
		return object, nil
	}
	return map[string]any{"value": selected}, nil
}

func enforceHTTPVolumeGuard(ctx context.Context, p Plugin, g HTTPVolumeGuard, auth *mcp.CallAuth) error {
	read, _ := findHTTPTool(p.Tools, g.ReadTool)
	set, _ := findHTTPTool(p.Tools, g.SetTool)
	check := func() (float64, error) {
		resp, err := callHTTPPluginInternal(ctx, p, read, nil, true, auth)
		if err != nil {
			return 0, err
		}
		value, err := httpValueAt(resp.Result.StructuredContent, g.ValuePath)
		if err != nil {
			return 0, err
		}
		number, ok := value.(float64)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
			return 0, fmt.Errorf("volume guard response is not numeric")
		}
		return number, nil
	}
	current, err := check()
	if err != nil {
		return fmt.Errorf("volume guard could not read volume: %w", err)
	}
	if current <= g.Maximum {
		return nil
	}
	if _, err := callHTTPPluginInternal(ctx, p, set, map[string]any{g.SetParameter: g.Maximum}, true, auth); err != nil {
		return fmt.Errorf("volume guard could not set volume: %w", err)
	}
	current, err = check()
	if err != nil || current > g.Maximum {
		return fmt.Errorf("volume guard could not verify safe volume")
	}
	return nil
}
