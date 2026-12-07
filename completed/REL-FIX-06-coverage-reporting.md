# REL-FIX-06 — Report actual verification coverage and limitations

Priority: P1. Dependencies: 01–05.

## Problem
The UI shows static capability scopes such as `claim_spans` and `tool_execution_receipts`, even when zero claims or receipts may have been examined. Policy acceptance can look like factual verification. The user's observed unchecked scopes were `semantic_entailment_not_checked_deterministically` and `freeform_unstructured_prose_truth_not_checked`.

## Implementation
- Inspect reliability report types, `engine.go`, coordinator SSE events, datastore record, OpenAPI, `ui/app/types/api.ts`, report card and activity timeline. Separate planned checks, executed checks, skipped checks/reasons, not applicable and actual counts. Maintain backward compatibility for old reports; missing counters are unknown, not zero.
- Add effective mode/profile, delivery, policy disposition, semantic scheduled/executed, verifier identity/independence, extracted/checked/omitted claims, support/contradiction/unsupported/unknown counts, evidence records and visible evidence counts, actual receipts/action claims checked, model calls, repairs, elapsed time and budget exhaustion reason. Distinguish initial draft vs final candidate counts. Do not present extraction coverage as recall or a probability of truth.
- UI: plain-language summary e.g. "Structural checks passed; factual accuracy not assessed", "No evidence available", "3 of 5 extracted claims checked; 2 omitted", "Model-assisted verification; self-check", or "Policy accepted with warnings". Use explicit reasons when Balanced/Strict skips verification. Do not label zero checked claims as factual pass. Display real statuses without misleading aggregate green checks.
- Persist minimal report metadata within selected datastore, honor unsaved turns and redaction. Emit versioned SSE progress and stable final report; avoid leaking raw evidence, private connector details or rejected drafts. Update docs and typed API consumers.

## Acceptance tests
- Zero claims/receipts and deterministic checks only render no factual assessment, not verified.
- Partial coverage, absent verifier, budget exhausted, malformed critic, actual pass with limitations, repaired candidate and old report all render correctly.
- SSE reconnect/final report consistency, persisted metadata in hosted/local stores, and no persistence for unsaved turns.

## Done
A user can tell exactly why a response passed policy and whether factual checks actually ran, without inspecting logs or reading raw scope identifiers.

## Completion — 2026-12-07

- Extended `reliability.Report`, `reliability.CheckResult`, `datastore.ReliabilityRecord`, SSE `verification_started`/`verification_finished` payloads, and `ui/app/types/api.ts` with optional backward-compatible fields for planned/executed/skipped checks, extracted/checked/omitted claims, supported/contradicted/unsupported/unknown counts, action claims, tool receipts, visible evidence, verifier identity/independence, delivery, model calls, repairs, and budget exhaustion. Missing counters on legacy reports remain `nil`/`undefined` (unknown, not zero).
- `buildReliabilityRecord` (`internal/chat/source_refs.go`) persists minimal metadata without raw evidence content by default (`StoreContent=false`), honors unsaved turns, and never leaks rejected drafts into SSE events or accepted messages.
- `ui/app/components/ReliabilityReportCard.vue` and `ui/app/components/ActivityTimeline.vue` display plain-language coverage summaries, distinguish structural-only policy acceptance from factual semantic checks (no misleading green shield-check when zero factual claims were checked), surface verdict breakdowns, self-check vs. independent verification, budget exhaustion, malformed critic output, non-factual profile skips, repaired attempts, and unknown coverage on older reports.
- Verification: `GOCACHE=/tmp/opencode/go-cache go test -race ./internal/reliability/... ./internal/chat/...`, `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...`, and `npm run typecheck && npm run build` in `ui/` passed.
