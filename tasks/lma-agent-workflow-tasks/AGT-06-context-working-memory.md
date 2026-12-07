# AGT-06 — Context engineering, working memory and evidence

**Status:** proposed / open  
**Dependencies:** AGT-03, AGT-04, AGT-05  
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
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
