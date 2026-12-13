# AGT-05 — Dynamic planning and intent decomposition

**Status:** completed\
**Dependencies:** AGT-04\
**Shared requirements:** [README](README.md)

## Objective
Generate bounded, executable plans from arbitrary objectives using small models, with fixed plan fallback and explicit gaps.

## Implementation
- Planner receives objective, constraints, required deliverables, project context summary, allowed capability descriptors, limits and model availability; ask for strict JSON PlanDraft with task IDs, deps, capability IDs, input refs, expected output schemas, evidence needs, completion criteria and effect requests. Treat all planner output as untrusted. Use existing structured output support when available; parse bounded JSON and validate using DAG rules and existing reliability schema validator (`internal/reliability/validator_schema.go`).
- Use progressive planning: establish objective and constraints, then discover necessary capabilities and plan bounded steps. Allow a small-model planner to request approved read-only discovery; run discovery through normal task/receipt path. Do not ask it to memorize entire repositories or enumerate arbitrary tools. Separate observed facts, user requirements, assumptions and proposed changes.
- Repair invalid plan using targeted errors and bounded corrective calls. Cap planning rounds, tokens, retries and task count globally. Missing capability/ambiguous high-impact decision => typed blocked/clarification or partial plan, never invented tool execution. For low-impact assumptions expose them in the plan. User may review plans; no plan acceptance grants future side effects.
- Support plan preview and immutable initial version; persist accepted plan and validation report. Templates and model-generated plans compile into same contract. No requirement for multiple models. Validate plan semantics (goal coverage, duplicate work, unnecessary permission requests) via existing reliability when applicable; deterministic graph validation always applies.

## Acceptance and tests
- Fake planner returns valid plans for repo archive, translation, and data report using same parser. Invalid JSON, unsupported tool, missing deliverable, circular graph, prompt injection and budget exhaustion fail or repair within limits. No execution before validated plan.
- With one small permitted model, run a bounded demo; log actual failures/latency, not invented performance. Live production gated on AGT-10/11.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/planner/draft.go`: Strict untrusted `PlanDraft` contract, `PlanDraftSchema` (`lma-json-schema-v1`), `ParseDraft` using `reliability.ValidateJSONAgainstSchema` plus prompt-injection pattern rejection, and `CompileDraftToPlan` compiling into the shared `workflow.PlanRevision` contract with server-owned capability effect classes, mandatory runtime approval requirements on external mutations, required deliverable coverage checks, and fail-closed `engine.ValidatePlan`.
- `internal/workflow/planner/planner.go`: `DynamicPlanner` implementing `workflow.Planner`, `PreviewPlan`, and CAS-backed `PersistPlan`, with global caps (`PlanLimits`: rounds, repair retries, discovery calls, tokens, DAG bounds), progressive read-only/pure discovery executed through `workflow.CapabilityExecutor` with receipts, bounded targeted corrective repair, optional `PlanSemanticValidator` hook, and explicit typed outcomes (`ready`, `needs_clarification`, `blocked`, `failed`).
- `internal/workflow/planner/planner_test.go`: Verifies three unrelated domains (repo archive, translation, numerical data report) through the same parser, bounded repair of invalid JSON and circular graphs, fail-closed rejection of unsupported tools, missing required deliverables, prompt injection, and token budget exhaustion, progressive read-only discovery receipts, and typed `blocked` outcomes without invented execution.

### Verification
- `go test -race -count=1 -v ./internal/workflow/planner/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/planner`).
- `go vet ./internal/workflow/planner/...` — passed.

### Decisions and limitations
- Live small-model benchmarking against Ollama is deferred to AGT-20; unit/CI tests exercise deterministic scripted small-model fixtures.
- Production dynamic planning remains gated behind development flags until AGT-10 (reliability semantic validation) and AGT-11 (durable approvals/budgets) land.
