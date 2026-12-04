# Local MCP Gateway (`lma mcp serve`)

LMA provides two complementary MCP commands with opposite directions of control:

| Command | Role of `lma` | Direction | What it does |
| --- | --- | --- | --- |
| **`lma mcp connect`** | MCP **client** (to local servers) + LMA tunnel connector | **Publish** local tools to LMA | Launches locally configured MCP servers (from `--mcp-config`) and advertises their tools upstream over an outbound LMA tunnel. |
| **`lma mcp serve`** | MCP **server** (to local desktop apps) + LMA API client | **Consume** remote tools from LMA | Exposes authorized remote MCP tools from LMA to desktop editors and local MCP clients over stdio (default) or an explicit loopback HTTP listener. |

`lma mcp serve` **never** publishes local tools, never reads `--mcp-config`, and never accepts incoming tunnel connections.

## Prerequisites

Sign in to your LMA server profile first (use a dedicated profile if you want separate revocation from a publishing connector):

```sh
lma auth login --profile desktop --server https://lma.darlinggoose.com/api
```

Credentials are stored in a user-only (`0600`) file bound to the exact server origin. `lma mcp serve` refuses to send a profile's token to any other `--server` URL.

## Transport: stdio (recommended)

By default, `lma mcp serve` speaks MCP JSON-RPC 2.0 (`2025-03-26`, backwards-compatible with `2024-11-05`) over **stdin/stdout**, with all diagnostic output written strictly to **stderr** (tokens are never logged).

### Claude Desktop setup

Add an entry under `mcpServers` in your `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "lma-remote": {
      "command": "/usr/local/bin/lma",
      "args": [
        "mcp",
        "serve",
        "--profile",
        "desktop"
      ]
    }
  }
}
```

### Cursor setup

Add an entry to `.cursor/mcp.json` (project-scoped) or `~/.cursor/mcp.json`:

```json
{
  "mcpServers": {
    "lma-remote": {
      "command": "/usr/local/bin/lma",
      "args": [
        "mcp",
        "serve",
        "--profile",
        "desktop",
        "--workspace",
        "team-eng"
      ]
    }
  }
}
```

## Scoping and isolation

Use CLI flags to lock a local client to an immutable profile, account/workspace scope, or single remote connector for the lifetime of the process:

- `--profile <name>`: selects the signed-in profile (defaults to `active_profile` in `config.yaml`).
- `--server <url>`: optional override, verified to match the profile's bound credential origin.
- `--workspace <id>` or `--scope <user:<id>|workspace:<id>>`: restricts discovery and calls to that scope.
- `--connector <connectorId>`: restricts discovery and calls to a single remote connector.
- `--timeout <duration>`: default per-tool-call timeout (default `30s`, capped by server/tool policy).

A local MCP client cannot widen its scope, change its target server, or bypass server-side tool grants or policy. Remote tools are exposed as `<server_id>__<tool_name>` (or `<connector_prefix>__<server_id>__<tool_name>` when multiple connectors expose the same server and tool name).

## Optional loopback HTTP transport

Only use HTTP when a local MCP client does not support stdio. You must opt in explicitly with `--transport http` and a loopback `--listen` address (`127.0.0.1`, `[::1]`, or `localhost`; non-loopback addresses are rejected):

```sh
lma mcp serve \
  --profile desktop \
  --transport http \
  --listen 127.0.0.1:8765
```

Security protections on the loopback listener (`POST /mcp`):

- **Per-run bearer token:** Unless `LMA_MCP_LOCAL_TOKEN` (16+ characters) is set, `lma mcp serve` generates a random 32-byte token and writes it atomically with `0600` permissions to `--local-token-file` (defaulting to `<user-cache-dir>/lma/mcp-gateway.token`). Only the file path is printed to stderr — the token value is never logged.
- **No browser access:** Requests with any `Origin` header are rejected (`403`) to prevent cross-site browser access to localhost.
- **DNS rebinding protection:** Requests with a non-loopback `Host` header are rejected (`403`).

## Revocation and server-side policy

- **Immediate revocation:** Running `lma auth logout --profile desktop` or revoking the device in LMA (`DELETE /v1/devices`) immediately causes subsequent `tools/list` and `tools/call` requests from an already-running `lma mcp serve` process to fail with an authentication error.
- **Least privilege:** The gateway token is restricted server-side (`GatewayPrincipal`) to `mcp.read` and `mcp.call` only — it cannot manage grants, devices, connectors, audit logs, or non-MCP APIs.
- **Stale schemas & policy:** Every `tools/call` is re-validated on the LMA API server against the live tool JSON Schema, active grants, per-tool `allowed` / `require_confirmation` policy, rate limits, and `expected_schema_hash`. If a remote tool's schema changes or is disabled, cached local clients are blocked immediately.
- **Cancellation:** MCP `notifications/cancelled` over stdio (or closing the HTTP request) cancels the upstream LMA API request and closes the remote connector stream.
