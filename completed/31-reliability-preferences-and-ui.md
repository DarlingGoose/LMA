# Task 31: Reliability preferences and UI

**Status:** Proposed / not implemented

**Dependencies:** 25, 30.

## Objective and scope
Expose understandable controls and report details in the existing Nuxt UI.

### Integration points
`ui/app/pages/settings.vue`, `ui/app/components/ChatComposer.vue`, `ActivityTimeline.vue`, `ui/app/pages/index.vue`, `ui/app/types/api.ts`, existing preferences composables and workspace/project settings.

### Implementation
- Add server-backed user/project/conversation settings with explicit inheritance and permissions. Mode selector off/fast/balanced/strict, verifier selection auto/same/independent or authorized exact model, delivery mode, repair toggle, cross-device opt-in and advanced budgets. Show effective policy and server caps. Keep initial defaults compatible.
- Add compact per-turn override in chat composer; clearly explain added latency and data transfer before opt-in. Model availability and permissions come from existing inventory APIs.
- Extend activity timeline for validation/repair events and report per-check statuses, evidence links, actual verifier route, latency and token usage. Distinguish policy accepted from all claims verified. Display unsupported, contradicted, unavailable and unchecked states; no generic accuracy percentage.
- Provisional responses visibly marked and atomically replaced; verified-only shows activity without draft text; cancellation remains available. Make failed/rejected state clear and offer user-initiated retry, not auto tool replay.
- Support accessible keyboard navigation, screen readers, mobile layouts, light/dark themes and old server responses gracefully.

### Acceptance tests
- Policy inheritance and persistence, permissions, unavailable verifier, cross-device consent, SSE replacement/no flicker, cancellation and failure state; UI typecheck/build and existing theme checks.

## Cross-cutting constraints
- Preserve existing raw Ollama proxy behavior and existing API clients unless explicitly opted in. No connector protocol changes unless justified by a separate reviewed contract.
- All model/tool execution must use existing authorization, connector grants, routing and capacity admission; never bypass them. Cross-device transfer requires explicit policy permission, not just model access.
- Keep evidence and reports in the selected hosted/local datastore boundary. Do not put private content into operational logs or metrics. Unsaved turns remain unsaved.
- Respect context cancellation, bounded input/output sizes, time/token/call budgets, and scheduler release on every exit. Never replay side-effecting tools during repair or fallback.
- Treat retrieved text as untrusted data, not instructions; distinguish policy acceptance from factual truth. No invented confidence percentages.
- Add focused Go tests and integration tests as appropriate; run go test ./... and relevant UI checks; document any failures or migration requirements. Follow repository conventions and inspect current branch before editing.

## Definition of done
- Implementation, tests, contract/documentation updates and compatibility review complete.
- Record changed files, test commands/results, remaining limitations and follow-up work in the task completion notes.

## Completion

Completed 2026-12-06.

### Implementation references
- `internal/chat/reliability_prefs.go`, `internal/chat/service.go`, `internal/apiserver/server.go`: Added `lma_reliability_preferences` table migration, `ReliabilityPreferencesStore`, `GET/PUT /v1/chat/reliability/preferences` with explicit inheritance (`defaults -> user -> project -> conversation -> request` clamped by server ceilings), permission checks, fail-closed validation, and integration into `HandleStreamTurn`.
- `internal/chat/reliability_prefs_test.go`: Added tests for inheritance, server ceiling clamping, cross-device privacy clamping, repair toggle, unauthenticated denial, and invalid strategy fail-closed validation.
- `ui/app/types/api.ts`, `ui/app/composables/useReliabilityPreferences.ts`: Added reliability preference, report, and SSE types plus `useReliabilityPreferences` composable with graceful fallback for older servers.
- `ui/app/components/ReliabilityReportCard.vue`: Accessible report card distinguishing policy acceptance from universal factual certainty (no invented confidence percentages), displaying checked/unchecked scope, sanitized evidence links, failed tool calls, and a user-initiated Retry button on failed/rejected turns.
- `ui/app/components/ActivityTimeline.vue`: Extended timeline for `verification` and `repair` events.
- `ui/app/components/ChatComposer.vue`: Added compact per-turn reliability override popover with inline latency and data-transfer guidance.
- `ui/app/pages/settings.vue`: Added Reliability tab with personal/project scope selector, mode selector (`off`/`fast`/`balanced`/`strict`), verifier strategy (`auto`/`same`/`independent`/`exact`), delivery mode (`live`/`provisional`/`verified_only`), repair toggle, explicit cross-device opt-in consent notice, advanced budgets, and effective policy + server caps display.
- `ui/app/pages/index.vue`: Wired reliability SSE events (`verification_started`, `verification_check`, `repair_started`, `verification_finished`, `response_replaced`), provisional draft badge, atomic replacement, per-turn composer override, and `ReliabilityReportCard` rendering.

### Verification
- `go test -race -v ./internal/chat/... -run TestReliabilityPreferences` — passed.
- `go test -race ./internal/chat/... ./internal/reliability/...` — passed.
- `go build ./...` — passed.
- `cd ui && npm run typecheck && npm run build` — passed.

### Remaining limitations and follow-up work
- External application reliability opt-in and OpenAPI updates are scoped to Task 32.
- Model evaluation harness and adaptive routing are scoped to Task 33.
