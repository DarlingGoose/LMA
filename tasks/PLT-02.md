# PLT-02: Structured results and artifact retrieval

Dependencies: None (may run in parallel)

## Objective and implementation
Unify existing tool receipts, structured outputs, projections and artifact references across command, HTTP and MCP. Provide bounded inspect/read/page operations for authorized agents and widgets; return useful compact summaries and stable IDs rather than opaque references. Preserve provenance, timestamps, partial/error status and output schema. Separate model, UI and full artifact projections without duplicating storage unnecessarily. Treat returned text as untrusted data. Support typed resource references and explicit truncation metadata.

## Acceptance criteria
Test large results, exact ID recovery by a small model, pagination, expired references, cross-user access, malformed output, verifier receipts and context budgets.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
