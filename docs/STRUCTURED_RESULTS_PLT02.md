# PLT-02 structured result audit

Status: implementation complete (2026-12-14).

## Existing paths

- Large chat tool responses are saved once as `ToolOutputArtifact` records. Model prompts receive a bounded receipt with a stable artifact ID and a preview. HTTP projection may preserve a `raw_response` inside the stored artifact while keeping that raw payload out of the model request.
- `lma_chat__read_tool_result` already authorizes the conversation and source connector before bounded byte or JSON-path reads. JSON arrays support record paging. The browser's tool-output endpoint performed the same authorization but returned the full artifact without an inspect or page view.
- Receipts carry call ID, status and artifact ID. The stored record also carries connector/server/tool provenance, timestamp, exit code and error. These fields were not consistently returned by bounded reads.

## First implementation slice

- Added a shared versioned page projection for the agent retrieval tool and browser endpoint. Page size is at most 8192 bytes; offsets must be integers at UTF-8 boundaries. Every page carries stable artifact/call IDs, status, provenance, timestamp, total bytes, `next_offset`, `has_more` and explicit `truncated`.
- Added `view=summary` and `view=page` to the existing authorized browser endpoint. Its default full response remains compatible with v1 clients. The summary omits full content and gives a bounded preview.
- Added tests for UTF-8 page boundaries, limits, provenance and summary truncation.

## Inspect and reference contract

- `lma_chat__read_tool_result` accepts `view: "summary"`; the browser endpoint accepts `view=summary` or `view=inspect`. Both use the same bounded summary. The existing default byte-page and browser full views remain compatible.
- Summary and page responses include a typed `resource` with `type: "tool_output"`, stable ID, conversation scope and the existing `tool-output-artifact:<id>` URI. A reference is not a bearer token: retrieval still checks conversation ownership and current source-tool access.
- Summaries classify stored content as `mcp_result`, `json`, `text`, or `malformed_json` and mark it `untrusted`. This is a format hint, not schema validation or proof that the returned data is correct. JSON-path reads reject trailing values in both outer artifacts and embedded JSON strings.
- Artifacts can carry an explicit `expires_at`; local and hosted stores return not found after that instant and omit expired artifacts from exports. Existing artifacts have no expiry. Hosted storage adds a nullable column without changing legacy rows.
- When a registered MCP tool declares an output schema, the schema is captured with the artifact at call time. Inspect returns schemas up to 2048 bytes and reports the byte count and truncation flag for larger schemas; the full authorized artifact retains the complete schema. If a call targets another device whose schema was not selected for the model tool definition, the artifact omits the schema rather than attaching the wrong device's schema.
- Inspect now includes a versioned `result_envelope` for command, HTTP and MCP call responses. It reports whether structured content or a private original HTTP response exists, content block count/types, application error and source truncation; it never embeds the full tool response. Command output that reaches its runtime cap carries an explicit `truncated` flag in the call response, and chat stores its artifact and receipt with `partial` status. Legacy text and JSON artifacts continue to inspect as `text`, `json` or `malformed_json`.
- The agent's `view: "summary"` now uses a tighter `projection: "model"` budget for preview, error and schema fields. Browser inspect uses `projection: "ui"`; byte reads use `projection: "page"`; the existing browser `view=full` returns the complete authorized stored artifact for compatibility. These views are generated from one stored artifact.

Example: `lma_chat__read_tool_result({"artifact_id":"<id>","view":"summary"})`, followed by a bounded page or JSON-path read using the same ID. Browser callers can request `?view=inspect` on the existing authorized tool-output URL.

## Widget artifact retrieval and verification

- Widget snapshots keep up to 32 KiB inline. Validated results up to 256 KiB return a bounded preview and a typed `widget_source` artifact reference. The hosted widget artifact table scopes records to the owner, connector, plugin, widget revision and source, deduplicates identical bytes until expiry, and enforces a one-hour expiry. Read requests repeat connector ownership, revision, source and current read-only policy checks. Page reads are limited to 8192 UTF-8 bytes.
- The standard widget view exposes page inspection. The sandbox SDK adds `getSnapshotEnvelope` and `readArtifactPage` behind the existing snapshot capability; `getSnapshot` remains compatible. Polling envelopes retain artifact metadata.
- Tool call records now carry the artifact ID into deterministic verifier receipts as provenance. The ID is a retrieval handle, not proof that returned content is true.
- The hosted API integration test covers browser inspect/page reads, cross-user denial and expiry for chat artifacts; it also covers large widget results, stable deduplicated IDs, page reads, cross-user denial and expiry. A browser fixture covers the widget inspect control. The local store tests cover scoped expired references. The optional live Ollama probe recovered the exact fixture ID with `qwen3:8b` after four bounded reads. That script emulates the documented read tool contract; the Go tests exercise the actual storage and authorization paths.

Chat artifacts retain their existing optional expiry for compatibility with saved conversations; widget artifacts expire after one hour. The model, UI and page projections are generated from one stored record per scope rather than storing separate copies.
