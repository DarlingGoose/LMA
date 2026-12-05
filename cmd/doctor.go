package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/connector"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/opencode"
	"github.com/DarlingGoose/lma/internal/speech"
	"github.com/DarlingGoose/lma/internal/webmcp"
	"github.com/spf13/cobra"
)

func newDoctorCommand() *cobra.Command {
	var profileFlag, serverFlag, ollamaURL string
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check local LMA CLI credentials, server reachability, Ollama, and optional service configs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "=== LMA Doctor ===")

			pass := func(label, detail string) { fmt.Fprintf(out, "  [OK]   %-22s %s\n", label, detail) }
			warn := func(label, detail string) { fmt.Fprintf(out, "  [WARN] %-22s %s\n", label, detail) }
			fail := func(label, detail string) { fmt.Fprintf(out, "  [FAIL] %-22s %s\n", label, detail) }
			skip := func(label, detail string) { fmt.Fprintf(out, "  [----] %-22s %s\n", label, detail) }

			// 1. Server profile & credentials
			cfgPath, credPath, err := configFiles()
			if err != nil {
				fail("Config directory", err.Error())
				return nil
			}
			profiles, err := loadProfiles(cfgPath)
			if err != nil {
				fail("Profile config", err.Error())
				return nil
			}
			serverURL, profile, err := resolveServerURL(serverFlag, os.Getenv("LMA_SERVER_URL"), profileFlag, profiles)
			if err != nil {
				fail("Server profile", err.Error())
			} else {
				pass("Server profile", fmt.Sprintf("profile=%s server=%s (allow_remote_plugin_install=%v)", profile, serverURL, profiles.AllowRemotePluginInstall))
			}

			if serverURL != "" {
				cred, cerr := loadBoundCredential(credPath, profile, serverURL)
				if cerr != nil {
					fail("Device credential", fmt.Sprintf("%v (run 'lma auth login')", cerr))
				} else {
					expNote := "no expiry recorded"
					if cred.ExpiresAt != "" {
						expNote = "expires " + cred.ExpiresAt
					}
					pass("Device credential", fmt.Sprintf("connector=%s (%s)", cred.ConnectorID, expNote))
				}

				// 2. Server reachability (/healthz)
				cli := &http.Client{Timeout: 4 * time.Second}
				resp, herr := cli.Get(strings.TrimRight(serverURL, "/") + "/healthz")
				if herr != nil {
					fail("LMA server health", herr.Error())
				} else {
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						pass("LMA server health", fmt.Sprintf("HTTP %d", resp.StatusCode))
					} else {
						warn("LMA server health", fmt.Sprintf("HTTP %d (check --server URL)", resp.StatusCode))
					}
				}
			}

			// 3. Local Ollama reachability
			if strings.TrimSpace(ollamaURL) == "" {
				ollamaURL = connector.DefaultOllamaURL
			}
			olCli := &http.Client{Timeout: 3 * time.Second}
			if resp, oerr := olCli.Get(strings.TrimRight(ollamaURL, "/") + "/api/version"); oerr != nil {
				fail("Local Ollama", fmt.Sprintf("unreachable at %s (%v)", ollamaURL, oerr))
			} else {
				var ver struct {
					Version string `json:"version"`
				}
				_ = json.NewDecoder(resp.Body).Decode(&ver)
				_ = resp.Body.Close()
				modelCount := 0
				if tResp, terr := olCli.Get(strings.TrimRight(ollamaURL, "/") + "/api/tags"); terr == nil {
					var tags struct {
						Models []any `json:"models"`
					}
					_ = json.NewDecoder(tResp.Body).Decode(&tags)
					_ = tResp.Body.Close()
					modelCount = len(tags.Models)
				}
				pass("Local Ollama", fmt.Sprintf("v%s at %s (%d models installed)", ver.Version, ollamaURL, modelCount))
			}

			// 4. Optional local configs
			if p, err := files.DefaultConfigPath(); err == nil {
				if _, serr := os.Stat(p); serr == nil {
					if cfg, _, lerr := files.LoadEffectiveConfig(p, files.FlagOverrides{}, os.Getenv); lerr != nil {
						fail("Files config", lerr.Error())
					} else {
						pass("Files config", fmt.Sprintf("root=%s execute=%s", cfg.RootDir, cfg.ExecuteMode))
					}
				} else {
					skip("Files config", "not configured (optional: run 'lma files setup')")
				}
			}

			if p, err := datastore.DefaultConfigPath(); err == nil {
				if _, serr := os.Stat(p); serr == nil {
					if cfg, lerr := datastore.LoadConfig(p); lerr != nil {
						fail("Local data config", lerr.Error())
					} else {
						pass("Local data config", fmt.Sprintf("dir=%s encrypted=%v", cfg.StorageDir, cfg.Encryption.Enabled))
					}
				} else {
					skip("Local data config", "not configured (optional: run 'lma data setup')")
				}
			}

			if p, err := webmcp.DefaultConfigPath(); err == nil {
				if _, serr := os.Stat(p); serr == nil {
					if cfg, lerr := webmcp.LoadConfig(p); lerr != nil {
						fail("Web MCP config", lerr.Error())
					} else {
						pass("Web MCP config", fmt.Sprintf("enabled=%v mode=%s domains=%d", cfg.Enabled, cfg.Mode, len(cfg.AllowedDomains)))
					}
				} else {
					skip("Web MCP config", "not configured (optional: run 'lma web setup')")
				}
			}

			if p, err := opencode.DefaultConfigPath(); err == nil {
				if _, serr := os.Stat(p); serr == nil {
					if cfg, lerr := opencode.LoadConfig(p); lerr != nil {
						fail("OpenCode config", lerr.Error())
					} else {
						pass("OpenCode config", fmt.Sprintf("repo=%s execute=%s", cfg.RepoPath, cfg.ExecuteMode))
					}
				} else {
					skip("OpenCode config", "not configured (optional: run 'lma opencode setup')")
				}
			}

			if p, err := speech.DefaultConfigPath(); err == nil {
				if _, serr := os.Stat(p); serr == nil {
					if cfg, lerr := speech.LoadConfig(p); lerr != nil {
						fail("Speech config", lerr.Error())
					} else {
						pass("Speech config", fmt.Sprintf("enabled=%v stt=%v tts=%v", cfg.Enabled, cfg.STTEndpoint != "", cfg.TTSEndpoint != ""))
					}
				} else {
					skip("Speech config", "not configured (optional: run 'lma speech setup')")
				}
			}

			return nil
		},
	}
	cmd.Flags().StringVar(&profileFlag, "profile", "", "profile name to inspect")
	cmd.Flags().StringVar(&serverFlag, "server", "", "server URL override")
	cmd.Flags().StringVar(&ollamaURL, "ollama-url", connector.DefaultOllamaURL, "local Ollama URL to check")
	return cmd
}
