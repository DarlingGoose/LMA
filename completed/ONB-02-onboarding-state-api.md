# ONB-02 — Account-level onboarding persistence

Priority: P0 · Dependencies: ONB-01

## Objective

Persist onboarding independently of connector health, browser and workspace storage. Support new accounts, legacy accounts, resume, completion, skip and explicit restart.

## Backend contract (proposed)

Use the existing authenticated user/profile persistence and migration conventions. Inspect schema, DAO and account creation paths before selecting a table or profile extension. Do not store metadata in a project-local data connector, as onboarding must work before one exists.

```go
type OnboardingState struct {
    UserID string // derived from authenticated actor, not request body
    Version int
    Status OnboardingStatus // not_started, in_progress, skipped, completed
    CurrentStep string
    CompletedSteps []string
    SkippedSteps []string
    SelectedFeatures []string
    Revision int64
    UpdatedAt time.Time
    CompletedAt *time.Time
}
```

Proposed API (reconcile naming with existing API):

| Method | Path | Behavior |
|---|---|---|
| GET | `/v1/user/onboarding` | Current account state and guide eligibility |
| PATCH | `/v1/user/onboarding` | Update progress, feature interest and current step |
| POST | `/v1/user/onboarding/complete` | Explicitly finish guide |
| POST | `/v1/user/onboarding/skip` | Persist global dismissal |
| POST | `/v1/user/onboarding/reset` | Explicitly restart guide, not actual settings |

Use stable step IDs: `welcome`, `devices`, `workspaces`, `storage-memory`, `reliability`, `capabilities`, `finish`. Feature IDs must be bounded and allowlisted. Use existing auth, CSRF/origin protection, request limits, errors and generated API types. No user ID is accepted from clients. Document responses and conflict semantics in OpenAPI.

## State rules

- New accounts are `not_started`; legacy accounts are migration-marked `skipped` or otherwise explicitly ineligible for automatic prompting. Determine eligibility using an explicit migration/account creation marker, never connector count or browser flags. Handle registration, invitations and other account creation mechanisms.
- `not_started` → `in_progress` → `completed` or `skipped`. Direct skip is valid. Completion is explicit and does not require any connected device or optional settings. Repeated terminal requests are idempotent. Terminal state cannot be reopened by delayed PATCH; only explicit reset can restart.
- Completed and skipped step sets must be disjoint. A step may be revisited without implicitly reapplying a preference. Validate IDs, version, lengths, transitions and timestamps. Set timestamps server-side.
- Use revision-based optimistic concurrency or existing equivalent to prevent cross-tab overwrites. Return conflict with enough information to reload; never silently overwrite newer state. Account-level guide status is independent of actual capabilities.
- Version upgrades do not automatically reset completed/skipped users. Unknown old step IDs get a deterministic migration/resume fallback. Future feature announcements are separate.
- Store only onboarding metadata and feature interest. Do not duplicate actual memory/reliability preferences, secrets, local paths, commands or storage contents. Settings are saved through their existing APIs and failures remain visible.
- Explicit reset clears guide progress only. It does not revoke tools, delete data, create workspaces or modify any settings. Preserve intentional user choices in actual settings.
- Legacy localStorage dismissal is not a reliable new-account signal; ignore or remove the retired key after safe migration, and never resurrect skipped accounts.

## Acceptance criteria

- [ ] Progress survives reloads, new browser/device, logout/login and unavailable inference/storage connectors.
- [ ] Existing accounts never receive mandatory first-run onboarding after migration; new accounts can start it.
- [ ] Two users cannot read or modify each other's state.
- [ ] Concurrent updates, duplicate requests and delayed updates after skip/complete behave safely.
- [ ] All state transitions and migration rules are covered by tests; API schema and client types updated.
- [ ] No feature is enabled as a side effect of progress updates or reset.

## Tests

Add backend handler, persistence, migration, authorization and concurrency tests; test unauthenticated requests, invalid IDs/versions, payload bounds, repeat skip/complete, reset, restart and cross-account isolation. Validate old DB upgrade and new installation using repository-supported database modes. Run `go test ./...` or document environment-specific failures and run relevant packages.

## Completion — 2026-12-07

- Added `internal/apiserver/onboarding.go` with MariaDB tables `lma_schema_migrations`, `lma_user_onboarding`, and `lma_user_ui_preferences` (kept separate so onboarding reset never mutates actual preferences).
- Implemented `MigrateOnboardingState` with a one-time idempotent backfill (`onboarding_v1_legacy_backfill`) that marks pre-existing accounts as `skipped` and `guide_eligible = FALSE`, while `InitNewAccountOnboarding` (wired into `HandleRegister` in `internal/apiserver/registration.go`) initializes new accounts as `not_started` and `guide_eligible = TRUE`.
- Implemented authenticated browser-session endpoints in `internal/apiserver/server.go`: `GET/PATCH /v1/user/onboarding`, `POST /v1/user/onboarding/complete`, `POST /v1/user/onboarding/skip`, `POST /v1/user/onboarding/reset`, and `GET/PUT/PATCH /v1/user/preferences` (`start_page`). Enforced step/feature allowlists, disjoint completed/skipped sets, bounded JSON payloads, optimistic concurrency (`expected_revision` -> `409 Conflict` with latest `state`), terminal state protection, and idempotent repeat `complete`/`skip`.
- Updated `api/openapi.yaml` and `ui/app/types/api.ts`.
- Verification: `internal/apiserver/onboarding_test.go` (`TestOnboardingValidationHelpers` + MariaDB-backed `TestOnboardingAPIAndMigrationIntegration`) and full `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...` passed.
