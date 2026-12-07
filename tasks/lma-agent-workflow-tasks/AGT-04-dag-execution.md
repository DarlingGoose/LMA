# AGT-04 — Task dependency graph and execution engine

**Status:** proposed / open  
**Dependencies:** AGT-01, AGT-02, AGT-03  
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
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
