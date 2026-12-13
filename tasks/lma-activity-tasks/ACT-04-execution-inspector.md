# ACT-04: Execution inspector and diagnostics

Priority: P1

Dependencies: ACT-01, ACT-02, ACT-03

## Objective
Execution inspector and diagnostics for LMA chat without changing authorization or execution semantics.

## Implementation requirements
Add a turn-scoped inspector as a desktop right drawer and mobile bottom sheet using existing UI primitives. Open from activity summary or message actions without losing chat position.
- Tools tab: grouped calls, invocation details, status, duration, device, sanitized input/output, error and artifact references; filter failures and copy safe details.
- Context tab: effective context limit, used tokens, retrieved bytes, inline evidence tokens, recalled memory count, compaction events and available budget. Label estimates and unavailable values. Do not expose private memory content by default.
- Events tab: chronological structured event history, filters and sanitized export/copy. Provide verification/workflow/artifact sections when corresponding data exists; reuse existing report components.
- Display model/device identity, tool and round budgets with distinct labels. Avoid fabricated durations, resource usage or progress percentages. Load details lazily, virtualize long lists, and enforce existing authorization on every fetch.
- Keep terminal warnings visible; show only real actionable controls. Inspector must work on historical turns and after reconnect.

## Acceptance criteria and tests
Test drawer/sheet, keyboard focus and escape, turn switching, reconnect, filters, redaction, permission denial, missing metrics, large logs and artifact links. Verify 12/48 tools, 12/12 rounds and 6892/32768 context remain distinct.

## Agent handoff
Inspect the current repository and identify affected files first. Reuse existing abstractions, implement the smallest compatible change, add tests, run relevant lint/build/test commands, and report changed files, test results, migration impact and unresolved issues. Do not invent paths or replace working infrastructure unnecessarily.
