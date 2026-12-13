# AGT-01 — Generic workflow and execution contracts

**Status:** completed\
**Dependencies:** None (existing LMA tasks 00–33)\
**Shared requirements:** [README](README.md)

## Objective
Define the versioned core vocabulary and trust boundaries, without implementing domain-specific workflows or a second model runtime.

## Implementation
- Create dependency-light `internal/workflow` (or equivalent). Define Run, PlanRevision, TaskSpec, TaskAttempt, InputRef, OutputRef, DeliverableSpec, Budget, capability requirement, validation/approval requirement and stable typed errors. Use opaque server-issued identifiers, explicit project and principal scope, timestamps, schema versions and content hashes. Distinguish existing resources, literal inputs, accepted upstream outputs and proposed new artifacts. No arbitrary executable expressions or model-provided authorization objects.
- Model task kinds as reason/generate, tool, validate, decision, approval, artifact; allow adapters to implement domain capabilities. Tasks declare dependencies, expected JSON schema or MIME/format, completion predicates, retry class and output bounds. Persist a snapshot of authorized objective, user constraints, applicable policy and plan revision; server resolves authorization at execution time. Include optional template provenance, model requirements and selected route audit data.
- Establish states: run created/planning/queued/running/waiting_approval/waiting_resource/paused/canceling/completed/completed_with_warnings/partial/failed/canceled; task pending/ready/leased/running/waiting/validating/accepted/failed/skipped/canceled/unknown_effect (names may follow conventions). Define valid transitions and terminal invariants. An accepted task has committed output plus mandatory checks; a completed run has all required deliverables committed and validated. An approval or policy decision is not a factual guarantee.
- Design capability interfaces, store interfaces, planner and executor ports; avoid cycles with `internal/chat` and `internal/reliability`. Keep `reliability.Policy`, `Report`, `AuthContext` semantics, not a parallel reliability enum. Separate task kind from role and independent-verifier capability. Publish contract and state-machine diagrams.

## Acceptance and tests
- Round-trip fixtures for two different domains use identical core types; unknown enum/version, malformed refs, invalid state transitions and oversized payloads fail closed.
- Model/tool credentials and opaque auth grants are never serialized. Inputs cannot cross projects by ID guessing.
- Core imports no repository, research, education or frontend package. Document compatibility strategy for future schema versions. Run package tests and race tests for transition primitives.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/errors.go`: Stable machine-readable `ErrorCode` constants, structured `*Error` (`Unwrap`, `Is`), `CodeOf`, and `IsRetryable` (fail-closed non-retryable classification for contract errors, auth/permission denials, stale leases, unknown effects, budget exhaustion, cancellation, and unsupported versions).
- `internal/workflow/states.go`: `RunStatus`, `TaskStatus`, `AttemptStatus`, `ValidationStatus`, `SourceCoverageStatus`, explicit transition tables (`CanTransitionRun`, `TransitionRun`, `CanTransitionTask`, `TransitionTask`, `CanTransitionAttempt`, `TransitionAttempt`), and terminal invariant validators (`ValidateTaskAcceptance`, `ValidateRunCompletion`).
- `internal/workflow/types.go`: Versioned (`SchemaVersion = "1"`) domain-agnostic contracts (`Scope`, `Run`, `RunSnapshot`, `PlanRevision`, `TaskSpec`, `TaskAttempt`, `TaskState`, `InputRef`, `OutputRef`, `DeliverableSpec`, `Budget`, `BudgetUsage`, `CapabilityRequirement`, `ModelRequirement`, `RouteAudit`, `ValidationRequirement`, `ApprovalRequirement`, `CompletionPredicate`, `OutputBounds`, `TemplateProvenance`, `PayloadRecord`, `OutboxEvent`) reusing `reliability.Policy`, `reliability.Report`, `reliability.Profile`, `reliability.ModelRef`, and `reliability.AuthContext` (`json:"-"`).
- `internal/workflow/ports.go`: Dependency-inverted ports (`Clock`, `IDGenerator`, `CapabilityCatalog`, `CapabilityExecutor`, `ModelRunner`, `StageValidator`, `ResourceAdmitter`, `Planner`, `RunStore`).
- `internal/workflow/contracts_test.go`: Round-trip fixtures for repository and dataset domains using identical core types, fail-closed validation tests, secret/grant non-serialization check, cross-project reference rejection, terminal invariants, `ModelRole.ToReliabilityRole` mapping, and concurrent transition race tests.
- `docs/WORKFLOW_CONTRACTS.md`: Contract boundaries, Mermaid state-machine diagrams, terminal invariants, and schema version compatibility strategy.

### Verification
- `go list -f '{{.Imports}}' ./internal/workflow` — `[context crypto/sha256 encoding/hex encoding/json errors fmt github.com/DarlingGoose/lma/internal/reliability strings time]` (zero domain, chat, datastore, or frontend imports).
- `go test -race -count=1 -v ./internal/workflow/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow`).
- `go vet ./internal/workflow/...` — passed (no issues).

### Decisions and limitations
- `internal/workflow` depends only on the Go standard library and `internal/reliability` to prevent import cycles with `internal/chat`, `internal/datastore`, and `internal/mcp`.
- Production workflow execution remains disabled and unexposed via HTTP/UI until reliability (AGT-10), permissions/budgets (AGT-11), artifacts (AGT-12), and recovery (AGT-13) gates are implemented.
