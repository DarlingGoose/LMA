# ACT-06: Verbosity preferences, accessibility and integration tests

Priority: P1

Dependencies: ACT-02, ACT-03, ACT-04, ACT-05

## Objective
Verbosity preferences, accessibility and integration tests for LMA chat without changing authorization or execution semantics.

## Implementation requirements
Add persisted Minimal, Standard (default), Developer activity preferences using existing user settings. Minimal shows a single status; Standard shows expandable groups; Developer exposes diagnostics and convenient inspector access. All modes record identical authorized execution data and retain visible approval prompts and terminal failures.
- Reuse current theme tokens and components; support light/dark, responsive layouts, reduced motion, keyboard navigation, screen reader labels, focus restoration and status text not dependent on color. Throttle live announcements to meaningful changes.
- Preserve per-turn expansion during streaming; avoid auto-opening inspector unexpectedly. Support historical turns and migration from old settings.
- Add deterministic fixture-based end-to-end tests for the screenshot scenario and heterogeneous tools, parallel workflows, verification, compaction, cancellation, reconnect, and result widgets. Include visual regression fixtures at desktop and mobile sizes.
- Measure rendering with long event histories; ensure bounded client memory and no full-history rerender per event. Document rollout, compatibility and rollback using existing feature flag mechanisms if available.

## Acceptance criteria and tests
Verify all three modes, settings persistence, theme contrast, keyboard/screen-reader behavior, mobile layout, no extra model calls, identical execution semantics, and old conversation compatibility. Run existing test suites and record commands/results and any remaining limitations.

## Agent handoff
Inspect the current repository and identify affected files first. Reuse existing abstractions, implement the smallest compatible change, add tests, run relevant lint/build/test commands, and report changed files, test results, migration impact and unresolved issues. Do not invent paths or replace working infrastructure unnecessarily.
