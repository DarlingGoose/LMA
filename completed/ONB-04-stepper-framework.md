# ONB-04 — Resumable first-run setup with Nuxt UI Stepper

Priority: P1 · Dependencies: ONB-02, ONB-03

## Objective

Replace the old checklist modal with a focused, accessible, optional guided setup route. The guide is an introduction and preference editor, not a gate to the application.

## Implementation

- Add `pages/onboarding.vue`, `layouts/onboarding.vue`, `composables/useOnboarding.ts` and components under `components/onboarding/`. Use installed Nuxt UI 4 `UStepper`, controlled current step, buttons, cards and semantic theme colors. Use a compact mobile progress label/vertical stepper if seven labels do not fit. Reuse `BrandMark` and docs links; no new UI framework.
- Step order and stable IDs: Welcome (`welcome`), Devices (`devices`), Workspaces (`workspaces`), Storage & memory (`storage-memory`), Reliability (`reliability`), Tools & coding (`capabilities`), Finish (`finish`). Tasks 05/06 implement step contents. Welcome explains LMA's four pillars and the hosted gateway vs self-hosted distinction, plus the fact that device setup and every optional capability can be deferred.
- Provide persistent Skip setup and Help links; Back, Continue, Skip step, and Finish. Skipping leaves actual settings untouched. Back restores current values/draft selections without repeating side effects. Allow reviewing prior steps; future step navigation must not silently mark prior steps complete. Explicit completion can leave deferred configuration tasks outstanding.
- On ordinary successful authentication, after auth and eligibility are resolved, offer setup to new `not_started` or `in_progress` accounts. For interrupted sessions show resume or skip. Skip/finish goes to `/overview`; explicit protected deep link or invitation flow takes precedence and never forces a detour. Add a shared post-auth destination resolver for registration, password login and TOTP. Returning users respect start page preference (implemented in ONB-07); setup state errors must not block access to LMA.
- Persist progress through ONB-02 API, not localStorage; hydrate account-scoped progress only after auth resolution, reset state on identity change, handle conflicts with reload/resume. Preserve acknowledged completed/skipped steps on reload; unsaved form fields may be lost unless deliberately stored as safe draft metadata. Do not store secrets or permission grants in draft state.
- Actual settings are loaded from existing APIs. On Continue, save only explicitly selected changes; on failure remain on the step, show retry/skip, preserve confirmed writes and never report success for failed operations. Only after required writes succeed mark the step complete. Avoid reissuing side effects on reload/back/retry. Use loading and disabled states to prevent duplicate submissions.
- Finish summarizes actual saved preferences and pending tasks separately, including devices/model readiness, selected features, and next steps. No device/feature is required to finish; finishing never grants permissions. If completion/skip persistence fails show an explicit retry and a non-blocking Continue to LMA fallback with clear warning that dismissal was not saved.
- Replace account menu Setup guide with a link to `/onboarding` (manual revisit always allowed); remove `OnboardingChecklist.vue` and old modal state after replacement. Revisit terminal state in review mode; do not reset status implicitly. Provide explicit Restart guide action with clear explanation that settings remain unchanged. Retire obsolete localStorage dismissal key safely.
- Use accessible step names, progress announcement, focus management on navigation, keyboard support, labeled controls, no forced animations, and visible error states. No public page should initialize account onboarding.

## Acceptance criteria

- [ ] First ordinary login can see the guide; skipping and completion persist across browsers; existing accounts are not forced through it.
- [ ] No connector changes, failed device requests or new guide versions reopen onboarding.
- [ ] All seven steps are navigable on phone/desktop, with global and per-step skip and Back.
- [ ] Reload resumes acknowledged progress; account switching and concurrent tabs cannot mix state.
- [ ] Settings failures, progress conflicts and persistence outages have clear recovery paths, and never block the application.
- [ ] Explicit deep links, TOTP, registration and invitation handling remain intact.
- [ ] Account menu can revisit or explicitly restart without resetting actual preferences.

## Tests

Test new/legacy accounts, direct route, auth redirects, reload/resume, skip, completion, manual revisit/reset, per-step write errors, optimistic concurrency, no connectors, and keyboard/mobile navigation. Use test doubles for API and connector state; do not require physical hardware for these tests.

## Completion — 2026-12-07

- Created `ui/app/layouts/onboarding.vue`, `ui/app/composables/useOnboarding.ts`, `ui/app/pages/onboarding.vue`, `ui/app/components/onboarding/WelcomeStep.vue`, and `ui/app/components/onboarding/FinishStep.vue`.
- Built the 7-step `UStepper` flow (with compact mobile progress bar & step chips, heading focus management, and screen-reader progress announcements), persistent Skip setup / Help links, review mode for terminal states, explicit Restart guide (which never mutates actual settings), optimistic concurrency conflict reload banner, and non-blocking error fallbacks.
- Wired `ui/app/pages/login.vue` post-auth destination resolution through `resolvePostAuthDestination` for password login, registration, and TOTP while preserving explicit deep links and invitation routes.
- Replaced the account menu Setup guide modal trigger with `/onboarding` in `ui/app/layouts/default.vue`, updated `ui/app/pages/index.vue`, retired `lma-onboarding-dismissed:<userID>` on hydration, and removed `ui/app/components/OnboardingChecklist.vue`.
- Verification: `node --test tests/routing.test.ts tests/onboarding-links.test.ts`, `npm run typecheck`, and `npm run build` passed.
