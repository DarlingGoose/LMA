# PLT-08: Human and agent widget interaction parity

Dependencies: PLT-02, PLT-03, PLT-04, PLT-06, PLT-07

## Objective and implementation
Give every persisted chat/dashboard widget a stable instance ID and authorized semantic inspection API. Expose compact paginated discovery, instance state, source data, component tree/semantic controls, action IDs, parameter schemas, enabled/disabled reasons and revision/state version. Add agent tools to inspect, read, set allowed state, invoke declared actions, navigate and refresh existing instances. Human and agent calls must use the same server-side validation, permission, confirmation and audit path; agents cannot approve their own restricted actions. Include actor attribution, optimistic concurrency, idempotency for mutations and clear conflict responses. Synchronize human and agent changes in the visible UI. Support historical snapshots as read-only unless explicitly converted to live. Keep agent tool descriptions compact and discoverable; do not require DOM access, screenshots or entire manifests. Expose accessible fallback data and actions when a custom component cannot render.

## Acceptance criteria
Test human-to-agent and agent-to-human handoff in the same chat widget, concurrent state conflicts, keyboard/screen-reader use, small-model discovery, approval denial, cross-user isolation, reload persistence and snapshot restrictions.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
