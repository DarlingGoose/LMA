# 08 — Expose authorized remote tools to local MCP clients

Depends on: 02, 07.

Add `lma mcp serve` to make LMA a mediator for desktop editors and other local MCP clients. This command is an MCP **server** to the local app and an authenticated LMA API client upstream. It complements `lma mcp connect`, which publishes local MCP servers to LMA.

## Deliverables

- A documented local MCP transport and setup instructions for at least one desktop MCP client; prefer stdio for a client-launched gateway and support a loopback listener only when explicitly configured.
- Forward authorized remote tool discovery and calls to the LMA API, preserving schemas, structured results, errors, cancellation, and timeouts.
- Choose a signed-in server profile, account/workspace, and optional connector scope through CLI flags/config; prevent one local client from silently gaining a broader scope or sending its profile-bound token to another server.
- Avoid token output in child process logs and protect any loopback endpoint from other local users/processes as far as the chosen transport allows.

## Acceptance

- A real MCP client can launch `lma mcp serve`, discover a tool from a remote connector, invoke it, and receive a result.
- Logout/revocation immediately prevents new calls; server-side policy still applies when local clients provide stale schemas.
- The docs clearly distinguish publishing local tools from consuming remote tools.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/authz/policy.go`, `internal/authz/policy_test.go`: Added `GatewayPrincipal` restricted strictly to `mcp.read` and `mcp.call` on own connectors, explicitly shared connectors, and explicitly granted workspace scopes (preventing gateway tokens from managing grants, devices, connectors, audit logs, or non-MCP resources).
- `internal/mcp/service.go`, `internal/apiserver/server.go`: Enabled bearer-token authentication (`TokenAuth` via `deviceauth.Service.AuthenticateToken`) on MCP consumer routes (`GET /v1/mcp/servers`, `GET /v1/mcp/servers/{serverId}/tools`, `POST /v1/mcp/servers/{serverId}/tools/{toolName}/call`) while keeping all management routes strictly browser-session-only and preserving `originGuard` protection against browser CSRF.
- `internal/mcp/gateway.go`, `internal/mcp/gateway_test.go`: Implemented `mcp.Gateway` mediating MCP JSON-RPC 2.0 (`2025-03-26` / `2024-11-05`) over default stdio (`ServeStdio`) with concurrent `notifications/cancelled` propagation, schema/annotation/structured-result preservation, secret redaction, and explicit loopback-only Streamable HTTP (`ServeHTTP`, protected by constant-time `0600` bearer token, zero-Origin rejection, and loopback `Host` validation).
- `cmd/mcp.go`, `cmd/mcp_serve_test.go`: Added `lma mcp serve` with isolated Viper config, profile-bound server origin verification (`loadBoundCredential`), immutable `--scope` / `--workspace` / `--connector` scoping, `--transport stdio|http`, `--listen`, `--local-token-file`, and `--timeout`, never logging upstream or local bearer tokens.
- `internal/apiserver/mcp_gateway_integration_test.go`: Live two-pod MariaDB end-to-end integration test launching the stdio MCP gateway with a real MCP client (`mcp.NewClient`), verifying cross-pod remote tool discovery & structured invocation, server-side schema validation & policy enforcement against cached local clients, least-privilege blocking on browser routes, and immediate failure after logout/token revocation (`DELETE /v1/auth/cli/token`).
- `docs/MCP_GATEWAY.md`, `README.md`: Documented `lma mcp serve` vs `lma mcp connect` (consuming remote tools vs publishing local tools), Claude Desktop and Cursor stdio setup, scoping flags, optional loopback HTTP hardening, and immediate revocation.

### Verification
- `go test -count=1 ./...` — passed (`cmd`, `internal/apiserver`, `internal/authz`, `internal/connector`, `internal/deviceauth`, `internal/mcp`, `internal/models`, `internal/peerauth`, `internal/tunnel`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
