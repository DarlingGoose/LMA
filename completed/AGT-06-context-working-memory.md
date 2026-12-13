# AGT-06 — Context engineering, working memory and evidence

**Status:** completed\
**Dependencies:** AGT-03, AGT-04, AGT-05\
**Shared requirements:** [README](README.md)

## Objective
Keep context compact and grounded across tasks; reuse existing reliability evidence rather than treating model summaries as facts.

## Implementation
- Build scoped context assembler using immutable user objective/constraints, accepted ancestor outputs, relevant retrieved records, authorized project instructions/memory (only when allowed), and model context estimates (`internal/contextsize`, chat context/compaction). Reserve system, schema, tool and output tokens; use bounded chunks, retrieval, summarization, and explicit truncation notices. Never silently drop a mandatory constraint; fail/replan if it cannot fit.
- Introduce run-local working memory with typed entries: observed evidence reference, hypothesis, decision, assumption, accepted stage result, open question. Separate from long-term memory and project sharing. Summaries link to original evidence, source version/hash and visible ranges; model-generated summaries are not independently verified facts. Do not promote run state to durable user memory automatically.
- Reuse `reliability.NewEvidenceLedger`, `Add`, `RecordFailedCall`, `CompactReferences`, `FormatContextBlock` and model-visible hashes. Existing ledger IDs are turn-local (`ev-1` etc); namespace by run/attempt internally and map to local IDs when invoking validators; never trust model-supplied IDs or copy unrelated private ledgers. Maintain provenance when rehydrating, verify original scope, hash, retrieval time and authorization; distinguish stale sources, snippets, user assertions and actual execution receipts. Record truncation and omitted counts; no claim of inspection of unseen content.
- Persist private state only through AGT-03 store and scoped artifact refs. Default reports omit raw evidence unless explicit retention policy permits. Recheck grants on subsequent retrieval and cross-device context transmission; no automatic cross-project recall. Add injection-safe delimiters and explicit data/instruction separation.

## Acceptance and tests
- Oversized context and UTF-8 truncation, conflicting sources, forged evidence IDs, repeated IDs across stages, revoked grant, stale source, failed tool calls and summary-only inputs. Assert source provenance stays intact and no unauthorized text enters model request or logs.
- Test independent tasks receive relevant context rather than full run transcript; benchmark context size reduction on fixture, without claiming accuracy improvements until AGT-20.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/wcontext/memory.go`: Run-local `WorkingMemory` with typed entries (`observed_evidence_ref`, `hypothesis`, `decision`, `assumption`, `accepted_stage_result`, `open_question`), `SourceLink` (evidence ID, version, content hash, visible byte range), explicit `ModelGenerated`/`IndependentlyVerified=false` tagging on model summaries, and `AutoPromoteAllowed() == false`.
- `internal/workflow/wcontext/evidence.go`: `RunEvidenceStore` wrapping `reliability.EvidenceLedger` per stage, internal `<runID>:<taskID>:<attemptID>:ev-N` namespacing mapped to fresh turn-local `ev-N` IDs during `RehydrateForValidator`, `ValidateRefs` rejecting forged IDs, content hash integrity checks, staleness tracking, `GrantChecker` reauthorization (including cross-device target checks), failed-call isolation via `RecordFailedCall`, and privacy-safe `ExportReportSummary(includeRawContent)`.
- `internal/workflow/wcontext/assembler.go`: `TokenBudget` + `BudgetForModel` integrating `internal/contextsize.ForModel`, explicit token reservations (system/schema/tools/output), fail-closed mandatory constraint overflow (`ErrCodePayloadTooLarge`), UTF-8-safe truncation (`reliability.TruncateUTF8`) with explicit notices, ancestor-only scoping, and injection-safe `NeutralizeUntrusted` delimiters.
- `internal/workflow/wcontext/context_test.go`: Verifies cross-stage namespacing, `OriginModelOutput` rejection, failed-call isolation, forged ID rejection, staleness detection, grant revocation filtering, default report omission of raw evidence, mandatory constraint overflow failure, UTF-8 truncation + delimiter neutralization, unverified summary tagging, and scoped vs full-transcript token reduction.

### Verification
- `go test -race -count=1 -v ./internal/workflow/wcontext/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/wcontext`).
- `go vet ./internal/workflow/wcontext/...` — passed.

### Decisions and limitations
- Context size reduction is measured on deterministic fixtures without claiming accuracy improvements; live accuracy evaluation is deferred to AGT-20.
