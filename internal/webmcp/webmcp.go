package webmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"gopkg.in/yaml.v3"
)

const (
	ConfigSchemaVersion = 1
	MCPServerID         = "lma_web"
)

var (
	ErrDisabled         = errors.New("web MCP server is disabled by owner configuration")
	ErrDomainBlocked    = errors.New("target domain is not in allowed_domains")
	ErrPrivateTarget    = errors.New("target resolves to a private, loopback, or metadata IP address")
	ErrSearchDisabled   = errors.New("web.search is disabled because no search_endpoint is configured")
	ErrRateLimited      = errors.New("web MCP rate limit exceeded")
	ErrOversizedContent = errors.New("response exceeded max_response_bytes")
)

type Config struct {
	Version            int      `yaml:"version" json:"version"`
	Enabled            bool     `yaml:"enabled" json:"enabled"`
	Mode               string   `yaml:"mode" json:"mode"` // direct | flaresolverr
	FlareSolverrURL    string   `yaml:"flaresolverr_url,omitempty" json:"flaresolverr_url,omitempty"`
	SearchEndpoint     string   `yaml:"search_endpoint,omitempty" json:"search_endpoint,omitempty"`
	AllowedDomains     []string `yaml:"allowed_domains" json:"allowed_domains"`
	MaxRequestsPerMin  int      `yaml:"max_requests_per_min" json:"max_requests_per_min"`
	MaxResponseBytes   int64    `yaml:"max_response_bytes" json:"max_response_bytes"`
	TimeoutSeconds     int      `yaml:"timeout_seconds" json:"timeout_seconds"`
	MaxRedirects       int      `yaml:"max_redirects" json:"max_redirects"`
	UserAgent          string   `yaml:"user_agent" json:"user_agent"`
	RequireApproval    bool     `yaml:"require_approval" json:"require_approval"`
	AuditLogPath       string   `yaml:"audit_log_path,omitempty" json:"audit_log_path,omitempty"`
}

func DefaultConfig() Config {
	return Config{
		Version:           ConfigSchemaVersion,
		Enabled:           false,
		Mode:              "direct",
		AllowedDomains:    []string{},
		MaxRequestsPerMin: 20,
		MaxResponseBytes:  256 << 10,
		TimeoutSeconds:    20,
		MaxRedirects:      5,
		UserAgent:         "LMA-WebMCP/1.0",
		RequireApproval:   true,
	}
}

func DefaultConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "lma", "web.yaml"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lma", "web.yaml"), nil
}

func (c Config) Validate() error {
	if c.Version != ConfigSchemaVersion {
		return fmt.Errorf("unsupported web.yaml version %d", c.Version)
	}
	mode := strings.ToLower(strings.TrimSpace(c.Mode))
	if mode != "direct" && mode != "flaresolverr" {
		return fmt.Errorf("invalid mode %q (must be direct or flaresolverr)", c.Mode)
	}
	if mode == "flaresolverr" {
		u, err := url.Parse(strings.TrimSpace(c.FlareSolverrURL))
		if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("flaresolverr mode requires a valid flaresolverr_url (e.g. http://127.0.0.1:8191/v1)")
		}
	}
	return nil
}

func SaveConfig(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, err
	}
	if cfg.Version == 0 {
		cfg.Version = ConfigSchemaVersion
	}
	return cfg, cfg.Validate()
}

func isPrivateOrSpecialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func domainAllowed(host string, allowed []string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	for _, pat := range allowed {
		p := strings.ToLower(strings.TrimSpace(pat))
		if p == "" {
			continue
		}
		if p == "*" {
			return true
		}
		if strings.HasPrefix(p, "*.") {
			p = strings.TrimPrefix(p, "*.")
		}
		if h == p || strings.HasSuffix(h, "."+p) {
			return true
		}
	}
	return false
}

