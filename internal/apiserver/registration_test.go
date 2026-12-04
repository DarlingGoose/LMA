package apiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestNormalizeRegistrationMode(t *testing.T) {
	mode, err := NormalizeRegistrationMode("")
	if err != nil || mode != RegistrationModeInvite {
		t.Fatalf("empty mode: got (%q, %v), want (%q, nil)", mode, err, RegistrationModeInvite)
	}
	for _, valid := range []string{"invite", "INVITE", "allowlist", "closed", "open"} {
		got, err := NormalizeRegistrationMode(valid)
		if err != nil || got != strings.ToLower(valid) {
			t.Fatalf("mode %q: got (%q, %v)", valid, got, err)
		}
	}
	if _, err := NormalizeRegistrationMode("magic"); err == nil {
		t.Fatal("expected invalid mode error")
	}
}

func TestNormalizeAllowedUsernames(t *testing.T) {
	got := NormalizeAllowedUsernames([]string{" Alice , bob ", "CAROL", ""})
	for _, want := range []string{"alice", "bob", "carol"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("missing normalized username %q in %v", want, got)
		}
	}
	if len(got) != 3 {
		t.Fatalf("got %d usernames, want 3", len(got))
	}
}

func startCustomRegistrationPod(t *testing.T, dsn string, cfgOverrides func(*Config)) (*Runtime, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	origin, _ := url.Parse("https://lma.darlinggoose.com")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	cfg := Config{
		Listen:        fmt.Sprintf("0.0.0.0:%d", port),
		Port:          port,
		PublicURL:     origin,
		DSN:           dsn,
		RBACDatabase:  "lma_rbac",
		OAuthDatabase: "lma_oauth",
		SessionSecret: strings.Repeat("r", 48),
		PeerSecret:    strings.Repeat("q", 48),
		Logger:        slog.New(slog.NewJSONHandler(io.Discard, nil)),
	}
	if cfgOverrides != nil {
		cfgOverrides(&cfg)
	}

	rt, err := Build(ctx, cfg)
	if err != nil {
		t.Fatalf("Build pod: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	go func() { _ = rt.Server.Run(ctx) }()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return rt, baseURL
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pod at %s did not become ready", baseURL)
	return nil, ""
}

func TestBootstrapAdminAndRegistrationModes(t *testing.T) {
	dsn := startTempMariaDB(t)
	client := &http.Client{Timeout: 10 * time.Second}

	doJSON := func(method, target string, cookies []*http.Cookie, body any) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, target, rdr)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Origin", "https://lma.darlinggoose.com")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, target, err)
		}
		return resp
	}

	// 1. Default registration mode (empty -> invite) + startup bootstrap admin.
	_, inviteURL := startCustomRegistrationPod(t, dsn, func(c *Config) {
		c.BootstrapAdminUsername = "owner_admin"
		c.BootstrapAdminPassword = "OwnerAdminPass!2026"
	})

	// Public registration policy reports invite-only by default.
	resp := doJSON(http.MethodGet, inviteURL+"/user/registration-policy", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("policy status = %d", resp.StatusCode)
	}
	var policyResp struct {
		RegistrationMode    string `json:"registration_mode"`
		InviteRequired      bool   `json:"invite_required"`
		RegistrationEnabled bool   `json:"registration_enabled"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&policyResp)
	resp.Body.Close()
	if policyResp.RegistrationMode != RegistrationModeInvite || !policyResp.InviteRequired || !policyResp.RegistrationEnabled {
		t.Fatalf("unexpected default policy: %+v", policyResp)
	}

	// Open registration without invite is rejected.
	resp = doJSON(http.MethodPost, inviteURL+"/user/register", nil, map[string]string{
		"username": "uninvited_user",
		"password": "UninvitedPass!2026",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("uninvited register status = %d, want 403", resp.StatusCode)
	}

	// Second startup with same bootstrap username and different password is idempotent and does not overwrite password.
	startCustomRegistrationPod(t, dsn, func(c *Config) {
		c.BootstrapAdminUsername = "owner_admin"
		c.BootstrapAdminPassword = "DifferentPass!2026"
	})

	// Admin signs in with original bootstrap password.
	resp = doJSON(http.MethodPost, inviteURL+"/user/login", nil, map[string]string{
		"username": "owner_admin",
		"password": "OwnerAdminPass!2026",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin login status = %d", resp.StatusCode)
	}
	adminCookies := resp.Cookies()
	resp.Body.Close()

	// GET /user reports is_admin = true.
	resp = doJSON(http.MethodGet, inviteURL+"/user", adminCookies, nil)
	var meAdmin struct {
		Username string `json:"username"`
		IsAdmin  bool   `json:"is_admin"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&meAdmin)
	resp.Body.Close()
	if !meAdmin.IsAdmin {
		t.Fatalf("expected bootstrapped admin to have is_admin=true, got %+v", meAdmin)
	}

	// Admin creates a single-use invite pinned to bob_invited.
	resp = doJSON(http.MethodPost, inviteURL+"/v1/admin/invites", adminCookies, map[string]any{
		"allowed_username": "bob_invited",
		"note":             "Friend invite",
		"max_uses":         1,
		"expires_in_hours": 24,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite status = %d", resp.StatusCode)
	}
	var created struct {
		Invite    RegistrationInvite `json:"invite"`
		Code      string             `json:"code"`
		InviteURL string             `json:"invite_url"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if created.Code == "" || !strings.Contains(created.InviteURL, "invite=") {
		t.Fatalf("unexpected created invite: %+v", created)
	}

	// Wrong username cannot redeem pinned invite.
	resp = doJSON(http.MethodPost, inviteURL+"/user/register", nil, map[string]string{
		"username":    "carol_wrong",
		"password":    "CarolWrongPass!2026",
		"invite_code": created.Code,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong username pinned invite status = %d, want 403", resp.StatusCode)
	}

	// Matching username redeems invite successfully.
	resp = doJSON(http.MethodPost, inviteURL+"/user/register", nil, map[string]string{
		"username":    "bob_invited",
		"password":    "BobInvitedPass!2026",
		"invite_code": created.Code,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("bob_invited register status = %d", resp.StatusCode)
	}

	// Reusing exhausted invite fails.
	resp = doJSON(http.MethodPost, inviteURL+"/user/register", nil, map[string]string{
		"username":    "bob_invited_2",
		"password":    "BobInvitedPass!2026",
		"invite_code": created.Code,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("reused invite status = %d, want 403", resp.StatusCode)
	}

	// Non-admin bob_invited cannot access /v1/admin/invites.
	resp = doJSON(http.MethodPost, inviteURL+"/user/login", nil, map[string]string{
		"username": "bob_invited",
		"password": "BobInvitedPass!2026",
	})
	bobCookies := resp.Cookies()
	resp.Body.Close()

	resp = doJSON(http.MethodGet, inviteURL+"/v1/admin/invites", bobCookies, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin list invites status = %d, want 403", resp.StatusCode)
	}

	// Admin creates and revokes an invite; revoked invite cannot be used.
	resp = doJSON(http.MethodPost, inviteURL+"/v1/admin/invites", adminCookies, map[string]any{"max_uses": 2})
	var revocable struct {
		Invite RegistrationInvite `json:"invite"`
		Code   string             `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&revocable)
	resp.Body.Close()

	resp = doJSON(http.MethodDelete, inviteURL+"/v1/admin/invites/"+revocable.Invite.ID, adminCookies, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke invite status = %d, want 204", resp.StatusCode)
	}
	resp = doJSON(http.MethodPost, inviteURL+"/user/register", nil, map[string]string{
		"username":    "revoked_user",
		"password":    "RevokedUserPass!2026",
		"invite_code": revocable.Code,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked invite register status = %d, want 403", resp.StatusCode)
	}

	// 2. Allowlist mode.
	_, allowURL := startCustomRegistrationPod(t, dsn, func(c *Config) {
		c.RegistrationMode = RegistrationModeAllowlist
		c.AllowedUsernames = []string{"dave_allowed"}
	})
	resp = doJSON(http.MethodPost, allowURL+"/user/register", nil, map[string]string{
		"username": "eve_denied",
		"password": "EveDeniedPass!2026",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("allowlist denied status = %d, want 403", resp.StatusCode)
	}
	resp = doJSON(http.MethodPost, allowURL+"/user/register", nil, map[string]string{
		"username": "dave_allowed",
		"password": "DaveAllowedPass!2026",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("allowlist allowed status = %d", resp.StatusCode)
	}

	// 3. Closed mode.
	_, closedURL := startCustomRegistrationPod(t, dsn, func(c *Config) {
		c.RegistrationMode = RegistrationModeClosed
	})
	resp = doJSON(http.MethodPost, closedURL+"/user/register", nil, map[string]string{
		"username": "nobody_allowed",
		"password": "NobodyPass!2026",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("closed register status = %d, want 403", resp.StatusCode)
	}
}
