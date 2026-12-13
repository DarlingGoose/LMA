# PLT-03: Reactive widget runtime

Dependencies: PLT-02

## Objective and implementation
Extend the existing widget state and result_source mechanism with typed state, bounded dependency graphs, conditional sources, debounced read-only refresh, cancellation and stale-response suppression. Define explicit state lifetime and persistence; keep secrets out. Support deterministic state transitions and source status. Reject cycles and uncontrolled fan-out; never trigger mutations implicitly. Preserve manual/polling modes and snapshot semantics.

## Acceptance criteria
Test rapid search changes, dependency cycles, cancellation, concurrent edits, offline connectors, snapshot behavior and no model calls during UI interactions.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
