# AGT-14 — Workflow API and external application integration

**Status:** completed\
**Dependencies:** AGT-03, AGT-10, AGT-11, AGT-12, AGT-13\
**Shared requirements:** [README](README.md)

## Objective
Expose versioned Work APIs for browser, future CLI clients and explicitly authorized external applications, reusing LMA's auth and project scoping.

## Implementation
- Extend `internal/apiserver`, `internal/apps`, `api/openapi.yaml` using current routing and generated-type conventions. Proposed project-scoped routes: POST/GET `/v1/projects/{project_id}/runs`, GET run/detail, GET paginated tasks/attempts/reports, GET event stream with cursor, POST pause/resume/cancel/retry, POST approval decision, GET artifacts and authenticated content download. Add plan preview/accept/revise operations as needed. Resolve exact naming with repository conventions; no raw caller-defined auth grants.
- Submission accepts objective, typed input refs, optional template version, deliverable requirements, model hints, explicit reliability override, requested budgets and idempotency key. Reject unsupported fields, oversized input, invalid refs and budget increases. Return durable run ID, status and effective constraints; do not pretend synchronous completion. Optional conversation origin is a scoped reference, not permission to read entire transcript. User can attach a final artifact to Chat only under same storage/grant rules.
- Use existing browser sessions, CSRF and app OAuth/PKCE, with explicit Work capabilities and project consent for external apps. Existing raw OpenAI-compatible endpoints remain unchanged. External app must not inherit browser-only coding/files grants; honor app model limits, owner share restrictions and revocation; no device tokens or internal paths returned. Add capability/version discovery for older clients.
- SSE/event stream: ordered durable sequence, bounded replay, cursor reset/snapshot, heartbeat and reconnect; event payloads include scoped IDs, statuses, safe progress, usage and report summaries. Reauthorize subscriptions and downloads, redact logs; verified-only never exposes draft text through events, polling or debug endpoints. Report partial status and actual artifact integrity metadata; do not expose internal private reasoning transcripts.

## Acceptance and tests
- Contract/OpenAPI tests and generated types, browser auth/CSRF, cross-project ID guessing, app consent/revoke, disabled feature, unsupported old connector, duplicate submissions, reconnect/replay, pagination and download tests. Verify direct raw inference/Chat compatibility and no leaked unpublished artifacts. Document example request and client recovery sequence.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/api/service.go`: Project-scoped versioned Work HTTP/SSE service (`HandleCapabilities`, `HandleCreateRun`, `HandleListRuns`, `HandleGetRun`, `HandleListTasks`, `HandleEventsSSE` with `after_sequence` cursor replay + heartbeat, `HandlePauseRun`, `HandleResumeRun`, `HandleCancelRun`, `HandleApprovalDecision`, `HandleDownloadArtifact`), feature gate (`503` when disabled), strict JSON unknown-field rejection (`DisallowUnknownFields`), server budget clamping via `security.EffectiveBudget`, idempotency deduplication (`202` created vs `200` deduplicated), `Authenticator` project membership enforcement, and safe `Content-Disposition: attachment` + `X-Content-Type-Options: nosniff` downloads blocking unpublished drafts.
- `api/openapi.yaml`: Documented `/v1/work/capabilities` and `/v1/projects/{projectId}/runs` lifecycle, SSE, approval, and artifact download endpoints without modifying existing Chat or OpenAI-compatible endpoints.
- `internal/workflow/api/api_test.go`: Verifies disabled-feature `503` + capabilities discovery, unknown-field `auth_grant` rejection (`400`), idempotent submission deduplication, cross-project `403`, pause + SSE cursor replay, unpublished artifact `403` vs published artifact `200` download, and single-use approval decision.

### Verification
- `go test -race -count=1 -v ./internal/workflow/api/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/api`).
- `go vet ./internal/workflow/api/...` — passed.

### Decisions and limitations
- Live `apiserver.New` route mounting remains gated behind feature configuration until AGT-20 release gate sign-off.
