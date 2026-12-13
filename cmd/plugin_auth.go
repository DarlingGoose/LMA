package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/mcp"
	"github.com/DarlingGoose/lma/internal/pluginoauth"
	"github.com/DarlingGoose/lma/internal/plugins"
	"github.com/spf13/cobra"
)

func newPluginAuthCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage per-user OAuth2 logins for plugins and MCP servers (stored in local `lma data`)",
		Long:  "Sign in, inspect, or disconnect OAuth2 credentials for plugins and MCP servers. Credentials are stored encrypted in your local `lma data` store (~/.config/lma/data.yaml) for offline/local use.",
	}
	cmd.AddCommand(
		newPluginAuthLoginCommand(),
		newPluginAuthStatusCommand(),
		newPluginAuthLogoutCommand(),
	)
	return cmd
}

func openLocalDataStoreFromFlag(dataCfgFlag string) (*datastore.LocalStore, error) {
	resolved, err := resolveDataConfigPath(dataCfgFlag)
	if err != nil {
		return nil, err
	}
	cfg, err := datastore.LoadConfig(resolved)
	if err != nil {
		return nil, fmt.Errorf("load local data config (%s): %w (run `lma data setup` first)", resolved, err)
	}
	key, err := datastore.LoadKeyFromConfig(cfg)
	if err != nil {
		return nil, err
	}
	return datastore.OpenLocalStore(cfg.StorageDir, key)
}

func lookupLocalAuthConfig(id, pluginsDir, mcpCfgPath string) (provider, credentialKey, authURL, tokenURL, resourceURL, clientID, clientSecret string, scopes []string) {
	if pluginsDir != "" {
		res := plugins.LoadDir(pluginsDir, nil)
		for _, p := range res.Plugins {
			if strings.EqualFold(p.ID, id) && p.Auth != nil {
				provider = p.Auth.Provider
				credentialKey = p.Auth.CredentialKey
				if provider == "" {
					provider = p.ID
				}
				authURL = p.Auth.AuthURL
				tokenURL = p.Auth.TokenURL
				resourceURL = p.Auth.ResourceURL
				if resourceURL == "" {
					resourceURL = p.URL
					if p.Kind == "http" {
						resourceURL = p.BaseURL
					}
				}
				clientID = p.Auth.ClientID
				clientSecret = p.Auth.ClientSecret
				scopes = append([]string(nil), p.Auth.Scopes...)
				return
			}
		}
	}
	if mcpCfgPath != "" {
		if cfg, err := mcp.LoadConfig(mcpCfgPath); err == nil {
			for _, s := range cfg.Servers {
				if strings.EqualFold(s.ID, id) && s.Auth != nil {
					provider = s.Auth.Provider
					credentialKey = s.Auth.CredentialKey
					if provider == "" {
						provider = s.ID
					}
					authURL = s.Auth.AuthURL
					tokenURL = s.Auth.TokenURL
					resourceURL = s.Auth.ResourceURL
					if resourceURL == "" {
						resourceURL = s.URL
					}
					clientID = s.Auth.ClientID
					clientSecret = s.Auth.ClientSecret
					scopes = append([]string(nil), s.Auth.Scopes...)
					return
				}
			}
		}
	}
	return id, "", "", "", "", "", "", nil
}

