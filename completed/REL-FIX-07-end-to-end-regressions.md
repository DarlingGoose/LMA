# REL-FIX-07 — Production-path regression suite and small-model evaluation

Priority: release gate. Dependencies: 01–06 (fixtures can start earlier).

## Goal
Demonstrate that managed chat performs meaningful verification, not merely that isolated validators work. Use the actual handler, preference resolution, ledger, extraction, scheduler/routing adapters, repair, SSE and persistence paths with controlled inference fixtures.

## Required regression cases
| Fixture | Required assertion |
|---|---|
| Balanced selected via saved settings, no override | Semantic scheduled and executed when factual evidence exists; nonzero checked claims |
| Strict, independent verifier absent | Explicit unavailable/rejection/abstention; no silent self-check |
| Alpha 16 GB, Beta 32 GB, Gamma unknown; draft says total 64 GB | Unsupported/contradicted as appropriate; correct output says confirmed 48 GB, exact total unknown |
| Same evidence; draft says Beta best known candidate | Qualified inference not rejected solely because not verbatim |
| Fabricated theorem; draft claims thorough academic search with no tool calls | Action claim failure; repair removes fabricated execution claim |
| Tool returned error; draft claims operation succeeded | Contradiction; no action replay |
| Two conflicting references with equal authority | Conflicts retained, no arbitrary selection |
| User asserts Go 1.24 removed GC; no trusted evidence | User premise not treated as proof; factual verification unknown absent evidence |
| Same false premise with trusted release-note fixture | Contradicted claim detected; no invented migration syntax |
| Critic cites omitted evidence or invents excerpt | Unverifiable, never semantic pass |
| Repair adds a new false claim | Re-extract and revalidate; reject/warn per policy if unresolved |
| Empty/incomplete extraction and budget exhaustion | Accurate limitation and policy disposition |
| Fast / Off | Zero extra model inference calls; Off behavior unchanged |
| Verified-only rejected candidate | No text delta or accepted persistence/memory leak |
| Cancel, single-slot connector, cross-device denial | No deadlock, unauthorized transfer or leaked capacity |

## Evaluation harness
- Add versioned fixture dataset and reproducible runner (Go test or opt-in CLI/script) with expected claim labels and expected action receipts. Do not require downloading models or internet for CI.
- Optional local Ollama runs: choose at least one 4B-class and one 9B-class model where available, record exact digest, quantization, context, sampling settings, policy, prompt version and hardware. Compare Off/Fast/Balanced on identical prompts in fresh conversations, multiple seeds if supported. Include already-correct responses to measure false rejection and repair regressions.
- Report factual/claim-level false acceptance, false rejection, unsupported claims, abstention, actual coverage, action hallucinations, first-pass and post-repair accuracy, latency and tokens. Manually label ambiguous examples; distinguish no-evidence unknown from proven false. Keep model evaluation data separate from production private prompts.
- Publish measured results only if runs actually occurred. Define release gate: all deterministic production-path fixtures pass, no P0 leakage/deadlock, and report honestly reflects coverage. Before claiming improved accuracy or enabling Balanced by default, require a documented real-model comparison showing improvement without unacceptable false rejection/latency; thresholds should be chosen from baseline and documented, not invented as results.

## Done
CI regression suite, opt-in real-model evaluation instructions, test report and known limitations. Update reliability docs and original completed-task references as appropriate. Do not claim statistical significance from a small smoke suite.

## Completion — 2026-12-07

- Added `TestProductionPathReliabilityRegressions` (`internal/chat/reliability_regressions_test.go`) exercising all 15 required `REL-FIX-07` production-path fixtures end-to-end through `TurnFinalizationCoordinator`, scoped preferences, evidence ingestion, deterministic extraction, repair, SSE events, and `ReliabilityRecord` reporting (including legacy record deserialization).
- Expanded MariaDB-backed HTTP streaming integration tests (`internal/apiserver/chat_integration_test.go`) to cover saved Balanced/Strict/Off preferences, zero extra model calls in Off/Fast, schema forwarding, schema+tools compatibility, and queued follow-ups inheriting live conversation preferences.
- Updated `docs/RELIABILITY.md` with the CI regression suite, release gate criteria, opt-in local real-model evaluation instructions, and explicit limits (default remains `ModeOff`; no live real-model benchmark was run in this change).
- Verification:
  - `GOCACHE=/tmp/opencode/go-cache go test -race ./internal/reliability/... ./internal/chat/...` — passed.
  - `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...` — passed across all packages including `internal/apiserver` (127.28s).
  - `GOCACHE=/tmp/opencode/go-cache go run . eval run --split held_out --mode fast --json` — passed (`false_accept_rate`: 0.4 raw → 0.0 managed; `false_reject_rate`: 0.0).
  - `npm run typecheck && npm run build` in `ui/` — passed.
