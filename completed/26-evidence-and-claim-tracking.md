# Task 26: Evidence and claim tracking

**Status:** Proposed / not implemented

**Dependencies:** 25.

## Objective and scope
Replace URL-only provenance with a bounded per-turn evidence ledger, retaining existing source rendering compatibility.

### Integration points
`internal/chat/source_refs.go`, successful tool-result handling in `internal/chat/service.go` (around line 2169 in reviewed main), `internal/chat/context_policy.go`, `internal/datastore/types.go`.

### Implementation
- Define evidence ID, kind, source URI/path, title, connector/tool call ID, retrieval timestamp, content hash, exact bounded content, truncation flag, origin and scope. Distinguish search snippets, fetched documents, files, structured results, user assertions, memory and execution receipts. Model output is not independent evidence.
- Capture only authorized successful tool results; record what was retrieved separately from what was actually passed into the model after truncation. Track failed calls separately. Preserve UTF-8 boundaries and byte/token ceilings; avoid retaining full unbounded raw tool responses.
- Assign stable server-generated IDs per turn; provide compact evidence references in the model context. Claims contain stable IDs, text/spans, cited evidence IDs, verdict and supporting excerpts. Extract claims via injectable interface; report coverage limitations; do not assume extractor completeness. Support direct caller-provided reference material with provenance labels.
- Keep legacy appendSources behavior in off mode; add source rendering from validated evidence IDs in managed modes. Never treat URL presence as entailment. Sanitize rendered links and paths.
- Define report persistence through existing selected datastore; store minimal metadata by default, content only under explicit retention policy. No cross-project lookup or storage leakage.

### Acceptance tests
- Successful/failed/truncated tool outputs; duplicate references, invalid IDs, malicious links, Unicode truncation; claim span bounds and missing evidence.
- Search snippets remain snippets; model assertions cannot promote themselves to trusted sources. Verify hosted/local and unsaved boundaries in integration tests.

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
- `internal/reliability/evidence.go`, `internal/reliability/types.go`: Added `EvidenceKind`, `EvidenceOrigin`, `EvidenceLimits`, `FailedToolCall`, `CompactEvidenceRef`, `EvidenceLedger`, and `TruncateUTF8`. Captures bounded retrieved vs. model-visible content separately with SHA-256 hashes, assigns stable server-generated `ev-N` IDs, deduplicates identical references, tracks failed tool calls separately, supports caller-provided references with explicit provenance, and rejects `OriginModelOutput` as independent evidence.
- `internal/reliability/claims.go`: Added `ClaimVerdict`, `SupportingExcerpt`, `Claim`, `ClaimExtractionResult`, `ClaimExtractor` interface, and `ValidateClaims` (UTF-8 span bounds validation, missing evidence detection on cited IDs and supporting excerpts, explicit `CoverageLimitations`).
- `internal/reliability/sources.go`: Added `SanitizeSourceURL`, `SanitizeSourcePath`, and `RenderValidatedSources` (renders only validated ledger IDs, rejects unsafe schemes/credentials/control characters, escapes Markdown link injection, preserves search snippet labeling).
- `internal/chat/source_refs.go`, `internal/chat/service.go`: Integrated per-turn `EvidenceLedger` capture for successful tool calls and separate `RecordFailedCall` tracking for failed tool calls; kept legacy `appendSources` behavior intact in `ModeOff` via `renderTurnSources`; added `buildReliabilityRecord` with minimal-metadata default (`StoreContent: false`).
- `internal/datastore/types.go`, `internal/datastore/hosted.go`: Added `ReliabilityPersistencePolicy`, `EvidenceMetadata`, `ReliabilityRecord`, and `Message.Reliability`; added `ALTER TABLE lma_chat_messages ADD COLUMN IF NOT EXISTS reliability_json MEDIUMTEXT NULL` and scan/insert wiring in `HostedStore` (with automatic JSON persistence in `LocalStore` and `RemoteStore` within the project boundary).
- `internal/reliability/evidence_test.go`, `internal/chat/source_refs_test.go`, `internal/datastore/local_test.go`: Added unit and boundary tests for truncation, Unicode boundaries, deduplication, malicious links, search snippet labeling, model-output rejection, claim spans/missing IDs, minimal vs. content retention, and local datastore project isolation.
- `docs/RELIABILITY.md`: Updated with evidence ledger, claim tracking, source sanitization, and datastore persistence documentation.

### Verification
- `go list -f '{{.Imports}}' ./internal/reliability` — standard library only (`[context crypto/sha256 encoding/hex encoding/json errors fmt net/url strings sync time unicode unicode/utf8]`).
- `go test -race -v ./internal/reliability/...` — passed.
- `go test -race -v ./internal/chat/... ./internal/datastore/...` — passed.
- `go vet ./internal/reliability/... ./internal/chat/... ./internal/datastore/...` — passed.
- `go build ./...` — passed.

### Remaining limitations and follow-up work
- Deterministic validators (schema, citation/quote verification, tool receipt consistency, pre-dispatch argument validation) are scoped to Task 27.
- Model-assisted claim extraction and semantic verification are scoped to Task 28.
- Persisting `assistantMsg.Reliability` on managed chat turns and streaming reliability events are scoped to Task 30.
