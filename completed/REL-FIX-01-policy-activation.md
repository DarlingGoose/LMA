# REL-FIX-01 — Make effective policies schedule the intended validators

Priority: P0. Dependencies: none.

## Problem
`internal/reliability/policy.go` enables model verification for Balanced/Strict but the observed `ResolveTurnReliability` in `internal/chat/reliability_coordinator.go` only populates citation and receipt validators. `Engine.Evaluate` plans from required/optional lists. `internal/chat/service.go` subsequently replaces the policy with scoped preferences, so fixing just the first resolver may not fix actual turns.

## Implementation
- Trace all preset, preference, project, conversation, request and server-constraint paths including queued follow-ups and schema-bearing turns. Find all assignments to effective policy and validator lists.
- Centralize final validator-plan resolution after preference layering, preserving explicit overrides and mandatory server restrictions. Distinguish omitted and explicit empty lists. Do not silently downgrade Strict when independent verification is unavailable or forbidden.
- Off: no extra validation/inference; Fast: deterministic citation/receipt checks, schema if supplied; Balanced: schedule semantic verification for applicable factual/grounded tasks; Strict: require semantic verification for applicable factual tasks and an authorized independent verifier. For nonfactual profiles, explicitly record applicability and reason; do not claim factual coverage.
- Ensure a model-verification-disabled server policy cannot be bypassed. Report a clear configuration conflict or unavailable check rather than silently accepting Strict.
- Schema validators must be selected when a schema is supplied, including via scoped preferences; verify request schema is also forwarded to generation where supported, without breaking tool calls.
- Keep plan generation deterministic and reuse it in chat and other managed paths. Expose effective planned names to reports (coordinate with 06).

## Acceptance tests
- Table-driven tests for all four modes, inherited and explicit preferences, server caps, supplied schema, and explicit overrides.
- Handler-level test with saved Balanced preference and no per-turn override reaches semantic check; Strict with no independent verifier fails/abstains explicitly. Fast and Off invoke no additional model calls.
- Test queued follow-ups inherit the intended policy or documented snapshot semantics.

## Done
One authoritative plan resolver, production call sites wired, no policy bypass, tests proving actual engine plan (not just preset fields).

## Completion — 2026-12-07

- `reliability.ResolvePolicy` selects the final validator plan after layering preferences and enforces server caps/allowlists. It distinguishes omitted validator lists from explicit empty lists, adds schema checks for schema-bearing turns, records non-factual profile applicability (`semantic_not_applicable_profile:<profile>`) in `UncheckedScope`, and rejects Balanced/Strict factual verification when server policy disables model verification.
- `chat.Service.HandleStreamTurn` now resolves turn reliability once through `resolveScopedPreferences` (removing the duplicate pre-preference `ResolveTurnReliability` call so inherited non-factual profiles under server-disabled model verification are not falsely rejected). Chat preferences, per-turn resolution, managed app inference, and fixture evaluation all use the shared planner. Schema-only chat turns forward the schema to Ollama generation; explicit tool turns retain their tool round without sending `format` alongside tools.
- Tests:
  - `internal/reliability/policy_plan_test.go`: table-driven tests across all four modes, inherited/explicit preference layers, server caps (`MaxMode`, `AllowModelVerification`, `MandatoryValidators`, `AllowedValidators`), schema overrides, mode-switch resets, and `TestNonFactualProfileRecordsUncheckedScope`.
  - `internal/chat/reliability_prefs_test.go` and `internal/chat/reliability_coordinator_test.go`: scoped preference + schema selection, creative profile under server-disabled model verification, and finalizer coverage.
  - `internal/apiserver/chat_integration_test.go`: MariaDB-backed HTTP streaming integration tests covering saved Balanced preference reaching semantic verification, Strict withholding drafts without an independent verifier, Off and Fast making zero extra model calls, schema forwarding and schema+tools compatibility, and queued follow-ups inheriting live conversation preferences at dispatch (documented in `docs/RELIABILITY.md`).
- Verification: `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...` and targeted `-race` tests for `./internal/reliability/...` and `./internal/chat/...` passed.
