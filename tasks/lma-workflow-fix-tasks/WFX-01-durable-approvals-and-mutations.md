# WFX-01 — Durable approval gates and external mutations

**Status:** Planned\
**Priority:** P0 for mutation-capable Work\
**Dependencies:** Current hosted Work runtime

## Objective

Execute an approval task or an explicitly authorized external mutation only after a human decision bound to the exact run, task, capability, target, arguments, schema/version and principal. Preserve the decision and effect outcome across API pods and restarts.

## Implementation plan

1. Define a persistent approval and mutation interface used by `api.Service`, `recovery.LifecycleController`, `security.ExecutionGuard`, and the scheduler. Migrate SQL tables with project/run/principal scope, state, expiry, canonical binding hash, decision actor/time, single-use consumption, operation ID, idempotency key, receipt and outcome. Use transactions and compare-and-swap or row locks; migrate existing installations safely. The current `security.ApprovalStore` and `MutationLedger` are in-memory and may remain test adapters.
2. Teach the scheduler to stop at `TaskKindApproval` and at mutation tasks requiring approval, persist `waiting_approval`, release model/connector slots, and emit one pending approval with a bounded expiry. Approval creation must be idempotent across scheduler retries and API pods. A denial or expiry produces a clear terminal task/run result; approval resumes only the bound task.
3. Wire the existing decision endpoint to the durable store. Recheck project write access and authorized decider on every decision, reject cross-run/cross-project IDs, make duplicate decisions deterministic, and dispatch the run after an approval. The model and connector must never be accepted as the decider.
4. Expose external-effect capabilities only after a concrete adapter, schema, permission policy and receipt strategy exist. Reuse the live MCP/tool policy and project allowlist checks. Pass the approval ID and exact binding through `guardedCapabilities` and `security.ExecutionGuard` immediately before dispatch; atomically consume once and record the mutation operation. Current read-only MCP registration must not be widened merely by changing a descriptor label.
5. Persist success, failure or `unknown_effect` with provider receipt and sanitized error. On timeout, crash or lost connection, reconcile provider state or require an authorized user decision before retry. Never auto-repeat an ambiguous mutation. Charge approval-related model/tool calls and effect attempts to the SQL budget and keep an audit trail without secrets.
6. Only after production execution works, advertise `single_use_approvals` and show pending/decided/expired/unknown states in the Work UI and OpenAPI. Until then, keep `planExecutionSupported` rejecting approval and mutation tasks.

## Acceptance criteria

- [ ] A pending gate appears once, survives restart and is visible only to authorized principals in its project.
- [ ] Approve resumes the exact bound task once; deny, expire, changed arguments/schema/grant, and revoked project access prevent execution.
- [ ] Two API pods deciding or dispatching concurrently cannot consume one approval twice or produce two external effects.
- [ ] Unknown effect after a lost response is retained and never retried automatically; a receipt/reconciliation resolves it explicitly.
- [ ] Pure and read-only tool workflows keep working without approval, and unauthorised mutations remain blocked.

## Verification

Add SQL migration/store concurrency tests and two-pod HTTP integration tests with a fake side-effect MCP/provider that counts writes and can drop responses. Cover approve, deny, expiry, replay, binding substitution, schema/policy revocation, cross-user/project decisions, restart during a pending gate, restart after dispatch, unknown outcome, budget exhaustion and audit redaction. Run focused `go test -race` where feasible, full Go tests, `go vet`, and UI checks if UI changes. Record actual test commands/results in the completion document.

## Source anchors

`internal/apiserver/{work,work_runtime}.go`, `internal/workflow/api/service.go`, `internal/workflow/security/{approvals,mutations,guard}.go`, `internal/workflow/wscheduler/coordinator.go`, `internal/workflow/recovery/controller.go`, `internal/workflow/store/sql_store.go`, `internal/mcp/`, `api/openapi.yaml`.
