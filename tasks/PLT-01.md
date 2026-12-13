# PLT-01: Unified credentials and settings

Dependencies: None (may run in parallel)

## Objective and implementation
Audit existing OAuth, HTTP, command and MCP authentication and settings paths. Extend the existing broker rather than replace it. Support optional named credentials, API keys, bearer tokens, basic auth, OAuth and local secret references; defer additional protocols behind adapters. Generate accessible configuration and connection forms from typed schemas. Define owner/caller scope, account selection, project/connector overrides and precedence. Never expose secrets to models, widget state or artifacts. Bind injection to approved destinations and tool requirements; preserve shared connector trust and encrypted hosted/local storage.

## Acceptance criteria
Test missing credentials, multiple accounts, refresh races, revocation, redaction, cross-user isolation, offline failure and existing OAuth compatibility.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.

## Status (2026-12-13)

In progress. The [credential audit](../docs/PLUGIN_CREDENTIALS_PLT01.md) records the existing paths, the first named-OAuth and fail-closed implementation slice, and the remaining typed credential, storage, form, scope, and test work. Do not move this task to `completed/` yet.
