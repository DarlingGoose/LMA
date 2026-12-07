# AGT-13 — Checkpointing, recovery, pause and cancellation

**Status:** proposed / open  
**Dependencies:** AGT-03, AGT-04, AGT-08, AGT-09, AGT-10, AGT-11, AGT-12  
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
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
