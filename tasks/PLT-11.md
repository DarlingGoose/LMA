# PLT-11: Plugin SDK, packaging and conformance

Dependencies: PLT-04, PLT-05, PLT-06, PLT-07, PLT-08

## Objective and implementation
Extend existing CLI and plugin store with package manifests, dependency lockfiles, capability requirements, validation, fixture testing, preview, install/upgrade/rollback and diagnostics. Support single YAML and modular packages. Publish schema and authoring skill for humans and agents. Include searchable compact capability metadata and examples. Build unrelated generic fixtures: catalog search, telemetry, and account-backed task management; one shared custom component package must be consumed by at least two fixtures. Add migration guidance and compatibility tests for existing manifests. No provider-specific code in core.

## Acceptance criteria
Test clean installation with transitive components, offline validation, version mismatch, permission review, rollback, agent authoring and full chat/dashboard interaction without provider-specific frontend changes.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
