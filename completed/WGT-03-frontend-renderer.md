# WGT-03: Generic frontend widget renderer

Dependencies: WGT-01, WGT-02

## Objective
Implement this layer of the generic LMA widget system without breaking existing plugin behavior.

## Requirements
- Inspect existing frontend stack and reuse its components, theme, accessibility and state conventions. Build a single renderer mapping validated primitive types to trusted local components, not plugin-specific Vue files.
- Implement responsive layouts, metrics, charts, tables, lists, bounded log views and controls. Resolve safe bindings reactively with scoped collection items, typed formatting, units, null handling and conditional visibility. Render unknown or unsupported definitions with a safe fallback.
- Build shared subscription client/store with reference counting, visibility awareness, reconnect and cleanup on unmount. Display loading, empty, stale, offline, error and permission-denied states with last update time; never show sample values as live data.
- Controls invoke action IDs via runtime; debounce or commit sliders, prevent duplicate submissions, show pending/error states and reconcile authoritative values. Do not optimistically claim successful mutations. Confirmation UI follows server requirements.
- Sanitize markdown, restrict image URLs and media loading through approved policies, prohibit arbitrary HTML/JS/CSS and unsafe URL schemes. Enforce component/collection bounds and virtualize large logs/tables where needed.
- Provide widget host API usable in chat, dashboard and sidebar, including size constraints, snapshot/live modes and accessibility (keyboard, focus, labels, reduced motion).

## Acceptance criteria
- One renderer displays GPU metrics, system tables, music controls and logs using only manifest changes.
- Component and integration tests cover bindings, missing data, responsive layouts, action errors, malicious content and cleanup.
- Hidden/unmounted widgets release subscriptions; updates do not trigger model calls.

## Completion
Inspect repository first, reuse existing abstractions, add automated tests and documentation, run relevant checks, and report changed files, test results and unresolved limitations. Do not mark complete on scaffolding alone.


## Completion record (2026-12-13)

Implementation: `ui/app/components/widgets/WidgetNode.vue`, `ui/app/components/widgets/WidgetInstance.vue`, `ui/app/utils/widgetSubscriptions.ts`, `ui/tests/widgets.test.ts`.

Verification: `go test ./internal/plugins ./internal/widgetdata ./internal/chat` passed; focused widget API tests and UI build/typecheck were reported during implementation. Remaining hardware-specific and browser end-to-end coverage is tracked in WGT-05.
