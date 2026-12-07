# AGT-08 — Parallel execution and distributed scheduling

**Status:** proposed / open  
**Dependencies:** AGT-03, AGT-04, AGT-07  
**Shared requirements:** [README](README.md)

## Objective
Execute independent tasks concurrently without bypassing connector capacity or double-consuming shared budgets.

## Implementation
- Schedule ready nodes across API pods using shared durable leases, fencing epochs and bounded worker pools. Reuse `internal/scheduler` capacity admission, existing priorities, queue/cancellation and residency hints. Do not reserve a GPU slot while waiting for approvals, local storage, dependencies or a different GPU; avoid nested admission deadlocks with reliability verifier/repair calls.
- Provide per-run, actor/project and server concurrency caps and resource-aware fairness; deterministic serial fallback. Fan-out uses only accepted immutable inputs; fan-in deterministic order. Account tokens, tool calls, retries, elapsed time and artifact bytes via AGT-11 shared budget, with transactional reservations and actual usage reconciliation. Unknown usage cannot be treated as free. No oversubscription across pods.
- Worker heartbeats, lease expiry, fencing and CAS ensure stale worker cannot commit after reassignment. Remote effect may have happened even if lease expires; preserve uncertain outcome, reconcile or require human decision; no blind retry. Separate pure computation from external mutation dispatch. Recheck auth before commit and release resources on all paths.
- Emit privacy-safe task/queue events; don't stream worker prompts or drafts in verified-only mode. Report queue/resource wait and actual execution separately. Parallelism is optional, not required for Work.

## Acceptance and tests
- Multi-pod simulation with competing leases, stale worker, crash, queue cancellation and shared budget exhaustion. Diamond graph runs eligible branches concurrently with fake capacity and never exceeds cap. Single connector at capacity queues rather than bypasses policy.
- Test mixed generation and verification on same constrained device does not deadlock; no duplicate external effect on worker crash. Race tests; measured scheduling traces with fake clock and optional live connectors.

## Completion
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
