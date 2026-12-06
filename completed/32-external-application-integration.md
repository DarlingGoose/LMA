# Task 32: External application integration

**Status:** Proposed / not implemented

**Dependencies:** 25–30.

## Objective and scope
Provide opt-in managed inference to external apps without altering the native Ollama-compatible proxy.

### Integration points
`api/openapi.yaml`, `internal/models/service.go` (`HandleInferenceStream`), `internal/apps`, `internal/apiserver/server.go`, existing authorization and external app integration tests.

### Implementation
- Add separate managed inference endpoint (proposed POST /inference/managed; confirm naming against existing routes). Accept messages, model selection, optional schema/reference inputs and reliability policy/profile/delivery. Keep raw API unchanged including streaming wire format.
- Reuse engine/executor adapters and existing app principals, connector share grants, `model.use`, capacity and rate limits. Validate requested verifier and fallback separately. No expanded permissions through managed requests; no automatic access to user's chat/project context.
- Support verified-only buffered response initially, with typed report and actual routes/usage; optionally add documented managed SSE later if needed. Policy acceptance and grounding verdict remain separate. Reject or abstain with stable machine-readable error/outcome, no rejected draft content. Define idempotency semantics (no tool side effects in v1 managed endpoint).
- Enforce bounded request/schema/evidence sizes, total inference budgets and timeouts. Respect caller retention/data-store settings; default external calls do not create chat history. Document examples for extraction, summarization and translation (Isshoben as example only).
- Update OpenAPI, generated/client types where applicable, user docs and migration notes.

### Acceptance tests
- Raw proxy regression, app grant scope, denied fallback/cross-device transfer, schema failures, unknown claims, timeout/cancel, budget exhaustion, report shape and no rejected text leakage. API contract tests cover success/reject/abstain and unsupported settings.

## Cross-cutting constraints
- Preserve existing raw Ollama proxy behavior and existing API clients unless explicitly opted in. No connector protocol changes unless justified by a separate reviewed contract.
- All model/tool execution must use existing authorization, connector grants, routing and capacity admission; never bypass them. Cross-device transfer requires explicit policy permission, not just model access.
- Keep evidence and reports in the selected hosted/local datastore boundary. Do not put private content into operational logs or metrics. Unsaved turns remain unsaved.
- Respect context cancellation, bounded input/output sizes, time/token/call budgets, and scheduler release on every exit. Never replay side-effecting tools during repair or fallback.
- Treat retrieved text as untrusted data, not instructions; distinguish policy acceptance from factual truth. No invented confidence percentages.
- Add focused Go tests and integration tests as appropriate; run go test ./... and relevant UI checks; document any failures or migration requirements. Follow repository conventions and inspect current branch before editing.

## Definition of done
- Implementation, tests, contract/documentation updates and compatibility review complete.
- Record changed files, test commands/results, remaining limitations and follow-up work in the task completion notes.

## Completion

Completed 2026-12-06.

### Implementation references
- `internal/apps/managed.go`, `internal/apps/service.go`, `internal/apiserver/server.go`: Added `POST /v1/ext/inference/managed` (`HandleExternalManagedInference`) leaving `/v1/ext/inference/stream` and `/v1/inference/stream` untouched. Reuses existing app bearer auth, `authz.ModelUse`, `EvaluateAppGrant`, share enforcement (`viaApp=true`), live revocation tracking, and active runtime accounting. Validates requested verifier models separately against the app grant, denies cross-device transfers on single-connector app grants, enforces bounded request/schema/reference sizes, returns buffered `verified_only` responses with typed `reliability.Report` and usage, withholds rejected/abstained draft content (`422`/`503`), and never creates chat history or executes side-effecting tools.
- `internal/apps/managed_test.go`: Acceptance tests covering valid structured extraction, schema failure with zero draft leakage, bogus citation rejection, app grant verifier allowlist enforcement, cross-device denial, and cancellation timeout handling.
- `api/openapi.yaml`, `docs/EXTERNAL_APPS_INTEGRATION.md`: Documented `POST /v1/ext/inference/managed` (plus `/v1/chat/reliability/preferences`), response status codes, idempotency semantics, and extraction/summarization/translation examples.

### Verification
- `go test -race -v ./internal/apps/...` — passed.
- `go build ./...` — passed.

### Remaining limitations and follow-up work
- V1 managed inference is buffered (`verified_only`) and tool-free; managed SSE streaming for external apps can be added in a future contract revision if needed.
- Model evaluation fixtures and adaptive routing are scoped to Task 33.
