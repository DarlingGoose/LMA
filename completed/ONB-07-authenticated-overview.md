# ONB-07 — Authenticated overview and setup dashboard

Priority: P1 · Dependencies: ONB-02 through ONB-06

## Objective

Give users an actionable overview of their AI environment that remains useful without inference devices. Surface setup progress, operational status and actual capabilities without interrupting Chat.

## UI and data

Add `/overview`, navigation item Overview, `useOverview.ts` and small components under `components/overview/`. Reuse `useConnectors`, `useWorkspaceContext`, `useReliabilityPreferences`, existing conversation and settings APIs; inspect actual contracts. Prefer parallel independent requests and per-section errors over a blocking aggregate request. Avoid a new backend aggregation endpoint unless measurement justifies it. Do not duplicate SSE streams or poll private data on public routes. Scope data to the authenticated account and authorized workspace/project; respect local datastore offline behavior and existing filters.

### Sections

| Section | Content and action |
|---|---|
| Header | Your AI environment; workspace/project switcher; start chat |
| Summary | Connected devices, permitted available models, accessible workspaces, active/queued requests where authoritative data exists |
| Quick actions | New chat, connect device, new project, coding session, settings |
| Getting started | Resume/revisit guide; account created, model ready, workspace selected, preferences reviewed, requested optional setup tasks |
| Devices | Online/offline/busy/queued/stale statuses, permitted model counts, connector ownership/shared distinction, Devices link |
| Workspaces | Personal/shared list, active project, pending invitations and permitted storage state |
| Configuration | Memory opt-in/candidate review, current storage, reliability effective mode, OpenCode/MCP/files status |
| Recent conversations | Authorized recent project conversations; links to actual existing conversation selection mechanism |

- Cards display unknown/loading/unavailable separately from confirmed zero. Count only permitted models; define deduplication/counting semantics explicitly (e.g. model routes rather than unique model names). Do not show invented active-request statistics or infer healthy model readiness from unrelated capabilities. For absent endpoints omit metric or show unavailable.
- Show independently the guide status (not started/in progress/skipped/completed), selected feature interest, configured status and current readiness. User may dismiss the checklist after skipping/completing; optional setup items do not count as mandatory. Completion status never regresses due to offline device. Keep resume/revisit available from account menu. Do not silently mark a capability enabled because a user visited a step.
- When no devices exist, prioritize Connect a machine and docs; allow creating projects, reviewing settings and accepting invitations. Offline local data sections explain their storage requirement and never fetch or write via hosted fallback. New chat action can open the chat interface with its existing no-model state. Coding action routes to setup if not configured.
- Use Nuxt UI 4 cards, progress, alerts, skeletons and empty states; current BrandMark/theme. Responsive mobile stack and desktop grid; actionable links, no decorative fake controls. Avoid dense dashboards and visual clutter. Use shared feature registry for labels/help links.
- Add account-level start page preference to existing user settings persistence (or minimal new endpoint consistent with current API): Chat (default), Overview, Last visited safe application page. Preserve direct `/` Chat semantics for signed-in users; preference only affects ordinary post-auth entry. First successful finish/skip lands Overview unless a protected deep link takes precedence. Store last route safely, exclude auth/onboarding/invite routes and sensitive query parameters; validate authorization on navigation and fall back safely. Prefer account-level preference; last page may be per-browser if documented and account-scoped. Do not store conversation text or secret query params.
- Add an optional, dismissible What's New pattern only if needed to introduce overview to existing accounts. Do not implement a mandatory release modal or reset their onboarding.

## Acceptance criteria

- [ ] `/overview` works with no devices and with partial API failures; no mandatory modal or forced connector configuration.
- [ ] Data matches backend authorized scope; stale/unknown values are clearly distinguished from zero and ready.
- [ ] Checklist reflects guide state and actual readiness independently; skipped/completed state is durable and not reset by disconnect.
- [ ] All cards/actions lead to working existing destinations or clearly documented new routes; local offline data remains private and unavailable rather than silently falling back.
- [ ] Start page settings persist and ordinary sign-in respects them; explicit deep links and `/` Chat remain backward compatible.
- [ ] Account switching, workspace/project switching, themes, mobile and keyboard work correctly.

## Tests

Test empty account, connected models, shared models, offline connector, stale responses, partial API failure, local datastore offline, unauthorized workspace, active project change, pending invitations, skipped guide, completed guide, account switching and all start-page settings. Verify links against actual routes and conversation selection mechanism. Run frontend typecheck/build.

## Completion — 2026-12-07

- Created `ui/app/composables/useOverview.ts`, `ui/app/composables/useUserPreferences.ts`, `ui/app/pages/overview.vue`, and modular components under `ui/app/components/overview/` (`OverviewSummaryCards`, `OverviewChecklistCard`, `OverviewDevicesCard`, `OverviewWorkspacesCard`, `OverviewConfigCard`, `OverviewRecentConversationsCard`).
- Added `Overview` to primary navigation and account menu in `ui/app/layouts/default.vue`, and added the account-level **Start Page After Sign-in** selector (`Chat`, `Overview`, `Last visited page`) in `ui/app/pages/settings.vue` backed by `GET/PATCH /v1/user/preferences`.
- Ensured independent per-section loading/errors, explicit permitted model route counts, local-offline residency enforcement (no hosted fallback), safe last-visited route tracking (stripping sensitive query params), and conversation links to `/?conversation=<id>`.
- Verification: `node --test tests/connectors.test.ts tests/routing.test.ts`, `npm run typecheck`, `npm run build`, and Go integration tests for `/v1/user/preferences` passed.
