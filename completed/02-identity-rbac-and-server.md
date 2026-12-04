# 02 — mserve server, credentials, and RBAC

Depends on: 01.

Build the Go API around `mserve`, `credentials`, and `rbac`, using `jpn-learning/cmd/serve.go` as a wiring example. Provide LMA-specific roles and policies rather than importing classroom roles.

## Deliverables

- `lma serve` with externalized config, database migrations, health/readiness, metrics, structured logs, and OpenAPI generation.
- Browser login/session flow and CLI browser PKCE flow, including short-lived authorization codes, hashed device tokens, revocation, expiry/rotation policy, and secure local token storage. Persist CLI credentials only after the browser approves the device and the PKCE code exchange succeeds; a denied, expired, or failed exchange must leave no newly usable credential.
- Make the public site origin and API base deployment configuration, including redirects, cookie domain, OAuth/WebAuthn origin, CORS, and Nuxt API upstream. Support `https://lma.darlinggoose.com` as a packaged default while allowing a self-hosted operator to set their own public URL without code changes.
- RBAC for account/workspace administration, device registration, model use/management, MCP registration, tool use, file read/write/delete/execute/audit, and platform audit reading. Deny access when no grant exists.
- Keep connector ownership, recipient share grants, and external app grants as separate authorization layers. Add actions for share management and app registration/authorization, and a distinct app principal; a CLI device token must never stand in for a user or app token.
- Origin, CSRF, TLS/proxy, and internal peer authentication rules for both HTTP and WebSocket endpoints; no raw tokens in logs or API responses.

## Acceptance

- Unit/integration tests show a user's session and device token cannot read another user's devices, models, chats, tools, or workspace.
- Revoking a connector prevents reconnect and new calls; API pod restart does not erase grants or device identity.
- Local development instructions start a server and complete browser plus CLI sign-in.
- Browser sign-in, consent, and CLI token exchange work on both the default site and a distinct self-hosted origin; tests reject mismatched redirect/PKCE state and prove a rejected consent stores no credential.

## Progress (2026-12-04)

- Implemented Viper-backed server configuration, canonical public URL validation, MySQL setup for `credentials` and `rbac`, credential browser login endpoints, process/readiness checks, and mserve OpenAPI generation.
- Implemented MySQL-backed browser consent requests, single-use PKCE codes, hashed expiring device tokens, own-device listing, and revocation. Added `lma auth login/status/logout` with a loopback callback, state check, profile URL, and private atomic credential writes.
- Added a temporary browser sign-in and consent page. `go test ./...`, `go vet ./...`, and scaffold checks pass.
- Remaining: live MariaDB and browser end-to-end tests on both origins; multi-pod replay/restart tests; LMA-specific RBAC grants on actual protected routes; durable TOTP challenges; session/key rotation; metrics and structured request logs; proxy/TLS and WebSocket security checks. Published mserve v0.0.43 binds HTTP on all interfaces and does not offer graceful HTTP shutdown. Keep this task in `tasks/` until those acceptance items pass.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/authz/policy.go`, `internal/authz/rbac.go`, `internal/authz/policy_test.go`: LMA RBAC actions (including share management and app registration/authorization), distinct `BrowserPrincipal` / `ConnectorPrincipal` / `AppPrincipal`, separate connector ownership / recipient share / external app / workspace & platform RBAC authorization layers, `*rbac.Manager` adapter (`RBACGrantChecker`), idempotent LMA role/permission seeding (`SeedRBAC`), and `GrantRole`.
- `internal/peerauth/peerauth.go`, `internal/peerauth/peerauth_test.go`: HMAC-SHA256 internal peer request signing and verification with private-network enforcement, clock-skew bounds, and MySQL-backed cross-pod nonce replay protection (`lma_peer_nonces`).
- `internal/apiserver/totp.go`, `internal/apiserver/browser_login.go`: Durable MySQL-backed TOTP login challenges (`lma_totp_challenges`) working across API pods and supported in both `/user/login` + `/user/login/totp` and the browser sign-in flow.
- `internal/apiserver/audit.go`, `internal/apiserver/observability.go`, `internal/apiserver/server.go`, `cmd/serve.go`: Deterministic rotating session key ring (`session.NewRotatingKeyRing`), structured JSON request logging without raw tokens/cookies/query secrets, Prometheus-text `/metrics`, MySQL-backed audit log (`lma_audit_events`) exposed at RBAC-protected `GET /v1/audit`, WebSocket and HTTP `originGuard`, and `peer-secret` configuration.
- `internal/deviceauth/device.go`, `cmd/auth_test.go`: `authz.Policy` enforcement on `/v1/devices` and `/v1/auth/cli/authorize`, rotating keyring session verification, bearer-token rejection on browser endpoints, device token rotation (`POST /v1/auth/cli/token/rotate`), and CLI tests proving denied consent and state mismatch store no credential.
- `internal/apiserver/integration_test.go`, `docs/DEVELOPMENT.md`, `configs/server.example.yaml`: Live MariaDB multi-pod integration test covering both default (`https://lma.darlinggoose.com`) and self-hosted (`https://selfhosted.example`) origins, cross-user isolation, RBAC enforcement on `/v1/audit`, durable TOTP across pods, token rotation/revocation across pods, and shared-DB peer replay rejection. Note: published `mserve` v0.0.43 still binds `:port` without graceful HTTP listener shutdown; that upstream limitation remains documented.

### Verification
- `go test -count=1 ./...` — passed (`cmd`, `internal/apiserver` including live MariaDB multi-pod integration test, `internal/authz`, `internal/deviceauth`, `internal/peerauth`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
