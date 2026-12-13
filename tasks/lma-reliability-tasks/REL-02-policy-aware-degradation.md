# REL-02 — Policy-aware graceful degradation

Priority: P0
Dependencies: REL-01

## Objective
Avoid withholding ordinary informational answers solely because an optional semantic check could not execute, while preserving mandatory safety and integrity checks.

## Implementation
- Inspect existing policy profiles and risk classification. Extend the current evaluator rather than creating a parallel policy engine.
- Separate factual verdicts, check execution status, coverage and final delivery disposition. Support deliver, deliver_with_warning, repair_required and withhold (or equivalent existing states).
- For low-risk requests, use these proposed defaults: fast delivers with a warning on semantic execution failure; balanced permits a bounded retry then delivers with a warning if mandatory checks passed; strict withholds when required verification cannot complete.
- For balanced, unknown or unsupported factual claims must remain explicitly unverified; known contradictions follow existing repair policy and must not be hidden by a verifier error. If repair cannot resolve a material contradiction, withhold or remove the affected claim and recheck.
- Preserve mandatory tool receipt, authorization, citation integrity and safety checks. Fabricated receipts or failed mandatory integrity checks must not be bypassed by degradation. Actual tool success does not prove factual accuracy.
- Respect explicit user/admin policy overrides. High-risk or uncertain-risk requests must not automatically inherit low-risk fail-open behavior. Never deliver after cancellation or authorization failure.
- Keep the original generated response available internally for permitted recovery, using existing access controls and retention rules.
- UI: show “Verification incomplete” with failed stage, reason and checked coverage. Do not label an incomplete report verified or accepted without qualification. Clearly distinguish withheld responses from responses delivered with warnings.

## Acceptance tests
- Low-risk balanced Cybozu-style answer with successful mandatory checks and semantic timeout is delivered with warning after retry budget exhaustion.
- Strict policy with the same failure withholds when semantic verification is required.
- Known material contradiction plus semantic execution failure cannot silently pass.
- Fabricated receipt, failed authorization, mandatory-check failure and cancellation do not become deliverable via fallback.
- Unknown coverage is never rendered as zero errors or 100% verified.
- Test the policy matrix across fast/balanced/strict, risk classes, overrides and partial results.

## Deliverables
Policy changes, report/UI changes, table-driven tests and documented default policy matrix.