func newPluginAuthLoginCommand() *cobra.Command {
	var (
		dataCfgFlag  string
		pluginsDir   string
		mcpCfgFlag   string
		providerFlag string
		authURL      string
		tokenURL     string
		resourceURL  string
		clientID     string
		clientSecret string
		scopesFlag   []string
		timeout      time.Duration
	)
	cmd := &cobra.Command{
		Use:   "login <plugin-or-server-id>",
		Short: "Sign in to a plugin or MCP server via OAuth 2.1 + PKCE and save tokens in `lma data`",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			if pluginsDir == "" {
				pluginsDir, _ = plugins.DefaultPluginsDir()
			}
			if mcpCfgFlag == "" {
				mcpCfgFlag, _ = defaultMCPConfigPath()
			}

			prov, configuredKey, aURL, tURL, rURL, cID, cSec, sc := lookupLocalAuthConfig(id, pluginsDir, mcpCfgFlag)
			if providerFlag != "" {
				prov = providerFlag
			}
			if authURL != "" {
				aURL = authURL
			}
			if tokenURL != "" {
				tURL = tokenURL
			}
			if resourceURL != "" {
				rURL = resourceURL
			}
			if clientID != "" {
				cID = clientID
			}
			if clientSecret != "" {
				cSec = clientSecret
			}
			if len(scopesFlag) > 0 {
				sc = scopesFlag
			}

			if (aURL == "" || tURL == "") && rURL != "" {
				meta, err := pluginoauth.DiscoverMetadata(cmd.Context(), nil, rURL)
				if err != nil {
					return fmt.Errorf("oauth2 discovery failed: %w", err)
				}
				if aURL == "" {
					aURL = meta.AuthorizationEndpoint
				}
				if tURL == "" {
					tURL = meta.TokenEndpoint
				}
				if len(sc) == 0 && len(meta.ScopesSupported) > 0 {
					sc = meta.ScopesSupported
				}
			}
			if aURL == "" || tURL == "" {
				return errors.New("auth-url and token-url (or a discoverable resource-url) are required")
			}

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return fmt.Errorf("listen loopback callback: %w", err)
			}
			defer ln.Close()
			redirectURI := fmt.Sprintf("http://%s/callback", ln.Addr().String())

			verifier, challenge, err := pluginoauth.GeneratePKCE()
			if err != nil {
				return err
			}
			state, err := pluginoauth.RandomToken(24)
			if err != nil {
				return err
			}
			authorizeURL, err := pluginoauth.BuildAuthorizeURL(aURL, cID, redirectURI, state, challenge, sc, rURL)
			if err != nil {
				return err
			}

			type cbResult struct {
				code string
				err  error
			}
			ch := make(chan cbResult, 1)
			mux := http.NewServeMux()
			mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
				if e := r.URL.Query().Get("error"); e != "" {
					http.Error(w, "OAuth authorization denied: "+e, http.StatusBadRequest)
					select {
					case ch <- cbResult{err: fmt.Errorf("oauth authorization denied: %s", e)}:
					default:
					}
					return
				}
				if r.URL.Query().Get("state") != state {
					http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
					return
				}
				code := strings.TrimSpace(r.URL.Query().Get("code"))
				if code == "" {
					http.Error(w, "Missing authorization code", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = w.Write([]byte("Authentication complete. You can close this tab and return to LMA.\n"))
				select {
				case ch <- cbResult{code: code}:
				default:
				}
			})
			srv := &http.Server{Handler: mux}
			go func() { _ = srv.Serve(ln) }()
			defer func() {
				shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = srv.Shutdown(shutCtx)
			}()

			fmt.Fprintf(cmd.OutOrStdout(), "Open this URL in your browser to authorize %q:\n  %s\n", id, authorizeURL)

			waitCtx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			var res cbResult
			select {
			case res = <-ch:
			case <-waitCtx.Done():
				return fmt.Errorf("timed out waiting for OAuth callback: %w", waitCtx.Err())
			}
			if res.err != nil {
				return res.err
			}

			tr, err := pluginoauth.ExchangeCode(cmd.Context(), nil, tURL, cID, cSec, redirectURI, res.code, verifier, rURL)
			if err != nil {
				return fmt.Errorf("exchange oauth code: %w", err)
			}

			ls, err := openLocalDataStoreFromFlag(dataCfgFlag)
			if err != nil {
				return err
			}
			defer ls.Close()

			var exp *time.Time
			if tr.ExpiresIn > 0 {
				t := time.Now().UTC().Add(time.Duration(tr.ExpiresIn) * time.Second)
				exp = &t
			}
			if strings.TrimSpace(tr.Scope) != "" {
				sc = strings.Fields(tr.Scope)
			}
			intKey := configuredKey
			if intKey == "" {
				intKey = prov
			}
			if intKey == "" {
				intKey = id
			}
			saved, err := ls.UpsertOAuthCredential(cmd.Context(), datastore.OAuthCredential{
				UserID:         "local",
				IntegrationKey: intKey,
				Provider:       prov,
				AccessToken:    tr.AccessToken,
				RefreshToken:   tr.RefreshToken,
				TokenType:      tr.TokenType,
				Scopes:         sc,
				ExpiresAt:      exp,
				AuthURL:        aURL,
				TokenURL:       tURL,
				ClientID:       cID,
				ClientSecret:   cSec,
				ResourceURL:    rURL,
			}, 0)
			if err != nil {
				return fmt.Errorf("save oauth credential to local `lma data`: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved OAuth2 credential for %q in local `lma data` store (encrypted=%v).\n", saved.IntegrationKey, ls.Encrypted())
			return nil
		},
	}
	cmd.Flags().StringVar(&dataCfgFlag, "data-config", "", "path to local data.yaml (default ~/.config/lma/data.yaml)")
	cmd.Flags().StringVar(&pluginsDir, "dir", "", "override plugins directory")
	cmd.Flags().StringVar(&mcpCfgFlag, "mcp-config", "", "override mcp.yaml path")
	cmd.Flags().StringVar(&providerFlag, "provider", "", "override integration/provider key")
	cmd.Flags().StringVar(&authURL, "auth-url", "", "OAuth2 authorization endpoint URL")
	cmd.Flags().StringVar(&tokenURL, "token-url", "", "OAuth2 token endpoint URL")
	cmd.Flags().StringVar(&resourceURL, "resource-url", "", "MCP/resource URL for RFC 9728/8414 OAuth2 auto-discovery")
	cmd.Flags().StringVar(&clientID, "client-id", "", "OAuth2 client_id")
	cmd.Flags().StringVar(&clientSecret, "client-secret", "", "OAuth2 client_secret (optional for PKCE public clients)")
	cmd.Flags().StringSliceVar(&scopesFlag, "scope", nil, "OAuth2 scopes")
	cmd.Flags().DurationVar(&timeout, "timeout", 3*time.Minute, "maximum wait time for browser OAuth callback")
	return cmd
}

