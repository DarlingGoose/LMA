# REL-FIX-03 — Extract actual factual and action claims

Priority: P0. Dependencies: 02; integrate with 01.

## Problem
`NewDefaultFinalizationCoordinator` registers `NewSemanticValidator(..., nil, nil)`. The audited coordinator supplies neither `Input.Claims` nor action claim metadata. `LLMCriticVerifier.Verify` returns `no_claims_to_verify` on empty claims, and `extractActionClaims` in `validator_receipts.go` reads metadata only. This allows unsupported prose and fabricated searches to evade checks.

## Implementation
- Add a bounded extractor producing source spans, stable per-candidate IDs, verbatim text and claim categories (factual, action, inference, opinion, hypothetical, instruction compliance). Keep byte offsets consistent with existing `ValidateClaims`; validate exact substring correspondence and UTF-8 boundaries. Track omitted/ambiguous spans and extraction method; do not assume complete coverage.
- Start with sentence/paragraph segmentation plus conservative deterministic patterns for numbers/units, citations, identifiers and first-person completed actions (searched, read, executed, created, updated, verified). Handle markdown lists, tables, Unicode and multiple claims per sentence. Exclude quoted text, code, hypothetical/future/negated statements and user-reported actions. Record uncertainty instead of guessing tool identities.
- For Balanced/Strict, optionally use schema-constrained LLM extraction or a combined extract-and-check call with explicit spans. Count inference against shared budgets; malformed or incomplete extraction must be reported, not interpreted as no factual claims.
- Wire extractor into actual chat finalization, populate `Input.Claims` and `MetadataKeyActionClaims` before deterministic checks, and configure re-extraction for each repaired candidate. Do not retain stale claims or action metadata from a prior draft.
- Match action claims to authenticated tool receipts by call ID where available, otherwise constrained operation/target/status. Do not let an arbitrary successful tool call satisfy a claim to have searched academic databases or modified a file. A completed action with no matching receipt is a failure when confidently detected; ambiguous matches are unverifiable. Distinguish quantity claims (e.g. three papers) from simply calling search.
- Fast remains zero extra inference calls; label its limited coverage. Off remains unchanged.

## Acceptance tests
- No tools + "I have conducted a thorough search of mathematical literature" -> unexecuted action issue.
- "I would search", "I did not search", quoted claims and code examples do not trigger false completed-action findings.
- Successful unrelated call cannot validate a search; failed matching call cannot validate claimed success.
- Grounded multi-sentence answer yields nonzero factual claims with exact spans. Invalid spans, duplicate IDs, incomplete extraction and cap overflow report limitations.
- Repaired draft with new action/factual claim is extracted again. Production integration proves both deterministic and semantic validators receive claims.

## Done
No nil-only extraction in default managed chat; concrete coverage and receipt checks work end to end without requiring another model in Fast mode.

## Completion — 2026-12-07

- Added `DeterministicClaimExtractor` and `ExtractCompletedActions` (`internal/reliability/extractor_deterministic.go`) producing bounded, verbatim UTF-8-validated claim spans across English and CJK sentences, markdown lists/tables, and multi-quantity clauses while excluding fenced code, blockquotes, quoted segments, hypothetical/future/negated statements (including contractions), and user-reported actions. Always reports `heuristic_extraction_incomplete` and cap overflow.
- `ValidateClaims` (`internal/reliability/claims.go`) validates exact substring correspondence and UTF-8 boundaries, records `invalid_claim_spans` and `duplicate_claim_ids` in `CoverageLimitations`, and assigns collision-free IDs. `Engine.Evaluate` (`internal/reliability/engine.go`) propagates `Input.ClaimCoverageLimitations` into `Report.UncheckedScope` so `ModeFast` explicitly labels limited deterministic coverage while making zero extra inference calls.
- `NewDefaultFinalizationCoordinator` and `TurnFinalizationCoordinator.Finalize` (`internal/chat/reliability_coordinator.go`) wire `DeterministicClaimExtractor` into default managed chat, populate `Input.Claims`, `Input.ClaimCoverageLimitations`, and `MetadataKeyActionClaims` before deterministic checks, and configure `ReextractClaims` on `Corrector.Resolve` (`internal/reliability/corrective.go`) so repaired candidates are re-extracted without retaining stale claims or action metadata.
- `ToolReceiptValidator` (`internal/reliability/validator_receipts.go`) matches completed action claims against authenticated receipts by operation and target kind (e.g., academic literature searches do not match generic web search or unrelated tools; failed matching calls fail with `failed_tool_reported_success`).
- Tests: `internal/reliability/extractor_deterministic_test.go`, `internal/chat/reliability_coordinator_test.go`, and `internal/apiserver/chat_integration_test.go`.
- Verification: `GOCACHE=/tmp/opencode/go-cache go test -race ./internal/reliability/... ./internal/chat/...` and `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...` passed.