// ValidateTargetURL enforces HTTP(S), domain allowlist, and non-private IP resolution.
func ValidateTargetURL(rawURL string, allowedDomains []string, lookupIP func(string) ([]net.IP, error)) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("invalid http(s) URL")
	}
	host := u.Hostname()
	if !domainAllowed(host, allowedDomains) {
		return nil, fmt.Errorf("%w: %s", ErrDomainBlocked, host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateOrSpecialIP(ip) {
			return nil, ErrPrivateTarget
		}
		return u, nil
	}
	if lookupIP == nil {
		lookupIP = net.LookupIP
	}
	ips, err := lookupIP(host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("resolve host %s: %w", host, err)
	}
	for _, ip := range ips {
		if isPrivateOrSpecialIP(ip) {
			return nil, ErrPrivateTarget
		}
	}
	return u, nil
}

type FetchResult struct {
	FinalURL   string `json:"final_url"`
	SourceURL  string `json:"source_url"`
	Title      string `json:"title"`
	Text       string `json:"text"`
	Mode       string `json:"mode"`
	StatusCode int    `json:"status_code"`
	Truncated  bool   `json:"truncated,omitempty"`
}

type SearchResultItem struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type Server struct {
	cfg      Config
	audit    *files.AuditLogger
	lookupIP func(string) ([]net.IP, error)
	client   *http.Client

	mu       sync.Mutex
	winStart time.Time
	winCount int
}

func NewServer(cfg Config, lookupIP func(string) ([]net.IP, error), client *http.Client) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	var audit *files.AuditLogger
	if strings.TrimSpace(cfg.AuditLogPath) != "" {
		var err error
		audit, err = files.NewAuditLogger(cfg.AuditLogPath)
		if err != nil {
			return nil, err
		}
	}
	if client == nil {
		timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = 20 * time.Second
		}
		client = &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				Proxy: nil, // Prevent proxy env vars from broadening access.
			},
		}
	}
	return &Server{
		cfg:      cfg,
		audit:    audit,
		lookupIP: lookupIP,
		client:   client,
		winStart: time.Now(),
	}, nil
}

func (s *Server) checkRateLimit() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if now.Sub(s.winStart) >= time.Minute {
		s.winStart = now
		s.winCount = 0
	}
	limit := s.cfg.MaxRequestsPerMin
	if limit <= 0 {
		limit = 20
	}
	if s.winCount >= limit {
		return ErrRateLimited
	}
	s.winCount++
	return nil
}

func (s *Server) recordAudit(actorID, op, host, outcome string, n int64, errMsg string) {
	if s.audit != nil {
		_ = s.audit.Record(files.AuditEntry{
			ActorUserID:  actorID,
			Operation:    op,
			RelativePath: host,
			Bytes:        n,
			Outcome:      outcome,
			Error:        errMsg,
		})
	}
}

var (
	reScript = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	reTitle  = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reTags   = regexp.MustCompile(`(?s)<[^>]+>`)
)

func extractSanitizedText(htmlStr string) (title, text string) {
	if m := reTitle.FindStringSubmatch(htmlStr); len(m) > 1 {
		title = strings.TrimSpace(reTags.ReplaceAllString(m[1], ""))
	}
	clean := reScript.ReplaceAllString(htmlStr, " ")
	clean = reTags.ReplaceAllString(clean, " ")
	clean = strings.Join(strings.Fields(clean), " ")
	return title, clean
}

