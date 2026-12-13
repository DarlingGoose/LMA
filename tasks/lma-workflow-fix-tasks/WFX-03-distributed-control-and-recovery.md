# WFX-03 — Cross-pod control and restart recovery

**Status:** Planned\
**Priority:** P0 for multi-pod Work\
**Dependencies:** Current Work runtime; coordinate unknown mutation outcomes with WFX-01

## Objective

Make pause, cancel, resume, connector loss and server restart deterministic when the API request lands on a different pod from the worker. Resume safe work without duplicate model/tool effects or stale writes.

## Implementation plan

1. Replace the process-local cancellation hook as the only control signal with a durable run control revision or event. The worker polls or subscribes during long operations and passes cancellation to the connector tunnel. API control endpoints persist the desired state first; they must not depend on being routed to the worker's pod. Define acknowledgement and bounded latency for active model/tool calls.
2. Review the MariaDB `GET_LOCK` ownership and `LeaseEpoch` fencing together. Document lock acquisition failure, lock loss, database disconnect and handoff. Give each worker an owner/lease record or equivalent heartbeat so another pod can distinguish a live worker from a crashed one. A stale worker must be unable to commit an output after takeover.
3. On startup and periodic scan, reconcile all nonterminal run/attempt states. Respect active leases; recover expired pure/read-only work after the configured timeout. Preserve budget reservations, staged payload integrity and event ordering. Do not mark a run failed merely because its model connector is temporarily offline; surface `waiting_resource` and retry when availability returns.
4. Handle planner and model routing failures with a bounded retry policy that distinguishes transient connection errors from invalid plans, authorization failures and exhausted budgets. Record attempt counts and next retry time in durable state; prevent hot loops and retain a clear diagnostic.
5. For external mutations, use WFX-01's persistent outcome record. On an ambiguous result, enter `unknown_effect`; reconcile before any repeat. Pause/cancel cannot retroactively undo a dispatched external effect, and UI/API must say so.
6. Verify graceful shutdown: stop new dispatch, cancel/finish active safe calls, release locks, and leave resumable state. Add operational metrics for queued, waiting, active, recovering and unknown-effect runs, plus readiness that reflects project/model/storage dependencies.

## Acceptance criteria

- [ ] Pause/cancel/resume from pod B controls a run executing on pod A within a documented bound; terminal state and event stream agree.
- [ ] A worker crash or restart recovers safe work once; stale attempts cannot commit; budgets and accepted artifacts survive.
- [ ] Two pods scanning the same run never execute it concurrently, including during lock loss and reassignment.
- [ ] A disconnected model or tool yields a recoverable diagnostic and resumes when available; an invalid contract or revoked access does not retry endlessly.
- [ ] An ambiguous external effect remains blocked until reconciled or explicitly resolved.

## Verification

Build a two-pod MariaDB integration fixture with controllable fake Ollama and MCP connectors. Inject cancellation during planning, generation, validation and tool execution; pause/resume from the other pod; kill a worker before/after output commit; drop the connector mid-call; restart API and connector; make the DB lock unavailable; and test stale-lease fencing. Assert call counts, event cursor replay, final state, budget usage and artifact hashes. Include focused race tests, full Go tests and `go vet`.

## Source anchors

`internal/apiserver/work_runtime.go`, `internal/workflow/api/service.go`, `internal/workflow/recovery/controller.go`, `internal/workflow/wscheduler/coordinator.go`, `internal/workflow/store/sql_store.go`, `internal/workflow/security/sql_budget.go`, `internal/tunnel/`.