func newPluginAuthStatusCommand() *cobra.Command {
	var dataCfgFlag string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "List OAuth2 credentials saved in local `lma data` (tokens are never printed)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ls, err := openLocalDataStoreFromFlag(dataCfgFlag)
			if err != nil {
				return err
			}
			defer ls.Close()
			creds, err := ls.ListOAuthCredentials(cmd.Context(), "local")
			if err != nil {
				return err
			}
			if len(creds) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No OAuth2 credentials stored in local `lma data`.")
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Local `lma data` OAuth2 credentials (encrypted=%v):\n", ls.Encrypted())
			for _, c := range creds {
				sum := c.Summary()
				expStr := "no expiry"
				if sum.ExpiresAt != nil {
					expStr = "expires " + sum.ExpiresAt.Format(time.RFC3339)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "  - %-16s provider=%s refresh=%v (%s)\n", sum.IntegrationKey, sum.Provider, sum.HasRefreshToken, expStr)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dataCfgFlag, "data-config", "", "path to local data.yaml")
	return cmd
}

func newPluginAuthLogoutCommand() *cobra.Command {
	var dataCfgFlag string
	cmd := &cobra.Command{
		Use:   "logout <integration-key>",
		Short: "Remove a saved OAuth2 credential from local `lma data`",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := strings.TrimSpace(args[0])
			ls, err := openLocalDataStoreFromFlag(dataCfgFlag)
			if err != nil {
				return err
			}
			defer ls.Close()
			if err := ls.DeleteOAuthCredential(cmd.Context(), "local", key); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed OAuth2 credential %q from local `lma data`.\n", key)
			return nil
		},
	}
	cmd.Flags().StringVar(&dataCfgFlag, "data-config", "", "path to local data.yaml")
	return cmd
}
