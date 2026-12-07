# AGT-07 — Model roles and capability-aware routing

**Status:** proposed / open  
**Dependencies:** AGT-02, AGT-04, AGT-05, AGT-06  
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
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
