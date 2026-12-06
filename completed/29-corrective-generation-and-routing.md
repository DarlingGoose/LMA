# Task 29: Corrective generation and routing

**Status:** Proposed / not implemented

**Dependencies:** 25–28.

## Objective and scope
Use existing model routing and scheduler to resolve verification findings within hard budgets.

### Integration points
`internal/routing/router.go`, `internal/routing/divided.go`, `internal/chat/routing.go`, `internal/scheduler/service.go`, existing tunnel/model execution path.

### Implementation
- Add workload roles generation, verification, claim extraction, repair, classification; use existing candidate inventory, model capabilities, residency and queue constraints. Avoid hardcoded parameter-count accuracy thresholds. Explicit verifier preference and same-model fallback must be distinguishable.
- Implement bounded resolution: accept, targeted repair, authorized escalation, warn, abstain or reject. Repair prompts contain precise issues, evidence and original requirements; disable tools for repair by default. Revalidate repaired content, including newly introduced claims; never silently accept failed checks.
- Do not replay the original agent loop or any write/execute/MCP side effect. Retrieval, if later supported, must be explicitly read-only and separately authorized; omit automatic retrieval in first release.
- Release generator admission before acquiring verifier capacity; handle single-device/single-slot operation, cancellation and connector disconnect. Apply cumulative deadlines/call/token limits across attempts. Explicit connector/model pins stay pinned unless policy permits fallback.
- Require separate cross-device context transfer opt-in and validate actor/app grants, project restrictions and connector policies on every route. Record actual route/usage per attempt. Fallback unavailable is a defined outcome, not an implicit route to a cloud provider.

### Acceptance tests
- Repair succeeds/fails, new claim introduced, max attempts, verifier unavailable, authorization denied, single-slot scheduler, disconnect, cancellation, and no repeated side effects.
- Test cross-device grant revocation and privacy denial; no scheduler resource leaks; off mode uses existing route.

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
- `internal/routing/workload.go`: Added `WorkloadRole` (`generation`, `verification`, `claim_extraction`, `repair`, `classification`), `WorkloadRouteRequest`, `WorkloadRouteDecision`, `ModelFamily`, and `SelectForWorkload` using existing candidate inventory, capabilities, residency (`Loaded`), queue constraints, pin enforcement, cross-device opt-in, distinguishable independent vs. same-model fallback flags, and explicit `FallbackUnavailable` outcome (no hardcoded parameter-count thresholds or implicit cloud routes).
- `internal/reliability/corrective.go`: Added `AdmissionLease`, `AdmissionController`, `ResolutionAction`, `AttemptRecord`, `CorrectiveRequest`, `CorrectiveResult`, and `Corrector` implementing bounded resolution (`accepted`, `repaired`, `escalated`, `warned`, `abstained`, `rejected`, `fallback_unavailable`, `error`), generator-lease release prior to verifier/repair admission, single-slot safety, tool-free repair prompts (`repair-v1`), full revalidation of repaired output (including newly introduced claims), cumulative budget enforcement, and per-attempt route/usage recording.
- `internal/chat/routing.go`: Added `ResolveReliabilityRoute` re-validating actor/app grants and connector policies on every workload route.
- `internal/routing/workload_test.go`, `internal/reliability/corrective_test.go`: Acceptance tests covering repair success/failure, newly introduced invalid claims, max repair attempts, verifier/repair unavailable, auth denial, cross-device revocation, single-slot scheduler with zero leaks, connector disconnect, context cancellation, no repeated side effects, and `ModeOff` existing-route preservation.
- `docs/RELIABILITY.md`: Documented workload-role routing and corrective generation contracts.

### Verification
- `go test -race -v ./internal/routing/... ./internal/reliability/...` — passed.
- `go test -race ./internal/chat/... ./internal/datastore/... ./internal/scheduler/...` — passed.
- `go vet ./internal/routing/... ./internal/reliability/... ./internal/chat/...` — passed.
- `go build ./...` — passed.

### Remaining limitations and follow-up work
- Automatic read-only retrieval during repair is intentionally omitted in the first release.
- End-to-end chat SSE streaming integration, UI preferences, external app opt-in, and adaptive evaluation routing are scoped to Tasks 30–33.
