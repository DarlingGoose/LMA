# Connector protocol v1

Status: v1 wire encoding frozen by task 03 (`internal/tunnel/protocol.go`: big-endian `uint32` length prefixes, 1 MiB max envelope, 4 MiB max payload chunk, 0-length EOF chunk marker). Implementations must test this document and retain a versioned handshake.

## Transport and handshake

The CLI connects to `GET /v1/connectors/tunnel` with TLS WebSocket and a connector bearer token. The API validates the token and revocation before upgrade. The first message is JSON `register` with `protocol_version: 1`, connector ID, instance nonce, client version, advertised capabilities, capacity, Ollama inventory, and MCP server catalogs. The API replies with `registered` containing protocol version, connector generation, heartbeat interval, and max accepted frame size. A failed version or identity check returns a bounded error and closes the socket. The WebSocket then carries yamux frames; no further unauthenticated JSON messages are accepted.

Each yamux stream begins with one service/type byte and a length-delimited JSON envelope, followed by length-delimited payload chunks. Initial types: `0x01` model request/response, `0x02` heartbeat, `0x03` MCP discovery update, `0x04` MCP tool call/result, `0x05` file operation/transfer, and `0x06` isolated execution/job status. Unknown types fail that stream without crashing the session. The envelope includes request ID, connector generation, deadline, service ID, target ID, content type, and payload length limit. Request IDs are unique per connector generation. Stream closure or context cancellation propagates to the local Ollama/MCP/file operation. The wire implementation must specify byte order and maximum lengths in tests before release.

Widget event subscriptions use stream type `0x0C`. The API sends only installed plugin/widget/source IDs and revision; the connector resolves the fixed HTTP SSE endpoint from its current manifest and returns bounded JSON event frames. The API must authorize the source's read-only snapshot tool before opening this stream. Event streams have a separate eight-stream connector quota so they do not consume ordinary execution capacity. They close on cancellation and reopen at least once per minute to recheck local credentials and manifest changes. Existing connector protocol version 1 streams are unchanged.

The connector must never honor an arbitrary URL, absolute file path, shell command, or HTTP method sent from the API. Ollama requests map to a fixed allowlist of Ollama API paths and methods against the CLI's configured local base URL. MCP calls map to a configured server ID and a tool name present in the advertised catalog. Local stdio server startup arguments come only from CLI-side configuration. File operations carry opaque file IDs or relative paths scoped to the configured root; the CLI independently enforces path, type, quota, and permission rules. Execution names only a locally configured runner and approved input IDs; the API cannot supply host mounts or container privileges.

## Capability and event vocabulary

The registration advertises `ollama`, `mcp`, and/or `files` capabilities. Ollama capability has version, model names plus digests, running models, health, and inference capacity. MCP capability has named local servers, transport, negotiated MCP version, catalog revision, tool name/description/input schema/output schema, and health. Files capability advertises policy summary and remaining quota but not the absolute root. The API sanitizes catalog text before use in prompts or UI.

Heartbeats report connector generation, monotonic sequence, timestamp, active count, task summaries, health, and changed capability revisions. Task summaries contain IDs, service, kind, model/tool/file ID, and start time, without prompts or tool arguments. The server rejects heartbeats from an older generation. A catalog update replaces one server's catalog atomically by revision.

Chat SSE events use `turn_id` and increasing `sequence`. Event names: `turn.started`, `route.selected`, `activity.status`, `text.delta`, `tool.started`, `tool.finished`, `tool.failed`, `turn.interrupted`, `turn.completed`, and `turn.error`. `activity.status` has a truthful state from `connecting`, `waiting_for_model`, `generating`, `calling_tool`, or `finalizing`; it is not hidden model chain-of-thought. Tool events carry stable call ID, tool ID, connector ID, and safe display status. A final event includes the persisted message ID and actual model/connector IDs. On reconnect, the client fetches persisted turns and resumes by sequence if available; it does not create a second message.

## Errors and limits

Stable error codes: `unauthenticated`, `forbidden`, `not_found`, `connector_offline`, `connector_busy`, `model_unavailable`, `tool_unavailable`, `schema_changed`, `approval_required`, `deadline_exceeded`, `connection_lost`, `cancelled`, `protocol_unsupported`, and `upstream_error`. Error bodies are bounded and omit secrets. The server enforces request deadline, total bytes, concurrent streams, and per-tool result size. The CLI applies its own equal or lower limits. A rejected or timed-out stream is closed and its local request cancelled.

MCP SDK protocol version and transport support are negotiated at MCP initialize and pinned in the release matrix. The connector handshake version is independent of the MCP protocol version.

## Compatibility matrix

| API | CLI | Expected behavior |
| --- | --- | --- |
| v1 | v1 | Full v1 Ollama and MCP capability set advertised by both sides. |
| v1 | newer CLI supporting v1 | CLI selects v1 and omits newer stream types/capabilities. |
| newer API supporting v1 | v1 | API selects v1 and does not require new fields. |
| No shared protocol version | Any | Explicit `protocol_unsupported`; no tunnel or partial registration. |

Integration tests must exercise these rows using real WebSocket/yamux streams, including a reconnect during an in-flight request and a stale heartbeat after generation change.
