# AGT-22 — Deterministic software verification and corrective coding

**Status:** Completed\
**Dependencies:** AGT-21; completed AGT-10/11/13/17/20\
**Shared contract:** [README](../tasks/README.md)

## Completion
Completed 2026-12-07.

### Implementation references
- `internal/workflow/domains/verify/verifier.go`: Implemented `VerificationService` and `verify.check.run` capability reusing `files.BuildDockerArgsWithOptions` hardened sandbox args (`--network=none`, `--read-only`, `--cap-drop=ALL`, `--user=65534:65534`) and `security.ApprovalStore` single-use bound approvals (plus optional owner-opted-in immutable check profiles: `go_test`, `go_vet`, `nuxt_typecheck`, `generic_lint`). Records real `CheckReceipt`, redacted bounded logs, parsed test counts only when parsed, normalized file/line diagnostics, and `DetectTestWeakening` (`t.Skip` / removed tests).
- `internal/workflow/domains/verify/corrective.go`: Implemented bounded `RunCorrectiveLoop` (diagnose -> edit -> check) integrated with `wscheduler.BudgetAccountant`, stagnation detection, and reliability mode matrix (`Off`, `Fast`, `Balanced`, `Strict`).
- `internal/workflow/domains/verify/verify_test.go`: Verified failing-test repair loop with receipts, missing runtime (`unavailable`), missing approval (`blocked`), approval reuse denial, stale revision conflict, timeout, test-weakening detection in `Off`, 0 verifier calls in `Fast`, and fail-closed `Strict` without independent verifier.

### Verification
- `go test -race -count=1 -v ./internal/workflow/domains/verify/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/domains/verify`).

### Limitations
- Container runtime execution is verified via deterministic `SandboxRunner` mocks and real `files.BuildDockerArgsWithOptions` inspection; live Docker/Kubernetes container execution was not run in this environment.
