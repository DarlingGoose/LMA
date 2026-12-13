# ACT-02: Compact activity panel and grouped tool calls

Priority: P0

Dependencies: ACT-01

## Objective
Compact activity panel and grouped tool calls for LMA chat without changing authorization or execution semantics.

## Implementation requirements
Replace the raw event list with a compact expandable activity summary, matching the references in layout rather than copying invented data.
- Show current runtime phase, elapsed time when available, tool count and meaningful failure/interruption status. Collapse successful historical activity by default; keep current status and actionable blockers visible.
- Group consecutive invocations by stable tool identity and parent operation, not display name alone. Preserve chronological order and parallel operation relationships. Each invocation updates one row in place.
- Expand groups to reveal individual calls, status, duration, sanitized arguments/results and artifact links. Lazy-load large outputs; use existing artifact access controls.
- Distinguish recovered errors from unresolved failures; do not label a call successful merely because transport finished. Use neutral styling for routine activity, warning for interruption, red for actual failure.
- Use deterministic runtime labels; only show semantic milestones when supported by explicit events. No extra model call required. Keep the chat scroll stable and avoid layout jumps during streaming.

## Acceptance criteria and tests
Render 12 calls with 10 completed and 2 rejected as one group with accurate counts. Expand to inspect both failures; verify repeated calls, mixed tools, parallel calls, missing metadata, reload and large histories. Test narrow viewport and stable scrolling.

## Agent handoff
Inspect the current repository and identify affected files first. Reuse existing abstractions, implement the smallest compatible change, add tests, run relevant lint/build/test commands, and report changed files, test results, migration impact and unresolved issues. Do not invent paths or replace working infrastructure unnecessarily.

## Completion (2026-12-13)
- Replaced the raw activity list with a compact, expandable panel showing phase, elapsed time, call totals and visible blockers. Consecutive calls group by parent turn, connector, server and tool identity; individual calls retain status, duration and operation ID.
- Added explicit application failure handling for tool results with nonzero exit codes and an artifact ID in bounded activity metadata. Stored output loads only when opened through the existing authenticated, conversation-scoped endpoint. Raw arguments and inline results remain outside the activity event record; the panel states when they are unavailable.
- Suppressed duplicate tool badges on structured-event messages while preserving legacy messages and memory badges. No schema migration was needed beyond ACT-01.
- Verification: `node --experimental-strip-types app/utils/activity.test.mjs`, `npm run typecheck`, `npm run build`, `go test ./internal/chat ./internal/apiserver`, `node tests/browser/activity-browser.mjs` (360 px fixture), and `git diff --check` passed. The browser fixture covers the 12-call group, both rejected calls, narrow width and on-demand artifact display.
