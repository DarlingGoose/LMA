# Task 30: Chat and streaming integration

**Status:** Proposed / not implemented

**Dependencies:** 25–29.

## Objective and scope
Integrate managed reliability into chat without further expanding the already large turn handler.

### Integration points
`internal/chat/service.go`: `HandleStreamTurn`, `streamOllamaRound`, finalization before `appendSources` and `datastore.Message` creation (around line 2234 in reviewed main). `internal/chat/followup_queue.go`, `internal/datastore` hosted/local implementations.

### Implementation
- Extract a small finalization coordinator; capture evidence during successful tool rounds. Call engine after generation/synthesis and before final message persistence and memory capture. Interrupted turns do not silently become verified; cancellation remains responsive.
- Refactor round execution options into typed parameters while preserving current callers; support format/schema and sampling options when supported. Use existing scheduler and tunnel adapters for verification, not direct connector access.
- Add delivery modes: live (post-hoc report/correction), provisional (draft deltas then explicit replacement), verified_only (buffer candidate, release only policy-accepted content). Define versioned SSE events for verification_started, verification_check, repair_started, verification_finished and response_replaced; final event remains authoritative. Keep existing events compatible in off mode.
- In verified-only mode never emit rejected candidate content as text deltas, final assistant answer or memory. In provisional mode clearly mark drafts and ensure replacement is atomic; preserve final accepted text on reconnect. Bound buffers and reports. No tool replay.
- Persist report summary, actual model route and cumulative usage separately from raw drafts. Apply selected backend/migrations for both local and hosted; unsaved remains unsaved. Gate assistant-derived memory extraction on outcome; preserve independently user-provided memory policy. Follow-up queue pauses on terminal reject/interruption according to documented behavior.

### Acceptance tests
- SSE sequence/compatibility, live/provisional/verified-only outcomes, replacement, cancellation during validation, failed/unknown policy, no draft leakage, local/hosted/unsaved persistence and memory gating.
- Integration tests with fake Ollama streams and verifier; test usage aggregation and no duplicate messages/side effects.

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
- `internal/chat/reliability_coordinator.go`: Added `StreamDeliveryMode` (`live`, `provisional`, `verified_only`), `TurnReliabilityRequest`, `ResolveTurnReliability` (fail-closed validation), typed `ollamaRoundOptions`, `chatAuthContext`, `chatModelResolver`, `chatModelExecutor` (using existing tunnel/routing/authorization adapters), `sseReliabilityObserver`, and `TurnFinalizationCoordinator` handling versioned SSE events (`verification_started`, `verification_check`, `repair_started`, `verification_finished`, `response_replaced`), delivery guarantees, cumulative usage aggregation, assistant-memory gating, follow-up queue pause reasons, and interrupted-turn protection.
- `internal/chat/followup_queue.go`: Added `ActiveTurnStream.ReplaceProvisionalText` to strip stale provisional `text_delta` events on atomic replacement so reconnecting clients see only authoritative text.
- `internal/chat/service.go`: Added optional `Reliability` request field with fail-closed validation, unified `emitAssistantDelta` (bounded `MaxVerifiedBufferBytes` buffering in `verified_only`, `provisional: true` tagging in `provisional`, unchanged in `live`/`off`), wired `TurnFinalizationCoordinator.Finalize` before persistence/memory capture/follow-up pause, and refactored `streamOllamaRound` to delegate to `streamOllamaRoundWithOptions`.
- `internal/chat/reliability_coordinator_test.go`: Acceptance tests covering config validation, `ModeOff` compatibility, `verified_only` no-draft-leakage, `provisional` atomic replacement + reconnect replay cleanup + usage aggregation, interrupted turns, cancellation during validation, and `LocalStore` minimal-metadata persistence.
- `docs/RELIABILITY.md`: Documented chat streaming delivery modes, versioned SSE events, memory gating, and follow-up queue behavior.

### Verification
- `go test -race -v ./internal/chat/... -run "TestResolveTurnReliability|TestFinalizationCoordinator|TestAppendSources|TestRecordToolEvidence|TestValidateToolArguments"` — passed.
- `go test -race ./internal/chat/... ./internal/reliability/... ./internal/routing/... ./internal/datastore/...` — passed.
- `go vet ./internal/chat/... ./internal/reliability/... ./internal/routing/... ./internal/datastore/...` — passed.
- `go build ./...` — passed.

### Remaining limitations and follow-up work
- User/project/conversation reliability preference APIs and Nuxt UI badges/controls are scoped to Task 31.
- External application reliability opt-in and OpenAPI contract updates are scoped to Task 32.
- Model evaluation harness and adaptive routing are scoped to Task 33.
