# PLT-07: Unified actions and secure resources

Dependencies: PLT-02, PLT-03, PLT-04

## Objective and implementation
Extend action contracts for tool invocation, state changes, source refresh, navigation, dialogs, copy, download, safe links, authentication and send-to-chat. Resolve arguments server-side from validated state and item IDs; do not accept arbitrary tool names or arguments from clients. Introduce approved resource origins and safe resource loading with SSRF protection, redirect checks, MIME/size limits, caching and scoped authenticated access. Generalize provider-specific safety policies only through trusted enforceable policy hooks; preserve existing audio guard. Distinguish read-only and mutating actions and retain approval/audit paths.

## Acceptance criteria
Test malicious URLs, DNS rebinding/redirects, forged item IDs, stale selections, unauthorized actions, approval replay, resource revocation and existing audio safety.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
