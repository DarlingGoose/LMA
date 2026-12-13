# REL-01 — Typed verification errors and diagnostics

Priority: P0
Dependencies: None

## Objective
Distinguish verifier execution failures from factual verdicts. Preserve existing reliability contracts where possible.

## Reproduction
A balanced-policy turn asking “Tell me about Cybozu” completed seven search invocations, collected 36 evidence references, and withheld its response after 30,664 ms. The report showed semantic:error, one model call, zero repairs, and unknown factual coverage. A timeout is suspected, not confirmed.

## Implementation
- Inspect semantic verifier invocation, provider adapters, context deadlines, structured-output parsing, report persistence, and policy evaluation. Identify where errors are collapsed into semantic:error.
- Introduce typed execution outcomes: completed, timeout, cancelled, context_limit, provider_error, invalid_output, truncated_output, unavailable, internal_error. Map unknown failures conservatively; preserve wrapped causes internally.
- Keep execution status separate from claim verdicts (supported, contradicted, unsupported, unknown, ambiguous, unverifiable). Never manufacture factual verdicts from execution errors.
- Record stage, error code, retryability, elapsed time, effective deadline, model/provider, attempt number, finish reason, evidence counts and token counts when available. Distinguish measured, estimated and unavailable token counts.
- Record whether failure came from parent cancellation, verifier deadline or provider. Do not expose secrets, raw prompts, credentials or sensitive provider errors in user reports.
- Update API/UI reports with backward-compatible fields and readable diagnostics. Preserve partial completed checks and explicitly mark incomplete coverage. Do not display successful tool execution as factual support.
- Reuse existing telemetry and error conventions; avoid unrelated refactors.

## Acceptance tests
- Simulate deadline exceeded, parent cancellation, provider failure, malformed JSON, truncation and context overflow; assert distinct execution codes.
- Valid semantic contradiction remains a factual verdict, not an execution error.
- Partial verification retains completed findings; unchecked claims remain unchecked.
- Legacy reports remain readable and sensitive error data is redacted.
- Reproduce the reported failure with a mock 30-second verifier deadline using a fake clock or short test timeout.

## Deliverables
Implementation, migration if needed, unit/integration tests, and a short note documenting the actual failure path discovered in the repository.
