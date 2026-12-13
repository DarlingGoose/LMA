# PLT-10: Bounded orchestration and transformations

Dependencies: PLT-02, PLT-07

## Objective and implementation
Audit existing workflow engine and reuse it for declarative multi-tool operations, projections, joins, filtering and bounded fan-out. Validate typed inputs/outputs, dependency graphs, concurrency, budgets and permissions. Do not create a second workflow engine or arbitrary scripting language. Preserve provenance and partial failures; require explicit approval for mutations.

## Acceptance criteria
Test bounded fan-out, cycles, timeout, partial failure, cancellation, authorization and reproducible transformations.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
