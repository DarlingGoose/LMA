# LMA — onboarding, public landing and overview implementation

Repository: [DarlingGoose/LMA](https://github.com/DarlingGoose/LMA). These eight agent-ready tasks are a separate workstream from the numbered reliability tasks. The `ONB` prefix avoids collisions with the existing task index. Based on the previously reviewed `main` branch; inspect the current checkout before editing. No implementation or runtime testing is included in this archive.

## Product goal

Replace connector-driven onboarding interruptions with an account-scoped, resumable, skippable first-run guide. Introduce a public product landing page and an authenticated overview that remain useful without connected devices. Present LMA through four pillars: Compute, Context, Capabilities and Trust.

## Execution order

| Task | Scope | Dependencies | Priority |
|---|---|---|---|
| [ONB-01](ONB-01-remove-automatic-modal.md) | Remove automatic modal | None | P0 |
| [ONB-02](ONB-02-onboarding-state-api.md) | Persistent onboarding state and API | 01 | P0 |
| [ONB-03](ONB-03-public-landing-and-routing.md) | Public landing, registration policy and routing | 01 | P1 |
| [ONB-04](ONB-04-stepper-framework.md) | Guided setup framework | 02, 03 | P1 |
| [ONB-05](ONB-05-device-workspace-setup.md) | Device and workspace steps | 04 | P1 |
| [ONB-06](ONB-06-memory-reliability-capabilities.md) | Storage, memory, reliability, OpenCode and tools | 04, 05 | P1 |
| [ONB-07](ONB-07-authenticated-overview.md) | Authenticated dashboard | 02–06 | P1 |
| [ONB-08](ONB-08-release-regression-accessibility.md) | End-to-end release hardening | 01–07 | P1 |

## Shared decisions

- Use the existing Nuxt 4 and Nuxt UI 4 stack (`@nuxt/ui` ^4.4.0 at review time), current `BrandMark`, semantic theme tokens, existing icons and composables. No additional UI framework. Check installed component APIs and lockfile before use.
- `/about` is the canonical public overview; `/` remains Chat for authenticated users and redirects anonymous visitors to `/about` after auth resolution. `/overview` is authenticated. `/onboarding` is authenticated with a dedicated minimal layout. `/login`, `/doc/*` and invitation routes preserve their existing behavior. Do not move chat to a new URL in this workstream.
- Ordinary first authentication for eligible new accounts offers setup once; completion or skip goes to Overview unless a validated protected destination takes precedence. Returning users can choose Chat (backward-compatible default), Overview or last safe visited application page. Explicit links always win. Existing users are never forced through setup.
- No device is required to finish, skip or explore the UI. A connected device is not the same as a ready model. Feature interest is not configuration, authorization or availability.
- Onboarding metadata is stored at the server/account level independently of project storage and actual settings. Current settings and effective policies remain authoritative. Never persist credentials, local repository paths or arbitrary commands in onboarding metadata.
- Keep long-term memory opt-in and automatic confirmation off by default; recommend Fast reliability but do not apply it without explicit selection; existing default remains Off. Cross-device verification, command execution, folder access, tool authorization and sharing must not be implicitly enabled. Existing security checks remain active even with reliability Off.
- Existing users' settings are not changed by migration, visiting a guide, skipping, or browsing feature cards. Use existing APIs and extend only missing contracts. For multi-step saves, show failures and preserve successful operations; no silent success or duplicate side effects.
- Public content must accurately distinguish local inference from server-hosted storage/control-plane traffic; do not claim fully local processing, zero data exposure or guaranteed accuracy. Use only shipped features and real screenshots or clearly labeled illustrations. Respect open/invite-only/disabled signup policy.

## Implementation protocol for agents

Read current repository conventions, `api/openapi.yaml`, auth and storage implementations, completed task notes and relevant docs before editing. Treat proposed type and endpoint names as contracts to reconcile with the existing API. Record actual files changed, migrations, compatibility decisions, test commands/results and remaining limitations in the repository's task-completion convention. Do not mark acceptance criteria passed without running the corresponding checks. Avoid unrelated redesigns and preserve security and project boundaries. No task should require access to production secrets or real user data.

Useful source anchors: `ui/app/layouts/default.vue`, `ui/app/components/OnboardingChecklist.vue`, `ui/app/middleware/auth.global.ts`, `ui/app/pages/login.vue`, `ui/app/pages/index.vue`, `ui/app/pages/settings.vue`, `ui/app/pages/devices.vue`, `ui/app/pages/workspaces/index.vue`, `ui/app/composables/useAuth.ts`, `useConnectors.ts`, `useWorkspaceContext.ts`, `useReliabilityPreferences.ts`, `ui/app/data/docs.ts`, `docs/USER_GUIDE.md`, `docs/DEPLOYMENT.md`, `docs/HEADLESS_ENROLLMENT.md`, `docs/OPENCODE_WORKSPACE.md`, `docs/RELIABILITY.md`.
