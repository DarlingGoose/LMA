# PLT-05: Custom component packages and isolation

Dependencies: PLT-04

Status (2026-12-14): Complete. See [the declarative component package contract](../docs/COMPONENT_PACKAGES_PLT05.md).

## Objective and implementation
Support user-authored declarative composite components first: typed props, slots, events and reusable trees built from registered primitives. Allow packages to export components independently of plugins and bundle them with plugins. Define a future opt-in executable component tier only if necessary; do not load arbitrary Vue/JS into the host. If implemented, isolate in sandboxed origin/iframe with restrictive CSP, validated message protocol, no ambient credentials/network/storage, explicit capabilities and host-mediated actions. Require semantic accessibility and agent interaction contracts for every custom component; reject unsupported packages or provide a safe fallback. Apply resource quotas, integrity checks, trust review and revocation.

## Acceptance criteria
Test reusable components across unrelated plugins, nested dependencies, schema errors, hostile content, permission bypass, keyboard access, agent action parity and missing-component fallback.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.

## Completion (2026-12-14)

- Added typed props, named slots, semantic events, nested declarative component trees, and the `declarative` runtime to the versioned component contract. Packages export components as standalone `kind: component` manifests or alongside plugin tools/widgets.
- The connector expands only pinned, installed component versions into existing widget primitives. Missing, tampered, invalid, or revoked components produce an inert accessible fallback. Nested action events must be explicitly forwarded to a widget action; the existing server approval and audit path remains in charge of invocation.
- Added bounded template and expansion quotas, local version revocation and restore commands, and browser fallback for unexpanded Store previews. Existing sandboxed HTML widget views remain opt-in; no package JavaScript is loaded into the host.
- Tests cover reuse by unrelated plugins, nested dependencies, slots, typed/binding errors, hostile nodes and text, event permission boundaries, keyboard contract validation, exact version selection, revocation, tampering and fallback. Verified `go test ./internal/plugins ./internal/connector ./cmd ./internal/apiserver -count=1`, a subsequent `go test ./internal/plugins ./internal/connector ./cmd -count=1`, and UI typecheck, build, component/browser and widget/browser fixtures.
- Current limits: dynamic props are string bindings; composite trees cannot declare local widget state inputs. Component code export is deliberately unsupported; WGT-08 remains the isolated opt-in HTML view path.
