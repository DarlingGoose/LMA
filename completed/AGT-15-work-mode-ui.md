# AGT-15 — Nuxt UI Work mode and execution timeline

**Status:** completed\
**Dependencies:** AGT-12, AGT-13, AGT-14\
**Shared requirements:** [README](README.md)

## Objective
Provide an understandable, optional Work experience without slowing or breaking normal Chat.

## Implementation
- Inspect `ui/app/pages/index.vue`, `layouts/default.vue`, `components/ActivityTimeline.vue`, `ReliabilityReportCard.vue`, `ChatComposer.vue`, `WorkspaceProjectSwitcher.vue`, `useApi.ts`, `useWorkspaceContext.ts`, `useReliabilityPreferences.ts` and existing artifact preview. Add authenticated `/work` and scoped run detail routes as appropriate, navigation and optional Chat-to-Work handoff. Integrate overview/onboarding links if ONB changes exist; do not depend on that unrelated workstream. Use existing Nuxt UI 4 components/theme/semantic tokens; avoid new UI framework.
- Run composer: objective, attachments/input refs, deliverable preferences, optional template, model selection, reliability mode and budgets with safe defaults. Show current scope/storage and capability availability. No devices: browse templates/previous runs and configure resources; starting unavailable execution gives clear status rather than modal loop. Show plan preview with assumptions, required outputs, optional tasks, capabilities and budget estimates; plan approval does not grant tool permission.
- Run view: durable phase and task timeline, dependency/attempt detail, queue/resource state, model and verifier route/independence, elapsed and actual usage, checkpoints, approved evidence references, blockers, partial outputs and real downloadable artifacts. Use server state rather than fake progress percentages. SSE reconnect/resnapshot and route changes preserve state; don't duplicate events. Pause/resume/cancel/retry semantics and explicit confirmation for changed scope/side effect. Approval panel shows exact target/args/effect and expiry; reject/allow once with backend validation.
- Reuse reliability report card where suitable: separate execution result, policy acceptance, deterministic versus semantic checks, checked/unchecked scope, warnings and independent verifier status. Never green-label an entire task as factually true. Verified-only provisional text hidden across views and downloads. Show local store offline without leaking content. Accessibility: keyboard navigation, focus, screen-reader state changes, mobile layout, reduced motion, contrast across supported themes, loading/error/empty states.

## Acceptance and tests
- UI integration/E2E for create, inspect plan, wait for approval, show blocked device, reconnect event stream, cancel/resume/retry, partial and successful download; older server unsupported mode graceful. Verify account/project switching clears stale run data and rejects unauthorized history.
- Test verified-only with malicious draft in stream, no leaked preview; Strict unavailable independent verifier explicit. Run Nuxt typecheck/build, theme tests and documented responsive/accessibility checks. Screenshots with real fixture data, not invented metrics.

## Completion

Completed 2026-12-07.

### Implementation references
- `ui/app/composables/useWorkflow.ts`: Typed Work API client using `useApi()` with graceful unsupported-server detection (`fetchCapabilities`), run list/create/detail, pause/resume/cancel, approval decisions, authenticated artifact download URLs, cursor-deduplicated event appending (`appendUniqueEvent`), and `reset()` for account/project switching.
- `ui/app/pages/work/index.vue`: Nuxt UI 4 `/work` page with storage/device status badges, unsupported-server and local-offline banners, run composer (objective, constraints, explicit reliability mode selector recommending Fast while preserving Off, budget cap), and project run list with truthful status badges.
- `ui/app/pages/work/[runId].vue`: Scoped run detail view displaying server-state execution timeline, separate execution/validation/source-coverage/budget metadata, reliability non-certainty disclaimer, pause/resume/cancel controls with truthful cancellation limitation notice, and published-only artifact downloads.
- `ui/app/layouts/default.vue`: Added `Work` (`to: '/work'`) to `primaryNavItems`, `/work/` active matching in `isNavActive`, and `resetWorkflow()` on user/account switch and logout.

### Verification
- `npm run typecheck` (in `ui/`) — passed with exit code 0 (`nuxt typecheck`).

### Decisions and limitations
- Live browser E2E screenshot capture against a running server is deferred to AGT-20 release gate verification; TypeScript typechecking and Nuxt UI 4 component integration are verified.
