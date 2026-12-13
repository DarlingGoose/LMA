# AGT-04 — Task dependency graph and execution engine

**Status:** completed\
**Dependencies:** AGT-01, AGT-02, AGT-03\
**Shared requirements:** [README](README.md)

## Objective
Execute fixed, valid plans deterministically before introducing model-driven planning.

## Implementation
- Implement DAG validation: unique IDs, existing dependencies, acyclic graph, typed references restricted to ancestors or initial inputs, known capabilities, bounded task count/depth/fan-out/schema size and required deliverable reachability. Reject invalid plan before any effect. Topological ready-set and deterministic tie-breaks; no model controls graph state directly.
- Create a run executor loop using persistent state and attempt leases. Bind immutable inputs, acquire resource admission, invoke adapter/model, stage output, apply mandatory structural validation and configured reliability hook (AGT-10), then commit accepted output. Dependents never see provisional, failed or unknown-effect output. Distinguish warnings permitted by policy from blocked dependencies; optional branches are explicit. Maintain output provenance and attempt lineage.
- Use narrow execution interfaces to allow fake tools/models. Introduce always-on validation interfaces now; AGT-10 supplies production reliability adapter before dynamic Work release. Do not mark unimplemented checks passed. Initial executor test harness can use pure fixtures; do not enable public production runs until permissions, budgets and final validation gates land.
- Define typed terminal aggregation: required outputs missing => partial or failed, never completed. Cancellation stops new tasks and propagates context; unknown external effects preserved. Support sequential fallback; parallel scheduling follows AGT-08.

## Acceptance and tests
- Deterministic diamond graph, fan-in/fan-out, skipped optional task, required dependency failure, invalid cycles, dangling inputs and malicious capability refs. Test output schema mismatch prevents downstream execution, accepted output immutable, and run success requires deliverables.
- Repeat identical fake plan and compare transitions/provenance; race tests around duplicate completion and cancellation. Domain examples do not require special engine branches.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/engine/dag.go`: Fail-closed `ValidatePlan` (unique task IDs, existing dependencies, cycle detection, deterministic Kahn's topological sort with lexicographical tie-breaking, bounded task count/depth/fan-out/schema size, ancestor-only `InputRefUpstreamOutput` enforcement, capability catalog resolution, and required deliverable reachability) plus `ReadyTasks` and `SkippableOptionalTasks`.
- `internal/workflow/engine/executor.go`: Sequential `Executor` loop using `workflow.RunStore`, attempt lease fencing, immutable input binding (strictly from initial literal inputs or `accepted` published ancestor outputs), optional `ResourceAdmitter`, `CapabilityExecutor` / `ModelRunner` dispatch, private payload staging, always-on mandatory structural validation (`reliability.ValidateJSONAgainstSchema`, byte bounds, declarative `CompletionPredicate` checks), `StageValidator` hook (failing closed if required semantic validation is unconfigured rather than marking unimplemented checks passed), atomic `CommitAttemptAcceptance`, bounded retries (never retrying `unknown_effect`), context cancellation propagation, and terminal deliverable aggregation.
- `internal/workflow/engine/engine_test.go`: Deterministic diamond fan-out/fan-in repeatability test, cycle/dangling/non-ancestor/malicious-capability rejection tests, output JSON schema mismatch blocking downstream and preventing run completion, optional branch skipping, `unknown_effect` preservation without retry, and cancellation tests under `-race`.

### Verification
- `go test -race -count=1 -v ./internal/workflow/engine/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/engine`).
- `go test -race -count=1 ./internal/workflow/...` — all 4 Phase 1 packages passed with race detector enabled.
- `go vet ./internal/workflow/...` — passed.

### Decisions and limitations
- Executor executes ready tasks sequentially by default (supporting single small local model execution); parallel distributed scheduling is deferred to AGT-08.
- Engine is an internal package only and is NOT exposed on any public HTTP endpoint or UI route until AGT-10 (reliability), AGT-11 (permissions/budgets), AGT-12 (artifacts), and AGT-13 (recovery) gates are completed.
