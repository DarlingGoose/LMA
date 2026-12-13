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
