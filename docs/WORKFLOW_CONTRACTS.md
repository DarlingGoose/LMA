# Workflow Engine Contracts (`internal/workflow`)

`internal/workflow` defines the versioned, domain-agnostic execution vocabulary, state machines, invariants, and dependency-inverted ports for LMA's general-purpose Work mode.

## Architectural Boundaries

- **Dependency-light core**: `internal/workflow` imports only the Go standard library and `internal/reliability`. It does not import `chat`, `datastore`, `mcp`, `apiserver`, `files`, `opencode`, `webmcp`, `authz`, `tunnel`, or any domain-specific package (repository, research, education, or frontend).
- **Domain-agnostic**: All domain behavior (repository analysis, research, document processing, dataset reports, curriculum generation) is expressed through registered capabilities, JSON schemas, and declarative workflow templates — never core switch statements.
- **No serialized secrets or grants**: Runtime authorization (`reliability.AuthContext`) is tagged `json:"-"` on `Run`. Credentials, tokens, and opaque grants are never persisted in runs, plans, attempts, or outbox events.
- **Project isolation**: Every `InputRef` with `existing_resource` requires an explicit `project_id` and is validated against `Run.Scope.ProjectID` so inputs cannot cross projects by ID guessing.
- **Separated statuses**: Execution status (`RunStatus` / `TaskStatus`), configured validation status (`ValidationStatus`), and source coverage (`SourceCoverageStatus`) are distinct fields. An approval or policy acceptance is never a factual guarantee.

## Run Lifecycle State Machine

```mermaid
stateDiagram-v2
    [*] --> created
    created --> planning
    created --> queued
    created --> paused
    created --> canceling
    created --> failed
    created --> canceled

    planning --> queued
    planning --> waiting_approval
    planning --> waiting_resource
    planning --> paused
    planning --> canceling
    planning --> failed
    planning --> canceled

    queued --> running
    queued --> waiting_approval
    queued --> waiting_resource
    queued --> paused
    queued --> canceling
    queued --> failed
    queued --> canceled

    running --> planning
    running --> queued
    running --> waiting_approval
    running --> waiting_resource
    running --> paused
    running --> canceling
    running --> completed
    running --> completed_with_warnings
    running --> partial
    running --> failed
    running --> canceled

    waiting_approval --> queued
    waiting_approval --> running
    waiting_approval --> paused
    waiting_approval --> canceling
    waiting_approval --> partial
    waiting_approval --> failed
    waiting_approval --> canceled

    waiting_resource --> queued
    waiting_resource --> running
    waiting_resource --> paused
    waiting_resource --> canceling
    waiting_resource --> partial
    waiting_resource --> failed
    waiting_resource --> canceled

    paused --> planning
    paused --> queued
    paused --> running
    paused --> canceling
    paused --> partial
    paused --> failed
    paused --> canceled

    canceling --> canceled
    canceling --> partial
    canceling --> failed
```

Terminal states (`completed`, `completed_with_warnings`, `partial`, `failed`, `canceled`) allow no outgoing transitions.

## Task Lifecycle State Machine

```mermaid
stateDiagram-v2
    [*] --> pending
    pending --> ready
    pending --> waiting
    pending --> skipped
    pending --> canceled
    pending --> failed

    ready --> leased
    ready --> waiting
    ready --> skipped
    ready --> canceled
    ready --> failed

    leased --> running
    leased --> ready
    leased --> waiting
    leased --> canceled
    leased --> failed
    leased --> unknown_effect

    running --> validating
    running --> waiting
    running --> ready
    running --> failed
    running --> canceled
    running --> unknown_effect

    waiting --> ready
    waiting --> skipped
    waiting --> canceled
    waiting --> failed

    validating --> accepted
    validating --> ready
    validating --> failed
    validating --> canceled
    validating --> unknown_effect
```

`unknown_effect` is terminal for automatic execution: uncertain external mutations are never blindly replayed.

## Terminal Invariants

1. **Task acceptance (`ValidateTaskAcceptance`)**: A task attempt may enter `accepted` only when it has a committed, published `OutputRef` with a non-empty `PayloadID` and `ContentHash`, and `ValidationStatus` is `passed`, `passed_with_warnings`, or `bypassed`.
2. **Run completion (`ValidateRunCompletion`)**: A run may enter `completed` or `completed_with_warnings` only when every `DeliverableSpec` marked `Required: true` has a corresponding committed, published `OutputRef` in `Run.DeliverableOutputs`.

## Schema Version Compatibility Strategy

- All durable root records (`Run`, `PlanRevision`, `TaskAttempt`) carry `schema_version` (currently `"1"`).
- Unknown or future `schema_version` values fail closed with `ErrCodeUnsupportedVersion`.
- Additive optional fields (with `omitempty`) preserve backward compatibility within version `"1"`.
- Breaking contract changes increment `SchemaVersion` to `"2"` with explicit migration/upcaster functions registered in the persistence layer (`internal/workflow/store`) and version negotiation in the local datastore RPC protocol.
