package apiserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/peerauth"
	"github.com/DarlingGoose/rbac"
	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
)

func startTempMariaDB(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping live MariaDB integration test in -short mode")
	}
	if _, err := exec.LookPath("mariadbd"); err != nil {
		t.Skip("mariadbd not installed")
	}
	if _, err := exec.LookPath("mariadb-install-db"); err != nil {
		t.Skip("mariadb-install-db not installed")
	}

	baseTmp := "/tmp/opencode"
	if err := os.MkdirAll(baseTmp, 0700); err != nil {
		baseTmp = os.TempDir()
	}
	dir, err := os.MkdirTemp(baseTmp, "lma-mdb-*")
	if err != nil {
		t.Fatalf("mkdtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	dataDir := filepath.Join(dir, "data")
	sockPath := filepath.Join(dir, "m.sock")
	pidPath := filepath.Join(dir, "m.pid")

	install := exec.Command("mariadb-install-db",
		"--no-defaults",
		"--datadir="+dataDir,
		"--auth-root-authentication-method=normal",
		"--skip-test-db",
	)
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("mariadb-install-db failed: %v\n%s", err, string(out))
	}

	srv := exec.Command("mariadbd",
		"--no-defaults",
		"--datadir="+dataDir,
		"--socket="+sockPath,
		"--pid-file="+pidPath,
		"--skip-networking",
		"--innodb-use-native-aio=0",
	)
	var srvLogs bytes.Buffer
	srv.Stdout = &srvLogs
	srv.Stderr = &srvLogs
	if err := srv.Start(); err != nil {
		t.Fatalf("start mariadbd: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Process.Signal(os.Interrupt)
		done := make(chan error, 1)
		go func() { done <- srv.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = srv.Process.Kill()
			<-done
		}
	})

	rootDSN := fmt.Sprintf("root@unix(%s)/", sockPath)
	var db *sql.DB
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		db, err = sql.Open("mysql", rootDSN)
		if err == nil {
			if pingErr := db.Ping(); pingErr == nil {
				break
			}
			_ = db.Close()
		}
		time.Sleep(150 * time.Millisecond)
	}
	if db == nil {
		t.Fatalf("mariadbd did not become ready:\n%s", srvLogs.String())
	}
	defer db.Close()

	if _, err := db.Exec(`CREATE DATABASE IF NOT EXISTS lma`); err != nil {
		t.Fatalf("create database lma: %v", err)
	}
	return fmt.Sprintf("root@unix(%s)/lma?parseTime=true", sockPath)
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func startTestPod(t *testing.T, dsn, publicOrigin, sessionSecret, peerSecret string) (*Runtime, string, *bytes.Buffer) {
	t.Helper()
	port := freePort(t)
	origin, err := url.Parse(publicOrigin)
	if err != nil {
		t.Fatalf("parse origin: %v", err)
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rt, err := Build(ctx, Config{
		Listen:           fmt.Sprintf("0.0.0.0:%d", port),
		Port:             port,
		PublicURL:        origin,
		DSN:              dsn,
		RBACDatabase:     "lma_rbac",
		OAuthDatabase:    "lma_oauth",
		SessionSecret:    sessionSecret,
		PeerSecret:       peerSecret,
		RegistrationMode: RegistrationModeOpen,
		Logger:           logger,
	})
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
				return rt, baseURL, &logBuf
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pod at %s did not become ready", baseURL)
	return nil, "", nil
}

func extractInputValue(t *testing.T, html, name string) string {
	t.Helper()
	re := regexp.MustCompile(`name="` + regexp.QuoteMeta(name) + `" value="([^"]+)"`)
	m := re.FindStringSubmatch(html)
	if len(m) != 2 {
		t.Fatalf("input %q not found in HTML: %s", name, html)
	}
	return m[1]
}

func TestLiveMariaDBIdentityRBACMultiPodAndOrigins(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	// Start two pods sharing MariaDB and secrets:
	// Pod A uses the default origin (https://lma.darlinggoose.com),
	// Pod B uses a distinct self-hosted origin (https://selfhosted.example) first,
	// and Pod C shares Pod A's origin to test multi-pod session/TOTP/revocation durability.
	podA, urlA, logsA := startTestPod(t, dsn, "https://lma.darlinggoose.com", sessionSecret, peerSecret)
	_, urlSelfHosted, _ := startTestPod(t, dsn, "https://selfhosted.example", sessionSecret, peerSecret)
	podC, urlC, _ := startTestPod(t, dsn, "https://lma.darlinggoose.com", sessionSecret, peerSecret)

	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	doJSON := func(method, target, origin string, cookies []*http.Cookie, bearer string, body any) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, target, rdr)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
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

	// 1. Health, readiness, metrics, and OpenAPI docs.
	for _, path := range []string{"/healthz", "/readyz", "/metrics", "/openapi/v2.yaml?render=yaml"} {
		resp, err := client.Get(urlA + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, resp.StatusCode)
		}
	}

	// 2. Register Alice and Bob on Pod A (default origin).
	for _, u := range []struct{ name, pass string }{
		{"alice", "AliceStrongPassword!2026"},
		{"bob", "BobStrongPassword!2026"},
	} {
		resp := doJSON(http.MethodPost, urlA+"/user/register", "https://lma.darlinggoose.com", nil, "", map[string]string{
			"username": u.name, "password": u.pass,
		})
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("register %s status = %d", u.name, resp.StatusCode)
		}
	}

	// 3. Complete browser sign-in + consent + PKCE exchange on BOTH default origin and self-hosted origin.
	runBrowserAndCLIFlow := func(baseURL, origin, username, password string) (string, string, []*http.Cookie) {
		t.Helper()
		verifier := strings.Repeat("v", 43)
		sum := sha256.Sum256([]byte(verifier))
		challenge := base64.RawURLEncoding.EncodeToString(sum[:])
		state := strings.Repeat("s", 32)
		redirectURI := "http://127.0.0.1:45678/callback"

		authQuery := url.Values{
			"client_id":      {"lma-cli"},
			"code_challenge": {challenge},
			"state":          {state},
			"redirect_uri":   {redirectURI},
		}.Encode()

		// Unauthenticated GET /v1/auth/cli/authorize redirects to sign-in.
		resp, err := client.Get(baseURL + "/v1/auth/cli/authorize?" + authQuery)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "sign-in?next=") {
			t.Fatalf("unauthenticated authorize: status=%d loc=%q", resp.StatusCode, resp.Header.Get("Location"))
		}

		// Sign in via /v1/auth/cli/sign-in.
		form := url.Values{
			"next":     {"authorize?" + authQuery},
			"username": {username},
			"password": {password},
		}
		loginReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/auth/cli/sign-in", strings.NewReader(form.Encode()))
		loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		loginReq.Header.Set("Origin", origin)
		loginResp, err := client.Do(loginReq)
		if err != nil {
			t.Fatal(err)
		}
		loginResp.Body.Close()
		if loginResp.StatusCode != http.StatusSeeOther {
			t.Fatalf("browser sign-in on %s: status=%d", origin, loginResp.StatusCode)
		}
		cookies := loginResp.Cookies()
		if len(cookies) == 0 {
			t.Fatalf("no session cookie set on %s", origin)
		}

		// First test DENIED consent: must redirect with error=access_denied and no code.
		getConsent := func() (string, string) {
			req, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/auth/cli/authorize?"+authQuery, nil)
			for _, c := range cookies {
				req.AddCookie(c)
			}
			r, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			bodyBytes, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET consent on %s: status=%d body=%s", origin, r.StatusCode, string(bodyBytes))
			}
			html := string(bodyBytes)
			return extractInputValue(t, html, "request_id"), extractInputValue(t, html, "csrf")
		}

		reqID, csrf := getConsent()
		denyForm := url.Values{"request_id": {reqID}, "csrf": {csrf}, "decision": {"deny"}}
		denyReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/auth/cli/authorize", strings.NewReader(denyForm.Encode()))
		denyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		denyReq.Header.Set("Origin", origin)
		for _, c := range cookies {
			denyReq.AddCookie(c)
		}
		denyResp, err := client.Do(denyReq)
		if err != nil {
			t.Fatal(err)
		}
		denyResp.Body.Close()
		denyLoc, _ := url.Parse(denyResp.Header.Get("Location"))
		if denyResp.StatusCode != http.StatusSeeOther || denyLoc.Query().Get("error") != "access_denied" || denyLoc.Query().Get("code") != "" {
			t.Fatalf("deny consent unexpected redirect: status=%d loc=%s", denyResp.StatusCode, denyResp.Header.Get("Location"))
		}

		// Now test ALLOWED consent + PKCE exchange.
		reqID, csrf = getConsent()
		allowForm := url.Values{"request_id": {reqID}, "csrf": {csrf}, "decision": {"allow"}}
		allowReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/auth/cli/authorize", strings.NewReader(allowForm.Encode()))
		allowReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		allowReq.Header.Set("Origin", origin)
		for _, c := range cookies {
			allowReq.AddCookie(c)
		}
		allowResp, err := client.Do(allowReq)
		if err != nil {
			t.Fatal(err)
		}
		allowResp.Body.Close()
		allowLoc, _ := url.Parse(allowResp.Header.Get("Location"))
		code := allowLoc.Query().Get("code")
		if allowResp.StatusCode != http.StatusSeeOther || len(code) != 43 || allowLoc.Query().Get("state") != state {
			t.Fatalf("allow consent unexpected redirect: status=%d loc=%s", allowResp.StatusCode, allowResp.Header.Get("Location"))
		}

		// Mismatched PKCE verifier must be rejected.
		badVerifierResp := doJSON(http.MethodPost, baseURL+"/v1/auth/cli/token", "", nil, "", map[string]string{
			"code": code, "code_verifier": strings.Repeat("x", 43), "redirect_uri": redirectURI,
		})
		badVerifierResp.Body.Close()
		if badVerifierResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("mismatched PKCE verifier status = %d, want 400", badVerifierResp.StatusCode)
		}

		// Mismatched redirect URI must be rejected.
		badRedirectResp := doJSON(http.MethodPost, baseURL+"/v1/auth/cli/token", "", nil, "", map[string]string{
			"code": code, "code_verifier": verifier, "redirect_uri": "http://127.0.0.1:45679/callback",
		})
		badRedirectResp.Body.Close()
		if badRedirectResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("mismatched redirect_uri status = %d, want 400", badRedirectResp.StatusCode)
		}

		// Valid exchange succeeds.
		tokResp := doJSON(http.MethodPost, baseURL+"/v1/auth/cli/token", "", nil, "", map[string]string{
			"code": code, "code_verifier": verifier, "redirect_uri": redirectURI,
		})
		var tokBody struct {
			AccessToken string `json:"access_token"`
			ConnectorID string `json:"connector_id"`
			TokenType   string `json:"token_type"`
		}
		_ = json.NewDecoder(tokResp.Body).Decode(&tokBody)
		tokResp.Body.Close()
		if tokResp.StatusCode != http.StatusOK || len(tokBody.AccessToken) != 43 || tokBody.TokenType != "Bearer" {
			t.Fatalf("token exchange failed: status=%d body=%+v", tokResp.StatusCode, tokBody)
		}

		// Reusing the same authorization code must be rejected.
		reuseResp := doJSON(http.MethodPost, baseURL+"/v1/auth/cli/token", "", nil, "", map[string]string{
			"code": code, "code_verifier": verifier, "redirect_uri": redirectURI,
		})
		reuseResp.Body.Close()
		if reuseResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("reused code status = %d, want 400", reuseResp.StatusCode)
		}

		return tokBody.ConnectorID, tokBody.AccessToken, cookies
	}

	aliceDevID, aliceToken, aliceCookies := runBrowserAndCLIFlow(urlA, "https://lma.darlinggoose.com", "alice", "AliceStrongPassword!2026")
	_, _, _ = runBrowserAndCLIFlow(urlSelfHosted, "https://selfhosted.example", "alice", "AliceStrongPassword!2026")

	// Sign in Bob via /user/login.
	bobLogin := doJSON(http.MethodPost, urlA+"/user/login", "https://lma.darlinggoose.com", nil, "", map[string]string{
		"username": "bob", "password": "BobStrongPassword!2026",
	})
	bobCookies := bobLogin.Cookies()
	bobLogin.Body.Close()
	if bobLogin.StatusCode != http.StatusOK || len(bobCookies) == 0 {
		t.Fatalf("bob login failed: status=%d", bobLogin.StatusCode)
	}

	// 4. Cross-user isolation and principal separation.
	bobDevsResp := doJSON(http.MethodGet, urlA+"/v1/devices", "", bobCookies, "", nil)
	var bobDevs struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	_ = json.NewDecoder(bobDevsResp.Body).Decode(&bobDevs)
	bobDevsResp.Body.Close()
	if bobDevsResp.StatusCode != http.StatusOK || len(bobDevs.Items) != 0 {
		t.Fatalf("bob saw unexpected devices: status=%d items=%+v", bobDevsResp.StatusCode, bobDevs.Items)
	}

	// Bob cannot revoke Alice's device.
	bobRevoke := doJSON(http.MethodDelete, urlA+"/v1/devices?id="+aliceDevID, "https://lma.darlinggoose.com", bobCookies, "", nil)
	bobRevoke.Body.Close()
	if bobRevoke.StatusCode != http.StatusNotFound {
		t.Fatalf("bob revoking alice device: status=%d, want 404", bobRevoke.StatusCode)
	}

	// CLI device token must NEVER stand in for a browser session.
	for _, path := range []string{"/user", "/v1/devices", "/v1/audit"} {
		r := doJSON(http.MethodGet, urlA+path, "", nil, aliceToken, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("device token on %s: status=%d, want 401", path, r.StatusCode)
		}
	}

	// 5. Multi-pod session validity (cookie issued by Pod A works on Pod C).
	podCUser := doJSON(http.MethodGet, urlC+"/user", "", aliceCookies, "", nil)
	podCUser.Body.Close()
	if podCUser.StatusCode != http.StatusOK {
		t.Fatalf("session from Pod A rejected on Pod C: status=%d", podCUser.StatusCode)
	}

	// 6. RBAC on actual protected route (/v1/audit): denied by default, allowed after explicit grant.
	auditDenied := doJSON(http.MethodGet, urlC+"/v1/audit", "", aliceCookies, "", nil)
	auditDenied.Body.Close()
	if auditDenied.StatusCode != http.StatusForbidden {
		t.Fatalf("alice /v1/audit without grant: status=%d, want 403", auditDenied.StatusCode)
	}

	aliceUser, err := podA.Users.GetUserByUsername(context.Background(), "alice")
	if err != nil {
		t.Fatalf("GetUserByUsername(alice): %v", err)
	}
	if err := authz.GrantRole(context.Background(), podA.RBAC, aliceUser.ID, aliceUser.Username, authz.RolePlatformAuditor, rbac.PlatformScope(), uuid.NewString()); err != nil {
		t.Fatalf("GrantRole auditor: %v", err)
	}

	// Pod C immediately honors the persisted RBAC grant.
	auditAllowed := doJSON(http.MethodGet, urlC+"/v1/audit", "", aliceCookies, "", nil)
	auditBodyBytes, _ := io.ReadAll(auditAllowed.Body)
	auditAllowed.Body.Close()
	if auditAllowed.StatusCode != http.StatusOK {
		t.Fatalf("alice /v1/audit with grant on Pod C: status=%d body=%s", auditAllowed.StatusCode, string(auditBodyBytes))
	}
	if strings.Contains(string(auditBodyBytes), aliceToken) {
		t.Fatalf("audit response leaked raw device token!")
	}
	// Bob still gets 403.
	bobAudit := doJSON(http.MethodGet, urlC+"/v1/audit", "", bobCookies, "", nil)
	bobAudit.Body.Close()
	if bobAudit.StatusCode != http.StatusForbidden {
		t.Fatalf("bob /v1/audit without grant: status=%d, want 403", bobAudit.StatusCode)
	}

	// 7. Durable TOTP challenge across pods (start on Pod A, complete on Pod C).
	totpKey, err := totp.Generate(totp.GenerateOpts{Issuer: "LMA", AccountName: "bob"})
	if err != nil {
		t.Fatalf("totp.Generate: %v", err)
	}
	bobUser, err := podA.Users.GetUserByUsername(context.Background(), "bob")
	if err != nil {
		t.Fatalf("GetUserByUsername(bob): %v", err)
	}
	bobUser.TOTPEnabled = true
	bobUser.TOTPSecret = totpKey.Secret()
	if err := podA.Users.UpdateUser(context.Background(), bobUser); err != nil {
		t.Fatalf("enable TOTP on bob: %v", err)
	}

	totpStart := doJSON(http.MethodPost, urlA+"/user/login", "https://lma.darlinggoose.com", nil, "", map[string]string{
		"username": "bob", "password": "BobStrongPassword!2026",
	})
	var startBody struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(totpStart.Body).Decode(&startBody)
	totpStart.Body.Close()
	if totpStart.StatusCode != http.StatusAccepted || startBody.SessionID == "" {
		t.Fatalf("TOTP start on Pod A: status=%d body=%+v", totpStart.StatusCode, startBody)
	}

	totpCode, err := totp.GenerateCode(totpKey.Secret(), time.Now())
	if err != nil {
		t.Fatalf("totp.GenerateCode: %v", err)
	}
	totpFinish := doJSON(http.MethodPost, urlC+"/user/login/totp", "https://lma.darlinggoose.com", nil, "", map[string]string{
		"sessionId": startBody.SessionID, "totpCode": totpCode,
	})
	totpFinish.Body.Close()
	if totpFinish.StatusCode != http.StatusOK || len(totpFinish.Cookies()) == 0 {
		t.Fatalf("TOTP finish on Pod C: status=%d", totpFinish.StatusCode)
	}
	// Replaying the consumed TOTP challenge must fail.
	totpReplay := doJSON(http.MethodPost, urlA+"/user/login/totp", "https://lma.darlinggoose.com", nil, "", map[string]string{
		"sessionId": startBody.SessionID, "totpCode": totpCode,
	})
	totpReplay.Body.Close()
	if totpReplay.StatusCode != http.StatusUnauthorized {
		t.Fatalf("TOTP replay status = %d, want 401", totpReplay.StatusCode)
	}

	// 8. Device token rotation and revocation across pods.
	customExpiry := time.Now().UTC().Add(30 * 24 * time.Hour).Truncate(time.Second)
	bobExpiry := doJSON(http.MethodPatch, urlA+"/v1/devices", "https://lma.darlinggoose.com", bobCookies, "", map[string]any{"id": aliceDevID, "expires_at": 0})
	bobExpiry.Body.Close()
	if bobExpiry.StatusCode != http.StatusNotFound {
		t.Fatalf("another user changed device expiry: status=%d", bobExpiry.StatusCode)
	}
	setExpiry := doJSON(http.MethodPatch, urlA+"/v1/devices", "https://lma.darlinggoose.com", aliceCookies, "", map[string]any{"id": aliceDevID, "expires_at": customExpiry.Format(time.RFC3339)})
	setExpiry.Body.Close()
	if setExpiry.StatusCode != http.StatusNoContent {
		t.Fatalf("set custom device expiry: status=%d", setExpiry.StatusCode)
	}
	rotResp := doJSON(http.MethodPost, urlA+"/v1/auth/cli/token/rotate", "", nil, aliceToken, nil)
	var rotBody struct {
		AccessToken string `json:"access_token"`
		ConnectorID string `json:"connector_id"`
		ExpiresAt   string `json:"expires_at"`
	}
	_ = json.NewDecoder(rotResp.Body).Decode(&rotBody)
	rotResp.Body.Close()
	if rotResp.StatusCode != http.StatusOK || rotBody.ConnectorID != aliceDevID || rotBody.AccessToken == aliceToken || len(rotBody.AccessToken) != 43 {
		t.Fatalf("token rotation failed: status=%d body=%+v", rotResp.StatusCode, rotBody)
	}
	if rotBody.ExpiresAt != customExpiry.Format(time.RFC3339) {
		t.Fatalf("rotation changed custom expiry: got %q want %q", rotBody.ExpiresAt, customExpiry.Format(time.RFC3339))
	}
	if _, _, err := podC.Devices.AuthenticateToken(context.Background(), aliceToken); err == nil {
		t.Fatal("old device token still accepted on Pod C after rotation")
	}
	if devID, userID, err := podC.Devices.AuthenticateToken(context.Background(), rotBody.AccessToken); err != nil || devID != aliceDevID || userID != aliceUser.ID {
		t.Fatalf("rotated device token not accepted on Pod C: dev=%s user=%s err=%v", devID, userID, err)
	}
	noExpiry := doJSON(http.MethodPatch, urlC+"/v1/devices", "https://lma.darlinggoose.com", aliceCookies, "", map[string]any{"id": aliceDevID, "expires_at": 0})
	noExpiry.Body.Close()
	if noExpiry.StatusCode != http.StatusNoContent {
		t.Fatalf("set no expiry: status=%d", noExpiry.StatusCode)
	}
	listExpiry := doJSON(http.MethodGet, urlA+"/v1/devices", "", aliceCookies, "", nil)
	var expiryList struct {
		Items []struct {
			ID           string     `json:"id"`
			ExpiryPolicy string     `json:"expiry_policy"`
			ExpiresAt    *time.Time `json:"expires_at"`
		} `json:"items"`
	}
	if err := json.NewDecoder(listExpiry.Body).Decode(&expiryList); err != nil {
		t.Fatal(err)
	}
	listExpiry.Body.Close()
	foundNoExpiry := false
	for _, device := range expiryList.Items {
		if device.ID == aliceDevID && device.ExpiryPolicy == "never" && device.ExpiresAt == nil {
			foundNoExpiry = true
		}
	}
	if listExpiry.StatusCode != http.StatusOK || !foundNoExpiry {
		t.Fatalf("device list did not reflect no expiry: %+v", expiryList)
	}

	// Revoke on Pod C; Pod A immediately rejects the token.
	revResp := doJSON(http.MethodDelete, urlC+"/v1/devices?id="+aliceDevID, "https://lma.darlinggoose.com", aliceCookies, "", nil)
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusNoContent {
		t.Fatalf("alice revoke on Pod C: status=%d, want 204", revResp.StatusCode)
	}
	if _, _, err := podA.Devices.AuthenticateToken(context.Background(), rotBody.AccessToken); err == nil {
		t.Fatal("revoked device token still accepted on Pod A")
	}
	revRot := doJSON(http.MethodPost, urlA+"/v1/auth/cli/token/rotate", "", nil, rotBody.AccessToken, nil)
	revRot.Body.Close()
	if revRot.StatusCode != http.StatusUnauthorized {
		t.Fatalf("rotating revoked token: status=%d, want 401", revRot.StatusCode)
	}

	// 9. Multi-pod peer auth replay protection backed by shared MariaDB.
	signer := peerauth.Signer{PodID: "pod-a", Secret: []byte(peerSecret)}
	verifierA := peerauth.Verifier{Secret: []byte(peerSecret), Nonces: peerauth.MySQLNonceStore{DB: podA.DB}, RequirePrivate: true}
	verifierC := peerauth.Verifier{Secret: []byte(peerSecret), Nonces: peerauth.MySQLNonceStore{DB: podC.DB}, RequirePrivate: true}
	peerBody := []byte(`{"target":"conn-1"}`)
	peerReq, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1/internal/peer/call", bytes.NewReader(peerBody))
	peerReq.RemoteAddr = "127.0.0.1:50000"
	if err := signer.Sign(peerReq, peerBody); err != nil {
		t.Fatalf("peer Sign: %v", err)
	}
	if _, err := verifierA.VerifyRequest(peerReq); err != nil {
		t.Fatalf("peer VerifyRequest on Pod A: %v", err)
	}
	peerReplay := peerReq.Clone(context.Background())
	peerReplay.Body = io.NopCloser(bytes.NewReader(peerBody))
	if _, err := verifierC.VerifyRequest(peerReplay); err != peerauth.ErrReplay {
		t.Fatalf("peer replay on Pod C got %v, want ErrReplay", err)
	}

	// 10. Structured request logs never contain raw device tokens.
	if strings.Contains(logsA.String(), aliceToken) || strings.Contains(logsA.String(), rotBody.AccessToken) {
		t.Fatal("structured request logs leaked raw device token!")
	}
}
