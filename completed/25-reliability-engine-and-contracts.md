# Task 25: Reliability engine and contracts

**Status:** Proposed / not implemented

**Dependencies:** None (existing tasks 01–24).

## Objective and scope
Create a dependency-light `internal/reliability` package and a bounded execution contract shared by managed chat and inference. Do not modify chat behavior in this task.

### Implementation
- Define `Policy`, `Mode` (off/fast/balanced/strict), `Profile`, `Delivery`, `FailureAction`, `ModelRef`, `Input`, `Issue`, `CheckResult`, `Report`, `Outcome`, `Budget` and `Validator` interfaces. Statuses: passed, failed, unverifiable, skipped, error; distinguish execution errors from content findings and policy decisions.
- Define `ModelExecutor`, `ModelResolver`, `Observer` interfaces; inject dependencies rather than importing chat, HTTP, database or Ollama. Carry actor/scope through an opaque authorized execution context or adapter; never trust caller-supplied connector identifiers as grants.
- Implement ordered validator registry and policy evaluation; required checks cannot be silently skipped. Unknown validators/config values fail closed. Report checked/unchecked scope and policy version. Off means no extra inference, not disabling existing security checks.
- Resolve defaults → user → project → conversation → request subject to server ceilings and privacy restrictions. Use pointer/optional fields to distinguish omitted values from explicit false/zero. Define presets: fast deterministic; balanced adaptive; strict independent verification when authorized and available. Initial rollout off by default for compatibility; enable balanced for managed chat only after evaluation and explicit rollout decision.
- Use shared budget accounting for total model calls, repairs, tokens, evidence bytes, duration; allow cancellation and bounded concurrency. No retry on cancellation or auth denial. Define stable error codes and report serialization.

### Acceptance tests
- Table tests for precedence, explicit zero/false, invalid settings, mandatory checks, skipped/unverifiable/error handling, cancellation and exhausted budgets.
- Mock validators exercise deterministic ordering and no-op off path; race tests for concurrent independent turns.
- No dependency cycles; current chat and raw inference tests remain unchanged.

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
- `internal/reliability/errors.go`: Stable machine-readable `ErrorCode` constants, structured `*Error` (`Unwrap`, `Is`), `CodeOf`, and `IsRetryable` (non-retryable on cancellation, deadline, auth/cross-device/privacy denials, exhausted budgets, invalid config, unknown validators, and skipped required checks).
- `internal/reliability/types.go`: Core types (`Mode`, `Profile`, `Delivery`, `FailureAction`, `WorkloadRole`, `CheckStatus`, `IssueSeverity`, `Outcome`, `ModelRef`, `TextSpan`, `EvidenceItem`, `Input`, `Issue`, `Usage`, `CheckResult`, `Report`) with stable JSON serialization.
- `internal/reliability/budget.go`: `Budget`, `BudgetOverride`, and concurrency-safe `BudgetTracker` for model calls, repairs, tokens, evidence bytes, duration deadlines, and bounded concurrency.
- `internal/reliability/interfaces.go`: Injected contracts (`AuthContext`, `ModelExecutor`, `ModelResolver`, `Observer`, `NopObserver`, `ValidatorContext`, `Validator`) with zero imports of `chat`, HTTP, datastore, authz, or Ollama.
- `internal/reliability/policy.go`: `PolicyVersion`, `DefaultPolicy` (`off` by default), `PresetPolicy` (`off`/`fast`/`balanced`/`strict`), pointer-based `PolicyOverride`, `ServerConstraints`, and `ResolvePolicy` (`defaults -> user -> project -> conversation -> request` subject to server ceilings, privacy restrictions, mandatory validators, and fail-closed validation).
- `internal/reliability/registry.go`: Ordered, concurrency-safe `Registry` with deterministic `Plan` resolution and fail-closed unknown/duplicate validator handling.
- `internal/reliability/engine.go`: `Engine` supporting no-op `ModeOff` bypass, deterministic sequential and bounded-concurrency execution, distinction between execution errors vs. content findings vs. policy decisions, fail-closed skipped required checks, and privacy-safe observer summaries.
- `internal/reliability/policy_test.go`, `internal/reliability/budget_test.go`, `internal/reliability/engine_test.go`: Table tests for precedence, explicit zero/false, invalid config, server ceilings, mandatory checks, statuses/outcomes, cancellation, auth denial, budget exhaustion, bounded concurrency, report JSON serialization, and concurrent turn race tests.
- `docs/RELIABILITY.md`: Contract and architecture documentation for `internal/reliability`.

### Verification
- `go list -f '{{.Imports}}' ./internal/reliability` — standard library only (`[context encoding/json errors fmt strings sync time]`).
- `go test -race -v ./internal/reliability/...` — passed (all unit and race tests).
- `go vet ./internal/reliability/... ./docs/...` — passed (no issues).
- `go test ./internal/chat/... ./internal/routing/... ./internal/scheduler/... ./cmd/... ./docs/...` — passed (no chat or raw inference behavior changed).

### Remaining limitations and follow-up work
- Concrete evidence/claim ledger tracking, deterministic validators, semantic verification, corrective generation/routing, and chat/UI integration are intentionally scoped to Tasks 26–33.
- Initial rollout remains `ModeOff` by default; enabling `balanced` for managed chat awaits evaluation and an explicit rollout decision.
