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
