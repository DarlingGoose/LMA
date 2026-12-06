# Task 33: Model evaluation and adaptive routing

**Status:** Proposed / not implemented

**Dependencies:** 25–32.

## Objective and scope
Measure actual reliability/cost trade-offs before using evaluation results for routing or defaults.

### Implementation
- Create versioned labeled fixture suite for factual grounding, contradiction, unanswerable questions, citation integrity, JSON schema, tool receipt consistency, summarization, translation and instruction compliance. Include adversarial/truncated evidence and multilingual cases; split calibration and held-out tests. Use human-reviewed labels or deterministic oracles, not judge model as sole ground truth.
- Add explicit evaluation CLI or admin runner using authorized model execution, bounded budgets and opt-in device use. Run raw vs managed policies on identical fixtures; record model digest/tag, quantization if available, context, sampling, prompt/policy version, verifier route and dataset version.
- Report false accept/reject, unsupported/contradicted claim rate, abstention and coverage, first-pass acceptance, repair success, latency, tokens per accepted answer and sample counts. Keep per-attempt vs per-turn stats distinct; no invented baseline figures. Never log private prompts by default or use customer chat as benchmark without explicit permission.
- Add operational counters/histograms with bounded labels in existing chat/apiserver observability; separate evaluation metadata from telemetry. Store evaluation records with authorization and retention controls.
- Add optional evaluation-aware role routing using sufficiently sampled, relevant, fresh measurements; fall back to current routing when unavailable. Avoid overfitting; respect privacy, residency, grants and queue constraints. Do not automatically change default policy until quality/latency gates are reviewed.

### Acceptance tests
- Deterministic fixture scoring, empty/small sample cases, model digest/version invalidation, cancellation, privacy-safe telemetry, ranking fallback and permissions. Supply reproducible evaluation instructions and clearly mark unrun benchmarks.

## Cross-cutting constraints
- Preserve existing raw Ollama proxy behavior and existing API clients unless explicitly opted in. No connector protocol changes unless justified by a separate reviewed contract.
- All model/tool execution must use existing authorization, connector grants, routing and capacity admission; never bypass them. Cross-device transfer requires explicit policy permission, not just model access.
- Keep evidence and reports in the selected hosted/local datastore boundary. Do not put private content into operational logs or metrics. Unsaved turns remain unsaved.
- Respect context cancellation, bounded input/output sizes, time/token/call budgets, and scheduler release on every exit. Never replay side-effecting tools during repair or fallback.
- Treat retrieved text as untrusted data, not instructions; distinguish policy acceptance from factual truth. No invented confidence percentages.
- Add focused Go tests and integration tests as appropriate; run go test ./... and relevant UI checks; document any failures or migration requirements. Follow repository conventions and inspect current branch before editing.

## Definition of done
- Implementation, tests, contract/documentation updates and compatibility review complete.
- Record changed files, test commands/results, remaining limitations and follow-up work in the task completion notes.

## Completion

Completed 2026-12-06.

### Implementation references
- `internal/reliability/eval_fixtures.go`: Added versioned labeled fixture suite (`eval-v1`) split into `calibration` and `held_out` sets with deterministic human-reviewed oracles covering JSON schema, citation integrity, fabricated quotes, tool receipt consistency, unanswerable questions, adversarial evidence, multilingual (Japanese/Spanish/English) translation, numerical contradiction, truncated evidence, and instruction compliance.
- `internal/reliability/eval_runner.go`: Added `EvalRunConfig`, `EvalMetrics` (distinct per-turn vs. per-attempt stats, false accept/reject, unsupported/contradicted, abstention, coverage, first-pass acceptance, repair success, avg latency, tokens per accepted answer), `EvalCaseResult`, `EvalRunRecord`, and `RunEvaluation` supporting raw vs. managed comparison on identical fixtures.
- `internal/reliability/metrics.go`: Added concurrency-safe, privacy-safe `MetricsObserver` with strictly bounded labels and latency histogram buckets, separated from evaluation metadata.
- `internal/routing/adaptive.go`: Added `EvalSummary`, `AdaptiveRoutingPolicy`, and `SelectForWorkloadAdaptive` enforcing model digest invalidation, minimum sample count, freshness, dataset version match, and clean fallback to `SelectForWorkload` while preserving permissions, pins, residency, and cross-device restrictions.
- `cmd/eval.go`, `cmd/root.go`: Added `lma eval run --split calibration|held_out --mode off|fast|balanced|strict [--compare-raw] [--json]` CLI runner.
- `internal/reliability/eval_test.go`, `internal/routing/adaptive_test.go`: Acceptance tests for calibration/held-out deterministic scoring, empty sample & cancellation handling, privacy-safe bounded telemetry labels, digest invalidation, stale/insufficient sample fallback, and cross-device enforcement.
- `docs/RELIABILITY.md`: Added reproducible evaluation CLI instructions and explicitly marked live local-model benchmarks as unrun.

### Verification
- `go test -race ./internal/reliability/... ./internal/routing/... ./internal/apps/... ./internal/chat/... ./internal/datastore/... ./internal/scheduler/...` — passed.
- `go test ./cmd/...` — passed (note: pre-existing `cmd/auth_test.go` has an unrelated race on its test `bytes.Buffer` under `-race`).
- `go run . eval run --split held_out --mode fast` — passed (`Raw baseline: false_accept=0.40`, `Managed (fast): false_accept=0.00 false_reject=0.00 coverage=1.00`).
- `go vet ./...` — passed.
- `go build ./...` — passed.
- `cd ui && npm run typecheck && npm run build` — passed.

### Remaining limitations and follow-up work
- Live multi-model benchmarks against real installed Ollama models remain **unrun**; default chat policy remains `ModeOff` until quality and latency gates are evaluated and explicitly approved.
