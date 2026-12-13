# AGT-02 — Capability registry and authorized tool adapters

**Status:** completed\
**Dependencies:** AGT-01\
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

Completed 2026-12-07.

### Implementation references
- `internal/workflow/capability/registry.go`: Server-owned `Descriptor`, sanitized `PlannerDescriptor`, prompt-injection description rejection, `Registry` implementing `workflow.CapabilityCatalog` and `workflow.CapabilityExecutor`, dispatch-time `Authorizer`, JSON Schema argument validation via `reliability.ValidateMapAgainstSchema`, per-actor sliding-window rate limiting via `mcp.RateLimiter`, bounded deadlines and UTF-8 output truncation via `reliability.TruncateUTF8`, secret redaction via `mcp.RedactSecrets` / `mcp.SanitizeText`, immutable `workflow.ExecutionReceipt` capture, and `RecordReceiptInLedger` bridging into `reliability.EvidenceLedger` (failed calls recorded via `RecordFailedCall`, never added as successful evidence).
- `internal/workflow/capability/mcp_adapter.go`: `DescriptorFromMCPTool`, `ValidateMCPGrant` (expiry, revocation, schema hash drift checks), and `RegisterMCPTool` adapting `internal/mcp` tools with server-owned `ResourceBindings` without invoking HTTP handlers.
- `internal/workflow/capability/lma_adapters.go`: Read-only descriptor builders (`NewFilesReadDescriptor`, `NewOpenCodeReadDescriptor` with `OwnerOnly: true`, `NewWebMCPFetchDescriptor`) and `RegisterPureFunc` for deterministic pure capabilities.
- `internal/workflow/capability/registry_test.go`: Tests invoking two independent capabilities, malicious description rejection, external mutation denial by default, invalid argument rejection, secret redaction in tool errors, failed-call isolation from evidence items, expired/revoked/drifted MCP grants, owner-only OpenCode denial for external app principals, and cross-project denial.

### Verification
- `go test -race -count=1 -v ./internal/workflow/capability/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/capability`).
- `go test ./internal/mcp/... ./internal/opencode/...` — passed (existing MCP and OpenCode tests unchanged and green).
- `go vet ./internal/workflow/capability/...` — passed.

### Decisions and limitations
- External mutation capabilities (`EffectExternalMutation`) are disabled by default (`AllowExternalMutations: false`) until AGT-11 single-use approval gates and mutation reconciliation are implemented.
- No blanket shell, unrestricted filesystem, or arbitrary HTTP capability is registered.
