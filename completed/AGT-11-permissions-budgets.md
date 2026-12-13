# AGT-11 — Permissions, approval gates and execution budgets

**Status:** completed\
**Dependencies:** AGT-02, AGT-03, AGT-04, AGT-07, AGT-08, AGT-10\
**Shared requirements:** [README](README.md)

## Objective
Enforce authorization and hard limits at execution boundaries even if the model or planner is compromised. Production Work remains disabled until this task passes.

## Implementation
- Reuse `internal/authz`, `internal/shares`, `internal/apps`, `internal/workspace`, `internal/chat/approvals.go`, `internal/chat/tool_guard.go`, file and OpenCode policies. Resolve principal, project membership, app permissions, connector/tool grant and local policy on every discovery, dispatch, resume and publication. Snapshot policy for reproducibility but enforce current revocations and tighter server limits. Do not treat a run ID, model-selected device ID, workspace membership or plan approval as a grant.
- Define effect classes and mandatory approval gates. Approvals are explicit, single-use, expiring, tied to principal/project/run/task/attempt, capability version, normalized arguments, target, scope and policy revision. Changing args or revision invalidates approval; approval cannot exceed existing grants. Sensitive commands remain sandboxed and owner-approved per existing OpenCode policy. Do not allow model output to forge approval or run arbitrary commands. Never hold GPU leases while waiting for users.
- Implement durable budget reservations shared across workers/pods, with limits for tasks, revisions, model calls, input/output tokens, tool calls, repairs, context/evidence bytes, artifact count/bytes, concurrency and wall time. Apply lower of user/app/connector/server caps. Reserve before dispatch, reconcile actual usage afterward, conservatively charge uncertain work; nested verifier/repair usage must not exceed remaining run allocation. Enforce cancellation and admission even with missing provider usage reports; use documented conservative estimates. No budget reset on retry/resume.
- Establish durable mutation operation IDs and request fingerprints. Use provider idempotency when supported, receipt recording and reconciliation where available; if outcome cannot be established mark unknown_effect and require explicit decision rather than replaying. Approval, dispatch and external outcome are distinct. Pure/idempotent stages may retry safely; network timeout isn't evidence of no effect. Avoid SSRF, credential exfiltration and prompt-injection privilege escalation using existing tool restrictions. Redact audit logs.

## Acceptance and tests
- Adversarial plan requests shell/unauthorized files/private connector/cross-project data, approval reuse, argument substitution, expired or revoked grant, app token scope mismatch, concurrent budget races, and unknown remote effect. All fail closed without additional unauthorized calls. Verify no generated response or artifact escapes rejected policy through alternate API/event routes.
- Run auth, MCP, scheduler, workspace and OpenCode regression suites; include multi-replica budget reservation and approval consumption tests. Explicitly document unsupported mutation reconciliation and its user-facing behavior.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/security/approvals.go`: Single-use, expiring `ApprovalRecord` and `ApprovalStore` bound via `ApprovalBinding` (principal, project, run, task, attempt, capability ID/version, canonical JSON args hash, target, policy revision) with atomic `Consume` preventing reuse across concurrent replicas and invalidating on any parameter/argument substitution.
- `internal/workflow/security/budget.go`: `EffectiveBudget` (strictest ceiling across user/app/connector/server layers) and `DurableBudgetLedger` implementing `wscheduler.BudgetAccountant` with wall-time checks, artifact count/byte accounting, conservative charging when provider usage is unreported, and strict no-reset semantics across retries and resumes.
- `internal/workflow/security/mutations.go`: `MutationLedger` with opaque `OpID`, canonical `RequestFingerprint`, separated `approval_granted` / `dispatched` / `confirmed_succeeded` / `confirmed_failed` / `unknown_effect` states, blocking automatic replay on `unknown_effect` until explicit human `ResolveUnknownEffect`.
- `internal/workflow/security/guard.go`: `ExecutionGuard` enforcing `GrantAuthorizer` re-checks at dispatch, unconditional blocking of blanket shell/unrestricted FS/arbitrary HTTP prefixes, SSRF metadata/loopback and path-traversal argument inspection, cross-project `InputRef` rejection, single-use external mutation approval consumption, and `mcp.RedactSecrets`-redacted audit logging.
- `internal/workflow/security/security_test.go`: Tests adversarial shell/SSRF/traversal/cross-project/app-scope requests, approval argument substitution, wrong decider rejection, 8-way concurrent single-use approval consumption race, grant revocation + secret redaction in audit logs, 16-way concurrent budget reservation race, no budget reset on resume, and `unknown_effect` blocking replay until explicit human resolution.

### Verification
- `go test -race -count=1 -v ./internal/workflow/security/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/security`).
- `go test ./internal/authz/... ./internal/mcp/... ./internal/scheduler/... ./internal/workspace/... ./internal/opencode/...` — passed.
- `go vet ./internal/workflow/security/...` — passed.

### Decisions and limitations
- External providers that do not support idempotency keys or status queries cannot be automatically reconciled after network timeout/crash; those mutations remain in `unknown_effect` and require explicit operator/user resolution via `ResolveUnknownEffect` rather than blind replay.
