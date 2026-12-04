# 07 — Shared MCP registry, policy, and tool call API

Depends on: 02, 03, 06.

Store the advertised MCP server and tool catalog in the shared database so all API pods see the same capabilities. Treat tool definitions and responses from connectors as untrusted data.

## Deliverables

- User/workspace-scoped server registration and tool catalog, ownership, heartbeat, version/change detection, enable/disable, and deletion.
- Authorized `list tools` and `call tool` API with JSON schema validation, request IDs, idempotency policy, per-tool timeout/output limits, rate limits, and audit events.
- Routing of calls to a specific live connector and local MCP server, including peer-pod forwarding and cancellation.
- Tool approval policy for write or side-effectful operations; explicit user action for granting a tool to a chat or workspace.

## Acceptance

- Tool catalogs appear consistently on two pods, update after connector changes, and disappear or mark offline after expiry.
- User A cannot discover or call user B's tools. A revoked grant blocks new calls even if the connector remains online.
- Calls record who requested what, where it ran, outcome, and duration without recording credentials or sensitive result bodies by default.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/mcp/store.go`, `internal/tunnel/hub.go`: Dedicated shared MySQL/MariaDB MCP registry tables (`lma_mcp_servers`, `lma_mcp_tools`, `lma_mcp_grants`, `lma_mcp_tool_policies`, `lma_mcp_approvals`, `lma_mcp_idempotency`, `lma_mcp_call_audit`). Synchronized atomically on connector registration (before acknowledging `registered`), heartbeats, `StreamMCPCatalog` updates, disconnect/revocation, and stale-lease sweeps. Automatically increments `schema_version` when a tool's canonical `schema_hash` changes and treats all connector-supplied text/schemas as untrusted data.
- `internal/mcp/schema.go`, `internal/mcp/ratelimit.go`: JSON Schema argument validator (`ValidateArguments` covering `type`, `required`, `properties`, `additionalProperties`, `enum`, `const`, numeric bounds, string length, and array items/bounds) and sliding-window per-user/per-tool `RateLimiter`.
- `internal/mcp/service.go`, `internal/apiserver/server.go`: Shared registry endpoints (`GET /v1/mcp/servers`, `GET /v1/mcp/servers/{serverId}/tools`, `PATCH /v1/mcp/servers/{serverId}` enable/disable, `DELETE /v1/mcp/servers/{serverId}`, `GET /v1/mcp/grants`, `POST /v1/mcp/grants`, `DELETE /v1/mcp/grants/{grantId}`, `PUT /v1/mcp/servers/{serverId}/tools/{toolName}/policy`, `POST /v1/mcp/approvals`, `GET /v1/mcp/audit`, and `POST /v1/mcp/servers/{serverId}/tools/{toolName}/call`) with request IDs (`X-Request-ID`), `Idempotency-Key` replay/conflict handling, per-tool timeout and output limits, rate limiting, `GrantShareChecker` cross-pod grant re-verification, and metadata-only call audit logging (no credentials, raw args, or sensitive result bodies).
- `internal/mcp/schema_test.go`, `internal/apiserver/mcp_registry_integration_test.go`: Unit tests and live two-pod MariaDB integration test verifying consistent multi-pod catalogs, cross-user isolation, explicit per-tool grant discovery and cross-pod execution, immediate blocking after grant revocation while online, JSON Schema rejection, idempotency replay and conflict, metadata-only audit logs without secret leakage, server enable/disable/delete, and offline marking on disconnect/expiry.

### Verification
- `go test -count=1 ./...` — passed (`cmd`, `internal/apiserver`, `internal/authz`, `internal/connector`, `internal/deviceauth`, `internal/mcp`, `internal/models`, `internal/peerauth`, `internal/tunnel`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
