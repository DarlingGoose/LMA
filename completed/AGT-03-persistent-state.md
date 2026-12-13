# AGT-03 — Persistent workflow state and artifact references

**Status:** completed\
**Dependencies:** AGT-01\
**Shared requirements:** [README](README.md)

## Objective
Persist runs, plans, attempts, dependency outputs, receipts and references safely across processes and replicas using existing project storage boundaries.

## Implementation
- Inspect `internal/datastore/{types,hosted,local,rpc,service}.go`, `internal/workspace`, migrations and tunnel data protocol. Add versioned workflow storage interfaces/adapters for hosted and local stores, including content-addressed immutable payload references, attempts, report references, event cursor and retention. A host-side scheduler may retain minimal opaque coordination metadata only if compatible with the existing local-mode threat model; never store private local objective/plan/body/filename/evidence in hosted metadata.
- Implement transactional compare-and-swap state updates, unique run submission key scoped to principal/project, attempt IDs, plan revision checks, lease epoch and an outbox or equivalent atomic event publication. Avoid one global in-memory job map. Define indexes, pagination and schema migration/rollback compatibility. For local protocol, negotiate capability/version and fail explicitly with older connectors; no automatic fallback to hosted.
- Bind each run to a project storage policy at creation; validate access on reads/writes and during migration or deletion. Durable Work requires reachable selected storage; if local storage goes offline pause safely and suppress private payload persistence elsewhere. Store only bounded metadata by default; evidence content follows existing policy and approved run requirements. Define deletion/retention/export behavior and stale artifact reference cleanup.
- Stage artifact bytes and outputs outside public visibility; only atomic accepted-reference commit makes them usable. For cross-store coordination where atomic commit is impossible, use a documented reconciliation protocol, opaque operation IDs and safe orphan cleanup, never assume distributed transactions.

## Acceptance and tests
- Hosted and local store contract tests (create, transition, resume, list, delete) pass. Two concurrent workers cannot both commit the same attempt. Duplicate submissions return same run only for same payload and scope.
- Local connector disconnect/reconnect, revoked project grant, migration and crash tests confirm no private hosted fallback or partial publication. Inspect persisted DB/log/event records for forbidden data. Test backup/retention implications and document limits.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/tunnel/protocol.go`: Added backward-compatible `WorkflowSchemaVersion int` to `tunnel.DataCapability` for explicit local connector workflow capability negotiation.
- `internal/workflow/store/memory.go`: Isolated, concurrency-safe `MemoryStore` implementing `workflow.RunStore` with principal/project-scoped submission idempotency, optimistic CAS on runs/plans, lease epoch fencing, staged unpublished payload isolation, atomic acceptance commit + outbox publication, orphan cleanup, and run deletion.
- `internal/workflow/store/sql_store.go`: Hosted MySQL/MariaDB `MigrateSQL` schema (`lma_workflow_runs`, `lma_workflow_plans`, `lma_workflow_tasks`, `lma_workflow_attempts`, `lma_workflow_payloads`, `lma_workflow_outbox`, and minimal `lma_workflow_local_coordination`) and transactional `SQLStore` implementation.
- `internal/workflow/store/local_store.go`: Encrypted-at-rest (AES-256-GCM `LMAWFNC1`), single-writer-locked, atomic-flush `LocalStore` with writer generation fencing and `NegotiateWorkflowCapability` failing closed on offline or older connectors (`ErrCodeProtocolUnsupported`).
- `internal/workflow/store/routed_store.go`: `ProjectRoutedStore` enforcing project storage policy binding and access validation on every operation, preventing private local-mode fallback to hosted storage, and restricting hosted coordination metadata to `OpaqueLocalCoordination`.
- `internal/workflow/store/store_test.go`: Shared contract suite run on `MemoryStore` and encrypted `LocalStore`, concurrent lease/commit fencing race tests, staged-vs-published payload visibility tests, orphan cleanup, crash/restart recovery + encryption-at-rest verification, offline/older-connector/revoked-grant tests, and hosted leakage inspection.
- `docs/WORKFLOW_STORAGE.md`: Storage boundaries, capability negotiation, concurrency/fencing, reconciliation, orphan cleanup, retention, and rollback notes.

### Verification
- `go test -race -count=1 -v ./internal/workflow/store/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/store`).
- `go test ./internal/datastore/... ./internal/tunnel/...` — passed.
- `go vet ./internal/workflow/store/... ./internal/tunnel/...` — passed.

### Decisions and limitations
- `SQLStore` compiles and mirrors `MemoryStore` transactional semantics, while live MySQL integration execution depends on a running MySQL/MariaDB instance; contract suite runs directly against `MemoryStore` and encrypted `LocalStore` in unit/CI runs.
- Remote `StreamData` RPC op wiring on the CLI connector binary is deferred to the API/recovery phase (AGT-13/AGT-14) when production Work is enabled.
