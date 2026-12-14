# PLT-02: Structured results and artifact retrieval

Dependencies: None (may run in parallel)

## Objective and implementation
Unify existing tool receipts, structured outputs, projections and artifact references across command, HTTP and MCP. Provide bounded inspect/read/page operations for authorized agents and widgets; return useful compact summaries and stable IDs rather than opaque references. Preserve provenance, timestamps, partial/error status and output schema. Separate model, UI and full artifact projections without duplicating storage unnecessarily. Treat returned text as untrusted data. Support typed resource references and explicit truncation metadata.

## Acceptance criteria
Test large results, exact ID recovery by a small model, pagination, expired references, cross-user access, malformed output, verifier receipts and context budgets.

## Completion (2026-12-14)

Complete. The [implementation audit](../docs/STRUCTURED_RESULTS_PLT02.md) records the versioned result envelopes, bounded model/UI/page projections, typed references, explicit expiry, widget artifact retrieval and authorization, and verifier receipt provenance. Widget source results up to 256 KiB can be inspected through paged artifact reads; chat and widget artifacts are scoped to their owner and source. Existing v1 reads remain compatible.

Verification: `go test ./internal/chat ./internal/datastore ./internal/apiserver ./internal/reliability ./internal/plugins -count=1`; targeted widget API integration test after the final metadata change; UI typecheck, widget browser suite and production build; `git diff --check`. The optional `qwen3:8b` probe recovered the exact catalog ID after four bounded reads against an emulated tool contract. The Go integration tests cover the real storage and authorization paths.

Remaining scope: PLT-03 reactive widget work is tracked separately. Chat artifact expiry remains optional to preserve existing saved conversations; widget artifacts expire after one hour.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
