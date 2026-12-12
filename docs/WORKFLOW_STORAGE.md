# Workflow Persistent State & Artifact References (`internal/workflow/store`)

## Storage Boundaries

Workflow runs are bound to their project's storage policy (`hosted` or `local`) at creation and re-verified on every read, write, and delete through `ProjectRoutedStore`:

- **Hosted projects (`SQLStore`)**: Stored in shared MySQL/MariaDB tables (`lma_workflow_runs`, `lma_workflow_plans`, `lma_workflow_tasks`, `lma_workflow_attempts`, `lma_workflow_payloads`, `lma_workflow_outbox`).
- **Local projects (`LocalStore`)**: Stored exclusively on the user's device in `lma-workflows.db` (optionally AES-256-GCM encrypted with `LMAWFNC1` envelope, single-writer lock `workflow-writer.lock`, atomic temp-file + `fsync` + rename, and writer generation fencing).
- **No silent hosted fallback**: If a local data connector goes offline, `ResolveBackend` returns `ErrCodeStorageOffline` and durable Work pauses safely. Private objectives, plans, task inputs/outputs, filenames, artifacts, and evidence never spill into hosted storage.
- **Opaque coordination metadata**: Hosted `lma_workflow_local_coordination` (and `OpaqueLocalCoordination`) holds only `{run_id, project_id, connector_id, status, updated_at}` — zero private content.

## Local Protocol Capability Negotiation

`tunnel.DataCapability` advertises `workflow_schema_version`. `NegotiateWorkflowCapability` requires `WorkflowSchemaVersion == WorkflowStoreSchemaVersion` (`1`):

- Older connectors (`workflow_schema_version == 0` / omitted) fail explicitly with `ErrCodeProtocolUnsupported`.
- Newer connectors (`workflow_schema_version > 1`) fail explicitly with `ErrCodeUnsupportedVersion`.

## Concurrency, Fencing, and Atomic Publication

- **Submission idempotency**: `(principal_id, project_id, idempotency_key)` is unique. Re-submitting with the same `SubmissionHash` returns the existing run; a different hash fails closed with `ErrCodeIdempotencyMismatch`.
- **Optimistic CAS**: `TransitionRun` and `SavePlanRevision` require `expectedVersion` matching the persisted `version`.
- **Lease epoch fencing**: `LeaseTaskAttempt` atomically transitions a ready/pending task to `leased` and increments `lease_epoch`. Both `UpdateAttemptStatus` and `CommitAttemptAcceptance` require the active `lease_epoch`; stale workers fail closed with `ErrCodeStaleLease`.
- **Staged-to-committed payload publication**: `StagePayload` writes content-addressed bytes with `published = false`. `ReadPayload(..., allowStaged=false)` rejects unpublished payloads with `ErrCodeForbidden`. Only `CommitAttemptAcceptance` atomically verifies the payload hash, marks `published = true`, transitions the attempt/task to `accepted`, and appends an outbox event.

## Cross-Store Reconciliation, Orphan Cleanup, and Retention

- **Orphan cleanup**: If a worker crashes after `StagePayload` and before `CommitAttemptAcceptance`, the payload remains unpublished (`published = false`) and invisible to dependents or downloads. `CleanupStagedOrphans(ctx, projectID, olderThan)` safely reaps aged unpublished payloads without affecting committed outputs.
- **Deletion & retention**: `DeleteRun` atomically removes the run, all plan revisions, task states, attempts, payloads, and outbox events scoped to `(project_id, run_id)`.
- **Backup & rollback notes**: Hosted schema migrations use additive `CREATE TABLE IF NOT EXISTS` statements and are backward-compatible with existing LMA chat/memory tables. Local store files use `schema_version` checks so older binaries fail closed rather than corrupting newer snapshots.
