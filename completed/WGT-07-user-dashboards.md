# WGT-07: User-created widget dashboards

Dependencies: WGT-01 through WGT-04. WGT-06 supplies store previews and Add to Overview; its widget catalog can also feed the dashboard picker.

## Objective
Let users create and review additional dashboards of plugin widgets alongside the default Overview page.

## Requirements
- Keep `/overview` as the default dashboard and preserve its existing built-in cards. Provide a clear path from Overview to a dashboard list and an active dashboard, with create, open, rename and delete actions for user-created dashboards. Deletion needs an explicit confirmation and must not uninstall plugins or delete chat messages.
- Let users add an authorized widget from a catalog, a store listing after installation, or an existing chat widget to Overview or a chosen dashboard. Allow multiple instances of one widget with separate parameters, connectors and modes. Make the chosen destination clear before saving.
- On each dashboard, support move, resize, configure, refresh and remove. Persist per-user layout, order, widget instance references and workspace/project scope. Establish a sensible default layout on desktop and mobile, and avoid inaccessible drag-only controls.
- Show a dashboard list with names, scope, widget count and last edited time so users can review what they have. Empty dashboards should guide users to add a widget. Provide navigation between dashboards without losing unsaved layout changes.
- Reuse WGT-03's renderer and WGT-02's subscription/action path. Subscribe only to visible widgets, cap concurrent polling and resource use across dashboards, and stop updates when a dashboard is left. No model inference is needed to view, arrange, refresh or operate widgets.
- Reauthorize each widget when opening a dashboard or invoking an action. Handle offline connectors, revoked access, removed plugins and missing revisions with explicit states and a way to remove or replace the affected widget. Never expose private widgets from another user or workspace.
- Add API/storage contracts and tests for ownership, dashboard CRUD, widget placement, layout updates, reload, project switching, revocation and disconnect. Document migration from any WGT-04 Overview pins without data loss.

## Acceptance criteria
- A user can create two named dashboards, add different widget instances to each, return later and see the saved layouts and current authorized data.
- Overview still shows its built-in cards and optionally added widgets. A widget can be moved or copied between destinations without changing its parent plugin installation.
- Dashboard lists and pages show only authorized user/workspace content; offline or revoked widgets show truthful states and do not keep polling.

## Completion
Inspect repository first, reuse the widget contracts and existing Overview conventions, run relevant backend and frontend checks, and report changed files, results and remaining limitations. Do not mark complete on route scaffolding alone.


## Completion record (2026-12-13)

Implementation: `internal/apiserver/widget_named_dashboards.go`, `ui/app/pages/dashboards/index.vue`, `ui/app/pages/dashboards/[id].vue`, `ui/app/composables/useNamedWidgetDashboards.ts`.

Verification: `go test ./internal/plugins ./internal/widgetdata ./internal/chat` passed; focused widget API tests and UI build/typecheck were reported during implementation. Remaining hardware-specific and browser end-to-end coverage is tracked in WGT-05.
