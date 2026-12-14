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

## Completion

Added a persistent owner-scoped widget instance registry and versioned state in `internal/apiserver/widget_instances.go`. New chat widgets register when `show_widget` succeeds; dashboard saves register placements; reading older chat and dashboard records backfills them for the connector owner. The instance API exposes bounded discovery, semantic inspection, declared source reads, validated state replacement, refresh, tool actions, and navigation references. Mutations require the current version and a UUID idempotency key; a replay with different input fails. The server resolves the current connector widget revision on each use and continues to call the existing MCP action path. Agent interaction cannot supply approvals. Actor attribution is included in instance audit events.

Added compact agent tools in `internal/chat/widget_tools.go` for instance discovery and use. `WidgetHost.vue` and `WidgetPackageFrame.vue` load shared state, persist human edits, use the instance action path, and poll for version changes. The standard view remains available as an accessible fallback; the new `/widget-instances/{id}` page opens an existing instance. Saved snapshots allow inspection and source reads while rejecting mutations. The API and limits are documented in `docs/WIDGET_INSTANCE_INTERACTION_PLT08.md`.

Verification on 2026-12-14: `go test ./internal/plugins ./internal/apiserver ./internal/chat ./internal/datastore ./internal/connector ./cmd -count=1` passed. After the final registration, audit, and removal changes, `go test ./internal/apiserver -run 'TestWidgetInstanceActorAttribution|TestWidgetRoutesThroughMCPAndAudit' -count=1` passed. UI `npm run typecheck`, `npm run build`, `npm run test:widget-browser`, and `npm run test:component-browser` passed. Integration tests cover discovery, same-instance human/agent handoff in both directions, reload persistence, conflicts, idempotency, plugin allowlists, cross-user isolation, approval denial, snapshot restrictions, refresh, audit actor, and placement removal. The browser fixture covers visible agent-to-human state updates and human edits; existing browser fixtures cover keyboard and accessibility tree behavior.

Limits: live synchronization polls every two seconds. Agent source output is capped at 16 KiB; larger results use artifact inspection. A failed chat turn or deleted locally stored chat may leave a registry entry until later cleanup; each use still rechecks connector ownership and revision. Idempotency records are retained for seven days and capped at 1,024 recent operations per instance.
