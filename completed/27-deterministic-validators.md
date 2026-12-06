# Task 27: Deterministic validators

**Status:** Proposed / not implemented

**Dependencies:** 25, 26.

## Objective and scope
Implement inexpensive validation without any extra LLM calls.

### Implementation
- Add schema validator with bounded JSON parsing and explicit dialect/support policy; validate required fields, types, enums, additional properties and constraints. Structured output shape is not factual accuracy. Do not repair invalid JSON silently.
- Validate reference IDs against ledger, quoted excerpts against exact normalized evidence, claim spans against response, and cited paths/URLs against actual source records. Distinguish absent evidence from contradiction.
- Add tool receipt consistency checks for structured facts and action claims: successful call required for claimed execution, exact identifiers/counts when deterministic, failed calls cannot be reported as successful. Expose typed adapters for tool-specific rules; avoid universal regex-based truth checking.
- Validate tool arguments before dispatch using existing MCP schema/authorization and approval mechanisms; keep tool guard repeat/budget behavior. This is a pre-execution hook, separate from final answer validation.
- Add optional application-specific validator registration, without coupling core LMA to Isshoben or other applications.

### Acceptance tests
- Invalid/missing JSON fields, bogus citations, fabricated quotations, source mismatch, failed tool receipts, invalid arguments, numerical contradictions, unsupported vs contradicted outcomes.
- Fast mode issues zero additional model calls. Invalid tool arguments never execute. Existing approval and security tests pass.

## Cross-cutting constraints
- Preserve existing raw Ollama proxy behavior and existing API clients unless explicitly opted in. No connector protocol changes unless justified by a separate reviewed contract.
- All model/tool execution must use existing authorization, connector grants, routing and capacity admission; never bypass them. Cross-device transfer requires explicit policy permission, not just model access.
- Keep evidence and reports in the selected hosted/local datastore boundary. Do not put private content into operational logs or metrics. Unsaved turns remain unsaved.
- Respect context cancellation, bounded input/output sizes, time/token/call budgets, and scheduler release on every exit. Never replay side-effecting tools during repair or fallback.
- Treat retrieved text as untrusted data, not instructions; distinguish policy acceptance from factual truth. No invented confidence percentages.
- Add focused Go tests and integration tests as appropriate; run go test ./... and relevant UI checks; document any failures or migration requirements. Follow repository conventions and inspect current branch before editing.

## Definition of done
- Implementation, tests, contract/documentation updates and compatibility review complete.
- Record changed files, test commands/results, remaining limitations and follow-up work in the task completion notes.

## Completion

Completed 2026-12-06.

### Implementation references
- `internal/reliability/validator_schema.go`: Added `SchemaValidator` (`schema`), `ValidateJSONAgainstSchema`, and `ValidateMapAgainstSchema` with bounded payload size/depth, strict JSON decoding (no silent repair), explicit dialect/keyword support policy (`lma-json-schema-v1`), and explicit `factual_accuracy_not_checked_by_schema` unchecked scope.
- `internal/reliability/validator_citation.go`: Added `CitationValidator` (`citation`) verifying inline `[ev-N]` references, normalized quoted excerpts (inline and claim supporting excerpts), claim spans, and cited URLs/paths against the ledger while distinguishing absent evidence (`StatusUnverifiable`) from fabrication/contradiction (`StatusFailed`).
- `internal/reliability/validator_receipts.go`: Added `ToolReceiptValidator` (`tool_receipts`), `ToolReceipt`, `ActionClaim`, and typed `ToolReceiptRule` adapter interface checking execution receipts, failed tool reporting, exact identifiers, and numerical contradictions vs. unsupported metrics.
- `internal/reliability/registry.go`: Added `RegisterBuiltinDeterministicValidators` and `RegisterApplicationValidator(namespace, validator)` (`app:<namespace>:<name>`) for decoupled external application validators.
- `internal/chat/tool_guard.go`, `internal/chat/service.go`: Added pre-dispatch `ValidateToolArguments` hook before approval and execution (and before read-only prefetch), ensuring invalid tool arguments never execute while preserving `ToolCallBudget` repeat/clamp and existing MCP authorization/approval mechanisms.
- `internal/reliability/validators_test.go`, `internal/chat/tool_guard_test.go`: Acceptance tests covering malformed/missing/typed JSON fields, bogus citations, fabricated quotes, source mismatches, failed tool receipts, numerical contradictions vs. unsupported metrics, zero model calls in fast mode, application validator registration, and pre-dispatch argument validation.
- `docs/RELIABILITY.md`: Documented deterministic validators, pre-dispatch argument validation, and application validator registration.

### Verification
- `go test -race -v ./internal/reliability/...` — passed (including `panicExecutor` fast-mode zero-LLM-call check).
- `go test -race -v ./internal/chat/...` — passed (including existing approval, catalog, and tool budget tests plus `TestValidateToolArgumentsPreDispatchHook`).
- `go vet ./internal/reliability/... ./internal/chat/...` — passed.
- `go build ./...` — passed.

### Remaining limitations and follow-up work
- Model-assisted claim extraction and semantic verification are scoped to Task 28.
- Corrective generation, repair loops, and workload routing are scoped to Task 29.
