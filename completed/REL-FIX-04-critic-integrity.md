# REL-FIX-04 — Validate critic verdicts against actual batch evidence

Priority: P1 (release-blocking for semantic verification). Dependencies: 02–03.

## Problem
`parseAndValidateCriticOutput` in `internal/reliability/validator_semantic.go` validates schema and evidence ID existence, but the observed check uses the full evidence index and does not establish that excerpts were actually supplied to the critic. Empty/missing references may still be accepted as supported. Extractor coverage is not equivalent to full response coverage.

## Implementation
- Review `buildSemanticPrompt`, `LLMCriticVerifier.Verify`, `parseAndValidateCriticOutput`, `ValidateClaims` and citation validator. Use exact per-batch visible manifest from 02 for all validation.
- Require exactly one valid verdict for each submitted claim, reject unknown IDs, duplicates, malformed outputs and missing verdicts as unverifiable. Ensure claimed excerpts are nonempty and occur in the model-visible evidence slice (document normalization explicitly). Supported/contradicted factual verdicts require relevant evidence; do not permit a supported verdict with zero evidence IDs or an invented excerpt. Creative/instruction compliance profiles need distinct nonfactual checks.
- Use original claim text/span as authority, never replace with a critic paraphrase. Add conservative deterministic number/unit/identifier consistency checks when entity and relation match; avoid simplistic global number matching and handle unit conversion/derived values explicitly or mark unknown.
- Separate contradicted, unsupported in a closed evidence set, unknown in open-domain, and reasonable qualified inference. A matching excerpt is necessary for grounded support but not proof of entailment. Preserve model-assisted label and coverage caveats.
- Record omitted claims, omitted evidence, incomplete extraction and self-check versus independent verifier. Do not report a full semantic pass with incomplete material coverage; policy may permit warnings.
- Ensure an independent verifier requirement uses established model identity/family rather than tag string alone where possible. Unknown independence cannot satisfy Strict.

## Acceptance tests
- Evidence Alpha 16 GB; claim Alpha 64 GB; critic says supported with ev-1 -> reject/downgrade under deterministic relation check.
- Existing ID not sent in batch, quote beyond truncation, fabricated quote, zero references, duplicate verdict, unknown claim ID, malformed JSON, missing verdict -> never semantic pass.
- Valid paraphrase and clearly qualified arithmetic inference accepted when supported; unsupported open-domain claim remains unknown, not false.
- Evidence prompt injection cannot alter policy or initiate tool calls. Same-model self-check labeled accurately.

## Done
Verifier parser is independently tested and actual chat uses the batch manifest; no supported verdict based merely on ledger ID existence.

## Completion — 2026-12-07

- `LLMCriticVerifier.Verify` and `parseAndValidateCriticOutput` (`internal/reliability/validator_semantic.go`) validate every critic verdict strictly against the per-batch visible manifest returned by `buildSemanticPromptWithManifest` (`internal/reliability/semantic.go`). Unknown claim IDs, duplicates, missing verdicts, malformed JSON, zero references on supported/contradicted verdicts, invisible evidence IDs, and excerpts absent from the visible batch slice are downgraded to `VerdictUnverifiable`.
- Fixed `subjectQuantity` / `numericContradiction` to match named subjects (skipping stop words like `has`/`is`/`least`/`total`) so multi-subject excerpts do not trigger false contradictions while still catching subject+unit conflicts (`Alpha has 64 GB` vs `Alpha has 16 GB`).
- Separated closed-source unsupported (`closed_source_unsupported`, `StatusFailed`) from open-domain unknown (`open_domain_unknown`, `StatusUnverifiable`), recorded `omitted_evidence:<N>`, `omitted_claims:<N>`, `unknown_token_usage`, and `self_check_verifier`, enforced `AllowTools: false` on verifier requests, and required established model family independence (`isIndependentModel`) rather than tag differences alone.
- Tests: `internal/reliability/critic_manifest_test.go`, `internal/reliability/closed_source_test.go`, and `internal/reliability/semantic_test.go`.
- Verification: `GOCACHE=/tmp/opencode/go-cache go test -race ./internal/reliability/... ./internal/chat/...` and `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...` passed.
