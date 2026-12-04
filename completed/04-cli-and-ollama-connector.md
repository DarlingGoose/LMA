# 04 — Cobra/Viper CLI and local Ollama connector

Depends on: 02, 03.

Turn the existing `lma` Cobra scaffold into the open source connector. Follow `jpn-learning/cmd/isshoben-ollama/main.go`, `pkg/ollamatunnel/auth.go`, and `pkg/ollamatunnel/agent.go` for browser sign-in, outbound WebSocket, yamux, heartbeat, and model inventory.

## Deliverables

- Commands: `lma auth login|status|logout`, `lma ollama connect|status`, `lma version`; Viper flags, config file, and environment overrides with documented precedence. Use a reusable, isolated Viper instance per command tree so the later `lma files` config can use `--config` and the same precedence without leaking settings between commands.
- Use `https://lma.darlinggoose.com/api` only as the default API base. `--server`, `LMA_SERVER_URL`, and a named profile in `${XDG_CONFIG_HOME:-~/.config}/lma/config.yaml` (with OS equivalents) override it. Derive all browser authorization, token, tunnel, and status URLs from the chosen base. Canonicalize and bind credentials to that origin; require HTTPS except explicit loopback development. Never silently send a token to a different server.
- After successful browser consent and PKCE exchange, atomically save the resulting server URL, user/device identity, token, and expiry under the selected profile in a protected credentials store such as `${XDG_CONFIG_HOME:-~/.config}/lma/credentials.json` with user-only permissions. Keep tokens **out of** `config.yaml` and `files.yaml`; optionally support an OS keychain later. `auth status` shows the active server/profile without printing the token, and `auth logout` removes that profile's credential. A failed or denied login leaves the previous valid profile intact and creates no new credential.
- Outbound reconnect with backoff and jitter, graceful shutdown, token refresh or re-login behavior, and readable status/error messages.
- Local Ollama discovery (`/api/tags`, version and running models), periodic capability heartbeat, owner-visible hardware summary, per-device concurrency limit, and streamed proxying of authorized Ollama requests. For model-pull preflight, report free bytes on Ollama's actual model-storage filesystem and available RAM/VRAM where the local platform can measure them; mark unavailable measurements unknown and never expose host paths or detailed hardware to shared users/apps.
- Bind the local Ollama target to loopback by default; validate configurable target URLs and restrict allowed Ollama paths/methods so the tunnel is not a general HTTP proxy.
- Cross-platform build and distribution automation for Linux, macOS, and Windows on supported architectures.

## Acceptance

- With a local Ollama instance, `lma auth login` followed by `lma ollama connect` shows the device and models in the server status API.
- An API call can stream a model response; disconnect/reconnect updates presence and does not leak the device token.
- A user can sign in to a self-hosted URL with `lma auth login --server https://example.com/api --profile home` and connect without repeating `--server`; the default site is used only when no override/profile exists. Tests verify flag/environment/profile/default precedence, credential file mode, origin binding, logout, and failed consent.
- `go test ./...` and cross-compilation targets pass; CLI help documents all commands and flags.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/connector/hardware.go`, `hardware_unix.go`, `hardware_windows.go`, `hardware_other.go`, `internal/tunnel/protocol.go`: Cross-platform owner-visible hardware and Ollama model-storage free-space preflight probe (`HardwareSummary`) without exposing host filesystem paths; unavailable measurements are marked unknown.
- `internal/connector/ollama.go`, `internal/connector/ollama_test.go`: Local Ollama discovery (`/api/version`, `/api/tags`, `/api/ps`), loopback-by-default `ValidateOllamaURL`, strict `ValidateOllamaEndpoint` path/method allowlist, and `OllamaAgent` with outbound WebSocket+yamux, exponential backoff + jitter reconnect, periodic capability heartbeats, bounded per-device concurrency, streamed proxying with cancellation, and clear re-login errors on revoked tokens.
- `cmd/viper.go`, `cmd/version.go`, `cmd/ollama.go`, `cmd/auth.go`, `cmd/root.go`, `internal/deviceauth/device.go`: Isolated Viper instances per command tree, documented `--server` > `LMA_SERVER_URL` > profile > default precedence, strict origin binding (`loadBoundCredential`), `expires_at` persistence in `0600` `credentials.json`, `lma version`, and `lma ollama connect|status`.
- `cmd/cli_test.go`, `internal/apiserver/ollama_connector_integration_test.go`: Unit and live two-pod MariaDB integration tests verifying precedence, origin binding, logout/status/help outputs, Ollama discovery, cross-pod streamed `/api/chat`, allowlist enforcement, disconnect/reconnect generation updates, and zero token leakage.
- `scripts/build-release.sh`, `.github/workflows/ci.yml`, `.github/workflows/release-cli.yml`: Cross-platform build and release automation for `linux`, `darwin`, and `windows` on `amd64` and `arm64` with `SHA256SUMS`.

### Verification
- `go test -count=1 ./...` — passed (`cmd`, `internal/apiserver`, `internal/authz`, `internal/connector`, `internal/deviceauth`, `internal/peerauth`, `internal/tunnel`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
- `OUT_DIR=/tmp/opencode/lma-dist VERSION=0.1.0-test sh scripts/build-release.sh` — passed for all 6 targets (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`, `windows/arm64`).
