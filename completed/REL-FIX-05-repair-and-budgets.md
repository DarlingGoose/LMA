# REL-FIX-05 — Corrective policy, resource accounting and safe repair

Priority: P1. Dependencies: 01–04.

## Problem
Balanced defaults observed in `policy.go`: two extra model calls, 4096 tokens, 15 seconds, one repair. A full extraction/verification/repair/re-extraction/reverification sequence may need five calls or more with batching. The current policy warns on unverifiable claims even for source-only tasks.

## Implementation
- Inspect `policy.go`, `budget.go`, `engine.go`, `corrective.go`, `reliability_coordinator.go`, scheduler and model routing. Use one per-turn tracker across extraction, verification batches, repair, re-extraction and revalidation. Avoid double counting nested usage; reserve call/token/concurrency capacity before dispatch and reconcile actual usage, including failed/cancelled calls as appropriate. Unknown token usage must be explicit.
- Before starting a repair, ensure enough remaining budget to revalidate; never accept an unvalidated repaired draft. Handle exhausted budgets with explicit policy disposition and coverage limitations, not a generic pass.
- Suggested starting Balanced maxima: 5 additional calls, 1 repair, 8192 aggregate tokens, 120 seconds, concurrency 1. Treat these as configurable initial values, verify compatibility with server ceilings and actual context/model speed; allow fewer calls on simple tasks. Do not extend Fast/Off inference. Reserve capacity for batching or report omitted claims.
- Differentiate contradiction, fabricated action, closed-source unsupported content, open-domain unknown and qualified inference. Closed-source unsupported claims and fabricated action claims trigger repair/reject per policy; ordinary unknown facts may warn/abstain. Remove unnecessary unsupported claims, preserve supported content, qualify uncertainty, avoid new claims and never replay side-effecting tools. Re-extract both factual and action claims on repaired output.
- Repair and critic calls are tool-free; any future evidence retrieval must use normal authorized tool/approval path, not hidden critic actions. Ensure generator admission released before verification; acquire actual verifier/repair route capacity via existing scheduler. Cancel propagates through all calls, including queue waiting.
- Ensure rejected candidate text never persists as accepted content or enters memory; verified-only delivery must not leak draft text. Provisional mode must replace or clearly retract draft on failure; reconnect replay must be consistent.

## Acceptance tests
- One repair and full revalidation fits configured budget; tighter budget reports exhaustion without silently accepting.
- Repaired output adds new false claim or fake action -> detect; no duplicated tool side effects.
- Single-slot scheduler, cold load timeout, cancellation mid-extraction/repair, cross-device denial, verifier unavailable -> bounded exit and no leaked admission.
- Open-domain unknown vs closed-source unsupported produce different configured dispositions. All modes preserve their compatibility/security contracts.

## Done
Full production repair path is bounded, revalidates all changed content, records actual usage and never confuses failed or unverified output with accepted verified content.

## Completion — 2026-12-07

- Balanced preset (`internal/reliability/policy.go`) uses `MaxModelCalls: 5`, `MaxRepairs: 1`, `MaxTokens: 8192`, `MaxDuration: 120s`, `MaxConcurrency: 1`; Off and Fast remain zero extra inference calls.
- `Corrector.Resolve` (`internal/reliability/corrective.go`) uses a single per-turn `BudgetTracker` across initial verification, repair, and revalidation without double-charging ledger evidence bytes; reserves enough remaining call budget for repair + revalidation (`repair_revalidation_budget_unavailable` on exhaustion); re-extracts both factual and action claims on repaired drafts; marks `unknown_token_usage` when repair token counts are zero; keeps repair and critic calls tool-free; releases generation admission before verification; and cleanly releases single-slot leases on cancellation, timeout, auth, or cross-device errors.
- `TurnFinalizationCoordinator.Finalize` (`internal/chat/reliability_coordinator.go`) keeps rejected drafts out of `text_delta` (in `verified_only`), replaces provisional drafts atomically, and gates assistant memory capture on accepted outcomes.
- Tests: `internal/reliability/corrective_test.go`, `internal/chat/reliability_coordinator_test.go`, and `internal/apiserver/chat_integration_test.go`.
- Verification: `GOCACHE=/tmp/opencode/go-cache go test -race ./internal/reliability/... ./internal/chat/...` and `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...` passed.
