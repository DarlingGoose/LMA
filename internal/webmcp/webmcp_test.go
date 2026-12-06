package webmcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebMCPDisabledSSRFAllowlistAndFlareSolverr(t *testing.T) {
	publicIP := func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil }
	privateIP := func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }

	// 1. Disabled by default.
	disabledSrv, _ := NewServer(DefaultConfig(), publicIP, nil)
	if _, err := disabledSrv.Fetch(context.Background(), "u1", "https://example.com"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled, got %v", err)
	}

	// 2. Domain allowlist & private/metadata IP rejection.
	if _, err := ValidateTargetURL("https://evil.example.org/", []string{"example.com"}, publicIP); !errors.Is(err, ErrDomainBlocked) {
		t.Fatalf("expected ErrDomainBlocked, got %v", err)
	}
	if _, err := ValidateTargetURL("https://example.com/", []string{"example.com"}, privateIP); !errors.Is(err, ErrPrivateTarget) {
		t.Fatalf("expected ErrPrivateTarget for loopback IP, got %v", err)
	}
	if _, err := ValidateTargetURL("http://169.254.169.254/latest/meta-data", []string{"169.254.169.254"}, nil); !errors.Is(err, ErrPrivateTarget) {
		t.Fatalf("expected ErrPrivateTarget for metadata IP, got %v", err)
	}

	// 3. FlareSolverr mode routes through configured local FlareSolverr endpoint and sanitizes HTML.
	fakeFS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"solution": map[string]any{
				"url":      req["url"],
				"status":   200,
				"response": "<html><head><title>Test Page</title><script>evil()</script></head><body><p>Hello FlareSolverr</p></body></html>",
			},
		})
	}))
	defer fakeFS.Close()

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = "flaresolverr"
	cfg.FlareSolverrURL = fakeFS.URL
	cfg.AllowedDomains = []string{"example.com"}

	fsSrv, err := NewServer(cfg, publicIP, fakeFS.Client())
	if err != nil {
		t.Fatal(err)
	}
	res, err := fsSrv.Fetch(context.Background(), "u1", "https://example.com/docs")
	if err != nil {
		t.Fatalf("flaresolverr fetch failed: %v", err)
	}
	if res.Mode != "flaresolverr" || res.Title != "Test Page" || !strings.Contains(res.Text, "Hello FlareSolverr") || strings.Contains(res.Text, "evil()") {
		t.Fatalf("unexpected flaresolverr result: %+v", res)
	}
	// Search without search_endpoint is disabled (FlareSolverr is not a search index).
	if _, err := fsSrv.Search(context.Background(), "u1", "test"); !errors.Is(err, ErrSearchDisabled) {
		t.Fatalf("expected ErrSearchDisabled when search_endpoint empty, got %v", err)
	}
}

func TestWildcardAllowedDomainsStillBlocksPrivateIPs(t *testing.T) {
	publicIP := func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil }
	privateIP := func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("192.168.1.50")}, nil }

	if _, err := ValidateTargetURL("https://duckduckgo.com/?q=lma", []string{"*"}, publicIP); err != nil {
		t.Fatalf("expected wildcard '*' to allow public domain, got %v", err)
	}
	if _, err := ValidateTargetURL("https://sub.example.org/page", []string{"*.example.org"}, publicIP); err != nil {
		t.Fatalf("expected '*.example.org' to allow subdomain, got %v", err)
	}
	if _, err := ValidateTargetURL("http://127.0.0.1:8080/secret", []string{"*"}, publicIP); !errors.Is(err, ErrPrivateTarget) {
		t.Fatalf("expected wildcard '*' to still block loopback IP, got %v", err)
	}
	if _, err := ValidateTargetURL("https://internal.local/admin", []string{"*"}, privateIP); !errors.Is(err, ErrPrivateTarget) {
		t.Fatalf("expected wildcard '*' to still block private resolved IP, got %v", err)
	}
}
