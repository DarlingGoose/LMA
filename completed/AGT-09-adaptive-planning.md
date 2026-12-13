# AGT-09 — Adaptive replanning and conditional execution

**Status:** completed\
**Dependencies:** AGT-05, AGT-06, AGT-08\
**Shared requirements:** [README](README.md)

## Objective
Allow bounded plan revision based on discoveries or failure without invalidating accepted history or expanding authority.

## Implementation
- Define revision proposal schema (base revision, reason/evidence, add/replace pending nodes, skip optional branches, new refs, impact on deliverables, budget delta). Validate against original objective, immutable accepted results, scope, current permissions and remaining budget. CAS on plan revision; reject stale concurrent patches. Running/committed attempts retain their version and cannot be rewritten; cancel safely if replacement is authorized.
- Conditional nodes use a small declarative predicate vocabulary over typed accepted outputs, no arbitrary code/eval. Represent loops as bounded expansion of new DAG nodes; never create graph cycles. Track max revisions, fan-out, depth, elapsed time and no-progress detection. Replan only for explicit triggers (missing source, unavailable capability, failed validation, discovered dependency); do not repeatedly replan a permanent authorization denial.
- Existing reliability findings become structured inputs to repair/replan; choose targeted repair for local output issue, replan for missing prerequisite or infeasible plan. Unknown external effects block dependent work pending reconciliation; never rerun side effects because a reviewer wants a cleaner result. Changes requiring new user authority or changed objective require explicit confirmation.
- Preserve all decisions/reasons and superseded attempt refs; UI shows what changed and why. Keep bounded partial delivery when required goals cannot be met; don't redefine success to match available outputs.

## Acceptance and tests
- Fixture discovers missing dependency and adds read-only task; failed validator triggers targeted repair; exhausted revision budget yields partial/failed with reason. Reject stale revision, cycles, widening scope, changed required deliverable, edit of accepted node and attempt to rerun unknown mutation. Repeated identical proposals stop with no-progress outcome.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/replan/conditional.go`: Bounded declarative `ConditionExpr` vocabulary (`eq`, `ne`, `gt`, `lt`, `gte`, `lte`, `exists`, `not_exists`, `contains`, `in`, `all`, `any`, `not`) evaluated deterministically over typed accepted JSON outputs with max nesting depth and zero arbitrary code/eval.
- `internal/workflow/replan/replan.go`: `RevisionProposal`, `ReplanTrigger`, `ReplanPolicy`, `History` (with canonical proposal fingerprint no-progress detection), `DecideRecoveryAction` (distinguishing `targeted_repair`, `replan`, `block_unknown_effect`, and `stop_auth_denied`), `ApplyRevision` (CAS on `BaseRevision` + `RunStore.SavePlanRevision`, immutable accepted/running/`unknown_effect` protection, required deliverable preservation, scope/cycle/capability validation via `engine.ValidatePlan`, explicit approval requirement on authority/objective changes, revision & token budget caps, and full `RevisionAuditEntry` lineage), and `ExpandBoundedLoop` (acyclic DAG node expansion).
- `internal/workflow/replan/replan_test.go`: Verifies discovered missing dependency adding a read-only task, no-progress rejection of repeated identical proposals, rejection of stale revisions, accepted-node edits, `unknown_effect` reruns, cycles, cross-project scope widening, downgraded required deliverables, permanent auth denials, revision budget exhaustion, recovery action classification, conditional predicates, and bounded loop expansion.

### Verification
- `go test -race -count=1 -v ./internal/workflow/replan/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/replan`).
- `go vet ./internal/workflow/replan/...` — passed.

### Decisions and limitations
- Live reliability `Report` generation feeding `DecideRecoveryAction` is wired in AGT-10; approval confirmation UI/API flows land in AGT-11/AGT-14/AGT-15.
