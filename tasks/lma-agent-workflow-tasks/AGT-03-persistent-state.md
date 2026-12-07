# AGT-03 — Persistent workflow state and artifact references

**Status:** proposed / open  
**Dependencies:** AGT-01  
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
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
