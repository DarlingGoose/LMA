# REL-03 — Adaptive evidence and context budgets

Priority: P1
Dependencies: None (coordinate report fields with REL-01)

## Objective
Make semantic verification fit small context windows and avoid sending redundant evidence to local models.

## Implementation
- Inspect evidence collection, claim extraction, compaction, model capability registry and tool-loop budgeting. Reuse existing token estimation and context accounting.
- Derive a verifier input budget from the effective configured context limit, not merely the model's advertised maximum. Account for system instructions, schema, claims, evidence, provider overhead, output reservation and a safety margin.
- Deduplicate by canonical URL and normalized content; retain stable evidence IDs and provenance. Do not merge materially different passages or discard conflicting evidence merely because it disagrees.
- Rank evidence per claim using inexpensive relevance scoring and source quality signals. Prefer primary sources where relevant. Preserve evidence supporting and contradicting claims.
- Batch claims with relevant evidence; split oversized batches before invocation. Preserve claim IDs and aggregate partial results deterministically. Mark omitted or unprocessed claims unknown/unverified rather than supported.
- Add configurable per-batch evidence caps, token budgets, maximum batches and total verifier work limits. Suggested starting caps for 4K/8K/16K/32K/64K contexts: 4/6/10/16/24 references; evidence tokens 512/1024/2048/4096/8192; output reservation 1024/1536/2048/4096/4096. These are tunable ceilings, not guaranteed allocations; shrink to fit actual prompt overhead.
- If no viable batch fits, return an explicit context-limit outcome. Never silently truncate structured output or evidence identifiers.
- Integrate search stopping guidance with the existing agent loop: stop when sufficient relevant evidence is available; use configurable soft search budgets and hard resource limits, not an arbitrary universal search cap. Allow complex queries to gather more evidence within policy.
- Keep active verifier retrieval separate from evidence collected by generation tools. Disabled active retrieval must not discard existing evidence.
- Report available/selected/deduplicated evidence, batch counts, token estimates, omitted claims and budget exhaustion.

## Acceptance tests
- Replay a fixture with 36 references, duplicate URLs, irrelevant snippets and contradictory evidence under a 4K context limit; every dispatched request fits its effective budget.
- Repeat for 8K and larger contexts; larger budgets can process more evidence without requiring a different implementation.
- Verify stable citation IDs and preservation of conflicting evidence after deduplication.
- Test unknown model limits, oversized individual claims, missing token counts, empty evidence and exhausted batch budgets.
- Confirm partial results never imply complete factual coverage and existing evidence remains usable with active retrieval disabled.
- Benchmark prompt size, latency and coverage against the existing pipeline; document tradeoffs without asserting unmeasured improvements.

## Deliverables
Budgeting and evidence-selection implementation, configurable defaults, regression fixtures, tests and benchmark notes.
