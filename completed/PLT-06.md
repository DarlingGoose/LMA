# PLT-06: Generic collections and accessible component vocabulary

Dependencies: PLT-03, PLT-04

## Objective and implementation
Add or extend repeated item templates, stable keys, item-scoped bindings, pagination/cursors, sorting, filters, selection and detail navigation. Add reusable accessible forms, search, range/date controls, media/file previews, charts and responsive layouts as needed; prioritize collection and form primitives over breadth. Expose meaningful labels, roles, values, units, table headers, focus order, keyboard operation, screen-reader announcements and text alternatives. Provide semantic equivalents for charts and visual-only data. Keep rendering bounded and virtualize large collections where useful.

## Acceptance criteria
Test two unrelated catalog fixtures, keyboard-only navigation, screen-reader semantics, mobile layout, empty/error/loading states, large collections and stable item identity.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.

## Completion (2026-12-14)

- Added bounded `list` and `table` collection fields for stable row keys, local paging, sorting/filtering, selection, item-scoped detail templates, and reactive source cursors. Added native `form` and `date` controls, accessible chart data labels, and distinct collection loading, empty, stale, and error states. The renderer caps loaded rows at 1,000 and each visible page at 100.
- Collection actions carry the selected key as `$event.value`. The server verifies that exactly one row with that key exists in a fresh authorized source snapshot before the existing grant, approval, schema, and audit path can invoke the tool. Definition validation bounds fields, page size, cursor binding, and tree size.
- Added the [collection contract and example](../docs/WIDGET_COLLECTIONS_PLT06.md), browser fixtures for two unrelated catalogs and cursors, unit validation/event tests, and an API integration test for valid and forged selections.
- Verified `go test ./internal/plugins ./internal/apiserver ./internal/connector ./cmd -count=1` (before the final focused integration addition), `go test ./internal/plugins ./internal/apiserver -run 'TestCollectionAndFormVocabularyValidation|TestWidgetActionEventTypes|TestWidgetRoutesThroughMCPAndAudit' -count=1`, `npm --prefix ui run test:widget-browser` at desktop and mobile widths, `npm run typecheck`, and `npm run build`. Typecheck exits successfully but prints a pre-existing Vue language plugin load warning.
- Large remote catalogs should expose source cursors because the artifact API intentionally returns only a small inline preview above 32 KiB. File/PDF previews and media controls remain with WGT-11 and PLT-07; PLT-06 reuses the existing safe image node.
