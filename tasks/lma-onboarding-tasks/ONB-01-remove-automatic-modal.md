# ONB-01 — Stop connector-driven onboarding interruptions

Priority: P0 · Dependencies: none

## Objective

Remove the existing automatically displayed modal without waiting for the new onboarding system. Keep the current setup guide accessible manually until ONB-04 replaces it.

## Current behavior

`ui/app/layouts/default.vue` initializes connectors/workspaces, starts connector events, then opens `OnboardingChecklist` if the connector list is empty and `localStorage[lma-onboarding-dismissed:<userID>]` is absent. `useConnectors.refresh()` returns its cached list on failure, so an initial failed request can look like an empty account. `OnboardingChecklist.vue` uses a modal and only its explicit finish path emits dismissal. The chat page already offers a device empty-state action.

## Implementation

- Remove the automatic modal trigger from `initAuthenticatedState()` and any equivalent route, sign-in, reconnect or device watcher. Do not remove connector refresh, workspace initialization or SSE lifecycle.
- Preserve the explicit account menu Setup guide action. Until ONB-04, keep the modal as a manually invoked guide only; close/Escape must work normally. Remove misleading required-to-finish language; commands are prerequisites for local inference, not account access.
- Separate connector loading, confirmed empty, stale/unreachable, offline, at-capacity and available states. Never infer successful discovery from a cached empty response or a connection event before a valid snapshot. Use existing `stale`, `loading`, `lastUpdatedAt` and connector status classifications where appropriate; extend minimally if needed.
- Chat with no permitted usable models should offer inline Connect a machine, Setup guide and documentation actions. Keep history, navigation, workspace/settings access usable. A connected files-only or MCP-only connector must not count as an available Ollama model.
- Ensure account changes clear user-scoped stale state and old event streams; prevent in-flight responses from the previous account overwriting the current one.
- Do not treat the legacy localStorage flag as authoritative. Leave migration/retirement to ONB-02/04.

## Acceptance criteria

- [ ] No automatic onboarding modal appears on first login, returning login, reload, connector loss or fetch failure in the interim implementation.
- [ ] Manual setup guide is still accessible and dismissible without connecting hardware.
- [ ] Existing connector/workspace initialization and updates still work.
- [ ] Empty and failed states are visibly distinguishable; existing conversations remain accessible where their storage is available.
- [ ] Logging out and switching accounts cannot display the previous account's connector state.

## Tests

Cover zero connectors, only offline connectors, only non-model connectors, successful model discovery, initial API failure and later recovery, SSE reconnect, explicit guide open/close and account switching. Run frontend typecheck and build. Add focused tests using the repository's established test approach or introduce a minimal harness with justification.