// Fetch retrieves a permitted URL using ONLY the configured mode (direct or flaresolverr);
// never silently switches modes on failure.
func (s *Server) Fetch(ctx context.Context, actorID, rawURL string) (FetchResult, error) {
	if !s.cfg.Enabled {
		return FetchResult{}, ErrDisabled
	}
	if err := s.checkRateLimit(); err != nil {
		s.recordAudit(actorID, "web.fetch", rawURL, "deny", 0, err.Error())
		return FetchResult{}, err
	}
	u, err := ValidateTargetURL(rawURL, s.cfg.AllowedDomains, s.lookupIP)
	if err != nil {
		s.recordAudit(actorID, "web.fetch", rawURL, "deny", 0, err.Error())
		return FetchResult{}, err
	}

	maxBytes := s.cfg.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = 256 << 10
	}

	if strings.EqualFold(s.cfg.Mode, "flaresolverr") {
		payload, _ := json.Marshal(map[string]any{
			"cmd":        "request.get",
			"url":        u.String(),
			"maxTimeout": s.cfg.TimeoutSeconds * 1000,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.FlareSolverrURL, bytes.NewReader(payload))
		if err != nil {
			return FetchResult{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := s.client.Do(req)
		if err != nil {
			s.recordAudit(actorID, "web.fetch", u.Hostname(), "error", 0, "flaresolverr unavailable")
			return FetchResult{}, fmt.Errorf("flaresolverr request failed: %w", err)
		}
		defer resp.Body.Close()
		var fsResp struct {
			Status   string `json:"status"`
			Solution struct {
				URL      string `json:"url"`
				Status   int    `json:"status"`
				Response string `json:"response"`
			} `json:"solution"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxBytes*2)).Decode(&fsResp); err != nil {
			return FetchResult{}, err
		}
		body := fsResp.Solution.Response
		truncated := int64(len(body)) > maxBytes
		if truncated {
			body = body[:maxBytes]
		}
		title, text := extractSanitizedText(body)
		s.recordAudit(actorID, "web.fetch", u.Hostname(), "allow", int64(len(text)), "")
		return FetchResult{
			FinalURL:   fsResp.Solution.URL,
			SourceURL:  u.String(),
			Title:      title,
			Text:       text,
			Mode:       "flaresolverr",
			StatusCode: fsResp.Solution.Status,
			Truncated:  truncated,
		}, nil
	}

	// Direct mode with per-redirect SSRF & allowlist re-validation!
	cli := *s.client
	maxRedir := s.cfg.MaxRedirects
	if maxRedir <= 0 {
		maxRedir = 5
	}
	cli.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= maxRedir {
			return errors.New("too many redirects")
		}
		if _, err := ValidateTargetURL(r.URL.String(), s.cfg.AllowedDomains, s.lookupIP); err != nil {
			return err
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return FetchResult{}, err
	}
	if s.cfg.UserAgent != "" {
		req.Header.Set("User-Agent", s.cfg.UserAgent)
	}
	resp, err := cli.Do(req)
	if err != nil {
		s.recordAudit(actorID, "web.fetch", u.Hostname(), "error", 0, err.Error())
		return FetchResult{}, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return FetchResult{}, err
	}
	truncated := int64(len(data)) > maxBytes
	if truncated {
		data = data[:maxBytes]
	}
	title, text := extractSanitizedText(string(data))
	s.recordAudit(actorID, "web.fetch", u.Hostname(), "allow", int64(len(data)), "")
	return FetchResult{
		FinalURL:   resp.Request.URL.String(),
		SourceURL:  u.String(),
		Title:      title,
		Text:       text,
		Mode:       "direct",
		StatusCode: resp.StatusCode,
		Truncated:  truncated,
	}, nil
}

// Search queries the explicitly configured search_endpoint and filters results to allowed_domains.
func (s *Server) Search(ctx context.Context, actorID, query string) ([]SearchResultItem, error) {
	if !s.cfg.Enabled {
		return nil, ErrDisabled
	}
	if strings.TrimSpace(s.cfg.SearchEndpoint) == "" {
		return nil, ErrSearchDisabled
	}
	if err := s.checkRateLimit(); err != nil {
		return nil, err
	}
	u, err := url.Parse(s.cfg.SearchEndpoint)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("q", query)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var raw struct {
		Results []SearchResultItem `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&raw); err != nil {
		return nil, err
	}
	var allowed []SearchResultItem
	for _, it := range raw.Results {
		if _, err := ValidateTargetURL(it.URL, s.cfg.AllowedDomains, s.lookupIP); err == nil {
			allowed = append(allowed, it)
		}
	}
	s.recordAudit(actorID, "web.search", u.Hostname(), "allow", int64(len(allowed)), "")
	return allowed, nil
}

// Config returns a copy of the server's active configuration.
func (s *Server) Config() Config {
	return s.cfg
}

// MCPSummary returns the tunnel MCPServerSummary so connector.Agent can advertise
// local direct / FlareSolverr web tools over the standard MCP registry.
func (s *Server) MCPSummary() tunnel.MCPServerSummary {
	modeLabel := "Direct"
	if strings.EqualFold(s.cfg.Mode, "flaresolverr") {
		modeLabel = "FlareSolverr"
	}
	domainsDesc := strings.Join(s.cfg.AllowedDomains, ", ")
	for _, d := range s.cfg.AllowedDomains {
		if strings.TrimSpace(d) == "*" {
			domainsDesc = "any public domain (SSRF-protected)"
			break
		}
	}
	fetchSchema := json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","description":"Permitted http(s) URL to retrieve and extract text from"}},"required":["url"]}`)
	tools := []tunnel.MCPToolSummary{
		{
			Name:         "fetch",
			Description:  fmt.Sprintf("Fetch and extract clean text from an allowed URL via local %s retrieval (domains: %s).", modeLabel, domainsDesc),
			InputSchema:  fetchSchema,
			ReadOnlyHint: true,
		},
	}
	if strings.TrimSpace(s.cfg.SearchEndpoint) != "" {
		searchSchema := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Search query to run against the configured search endpoint"}},"required":["query"]}`)
		tools = append(tools, tunnel.MCPToolSummary{
			Name:         "search",
			Description:  "Search the owner's configured search endpoint and return results filtered to allowed domains.",
			InputSchema:  searchSchema,
			ReadOnlyHint: true,
		})
	}
	return tunnel.MCPServerSummary{
		ID:              MCPServerID,
		Name:            fmt.Sprintf("Web Research (%s)", modeLabel),
		Transport:       "builtin-web",
		CatalogRevision: 1,
		Healthy:         s.cfg.Enabled,
		Tools:           tools,
	}
}

// CallMCP invokes fetch or search via the standard MCP CallResponse envelope.
func (s *Server) CallMCP(ctx context.Context, actorID, toolName string, args map[string]any) (mcp.CallResponse, error) {
	switch toolName {
	case "fetch":
		rawURL, _ := args["url"].(string)
		if strings.TrimSpace(rawURL) == "" {
			return mcp.CallResponse{}, errors.New("url is required")
		}
		res, err := s.Fetch(ctx, actorID, rawURL)
		if err != nil {
			return mcp.CallResponse{}, err
		}
		var b strings.Builder
		if res.Title != "" {
			fmt.Fprintf(&b, "Title: %s\n", res.Title)
		}
		fmt.Fprintf(&b, "URL: %s\nMode: %s (HTTP %d)\n\n%s", res.FinalURL, res.Mode, res.StatusCode, res.Text)
		if res.Truncated {
			b.WriteString("\n...(truncated)")
		}
		return mcp.CallResponse{
			ServerID:        MCPServerID,
			ToolName:        "fetch",
			CatalogRevision: 1,
			Result: mcp.CallToolResult{
				Content: []map[string]any{{"type": "text", "text": b.String()}},
			},
		}, nil

	case "search":
		q, _ := args["query"].(string)
		if strings.TrimSpace(q) == "" {
			return mcp.CallResponse{}, errors.New("query is required")
		}
		items, err := s.Search(ctx, actorID, q)
		if err != nil {
			return mcp.CallResponse{}, err
		}
		var b strings.Builder
		if len(items) == 0 {
			fmt.Fprintf(&b, "No allowed-domain search results for %q.", q)
		} else {
			fmt.Fprintf(&b, "Search results for %q:\n", q)
			for i, it := range items {
				fmt.Fprintf(&b, "%d. %s — %s\n", i+1, it.Title, it.URL)
			}
		}
		return mcp.CallResponse{
			ServerID:        MCPServerID,
			ToolName:        "search",
			CatalogRevision: 1,
			Result: mcp.CallToolResult{
				Content: []map[string]any{{"type": "text", "text": strings.TrimSpace(b.String())}},
			},
		}, nil

	default:
		return mcp.CallResponse{}, fmt.Errorf("unknown web MCP tool %q", toolName)
	}
}
