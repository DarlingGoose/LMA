# REL-FIX-02 — Ingest scoped evidence and track what the model actually sees

Priority: P0. Dependencies: none.

## Problem
The observed chat path creates an evidence ledger and records tool results, but no equivalent user-reference ingestion was found. The critic returns unknown when evidence is empty. The original user prompt must not be promoted wholesale into objective truth.

## Implementation
- Inspect `internal/chat/service.go`, `source_refs.go`, `internal/reliability/evidence.go`, `semantic.go`, datastore persistence and context compaction. Capture explicit user-supplied references (e.g. delimited material, authorized attachments) and distinguish ordinary assertions, instructions and prior assistant outputs. Use conservative classification; support explicit reference metadata if useful. Preserve source bytes, source kind, project/turn scope, truncation and provenance.
- For closed-source tasks, user reference material supports fidelity to that material, not independent external truth. For open factual questions, unverified assertions are not authoritative; false premises must not be validated solely by repetition in the prompt.
- Record successful tool observations and execution receipts separately. Failed calls cannot support success claims. Search snippets are not full fetched documents. Do not treat a successful call as proof of arbitrary claims about its result.
- Track immutable retrieved, generator-visible and critic-visible slices/IDs separately, including byte-safe UTF-8 truncation and omissions. Build a per-batch evidence manifest from actual serialized verifier input, not the entire ledger. Apply bounds before sending; never label truncated-away text visible.
- Respect existing context/token limits, data store mode, authorization and unsaved behavior. No new persistent raw-content storage by default. Prior model output never becomes independent evidence.

## Acceptance tests
- Infrastructure prompt with Alpha 16 GB, Beta 32 GB, Gamma unknown supplies reference evidence without tool calls; known total at least 48 GB, exact total unknown.
- False premise about Go GC is not established by user assertion alone.
- Failed tool, truncated Unicode, search snippet, attachment denied, cross-project reference, and previously generated assistant fact all receive correct provenance or are rejected.
- Critic manifest excludes omitted text and unrelated evidence IDs, even if present in ledger.

## Done
Evidence reaches the production verifier with clear origin and visibility; unit and chat integration tests prove scope and privacy invariants.

## Completion — 2026-12-07

- Explicit fenced `reference`/`source`/`document` blocks in the current prompt and successfully read attachment excerpts enter the turn `EvidenceLedger` via `recordUserReferenceEvidence` and `recordAttachmentEvidence` (`internal/chat/source_refs.go`), with `EvidenceKindUserReference` / `EvidenceKindFile` and `OriginCallerReference`. Ordinary user assertions, denied attachment messages, and prior assistant outputs are never promoted to evidence.
- `EvidenceLedger.Add` (`internal/reliability/evidence.go`) enforces project/turn scope (`Scope` mismatch returns `ErrCodeAuthDenied`), rejects `OriginModelOutput`, records retrieved vs. model-visible content with UTF-8-safe truncation, and tracks failed tool calls separately via `RecordFailedCall`. `SemanticValidator.Validate` (`internal/reliability/validator_semantic.go`) also filters out any cross-scope `EvidenceItem` and records `cross_scope_evidence_rejected`.
- `ToolCallBudget.ClampOutput` (`internal/chat/tool_guard.go`) and `buildAttachmentContext` (`internal/chat/attachments.go`) use UTF-8-safe truncation (`reliability.TruncateUTF8`). `buildSemanticPromptWithManifest` (`internal/reliability/semantic.go`) builds a per-batch manifest strictly from the exact bounded UTF-8 bytes serialized into the critic prompt.
- Tests: `internal/chat/reliability_evidence_test.go`, `internal/reliability/critic_manifest_test.go`, `internal/reliability/closed_source_test.go`, and `internal/apiserver/chat_integration_test.go`.
- Verification: `GOCACHE=/tmp/opencode/go-cache go test -race ./internal/reliability/... ./internal/chat/...` and `GOCACHE=/tmp/opencode/go-cache go test -timeout 3m ./...` passed.
