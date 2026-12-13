# AGT-07 — Model roles and capability-aware routing

**Status:** completed\
**Dependencies:** AGT-02, AGT-04, AGT-05, AGT-06\
**Shared requirements:** [README](README.md)

## Objective
Route workflow generation, extraction, planning and review through existing LMA inference admission and permissions.

## Implementation
- Define workflow role requirements (planner, researcher, extractor, generator, synthesizer, reviewer, repairer) as routing hints with structured-output, context, tool-call and modality constraints. Map roles to existing reliability `WorkloadRole` values where meaningful (`generation`, `verification`, `claim_extraction`, `repair`, `classification`); do not pass unknown roles into validators. Extend shared routing carefully if needed; distinguish model capability from unverified label.
- Inspect `internal/chat/reliability_coordinator.go` (`chatModelResolver`, `chatModelExecutor`), `internal/chat/routing.go`, `internal/routing`, `internal/scheduler` and connector grants. Extract reusable authorized resolver/executor/admission adapter where necessary; avoid importing a Chat HTTP service into core or direct Ollama requests. All model calls including planning and repair traverse existing grant, queue, capacity, model residency and app runtime limits.
- Honor exact pinned route and model; automatic route uses verified model identity and authorized capacity fallback. Record selected connector/model digest, capabilities, observed usage and reason. One small model can perform all normal roles sequentially; explicit Strict independence cannot be satisfied by a second call to same model. Respect existing independence semantics and cross-device policy; require separately authorized context transfer for each stage, not only verification.
- Handle unavailable model, no tool-calling support, context overflow and capacity waits as typed outcomes; use structured calls without tools where appropriate, avoid silently switching to cloud or another device. Report estimates versus actual usage, no assumed speedups.

## Acceptance and tests
- Pinned unavailable route, auto fallback same digest, role constraints, revoked grant, app limits, independent verifier absence, cross-device denial, single-model sequential run and scheduler lease cleanup. Existing chat/reliability routing tests remain green.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/wrouting/roles.go`: `RoleConstraints`, `DefaultConstraintsForRole`, and `MergeTaskRequirement` mapping all 7 workflow `ModelRole` values strictly onto existing `reliability.WorkloadRole` / `routing.WorkloadRole` values (failing closed on unknown roles).
- `internal/workflow/wrouting/router.go`: `Router` (implementing `workflow.ModelRunner` and `AsReliabilityResolver` -> `reliability.ModelResolver`) delegating directly to `internal/routing.SelectForWorkload` without importing `internal/chat` or calling Ollama directly. Enforces exact pinned routes, optional same-digest fallback verification, context-length bounds, verified model capabilities (`tools` vs structured-only fallback), Strict independent verifier enforcement, per-stage `StageTransferAuthorizer` cross-device checks, `AppLimitChecker`, guaranteed `ResourceAdmitter` lease release on all exit paths, and complete `workflow.RouteAudit` capture.
- `internal/workflow/wrouting/router_test.go`: Verifies pinned unavailable failure, auto fallback matching verified same digest, tool-calling constraint vs structured-only fallback, revoked grant denial, app runtime limit denial, Strict independent verifier absence, per-stage cross-device denial, single-model sequential execution across roles, and lease cleanup on both success and error.

### Verification
- `go test -race -count=1 -v ./internal/workflow/wrouting/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/wrouting`).
- `go test ./internal/routing/... ./internal/chat/...` — passed (existing routing and chat tests remain green).
- `go vet ./internal/workflow/wrouting/...` — passed.

### Decisions and limitations
- Connector tunnel `ModelInvoker` wiring for live inference remains gated on AGT-10/AGT-11/AGT-14 before production Work exposure.
