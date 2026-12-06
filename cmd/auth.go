package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

const defaultServer = "https://lma-api.darlinggoose.com"

type profileConfig struct {
	Version                  int    `yaml:"version"`
	ActiveProfile            string `yaml:"active_profile"`
	AllowRemotePluginInstall bool   `yaml:"allow_remote_plugin_install,omitempty"`
	AllowRemotePluginEdit    *bool  `yaml:"allow_remote_plugin_edit,omitempty"`
	AllowRemoteConfigEdit    bool   `yaml:"allow_remote_config_edit,omitempty"`
	MaxRAMPercent            int    `yaml:"max_ram_percent,omitempty"`
	MaxVRAMPercent           int    `yaml:"max_vram_percent,omitempty"`
	Profiles                 map[string]struct {
		ServerURL string `yaml:"server_url"`
	} `yaml:"profiles"`
}

type deviceCredential struct {
	ServerURL   string `json:"server_url"`
	ConnectorID string `json:"connector_id"`
	AccessToken string `json:"access_token"`
	ExpiresAt   string `json:"expires_at,omitempty"`
}
type credentialFile struct {
	Profiles map[string]deviceCredential `json:"profiles"`
}

func configFiles() (string, string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(dir, "lma", "config.yaml"), filepath.Join(dir, "lma", "credentials.json"), nil
}

func loadProfiles(path string) (profileConfig, error) {
	cfg := profileConfig{Version: 1, ActiveProfile: "default", Profiles: map[string]struct {
		ServerURL string `yaml:"server_url"`
	}{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]struct {
			ServerURL string `yaml:"server_url"`
		}{}
	}
	return cfg, nil
}

func loadCredentials(path string) (credentialFile, error) {
	creds := credentialFile{Profiles: map[string]deviceCredential{}}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return creds, nil
	}
	if err != nil {
		return creds, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return creds, errors.New("credentials file must be a regular user-only file")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return creds, err
	}
	if err := json.Unmarshal(b, &creds); err != nil {
		return creds, err
	}
	if creds.Profiles == nil {
		creds.Profiles = map[string]deviceCredential{}
	}
	return creds, nil
}

func atomicPrivateFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return errors.New("destination must be a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".lma-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func normalizeServer(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("server must be an HTTPS API base URL without query or credentials")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return "", errors.New("server requires HTTPS except for loopback development")
	}
	if u.Path != "" && u.Path != "/api" {
		return "", errors.New("server API base must be the root origin or end in /api")
	}
	return u.String(), nil
}

