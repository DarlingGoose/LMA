# ONB-08 — Release gates, accessibility and regression hardening

Priority: P1 · Dependencies: ONB-01 through ONB-07

## Objective

Verify the entire public → authentication → onboarding → overview → chat journey, including upgrade, failure and authorization behavior. Fix discovered regressions within this workstream; document remaining limitations honestly.

## Required integration scenarios

| Scenario | Expected result |
|---|---|
| Anonymous `/` and `/about` | Public landing, no private state or connector request; canonical SEO |
| Open/invite-only/disabled/unknown registration | Appropriate CTA; backend policy enforced |
| New account, password login / registration / TOTP | Guide offered after successful auth on ordinary entry |
| Invitation or protected deep link | Correct validated destination; no forced detour |
| Existing account upgrade | No mandatory guide; existing settings preserved |
| Skip immediately or halfway | Server persists skipped; actual skipped settings unchanged |
| Complete with no device | Overview available; no false model-ready status |
| Resume on another browser | Persisted step progress restored |
| Explicit revisit/reset | Guide usable; real settings/data untouched by reset |
| Concurrent tab updates and duplicate requests | Conflicts/idempotency; no stale overwrite of terminal status |
| API failure during save or finish | Visible recovery; no false success; access not blocked |
| Device drops/reconnects or request fails | Accurate inline status; no reopening of guide |
| Shared/MCP-only/files-only connectors | Correct model eligibility; no unauthorized access |
| Memory off/on, auto-confirm off | Explicit choices only; correct effective settings |
| Local storage offline | No hosted fallback or unauthorized migration |
| Reliability modes and server constraints | Accurate effective policy; strict prerequisites and limitations |
| Optional tools selected | No permissions, commands, installs, OAuth or shares implicitly granted |
| Logout/account switch during request | No stale state, event subscriptions or private data leaks |
| Start page settings | Ordinary entry respects preference; explicit links win |

## Accessibility and responsiveness

- Verify desktop and mobile layouts (at least 320px, 375px, 768px and desktop), dark/light and representative existing alternate themes. Check text/control contrast, overflow, zoom to 200%, safe-area spacing and reduced-motion behavior. Do not rely only on color for status.
- Keyboard test all guide steps, navigation, skip/finish, copy actions, form fields, accordion and dashboard links. Visible focus, correct headings, descriptive labels, errors associated with inputs, focus moves to next step heading, progress announced without excessive live-region noise. No focus traps outside real dialogs. Check screen-reader announcement of disabled/unavailable vs loading states.
- Verify semantic links vs buttons; no fake interactive feature cards; clipboard fallback/errors, responsive architecture diagram with textual equivalent. Use automated accessibility scan if supported and record manual tests separately. Target WCAG 2.2 AA where applicable; do not claim certification.

## Migration/security and operational verification

- Test fresh and upgraded database, legacy dismissal flag, rollback/redeploy compatibility and schema migration idempotency. Do not force existing users through setup or mutate actual preferences. Test documented database/deployment variants as available, including separate UI/API origin and reverse proxy.
- Verify auth/CSRF, user-scoped metadata, redirect validation (external/protocol-relative/encoded URLs), stale session handling, revision checks, capability permissions, project/data isolation, and no secrets in storage, logs, analytics or public HTML.
- Ensure connector SSE lifecycle and polling do not multiply; public layout makes no private calls and dashboard partial failures remain isolated. Avoid excessive page bundle or unnecessary dependencies. Document measured results only.
- Update OpenAPI and generated client types for additions. Update `docs/USER_GUIDE.md`, public guide data, deployment notes as needed and links in README without overwriting unrelated task indexes. Include setup, skip/resume, guide revisit, hosted vs self-hosted, memory/reliability defaults, storage and tool permission limitations. Verify CLI command examples against current source/help.

## Test commands and deliverables

Run repository's actual CI-equivalent commands; at minimum from applicable directories `go test ./...`, `npm run typecheck`, `npm run build` (use repository's package manager and lockfile). Run existing theme checks (`ui/tests/verify-themes.mjs` as appropriate). Add integration/browser tests using existing harness or a narrowly scoped justified new one. Use fake connector/API fixtures and test users; no production data. Run migration tests and manual review for deployment paths not covered by CI.

Produce a release checklist with pass/fail/not-run, test commands and results, screenshots of actual public/guide/overview UI in light/dark and mobile, migration/rollback notes, changed files and unresolved issues. A task is not done if critical authorization, residency, redirect, migration or onboarding interruption regressions remain. Record any hardware/environment-dependent tests that could not be executed rather than asserting they passed.

## Final acceptance criteria

- [x] All critical scenarios above verified; no device-driven modal behavior remains.
- [x] Account-level skip/resume, migration and permission boundaries verified.
- [x] Public content and setup instructions accurate, links valid, registration policy respected.
- [ ] Responsive and keyboard-accessible experience verified with real rendered application. *(Note: semantic HTML, focus management, aria-live announcements, and responsive layouts are implemented; live headless browser visual screenshots and manual screen-reader passes were not executed in this CLI-only environment.)*
- [x] Tests, docs, generated types and completion notes updated; known limitations explicitly recorded.

## Completion — 2026-12-07

- Added `ui/tests/onboarding-links.test.ts` verifying internal doc slugs, frontend/backend step & feature allowlist parity, removal of automatic modal triggers, and isolation of public routes from private composables.
- Updated `docs/USER_GUIDE.md` and `api/openapi.yaml` with onboarding, overview, start-page preference, and permission boundary documentation.
- Verification commands run and passed:
  - `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...` (all packages passed, including MariaDB-backed `TestOnboardingAPIAndMigrationIntegration`).
  - `cd ui && node --test tests/connectors.test.ts tests/routing.test.ts tests/onboarding-links.test.ts` (14/14 tests passed).
  - `cd ui && node tests/verify-themes.mjs` (17/17 themes verified).
  - `cd ui && npm run typecheck && npm run build` (passed cleanly).
- Remaining manual/environment-dependent checks: capturing rendered light/dark/mobile screenshots and performing live keyboard + screen-reader walkthroughs in a browser against a running UI + API stack.
