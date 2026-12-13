# ACT-01: Structured execution events and lifecycle states

Priority: P0

Dependencies: None

Status: Complete (2026-12-13)

## Completion
- Added versioned, metadata-only `activity_event` companions to the existing chat SSE stream. Each carries a turn ID, stable operation ID, event ID, activity sequence, timestamp, source, kind, state and bounded payload. Tool, sandbox, model phase, retrieval, verification, repair, compaction, metrics and terminal turn events are represented without arguments, output or raw error text. Workflow runs retain their existing ordered durable outbox and SSE endpoint.
- Saved the normalized activity log with assistant messages in local and hosted stores. Conversation reload and cross-pod reads return the same events. The active-turn replay cursor remains monotonic after provisional text replacement. Legacy messages are adapted from stored tool receipts without exposing summaries.
- The browser reducer sorts, deduplicates and folds activity into one row per operation. First terminal state wins for each operation and the turn. Tool rows correlate by `call_id`; approval rejection, cancellation, interruption, context budget, round and call limits remain distinct. Metrics state explicit units and limits; absent context values remain unknown.
- Verified with `go test ./internal/chat ./internal/datastore`, the targeted two-pod chat API integration test, `node --experimental-strip-types app/utils/activity.test.mjs`, `npm run typecheck`, and `git diff --check`. The existing Vue language plugin warns during typecheck, which still exits successfully.

## Objective
Structured execution events and lifecycle states for LMA chat without changing authorization or execution semantics.

## Implementation requirements
Inspect existing chat streaming, tool receipts, workflow events and persistence before changing contracts. Extend existing contracts rather than introducing a parallel event bus.
- Define versioned events with turn ID, event ID, sequence, timestamp, operation ID, parent ID, source, kind and typed payload. Correlate tool start/update/end with a stable invocation ID; distinguish transport success from tool/application success.
- Model queued, running, waiting, approval-required, succeeded, failed, rejected, cancelled, interrupted and budget-exhausted states. Represent model generation, retrieval, tools, verification, compaction and workflows without tool-specific branching.
- Make terminal states authoritative; late or duplicate events must not resurrect completed operations. Distinguish round exhaustion from tool budget exhaustion and from a still-running final generation.
- Reuse durable history and reconnect mechanisms; provide deterministic replay and a legacy adapter where necessary. Bound payload sizes and redact credentials before serialization. Keep user/workspace authorization intact.
- Expose structured metrics with units, limits and unknown values; never infer missing timing or progress.

## Acceptance criteria and tests
Unit-test reducer transitions, duplicate/out-of-order delivery, reconnect, concurrent calls, cancellation, legacy events and both budget limits. Verify one invocation has one stable lifecycle and terminal state survives reload. Verify secrets never appear in emitted payloads.

## Agent handoff
Inspect the current repository and identify affected files first. Reuse existing abstractions, implement the smallest compatible change, add tests, run relevant lint/build/test commands, and report changed files, test results, migration impact and unresolved issues. Do not invent paths or replace working infrastructure unnecessarily.
