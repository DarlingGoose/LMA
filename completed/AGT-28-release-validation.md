# AGT-28 — Security, evaluation and release gates

**Status:** Completed\
**Dependencies:** AGT-21–27; completed AGT-20 and reliability tasks 25–33\
**Shared contract:** [README](../tasks/README.md)

## Completion
Completed 2026-12-07.

### Implementation references
- `internal/workflow/eval/coding_eval.go` & `coding_eval_test.go`: Extended `internal/workflow/eval` (preserving AGT-20's `RunReleaseGateSuite` intact) with `RunCodingReviewReleaseGateSuite` covering 5 deterministic release-gate fixtures (`local_coding_corrective_loop`, `mock_github_branch_pr_and_security_matrix`, `agentic_code_review_precision_and_stale_gates`, `webhook_automation_dedup_supersede_and_loop_guard`, `reliability_mode_matrix_coding`) with `0` false acceptances and explicit `LiveHardwareExecuted: false` / `LiveProviderExecuted: false` reporting.
- `docs/CODING_REVIEW_RELEASE_GATES.md`: Documented per-capability feature flags (all disabled by default), kill switches, owner-side GitHub branch ruleset setup, least-privilege credentials, local storage privacy, rollback/recovery runbook, and honest evaluation limitations.

### Verification
- `go list -f '{{.Imports}}' ./internal/workflow` — `[context crypto/sha256 encoding/hex encoding/json errors fmt github.com/DarlingGoose/lma/internal/reliability strings time]` (core remains domain-agnostic).
- `go test -race -count=1 -v ./internal/workflow/eval/...` — passed (AGT-20: `4/4`, AGT-28: `5/5`, `0` false acceptances).
- `go test -race -count=1 ./internal/workflow/...` — all 24 workflow packages passed with `-race`.
- `go vet ./internal/workflow/...` — passed with no issues.
- `go test -race -count=1 ./internal/opencode/... ./internal/files/... ./internal/datastore/... ./internal/reliability/... ./internal/authz/... ./internal/pluginoauth/... ./internal/scheduler/... ./internal/apps/...` — all 8 existing LMA packages passed with `-race`.
- `npm run typecheck` (in `ui/`) — passed with exit code 0.

### Limitations
- Live small-model Ollama hardware benchmarks (`LiveHardwareExecuted: false`) and live disposable GitHub repository write/protection tests (`LiveProviderExecuted: false`) were not executed in this CI environment. Remote write and webhook automation feature flags remain off by default until live operator verification is completed.
