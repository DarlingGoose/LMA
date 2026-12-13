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

## Completion record (2026-12-14)

Implemented the versioned credential contract, encrypted hosted/local static credential storage, redacted settings API, schema-generated accessible form, account labels and named selection, owner/caller scope, project/connector precedence, shared connector trust, approved origin/header/environment injection, connector-local references, and fail-closed missing/offline behavior. Existing OAuth refresh and encrypted storage remain in use. See the [contract](../docs/PLUGIN_CREDENTIALS.md) and [audit](../docs/PLUGIN_CREDENTIALS_PLT01.md) for transport limits and migration notes.

Validation: `go test ./internal/datastore ./internal/pluginoauth ./internal/mcp ./internal/plugins ./cmd -count=1`; `go test ./internal/apiserver -run '^TestPluginCredentialHostedStorageAndBrowserIsolation$' -count=1`; `npm run typecheck`; `npm run build`; `node tests/browser/credential-browser.mjs`; `git diff --check`. The UI typecheck exits 0 with an existing Volar plugin warning, and the UI build exits 0 with a chunk-size warning.
