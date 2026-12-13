# AGT-10 — Workflow reliability, corrective execution and validation

**Status:** completed\
**Dependencies:** AGT-04, AGT-06, AGT-07, AGT-09\
**Shared requirements:** [README](README.md)

## Objective
Make LMA's existing reliability subsystem the authoritative model-output evaluation path for Work, with stage-level and final reports. This is mandatory before production Work is exposed.

## Existing integration points
`internal/reliability/{interfaces,engine,corrective,policy,budget,evidence,claims,registry,validator_schema,validator_citation,validator_receipts,validator_semantic,sources}.go`; `internal/chat/reliability_coordinator.go`; `internal/chat/reliability_prefs.go`; `internal/datastore/types.go`; `docs/RELIABILITY.md`. Existing core has `Engine.Evaluate(ctx, Policy, Input)`, `Corrector.Resolve`, `ModelResolver`, `ModelExecutor`, `AdmissionController`, `EvidenceLedger`, `Report`. Chat-specific coordinator also handles SSE, memory and follow-up behavior; extract shared composition/adapters only, don't invoke Chat-specific finalizer as workflow engine.

## Implementation
- Resolve effective reliability policy using existing presets/override precedence. Define how user/project and optional originating conversation prefs apply; Work-specific explicit run overrides are request-layer, per-stage overrides cannot weaken run/server requirements without authorized policy. Snapshot effective policy/version; reapply stricter current server constraints at dispatch/resume. Off preserves zero extra reliability model calls; Fast deterministic only; Balanced bounded adaptive semantic checks/repair; Strict requires independent verifier with authorized evidence, otherwise abstain/reject. No silent downgrade. Security, structural schema/DAG, capability args, budget and artifact integrity are mandatory regardless of mode.
- Register existing built-in deterministic and semantic validators through shared registry factory; new generic validators may implement `reliability.Validator` for task output contract, input/ref provenance, deliverable manifest consistency and execution receipts. No hardcoded repository-specific rules in reliability core; adapters provide extensions. Construct `reliability.Input` with attempt ID, authorized scope, real source ledger, schema/profile, draft and observed model route. Use existing claim extraction/source rendering; never label model summaries as tool evidence. Only model-visible source text can support claimed quotations; show coverage limits and unsupported facts.
- Invoke validation after planner output, relevant intermediate accepted model results, synthesis and final candidate. Use `Corrector.Resolve` for bounded targeted regeneration; reuse model resolver/executor/admission and count all validator/repair tokens/calls in run budget. Existing per-turn `BudgetTracker` must be bounded by shared run reservations; no per-stage reset loophole. Deterministic failures can be returned to repair without repeating side-effect tool calls; corrective prompts disable tools except explicitly authorized read-only tasks via normal engine. Never send private context to unauthorized independent verifier.
- Map `Report.Outcome` and resolution actions to workflow gating explicitly: accepted or policy-permitted warnings can commit with labels; needs_repair remains provisional; rejected/abstained/error/required-check-skipped block required dependents and publication; bypassed means no reliability inference, not verified. Interrupted candidate never verified. Preserve raw check status, checked/unchecked scopes, attempt lineage, error codes, usage, selected model and independence. Persist minimal report metadata in selected project store; no raw evidence by default. Gate memory promotion and final publication on accepted output; don't upgrade rejected output after cancellation.
- Final validation checks actual deliverable bytes, required task coverage, cross-task contradictions/deps, source refs, unresolved assumptions and receipt status, not merely a polished summary. Reconcile rendered bytes/hash with accepted content; if artifact changes, revalidate. User may download explicitly labeled permitted partial artifacts, never rejected drafts as successful results. Verified-only hides provisional content in UI/SSE/API/downloads; diagnostics stay appropriately scoped. Reports must say passing configured checks is not factual certainty; semantic checks are fallible and structured validators do not establish freeform truth.

## Acceptance and tests
- Matrix Off/Fast/Balanced/Strict, optional/required unavailable validator, independent verifier missing/denied, invalid schema, fabricated evidence ID, quoted text absent, stale source, failed tool claimed success, repair exhaustion, canceled stage, and final manifest mismatch. Assert Fast zero extra model calls, strict no same-model fallback, no side-effect replay, no rejected output accepted downstream, and warnings/unchecked scopes visible.
- Test global budget under concurrent validators and repairs, auth revocation, cross-device privacy, local storage persistence and verified-only non-leakage including event replay/download. Regression run existing `internal/reliability` and `internal/chat` suites; raw Chat/API behavior unchanged. Add workflow fixtures to existing reliability evaluation framework, report real results.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/wreliability/registry.go`: `NewWorkflowValidatorRegistry` registering built-in `SchemaValidator`, `CitationValidator`, `ToolReceiptValidator`, `SemanticValidator`, and generic `DeliverableManifestValidator`; `ResolveEffectivePolicy` enforcing run-baseline floor, server constraint precedence, mandatory schema checks, and no silent downgrade; `ValidationDisclaimer` explicitly stating configured checks are not factual certainty.
- `internal/workflow/wreliability/adapter.go`: `StageReliabilityAdapter` implementing `workflow.StageValidator` and `EvaluateStage` (wiring `reliability.Engine.Evaluate` and `reliability.Corrector.Resolve`, rehydrating scoped `wcontext.RunEvidenceStore` ledgers with grant/staleness rechecks, bounding validator/repair calls via `wscheduler.BudgetAccountant`, explicitly gating `OutcomeBypassed`/`OutcomeAccepted`/`OutcomeAcceptedWithWarnings`/`OutcomeNeedsRepair`/`OutcomeRejected`/`OutcomeAbstained`/`OutcomeError`, and blocking mandatory failed checks or canceled outputs); `ValidateFinalDeliverables` checking actual persisted deliverable bytes and SHA-256 hashes from `RunStore`.
- `internal/workflow/wreliability/reliability_test.go`: Verifies Off/Fast/Balanced/Strict matrix, zero extra model calls in Fast mode, schema and fabricated `[ev-999]` citation rejection, Strict independent verifier enforcement, stage policy downgrade rejection, shared run budget exhaustion, canceled stage non-acceptance, and final deliverable manifest byte/hash verification.

### Verification
- `go test -race -count=1 -v ./internal/workflow/wreliability/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/wreliability`).
- `go test ./internal/reliability/... ./internal/chat/...` — passed (existing reliability and chat suites unchanged and green).
- `go vet ./internal/workflow/wreliability/...` — passed.

### Decisions and limitations
- Live small-model evaluation harness runs against real Ollama models are deferred to AGT-20; deterministic fixtures validate all policy, budget, provenance, and manifest invariants in CI.
