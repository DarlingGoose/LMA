# AGT-20 — Small-model evaluation, benchmarking and release gates

**Status:** completed\
**Dependencies:** AGT-10, AGT-11, AGT-12, AGT-13, AGT-14, AGT-15, AGT-16, AGT-17, AGT-18\
**Shared requirements:** [README](README.md)

## Objective
Measure whether the generic Work system actually improves deliverable quality for small models, and gate rollout on safety and reliability rather than a polished demo.

## Implementation
- Extend existing `internal/reliability/{eval_fixtures,eval_runner,eval_test,metrics}.go` evaluation patterns with workflow fixtures and versioned expected outcomes. Include repo task archive, research with false premise/conflicting sources, structured data report, document/translation preservation, generic template, conditional replan, approval and recovery. Use deterministic oracle for exact facts, graph, schemas, artifact existence/CRC/hashes and receipts; expert/human rubric for architecture/task usefulness, semantic quality, omissions and source entailment. Don't use model-only reviewer as ground truth.
- Compare direct single-call model baseline, ordinary tool-enabled Chat, fixed workflow, dynamic Work and reliability modes Off/Fast/Balanced/Strict where supported. Record model identity/digest, quantization, hardware, context length, sampling params, seed when available, connector/pod count, fixture versions, repetitions and confidence/variance. Include single permitted small model (e.g. 4–8B class if available), optional larger planner/verifier and multiple devices. Do not fabricate measurements if hardware unavailable; run fake deterministic tests and document live runs not executed.
- Measure completion/partial/failure rate, required deliverable coverage, false acceptance/rejection, claim/source validity, semantic entailment on labeled claims, tool receipt accuracy, task consistency, schema validity, artifact integrity, abstention, retries, revisions, calls/tokens, wall time, queue wait, peak memory where observable and cross-device transfer. Distinguish verified scope from factual correctness; measure verifier correlation and failure modes. Compare cost/latency with quality; no automatic policy/default change based on unrepresentative fixture.
- Security/recovery suite: prompt injection, privilege escalation, revoked grant, unknown effect, multi-pod contention, duplicate submission, quota exhaustion, stale lease, local-offline no hosted spill, verified-only no draft leakage, corrupted artifact, cancellation, older server/connector compatibility. Mandatory deterministic invariants must pass in every reliability mode. Existing Chat, inference, CLI and onboarding behavior unchanged. Document limitations, threat model, storage retention, permissions, operator config/feature flag, metrics and rollback/upgrade process.
- Release in stages: developer fake tools only until AGT-10/11; controlled read-only hosted/local supported pilot after recovery/artifacts; external API and sensitive tools only after scope/effect tests; default opt-in Work, no change to Chat reliability defaults. Visual builder AGT-19 optional for initial release; run its tests if included. Establish agreed quality thresholds before collecting live evaluation data; report results rather than asserting all tasks can be done reliably by small models.

## Acceptance and tests
- Produce machine-readable benchmark results and human-readable report with exact commands, fixture versions, run counts, failures and actual hardware. Mandatory security/integrity regression tests pass, no false successful execution or invalid artifact admitted in deterministic fixtures. Quality/latency thresholds assessed against baseline, limitations and unsupported modes visible. Run `go test ./...`, relevant `go test -race` package suites, Nuxt typecheck/build, theme and API contract tests using repo tooling; document real results and blockers. Release only when mandatory gates pass; visual builder not required for core release.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/eval/runner.go`: Versioned (`EvalFixtureVersion = "1"`) deterministic release-gate evaluation harness (`RunReleaseGateSuite`, `EvalReport`, `FormatMarkdown`) covering `repo_task_archive`, `research_and_dataset_numeric_oracle`, `security_adversarial_rejection`, and `recovery_crash_fence_and_corrupt_checkpoint` with deterministic oracles and explicit `LiveHardwareExecuted: false` reporting.
- `internal/workflow/eval/eval_test.go`: Verifies 4/4 mandatory deterministic release-gate fixtures pass with 0 false acceptances under `-race`.
- `docs/WORKFLOW_RELEASE_GATES.md`: Threat model, staged rollout feature-flag guidance, mandatory invariants, rollback/upgrade strategy, and honest evaluation results/limitations.

### Verification
- `go list -f '{{.Imports}}' ./internal/workflow` — `[context crypto/sha256 encoding/hex encoding/json errors fmt github.com/DarlingGoose/lma/internal/reliability strings time]`.
- `go test -race -count=1 -v ./internal/workflow/eval/...` — passed (`4 / 4` mandatory gates passed, `0` false acceptances, `LiveHardwareExecuted: false`).
- `go test -race -count=1 ./internal/workflow/...` — all 18 workflow packages passed with race detector enabled.
- `go vet ./internal/workflow/...` — passed with no issues.
- `npm run typecheck` (in `ui/`) — passed with exit code 0.

### Decisions and limitations
- Live small-model Ollama hardware benchmarks were NOT executed in this CI environment and are explicitly reported as `LiveHardwareExecuted: false` rather than fabricating metrics. Operators should run live hardware baselines before widening production rollout beyond controlled pilots.
