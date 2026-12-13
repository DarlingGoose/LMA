# REL-04 — Bounded verification retries and recovery

Priority: P1
Dependencies: REL-01, REL-02, REL-03

## Objective
Recover from transient verification failures without repeating successful searches or regenerating the entire answer.

## Implementation
- Inspect current retry-turn behavior, persistence, reliability repair loop and provider deadlines. Reuse existing orchestration primitives.
- Distinguish verifier execution retries from factual response repairs and full-turn retries. Report separate counters and enforce independent limits within a shared wall-clock/token/cost budget.
- Default balanced policy to at most one automatic retry for retryable semantic execution errors, subject to remaining budget. Keep configurable per-attempt and overall deadlines; do not blindly extend parent deadlines.
- Timeout/transient provider failure: retry if sufficient budget remains, optionally using a smaller evidence batch. Invalid structured output: retry with a constrained schema or corrective prompt. Context overflow: rebudget/split before retry. Cancellation, authorization failure and permanent configuration errors: do not retry automatically.
- Respect provider retry-after guidance where available. Avoid retry storms and nested retry multiplication. No automatic fallback to a different provider/model unless explicitly permitted by configuration and data-handling policy.
- Preserve completed checks, immutable response revision, evidence snapshot and tool receipts. Retry only failed/incomplete checks where safe. Never replay side-effecting tools during verification recovery.
- If a factual repair changes response content, invalidate affected verdicts and reverify the changed revision before delivery. Do not reuse stale verdicts for modified claims.
- Add a “Retry verification” action for eligible persisted responses. Validate ownership, authorization, response/evidence revision and retention; make requests idempotent or single-flight. If recovery data is unavailable, explain why and offer full-turn retry separately.
- Show attempt status, final disposition, failure reason and whether previous evidence was reused. Keep cancellation responsive.

## Acceptance tests
- First semantic call times out, second succeeds: same response/evidence reused, no additional generation/search calls, correct attempt count.
- Both attempts fail: apply configured policy disposition and show incomplete coverage.
- Malformed output recovers with constrained retry; context overflow triggers smaller batches.
- Parent cancellation and exhausted budgets stop retries promptly.
- Concurrent manual retries do not duplicate work; cross-user access is denied.
- Repaired response cannot inherit stale verification; successful side-effecting tools are never replayed.
- End-to-end regression for the Cybozu fixture: seven successful search invocations, 36 references, semantic execution failure, balanced low-risk disposition with explicit warning if recovery fails.

## Deliverables
Retry orchestration, recovery API/UI, persistence changes if required, tests and documented retry/deadline defaults.
