# AGT-27 — Coding, review and integration experience

**Status:** Completed\
**Dependencies:** AGT-21–26; completed AGT-14/15/19\
**Shared contract:** [README](../tasks/README.md)

## Completion
Completed 2026-12-07.

### Implementation references
- `internal/workflow/api/integrations.go` & `integrations_test.go`: Added write-only secret vault endpoints (`GET/POST /v1/projects/{projectId}/secrets`, `DELETE /v1/projects/{projectId}/secrets/{secretId}`), event subscription endpoints (`GET/POST /v1/projects/{projectId}/event-subscriptions`), and signed GitHub webhook receiver (`POST /v1/webhooks/github/{subscriptionId}`). Verified zero secret canary leakage in HTTP responses.
- `api/openapi.yaml`: Documented template validation, secret vault, event subscription, and GitHub webhook endpoints.
- `ui/app/composables/useWorkflow.ts`: Added `CodingAutonomyLevel`, `SecretMetadata`, `EventSubscription`, and secret/subscription API helpers.
- `ui/app/pages/work/integrations.vue`: Added Nuxt UI 4 integration page with masked write-only credential form (cleared immediately on submit/error), branch protection policy notice (no override for main/default/protected refs), and disabled-by-default webhook automation toggles.
- `ui/app/pages/work/index.vue` & `ui/app/pages/work/templates.vue`: Added General / Local Coding / PR Code Review workflow modes (defaulting to `suggest` for coding and `read_only` for review), repository/PR inputs, link to `/work/integrations`, and coding/verify/Git capability presets in the template builder.

### Verification
- `go test -race -count=1 -v ./internal/workflow/api/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/api`).
- `npm run typecheck` (in `ui/`) — passed with exit code 0.

### Limitations
- Automated browser E2E and visual theme/mobile screenshot tests were not executed in this environment.
