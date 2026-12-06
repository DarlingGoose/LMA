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
