# AGT-02 — Capability registry and authorized tool adapters

**Status:** proposed / open  
**Dependencies:** AGT-01  
**Shared requirements:** [README](README.md)

## Objective
Provide discoverable, typed capabilities backed by existing LMA tools and permissions rather than assuming unrestricted agent access.

## Implementation
- Implement server-owned registry descriptors: stable ID/version, input/output schemas, resource bindings, effect class (read-only, pure, staged-write, external mutation), timeout, cost hints, locality, permission needs, idempotency/reconciliation support. Discovery is filtered by actor, project, app grants, connected tools and server policy. Expose only bounded relevant descriptors to planners; raw credentials and private endpoints never appear.
- Adapt existing MCP registry/gateway (`internal/mcp`), chat builtins/tool guards (`internal/chat/{builtin_tools,runtime_tools,tool_guard,approvals,sandbox_tools,opencode_tools}.go`), `internal/files`, `internal/opencode`, and `internal/webmcp` where applicable. Extract shared services rather than invoke HTTP handlers internally or clone security rules. Reuse connector grants, owner-only coding restrictions, and existing approval semantics.
- Validate arguments against trusted descriptor and server-owned resource bindings before invoking; reauthorize at dispatch and connector boundary; normalize outputs/errors and capture actual execution receipts. Fail closed for unsupported capabilities or unknown effects. Treat output strings as data, never new instructions. Apply bounded results, deadlines, rate limits and safe redaction.
- Read-only discovery and execution may be permitted under existing grants. Mutations require effect-specific policy; expose no blanket shell, unrestricted filesystem, arbitrary HTTP or auto-approved tool. Support fake pure and read-only adapters for tests before production mutation adapters land in AGT-11.

## Acceptance and tests
- A generic test run invokes two independently registered capabilities without core changes; invalid args, unauthorized IDs, expired/revoked grants and malicious tool descriptions are rejected.
- Tool receipt records actual call status and identity; failed calls cannot be added as successful evidence. Secret-containing tool errors are redacted. Verify existing MCP and OpenCode tests still pass.

## Completion
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
