# 06 — Register local MCP servers through the same CLI

Depends on: 01, 02, 03, 04.

Add `lma mcp connect` to the same Go binary that connects Ollama. The CLI acts as an MCP client to approved local servers and advertises their tools through its outbound tunnel. Start with documented MCP transports and pin/test a compatible protocol version during implementation.

## Deliverables

- Configured local MCP servers with names, command/args/environment or loopback endpoint, transport, owner scope, and explicit enable/disable; never accept an arbitrary remote command from the API.
- MCP initialize/negotiation, tool discovery with schemas, catalog updates, call/result forwarding, cancellation, timeouts, bounded output, error mapping, and process lifecycle for stdio servers.
- Per-tool metadata and user/admin controls for allowlisting, confirmation of consequential calls, and redaction of secrets from logs and chat traces.
- Optionally run Ollama and MCP services in one `lma connect` process using the common tunnel once the standalone commands are verified.

## Acceptance

- A local stdio MCP fixture registers two tools; a permitted remote call returns the correct typed result through a different API pod.
- A forbidden tool, changed schema, timeout, disconnect, and server crash produce bounded, actionable errors without invoking another tool.
- CLI configuration cannot cause the server to execute local shell commands or expose environment secrets.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/mcp/config.go`, `internal/mcp/redact.go`: Local YAML MCP server configuration with strict validation (stdio direct exec without shell, loopback-only streamable HTTP by default, explicit enable/disable, owner scope, allow/deny tool lists, confirmation requirements, bounded timeouts and output sizes), deterministic canonical `ComputeSchemaHash`, catalog text sanitization, and secret/env redaction.
- `internal/mcp/client.go`, `internal/mcp/manager.go`: MCP JSON-RPC 2.0 client supporting `stdio` (controlled minimal base env + explicit config env, bounded stderr capture, crash detection, clean shutdown/kill, `notifications/cancelled` on timeout/cancel, `notifications/tools/list_changed` catalog refresh) and loopback `streamable_http` transports with pinned protocol version `2025-03-26` (accepting `2024-11-05` during negotiation).
- `internal/connector/agent.go`, `internal/tunnel/protocol.go`: Unified multi-service outbound connector `Agent` multiplexing `StreamModel` (`0x01`), `StreamHeartbeat` (`0x02`), `StreamMCPCatalog` (`0x03`), and `StreamMCPCall` (`0x04`) over one authenticated WebSocket+yamux tunnel.
- `internal/mcp/store.go`, `internal/mcp/service.go`, `internal/apiserver/server.go`: Shared MySQL/MariaDB persistence (`lma_mcp_grants`, `lma_mcp_tool_policies`, `lma_mcp_approvals`) and HTTP endpoints (`GET /v1/mcp/servers`, `POST /v1/mcp/grants`, `DELETE /v1/mcp/grants/{grantId}`, `PUT /v1/mcp/servers/{serverId}/tools/{toolName}/policy`, `POST /v1/mcp/approvals`, `POST /v1/mcp/servers/{serverId}/tools/{toolName}/call`) enforcing RBAC/owner authorization, per-tool allowlists, schema-change rejection (`schema_changed`), single-use confirmation approvals (`approval_required`), cross-pod routing, bounded outputs, and secret redaction.
- `cmd/mcp.go`, `cmd/connect.go`, `cmd/root.go`: Added `lma mcp connect`, `lma mcp status`, and unified `lma connect` (running Ollama and/or MCP over one tunnel).
- `internal/mcp/mcp_test.go`, `internal/apiserver/mcp_integration_test.go`, `cmd/mcp_test.go`: Unit tests and live two-pod MariaDB integration test with a real stdio MCP fixture verifying cross-pod typed tool calls, unified Ollama+MCP tunneling, secret redaction, confirmation approvals, policy denylist, schema drift, timeout, server crash, disconnect, and cross-user 403 isolation.

### Verification
- `go test -count=1 ./...` — passed (`cmd`, `internal/apiserver`, `internal/authz`, `internal/connector`, `internal/deviceauth`, `internal/mcp`, `internal/models`, `internal/peerauth`, `internal/tunnel`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
