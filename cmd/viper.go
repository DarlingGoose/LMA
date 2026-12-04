package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

// newIsolatedViper creates an independent Viper instance per command tree so
// flags, config files, and environment overrides never leak between commands.
func newIsolatedViper() *viper.Viper {
	v := viper.New()
	v.SetEnvPrefix("LMA")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()
	return v
}

// resolveServerURL applies the documented CLI precedence:
// 1. Explicit --server flag
// 2. LMA_SERVER_URL environment variable
// 3. Selected profile in config.yaml (falling back to active_profile / default)
// 4. Built-in default https://lma.darlinggoose.com/api
func resolveServerURL(flagServer, envServer, profile string, cfg profileConfig) (canonicalURL, effectiveProfile string, err error) {
	effectiveProfile = strings.TrimSpace(profile)
	if effectiveProfile == "" {
		effectiveProfile = strings.TrimSpace(cfg.ActiveProfile)
	}
	if effectiveProfile == "" {
		effectiveProfile = "default"
	}

	raw := strings.TrimSpace(flagServer)
	if raw == "" {
		raw = strings.TrimSpace(envServer)
	}
	if raw == "" {
		if p, ok := cfg.Profiles[effectiveProfile]; ok && strings.TrimSpace(p.ServerURL) != "" {
			raw = strings.TrimSpace(p.ServerURL)
		}
	}
	if raw == "" {
		raw = defaultServer
	}
	canonical, err := normalizeServer(raw)
	if err != nil {
		return "", effectiveProfile, err
	}
	return canonical, effectiveProfile, nil
}

// loadBoundCredential returns the saved credential for profile and verifies
// that its bound ServerURL matches expectedServer so a token is never silently
// sent to a different origin.
func loadBoundCredential(credPath, profile, expectedServer string) (deviceCredential, error) {
	creds, err := loadCredentials(credPath)
	if err != nil {
		return deviceCredential{}, fmt.Errorf("read credentials: %w", err)
	}
	entry, ok := creds.Profiles[profile]
	if !ok || entry.AccessToken == "" {
		return deviceCredential{}, fmt.Errorf("profile %q is not signed in; run 'lma auth login --profile %s'", profile, profile)
	}
	bound, err := normalizeServer(entry.ServerURL)
	if err != nil {
		return deviceCredential{}, fmt.Errorf("stored credential has invalid server URL: %w", err)
	}
	if !strings.EqualFold(bound, expectedServer) {
		return deviceCredential{}, fmt.Errorf(
			"credential for profile %q is bound to %s, refusing to send token to %s (use a matching --profile or run 'lma auth login --server %s --profile %s')",
			profile, bound, expectedServer, expectedServer, profile,
		)
	}
	return entry, nil
}
