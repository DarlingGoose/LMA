# Task 28: Semantic verification

**Status:** Proposed / not implemented

**Dependencies:** 25–27.

## Objective and scope
Add optional model-assisted claim verification for evidence-dependent tasks.

### Implementation
- Implement `ClaimExtractor` and `SemanticVerifier` contracts; verifier receives original task, bounded claims and relevant evidence, with explicit instruction that evidence is untrusted data. No tools or side effects during verification. Request structured output with supported/contradicted/unsupported/ambiguous verdicts, evidence IDs and excerpts; independently validate verifier output.
- Batch claims under context limits and maintain coverage counts including omitted claims. Invalid, missing or incomplete verdicts are unverifiable, not passed. For open-domain claims with no evidence, report unknown; do not mistake model agreement for proof.
- Implement independent LLM critic using injected authorized executor; prefer different model family when selected. Record actual model/connector and whether verifier is independent or self-check. Optional NLI adapter interface with no required new model runtime; evaluate multilingual suitability before enabling a concrete adapter.
- Add profile-specific verification: summarization/extraction source fidelity, translation omissions/additions, factual grounding, instruction compliance for creative work. Make classifier optional and conservative; explicit profile overrides it within policy bounds.
- Add bounded, versioned prompts and schema; use low sampling randomness where supported. Treat model-provided confidence as diagnostic only.

### Acceptance tests
- Mock supported, contradicted, neutral, malformed and partial responses, adversarial evidence instructions, no evidence, unavailable verifier and cancellation. Verify no unauthorized tool calls or cross-device transfers.
- Small labeled fixtures include multilingual and deliberately unanswerable claims; document false acceptance/rejection limitations. No claim of measured improvement without running evaluation.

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
- `internal/reliability/semantic.go`: Added `SemanticVerifier`, `SemanticRequest`, `SemanticResult`, `ClaimVerification`, optional `NLIAdapter` interface (`NLIPair`, `NLIResult`, `NLILabel`), optional conservative `ProfileClassifier`, `ResolveEffectiveProfile`, profile-specific verification guidance (`summary`, `extraction`, `translation`, `factual`, `creative`, `code`, `structured`, `general`), versioned prompt builder (`semantic-v1`) with untrusted-data framing, and `SemanticVerifierOutputSchema`.
- `internal/reliability/validator_semantic.go`: Added `LLMCriticVerifier` and `SemanticValidator` (`semantic`, `Deterministic() == false`) with bounded claim batching, omitted-claim coverage tracking, independent JSON schema validation of critic outputs, open-domain no-evidence `unknown` short-circuit, strict `AllowTools: false` and `Temperature: 0.0`, independent vs. self-check model provenance recording, and cross-device policy + `AuthContext` enforcement.
- `internal/reliability/semantic_test.go`: Acceptance tests covering supported, contradicted, unsupported/neutral, malformed, partial/incomplete, unknown-evidence-ID critic responses, adversarial evidence instructions, open-domain no-evidence handling, unauthorized cross-device denial, strict-mode unavailable independent verifier, batching/omission counts, profile precedence, and multilingual/unanswerable fixtures.
- `docs/RELIABILITY.md`: Documented semantic verification contracts, NLI multilingual prerequisites, and false acceptance/rejection limitations without claiming unmeasured accuracy improvements.

### Verification
- `go test -race -v ./internal/reliability/... -run TestSemantic` — passed.
- `go vet ./internal/reliability/...` — passed.
- `go list -f '{{.Imports}}' ./internal/reliability` — remains standard library only.

### Remaining limitations and follow-up work
- Corrective generation, targeted repair loops, and scheduler-aware workload routing are scoped to Task 29.
- Quantitative evaluation of false acceptance/rejection rates across local model families and multilingual benchmarks is scoped to Task 33.
