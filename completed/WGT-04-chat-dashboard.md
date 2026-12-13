# WGT-04: Chat, dashboard and widget lifecycle integration

Dependencies: WGT-01, WGT-02, WGT-03

## Objective
Implement this layer of the generic LMA widget system without breaking existing plugin behavior.

## Requirements
- Add compact model-facing `search_widgets` and `show_widget` tools through existing tool discovery. Search authorized widgets by name/description/capabilities; paginate and cap results. Show accepts registered widget ID, connector, validated parameters and supported mode; resolve ambiguity rather than guessing.
- `show_widget` creates a server-validated typed message block with instance ID, definition revision, connector/installation reference, parameters and mode. Do not parse arbitrary model markdown or tool stdout as trusted widget definitions. Integrate streaming message events, storage, reload, export and existing clients with backward-compatible fallback text.
- Support snapshot and live modes; interactive controls and streaming are capabilities, not mutually exclusive modes. Snapshot stores bounded authorized data with timestamp; live reauthorizes on mount. Persist references, not ongoing samples or credentials. Handle removed plugins, revoked access and unavailable revisions gracefully.
- Make `/overview` the default widget dashboard. Let users add widgets from the authorized catalog or a chat widget, change parameters/connector, reorder/resize and remove them while keeping the existing Overview cards available. Persist responsive layout and widget instances per user/workspace following existing ownership conventions. Reuse the same renderer for chat, Overview and optional sidebar. Pinning must not broaden access. Named dashboard management is covered by WGT-07.
- Preserve compact widget references through conversation compaction; exclude live updates and full definitions from prompts. Explicit model snapshot reads must be bounded and subject to normal tool budgets. Widget display must not imply that the model inspected its data.
- Support multiple instances with distinct parameters and connector selection. No inference for rendering, refresh, pinning or user control actions.

## Acceptance criteria
- Small-model flow can search then show a widget with two compact calls; invalid IDs and unauthorized connectors fail safely.
- Chat widget survives reload and compaction; an Overview widget and its layout persist; historical snapshot remains distinct from live values.
- Tests verify typed block streaming, legacy fallback, revocation, plugin removal and zero inference for direct interactions.

## Completion
Inspect repository first, reuse existing abstractions, add automated tests and documentation, run relevant checks, and report changed files, test results and unresolved limitations. Do not mark complete on scaffolding alone.


## Completion record (2026-12-13)

Implementation: `internal/chat/widget_tools.go`, `internal/apiserver/widget_chat.go`, `internal/apiserver/widget_dashboard.go`, `ui/app/pages/overview.vue`, `internal/chat/widget_tools_test.go`.

Verification: `go test ./internal/plugins ./internal/widgetdata ./internal/chat` passed; focused widget API tests and UI build/typecheck were reported during implementation. Remaining hardware-specific and browser end-to-end coverage is tracked in WGT-05.
