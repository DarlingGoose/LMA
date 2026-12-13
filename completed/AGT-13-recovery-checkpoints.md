# AGT-13 — Checkpointing, recovery, pause and cancellation

**Status:** completed\
**Dependencies:** AGT-03, AGT-04, AGT-08, AGT-09, AGT-10, AGT-11, AGT-12\
**Shared requirements:** [README](README.md)

## Objective
Make runs recoverable across disconnects, worker restarts and API pod failures without repeating harmful work.

## Implementation
- Persist a checkpoint after every accepted stage, plan revision, approval transition, durable budget settlement and artifact publication. Checkpoint references immutable inputs, outputs, effective policy, plan version and event cursor; do not serialize live goroutines, raw auth credentials or unbounded chat histories. Recover from durable run state, not from model remembering its prior actions.
- Define explicit pause (no new tasks, drain/cancel safe in-flight work), cancel (propagate context, prevent later commit using fencing), resume (reauthorize and revalidate current policy/storage/capabilities), retry (new attempt, preserve history and budget), and restart (new run with explicit input reuse). Resume only approved immutable inputs still accessible. Changing plan/model or retrying dependencies may invalidate descendants; create new revisions, not mutate previously accepted outputs.
- Reconcile leases and ambiguous effects on startup and periodic bounded scans; unknown effect cannot auto-resume as pending. Use effect-specific reconciliation, explicit user resolution and truthful status. Worker death after artifact upload but before reference commit leaves staged orphan; reconcile safely. Local data connector offline pauses durable run without copying content to host; when reconnected verify storage identity and checkpoint revision before resuming.
- Define idempotent cancel/resume APIs, terminal-state races and outbox event replay. Revoke in-flight authorization when supported, prevent new work and publication after revoke, expose limitations of stopping remote in-flight actions. Clean temporary storage and expire stale approvals; retain usage accounting.

## Acceptance and tests
- Fault injection at every boundary: before/after dispatch, before/after validation, after staged artifact write, before/after commit, before event publication. Confirm no accepted output loss, duplicate effect, stale commit or budget reset. Kill worker and recover on another pod with fake clock.
- Test user cancel during verification, connector disconnect, auth revocation before resume, stale approval and corrupted checkpoint. UI/API can distinguish canceled, paused, failed and unknown effects. No claim that cancellation undoes actions already executed.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/recovery/checkpoint.go`: Immutable, SHA-256 integrity-hashed `Checkpoint` (referencing durable IDs, hashes, storage identity, task statuses, budget usage, and event cursor — never live goroutines or raw credentials) and `CheckpointStore` failing closed on corrupted hashes (`ErrCodeValidationFailed`).
- `internal/workflow/recovery/controller.go`: `LifecycleController` providing `SaveCheckpoint`, idempotent `PauseRun` (context cancellation + CAS + checkpoint), idempotent `CancelRun` (propagating cancellation with explicit `CancellationLimitationNotice`), `ResumeRun` (rechecking `GrantAuthorizer`, `StorageHealthChecker` online & connector identity, checkpoint integrity, stricter server reliability constraints, blocking auto-resume on `unknown_effect`, and preserving cumulative budget without reset), and `ReconcileOnStartup` (requeueing expired pure/idempotent leases, marking expired external mutations `unknown_effect`, cleaning staged orphans, and expiring stale approvals).
- `internal/workflow/recovery/recovery_test.go`: Simulates worker crash after staging payload before commit with fake clock, Pod 2 lease recovery + stale Pod 1 epoch fencing rejection, orphan cleanup, stale approval expiration, `unknown_effect` blocking auto-resume, auth revocation before resume, local storage offline blocking resume, corrupted checkpoint rejection, preserved cumulative budget across pause/resume, and idempotent cancellation with truthful limitation notice.

### Verification
- `go test -race -count=1 -v ./internal/workflow/recovery/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/recovery`).
- `go test -race -count=1 ./internal/workflow/...` — all 13 workflow packages passed with race detector enabled.
- `go vet ./internal/workflow/...` — passed.

### Decisions and limitations
- Checkpoint persistence currently uses `CheckpointStore` alongside `RunStore`; SQL/local durable checkpoint table wiring aligns with AGT-14 API persistence wiring.
- Cancellation truthfully notifies callers that remote side effects already dispatched cannot be undone by canceling the local workflow context.
