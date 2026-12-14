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

## Completion

Implemented typed local action contracts in `internal/plugins/widgets.go` and `internal/plugins/widget_actions_resources.go`, with browser dispatch in `ui/app/components/widgets/WidgetHost.vue` and `WidgetPackageFrame.vue`. Tool invocations continue through the MCP approval and audit path. Collection action arguments now resolve `$item` from a freshly verified source row; forged or stale item IDs fail before tool execution. Trusted action guards are registered by the server, preserving the audio volume safety check.

Added declared resource origins and source-backed image/file references. `internal/apiserver/widget_resources.go` authorizes each request against the current owner, revision, and source row, then fetches through DNS-checked pinned connections with exact-origin redirect checks, MIME and size limits, short scoped caching, and audit metadata. The standard renderer uses revocable blob URLs. See `docs/WIDGET_ACTIONS_RESOURCES_PLT07.md` for the manifest example, behavior, and limits.

Verification on 2026-12-14: `go test ./internal/plugins ./internal/apiserver ./internal/connector ./cmd -count=1` passed; `go test ./internal/apiserver -run TestWidgetRoutesThroughMCPAndAudit -count=1` passed after the final local-action endpoint regression was added. UI `npm run typecheck`, `npm run build`, `npm run test:widget-browser`, and `npm run test:component-browser` passed. A concurrent focused test initially failed during MariaDB installation because of temporary disk quota pressure; its isolated rerun passed. Tests cover URL validation, DNS and redirects, MIME and size, forged/stale IDs, unauthorized and revoked resources, approval replay, existing audio safety, and browser resource rendering.

Limits: the proxy supports PNG, JPEG, WebP, GIF, PDF, and plain text up to 8 MiB. It does not provide video range streaming or PDF preview; those remain in WGT-11. Rich custom-view and agent interaction parity remains in PLT-08.
