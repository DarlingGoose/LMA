package cmd

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/DarlingGoose/lma/internal/apiserver"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newServeCommand() *cobra.Command {
	flags := viper.New()
	flags.SetEnvPrefix("LMA")
	flags.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	flags.AutomaticEnv()
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the LMA API server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if path := flags.GetString("config"); path != "" {
				flags.SetConfigFile(path)
				if err := flags.ReadInConfig(); err != nil {
					return fmt.Errorf("read server config: %w", err)
				}
			}
			origin, err := url.Parse(flags.GetString("public-url"))
			if err != nil {
				return fmt.Errorf("public-url: %w", err)
			}
			_, portString, err := net.SplitHostPort(flags.GetString("listen"))
			if err != nil {
				return fmt.Errorf("listen must be host:port: %w", err)
			}
			port, err := strconv.Atoi(portString)
			if err != nil || port < 1 || port > 65535 {
				return fmt.Errorf("invalid listen port %q", portString)
			}
			return apiserver.Run(cmd.Context(), apiserver.Config{
				Listen: flags.GetString("listen"), Port: port,
				PublicURL: origin, DSN: flags.GetString("db-dsn"),
				RBACDatabase:               flags.GetString("rbac-database"),
				OAuthDatabase:              flags.GetString("oauth-database"),
				SessionSecret:              flags.GetString("session-secret"),
				PeerSecret:                 flags.GetString("peer-secret"),
				PodID:                      flags.GetString("pod-id"),
				PeerURL:                    flags.GetString("peer-url"),
				RegistrationMode:           flags.GetString("registration-mode"),
				AllowedUsernames:           flags.GetStringSlice("allowed-usernames"),
				BootstrapAdminUsername:     flags.GetString("bootstrap-admin-username"),
				BootstrapAdminPassword:     flags.GetString("bootstrap-admin-password"),
				BootstrapAdminPasswordFile: flags.GetString("bootstrap-admin-password-file"),
				WorkEnabled:                flags.GetBool("work-enabled"),
			})
		},
	}
	configDefault := ""
	if dir, err := os.UserConfigDir(); err == nil {
		path := filepath.Join(dir, "lma", "server.yaml")
		if _, err := os.Stat(path); err == nil {
			configDefault = path
		}
	}
	cmd.Flags().String("config", configDefault, "server config YAML path")
	cmd.Flags().String("listen", "0.0.0.0:8079", "HTTP listener behind a TLS terminating proxy")
	cmd.Flags().String("public-url", "https://lma.darlinggoose.com", "browser-facing site origin")
	cmd.Flags().String("db-dsn", "", "MySQL DSN (prefer LMA_DB_DSN in production)")
	cmd.Flags().String("rbac-database", "lma_rbac", "MySQL database for RBAC")
	cmd.Flags().String("oauth-database", "lma_oauth", "MySQL database for OAuth")
	cmd.Flags().String("session-secret", "", "shared session signing secret (prefer LMA_SESSION_SECRET)")
	cmd.Flags().String("peer-secret", "", "shared internal peer HMAC secret (prefer LMA_PEER_SECRET)")
	cmd.Flags().String("pod-id", "", "unique replica/pod identifier (defaults to hostname + random suffix)")
	cmd.Flags().String("peer-url", "", "private internal HTTP base URL for peer pod forwarding")
	cmd.Flags().String("registration-mode", apiserver.DefaultRegistrationMode, "account registration mode: invite (default), allowlist, closed, or open")
	cmd.Flags().StringSlice("allowed-usernames", nil, "comma-separated usernames allowed to register when registration-mode=allowlist")
	cmd.Flags().String("bootstrap-admin-username", "", "optional initial platform admin username created on startup if missing")
	cmd.Flags().String("bootstrap-admin-password", "", "password for the bootstrap admin (prefer LMA_BOOTSTRAP_ADMIN_PASSWORD)")
	cmd.Flags().String("bootstrap-admin-password-file", "", "path to file containing the bootstrap admin password")
	cmd.Flags().Bool("work-enabled", true, "enable versioned Work workflow API endpoints")
	for _, key := range []string{
		"config", "listen", "public-url", "db-dsn", "rbac-database", "oauth-database",
		"session-secret", "peer-secret", "pod-id", "peer-url",
		"registration-mode", "allowed-usernames",
		"bootstrap-admin-username", "bootstrap-admin-password", "bootstrap-admin-password-file",
		"work-enabled",
	} {
		_ = flags.BindPFlag(key, cmd.Flags().Lookup(key))
	}
	return cmd
}
