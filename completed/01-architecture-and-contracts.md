# 01 — Architecture, API, and protocol contracts

Depends on: 00.

Specify the independently deployable LMA service before porting the tunnel. Reuse the `jpn-learning/pkg/ollamatunnel` approach, but do not make this module import `jpn-learning/internal/` or its learning data model.

## Deliverables

- Architecture document with API/UI/CLI boundaries, shared database, connector ownership, cross-pod routing, trust boundaries, and failure modes.
- Versioned connector handshake and capability manifest covering Ollama and MCP; define stream types, request IDs, cancellation, deadlines, errors, reconnects, and compatibility policy. Retain WebSocket + yamux unless a documented reason changes it.
- Define identities and scopes (user, workspace, connector, MCP server), per-operation authorization, model and tool selection semantics, and audit events.
- OpenAPI contracts for browser APIs and a separate protocol document for tunnel framing and local MCP transport. Define the common chat activity event schema, including status, tool, model, and connection IDs.
- Decide deployment database and migration strategy and document how upgrades work across mixed pod and CLI versions.

## Acceptance

- A diagram or text sequence traces sign-in, model request, and MCP call from browser or local client through any API pod to the owning connector.
- Contracts specify what happens when the chosen device disconnects, a tool times out, an MCP server changes its catalog, or a client reconnects during a request.
- A documented compatibility test matrix covers old/new CLI and API protocol versions.

## Completion

Completed 2026-12-04. `docs/ARCHITECTURE.md` defines the API/UI/CLI boundaries, two-pod request flows, scopes and permissions, shared state, failure and retry behavior, migration strategy, and audit model. `docs/CONNECTOR_PROTOCOL.md` defines the versioned handshake, service streams, capability updates, cancellation, errors, activity events, and old/new compatibility matrix. `api/openapi.yaml` describes the browser/gateway contract.

Verified the OpenAPI file parses as YAML, reviewed the sign-in/model/MCP cross-pod traces against the acceptance cases, and reran `go test ./...`, `go vet ./...`, and `sh scripts/check-license.sh`. Wire byte order and MCP SDK version are explicitly assigned to implementation tasks 03 and 06.

Amended 2026-12-04 for the new sandboxed local-file requirement. The architecture and protocol now include file transfer and isolated execution as connector capabilities; the API contract now has 25 paths and 11 schemas. Implementation is task 12.

Amended 2026-12-04 for server profiles and post-consent credential storage. The design binds each CLI token to a configured server origin, stores it separately from the YAML policy files, and treats the DarlingGoose site as an overridable default.
