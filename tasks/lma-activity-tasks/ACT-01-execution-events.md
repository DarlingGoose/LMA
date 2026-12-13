# ACT-01: Structured execution events and lifecycle states

Priority: P0

Dependencies: None

Status: In progress (2026-12-13)

## Progress
- Added versioned, metadata-only `activity_event` companions to the existing chat SSE stream and active-turn replay buffer. Known tool lifecycle events carry a stable `call_id` as `operation_id`; payloads omit arguments, results, and raw errors.
- Chat tool activity rows now update by `call_id` instead of matching only tool names.
- Unit tests cover event mapping, bounded names, approval rejection, and terminal turn states.
- Remaining: durable structured history after the active stream ends, a full client reducer for duplicate/out-of-order events and terminal precedence, round-vs-tool budget reason, reconnect and concurrency acceptance checks, and comprehensive legacy adaptation.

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
