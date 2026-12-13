# WGT-02: Live data and direct action runtime

Dependencies: WGT-01

## Objective
Implement this layer of the generic LMA widget system without breaking existing plugin behavior.

## Requirements
- Reuse existing connector tunnel, tool executor, RBAC, credentials, approval and audit infrastructure. Do not introduce an unrestricted command endpoint.
- Define provider adapter interfaces for one-shot reads, polling and optional event/stream subscriptions. Normalize structured results into timestamped envelopes with sequence, status, data and sanitized error. Validate size and schema; preserve text/log output as bounded data.
- Implement authenticated subscribe/unsubscribe, snapshot and action APIs using existing transport conventions. Multiplex subscriptions by authorization scope, connector, source revision and canonical arguments; never share private data across principals without proven equivalent authorization.
- Poll only while visible subscribers exist; deduplicate, enforce minimum intervals, concurrency limits, deadlines, backoff, cancellation and bounded queues. Keep bounded ring-buffer history and cap bytes/samples; coalesce metrics, preserve bounded log ordering and signal dropped events. Handle reconnect, sequence gaps, offline/stale state and authorization revocation.
- Direct UI actions resolve server-side from registered widget instance and action ID; validate event values and arguments, reauthorize every invocation, enforce confirmations and existing approvals, rate-limit and audit actor/origin/result. Never trust client-supplied tool names or read-only flags. Refresh affected sources after success; surface failures without claiming success.
- Audio reference actions must enforce safe volume in actual execution: cap destination at 15% before route/unmute/start, preserve lower volume, abort if safety checks fail. Explicit increases only; no automatic increase. Ensure playback paths use the guard, not just slider limits.
- Keep live data out of model context by default; allow explicit bounded snapshot reads via authorized tools. Do not persist telemetry indefinitely by default.

## Acceptance criteria
- Multiple equivalent subscribers share one polling loop; last unsubscribe cancels it. Different users/connectors/arguments remain isolated.
- Tests cover reconnect, stale data, timeout, malformed output, backpressure, permission revocation, forged actions and confirmation bypass.
- Direct actions require no inference and generate normal execution audit records; failed audio safety checks prevent routing/playback.

## Completion
Inspect repository first, reuse existing abstractions, add automated tests and documentation, run relevant checks, and report changed files, test results and unresolved limitations. Do not mark complete on scaffolding alone.

## Progress (2026-12-12)
- Implemented server-resolved snapshot, approval, and action routes. They reuse MCP authorization, schema validation, rate limiting, approval consumption, and execution audit; browser requests contain widget IDs and event/state values, not tool names.
- Added authenticated polling subscriptions shared by user, connector, source revision, and resolved arguments. They have concurrency and history caps, backoff, stale/recovery behavior, revocation cleanup, and visibility-driven lifecycle in the Widgets page.
- Added a destination volume guard for audio widget routing/playback actions and a server-derived widget origin in MCP call audit.
- Added focused unit/race tests for binding and event validation, malformed source output, polling cancellation/history/stale/recovery/revocation, and volume safety. Go package tests and Nuxt build/typecheck pass.
- A two-pod connector/MariaDB integration test now exercises snapshot authorization, forged action rejection, approval creation and single use, subscription ownership, unsubscribe, and widget audit origin.
- The integration fixture also emulates a failed audio volume read and verifies that the route command never runs. Native event/stream adapters remain unavailable because no provider exposes those capabilities yet; the manifest validator rejects those refresh modes. Real Cider and PipeWire services were unavailable for device-level validation.


## Completion record (2026-12-13)

Implementation: `internal/apiserver/widgets.go`, `internal/apiserver/widget_subscriptions.go`, `internal/apiserver/widgets_integration_test.go`, `internal/widgetdata/audio_test.go`.

Verification: `go test ./internal/plugins ./internal/widgetdata ./internal/chat` passed; focused widget API tests and UI build/typecheck were reported during implementation. Remaining hardware-specific and browser end-to-end coverage is tracked in WGT-05.