func randomAuthString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func newAuthCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "auth", Short: "Manage browser-approved CLI sign-in"}
	var server, profile string
	var noBrowser, deviceFlow bool
	login := &cobra.Command{
		Use: "login", Short: "Approve this CLI in a browser and save its device token",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deviceFlow {
				return loginDeviceRFC8628(cmd, server, profile)
			}
			return loginCLI(cmd, server, profile, noBrowser)
		},
	}
	login.Flags().StringVar(&server, "server", "", "API base URL (overrides LMA_SERVER_URL, profile config, and default https://lma-api.darlinggoose.com)")
	login.Flags().StringVar(&profile, "profile", "", "local profile name (defaults to active_profile or 'default')")
	login.Flags().BoolVar(&noBrowser, "no-browser", false, "print the authorization URL without opening a browser")
	login.Flags().BoolVar(&deviceFlow, "device", false, "use headless RFC 8628 device authorization (no browser or loopback port required)")
	cmd.AddCommand(login)
	var logoutProfile string
	logout := &cobra.Command{Use: "logout", Short: "Revoke this device token and remove its local credential", RunE: func(cmd *cobra.Command, _ []string) error {
		cfgPath, path, err := configFiles()
		if err != nil {
			return err
		}
		cfg, err := loadProfiles(cfgPath)
		if err != nil {
			return err
		}
		targetProfile := strings.TrimSpace(logoutProfile)
		if targetProfile == "" {
			targetProfile = strings.TrimSpace(cfg.ActiveProfile)
		}
		if targetProfile == "" {
			targetProfile = "default"
		}
		creds, err := loadCredentials(path)
		if err != nil {
			return err
		}
		entry, ok := creds.Profiles[targetProfile]
		if !ok {
			return fmt.Errorf("profile %q has no credential", targetProfile)
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, entry.ServerURL+"/v1/auth/cli/token", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+entry.AccessToken)
		client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("revoke remote token: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			return fmt.Errorf("remote revocation failed: HTTP %d", resp.StatusCode)
		}
		delete(creds.Profiles, targetProfile)
		data, err := json.MarshalIndent(creds, "", "  ")
		if err != nil {
			return err
		}
		if err := atomicPrivateFile(path, append(data, '\n')); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Revoked profile %s.\n", targetProfile)
		return nil
	}}
	logout.Flags().StringVar(&logoutProfile, "profile", "", "local profile name (defaults to active_profile)")
	cmd.AddCommand(logout)
	var statusProfile string
	status := &cobra.Command{Use: "status", Short: "Show the configured device without revealing its token", RunE: func(cmd *cobra.Command, _ []string) error {
		cfgPath, path, err := configFiles()
		if err != nil {
			return err
		}
		cfg, err := loadProfiles(cfgPath)
		if err != nil {
			return err
		}
		targetProfile := strings.TrimSpace(statusProfile)
		if targetProfile == "" {
			targetProfile = strings.TrimSpace(cfg.ActiveProfile)
		}
		if targetProfile == "" {
			targetProfile = "default"
		}
		creds, err := loadCredentials(path)
		if err != nil {
			return err
		}
		entry, ok := creds.Profiles[targetProfile]
		if !ok {
			fmt.Fprintf(cmd.OutOrStdout(), "Profile %s is not signed in.\n", targetProfile)
			return nil
		}
		if entry.ExpiresAt != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "Profile %s: device %s at %s (expires %s)\n", targetProfile, entry.ConnectorID, entry.ServerURL, entry.ExpiresAt)
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "Profile %s: device %s at %s\n", targetProfile, entry.ConnectorID, entry.ServerURL)
		}
		return nil
	}}
	status.Flags().StringVar(&statusProfile, "profile", "", "local profile name (defaults to active_profile)")
	cmd.AddCommand(status)
	return cmd
}

func loginDeviceRFC8628(cmd *cobra.Command, serverFlag, profileFlag string) error {
	cfgPath, credPath, err := configFiles()
	if err != nil {
		return err
	}
	profiles, err := loadProfiles(cfgPath)
	if err != nil {
		return err
	}
	serverURL, targetProfile, err := resolveServerURL(serverFlag, os.Getenv("LMA_SERVER_URL"), profileFlag, profiles)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "headless-connector"
	}
	reqBody, _ := json.Marshal(map[string]any{
		"device_name":  host,
		"capabilities": []string{"ollama"},
	})
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Post(strings.TrimRight(serverURL, "/")+"/v1/auth/device/authorize", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("start device authorization: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("device authorize failed (%d)", resp.StatusCode)
	}
	var start struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&start); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Open %s on any signed-in device and enter code: %s\n", start.VerificationURI, start.UserCode)
	interval := time.Duration(start.Interval) * time.Second
	if interval < time.Second {
		interval = 2 * time.Second
	}
	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		case <-time.After(interval):
		}
		pollBody, _ := json.Marshal(map[string]string{
			"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
			"device_code": start.DeviceCode,
		})
		pResp, err := client.Post(strings.TrimRight(serverURL, "/")+"/v1/auth/device/token", "application/json", bytes.NewReader(pollBody))
		if err != nil {
			continue
		}
		var payload struct {
			AccessToken string `json:"access_token"`
			ConnectorID string `json:"connector_id"`
			ExpiresAt   string `json:"expires_at"`
			Error       string `json:"error"`
		}
		_ = json.NewDecoder(pResp.Body).Decode(&payload)
		_ = pResp.Body.Close()
		if pResp.StatusCode == http.StatusOK && payload.AccessToken != "" {
			creds, err := loadCredentials(credPath)
			if err != nil {
				return err
			}
			creds.Profiles[targetProfile] = deviceCredential{
				ServerURL:   serverURL,
				ConnectorID: payload.ConnectorID,
				AccessToken: payload.AccessToken,
				ExpiresAt:   payload.ExpiresAt,
			}
			credBytes, _ := json.MarshalIndent(creds, "", "  ")
			if err := atomicPrivateFile(credPath, credBytes); err != nil {
				return err
			}
			profiles.ActiveProfile = targetProfile
			profiles.Profiles[targetProfile] = struct {
				ServerURL string `yaml:"server_url"`
			}{ServerURL: serverURL}
			profBytes, _ := yaml.Marshal(profiles)
			if err := atomicPrivateFile(cfgPath, profBytes); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Headless connector enrolled (profile=%s, connector_id=%s).\n", targetProfile, payload.ConnectorID)
			return nil
		}
		switch payload.Error {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += time.Second
		case "access_denied":
			return errors.New("device authorization was denied by owner")
		case "expired_token":
			return errors.New("device authorization code expired")
		}
	}
	return errors.New("device authorization timed out")
}

