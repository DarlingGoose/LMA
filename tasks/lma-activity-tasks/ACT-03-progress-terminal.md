# ACT-03: Progress messages, streaming and terminal states

Priority: P0

Dependencies: ACT-01, ACT-02

## Objective
Progress messages, streaming and terminal states for LMA chat without changing authorization or execution semantics.

## Implementation requirements
Separate assistant progress messages from final answer content in the stream and persisted message model. Preserve intentional whitespace and Markdown boundaries; never concatenate unrelated updates.
- Display short progress updates within activity, coalescing repetitive updates without losing raw history. Keep final answer streaming independently. Do not expose private reasoning as progress; use explicit user-facing status or runtime-derived labels.
- Render thinking, searching, executing, retrying, verifying, compacting, waiting, approval-required and finalizing when backed by runtime events. Unknown phases use neutral labels.
- Handle success, cancellation, disconnection, failure and budget exhaustion. Stop spinners on terminal events. If rounds are exhausted but final generation remains active, display finalizing; otherwise show interruption and what remains incomplete.
- Offer retry/continue only where existing backend semantics support it; preserve turn lineage, avoid replaying side effects automatically, and explain when new approval is required.
- Preserve old messages via compatibility rendering; do not silently rewrite historical final answers.

## Acceptance criteria and tests
Test split streaming chunks, Markdown boundaries, interleaved progress/tools/final output, round exhaustion at 12/12 with 12/48 tools, successful finalization after exhaustion, reconnect, stop, retry and approval. No indefinite spinner after terminal event; no duplicate final answer.

## Agent handoff
Inspect the current repository and identify affected files first. Reuse existing abstractions, implement the smallest compatible change, add tests, run relevant lint/build/test commands, and report changed files, test results, migration impact and unresolved issues. Do not invent paths or replace working infrastructure unnecessarily.