func loginCLI(cmd *cobra.Command, selectedServer, profile string, noBrowser bool) error {
	if strings.ContainsAny(profile, "/\\\x00") {
		return errors.New("invalid profile")
	}
	configPath, credentialPath, err := configFiles()
	if err != nil {
		return err
	}
	cfg, err := loadProfiles(configPath)
	if err != nil {
		return fmt.Errorf("read profile config: %w", err)
	}
	base, effectiveProfile, err := resolveServerURL(selectedServer, os.Getenv("LMA_SERVER_URL"), profile, cfg)
	if err != nil {
		return err
	}
	profile = effectiveProfile
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("start callback: %w", err)
	}
	defer listener.Close()
	redirect := "http://" + listener.Addr().String() + "/callback"
	verifier, err := randomAuthString()
	if err != nil {
		return err
	}
	state, err := randomAuthString()
	if err != nil {
		return err
	}
	hash := sha256.Sum256([]byte(verifier))
	u, _ := url.Parse(base + "/v1/auth/cli/authorize")
	q := u.Query()
	q.Set("client_id", "lma-cli")
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(hash[:]))
	q.Set("state", state)
	q.Set("redirect_uri", redirect)
	u.RawQuery = q.Encode()
	type result struct {
		code string
		err  error
	}
	resultCh := make(chan result, 1)
	callback := &http.Server{ReadHeaderTimeout: 5 * time.Second}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("state")), []byte(state)) != 1 {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}
		if e := r.URL.Query().Get("error"); e != "" {
			select {
			case resultCh <- result{err: fmt.Errorf("authorization denied: %s", e)}:
			default:
			}
			_, _ = io.WriteString(w, "Authorization denied. You can close this tab.")
			return
		}
		code := r.URL.Query().Get("code")
		if len(code) != 43 {
			http.Error(w, "invalid authorization code", http.StatusBadRequest)
			return
		}
		select {
		case resultCh <- result{code: code}:
		default:
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Device Approved — Local Model Anywhere</title>
<style>
  :root { --bg:#f3f5f4; --surface:#fbfcfb; --border:rgba(27,32,34,.14); --text:#1b2022; --muted:#515d5a; --primary:#2d6a57; --muted-bg:#e8ecea; }
  @media (prefers-color-scheme: dark) {
    :root { --bg:#151719; --surface:#202428; --border:rgba(231,233,231,.14); --text:#e7e9e7; --muted:#a8b1b0; --primary:#8ac6ac; --muted-bg:#1a1d20; }
  }
  * { box-sizing:border-box; }
  body { margin:0; min-height:100vh; display:flex; align-items:center; justify-content:center; padding:1.25rem; background:var(--bg); color:var(--text); font-family:ui-sans-serif,system-ui,-apple-system,sans-serif; }
  .card { width:100%; max-width:24rem; background:var(--surface); border:1px solid var(--border); border-radius:0.9rem; padding:1.75rem; text-align:center; }
  .badge { display:inline-block; font-size:0.75rem; font-weight:600; color:var(--primary); background:var(--muted-bg); padding:0.25rem 0.65rem; border-radius:999px; margin-bottom:0.85rem; }
  h1 { margin:0 0 0.5rem; font-size:1.25rem; }
  p { margin:0; font-size:0.9rem; color:var(--muted); }
</style>
</head>
<body>
  <main class="card">
    <div class="badge">Local Model Anywhere · CLI</div>
    <h1>Approval received</h1>
    <p>Your CLI is signed in. You can close this tab and return to your terminal.</p>
  </main>
  <script>setTimeout(function(){ window.close(); }, 600);</script>
</body>
</html>`)
	})
	callback.Handler = mux
	go func() { _ = callback.Serve(listener) }()
	fmt.Fprintf(cmd.OutOrStdout(), "Open this URL to approve the CLI:\n%s\n", u.String())
	if !noBrowser {
		_ = openBrowser(u.String())
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
	defer cancel()
	var received result
	select {
	case received = <-resultCh:
	case <-ctx.Done():
		return fmt.Errorf("authorization timed out or canceled: %w", ctx.Err())
	}
	shutdownCtx, stop := context.WithTimeout(context.Background(), time.Second)
	_ = callback.Shutdown(shutdownCtx)
	stop()
	if received.err != nil {
		return received.err
	}
	payload, _ := json.Marshal(map[string]string{"code": received.code, "code_verifier": verifier, "redirect_uri": redirect})
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/auth/cli/token", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("exchange authorization code: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("token exchange failed: HTTP %d", resp.StatusCode)
	}
	var token struct {
		AccessToken string `json:"access_token"`
		ConnectorID string `json:"connector_id"`
		TokenType   string `json:"token_type"`
		ExpiresAt   string `json:"expires_at"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&token); err != nil {
		return fmt.Errorf("decode token exchange: %w", err)
	}
	if len(token.AccessToken) != 43 || token.TokenType != "Bearer" {
		return errors.New("invalid token exchange response")
	}
	if _, err := uuid.Parse(token.ConnectorID); err != nil {
		return errors.New("invalid connector ID in response")
	}
	creds, err := loadCredentials(credentialPath)
	if err != nil {
		return fmt.Errorf("read credentials: %w", err)
	}
	creds.Profiles[profile] = deviceCredential{
		ServerURL:   base,
		ConnectorID: token.ConnectorID,
		AccessToken: token.AccessToken,
		ExpiresAt:   token.ExpiresAt,
	}
	data, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicPrivateFile(credentialPath, append(data, '\n')); err != nil {
		return fmt.Errorf("save credentials: %w", err)
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]struct {
			ServerURL string `yaml:"server_url"`
		}{}
	}
	cfg.Profiles[profile] = struct {
		ServerURL string `yaml:"server_url"`
	}{ServerURL: base}
	cfg.ActiveProfile = profile
	profileData, err := yaml.Marshal(cfg)
	if err == nil {
		err = atomicPrivateFile(configPath, profileData)
	}
	if err != nil {
		return fmt.Errorf("save profile config after credential: %w", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Signed in as device %s on profile %s.\n", token.ConnectorID, profile)
	return nil
}

func openBrowser(target string) error {
	var args []string
	switch runtime.GOOS {
	case "darwin":
		args = []string{"open", target}
	case "windows":
		args = []string{"rundll32", "url.dll,FileProtocolHandler", target}
	default:
		args = []string{"xdg-open", target}
	}
	return exec.Command(args[0], args[1:]...).Start()
}
