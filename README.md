# LMA — inference reliability implementation tasks

Nine agent-ready Markdown specifications, continuing completed task 24 in DarlingGoose/LMA. Based on the reviewed main branch; file paths and line references are orientation points, not pinned commit references. These are proposed tasks, not implementation changes.

## Goal
Improve small local model reliability through bounded evidence, deterministic validation, optional semantic checks, corrective generation, and explicit uncertainty. Reuse existing routing, scheduler, MCP permissions, streaming, and hosted/local datastore infrastructure.

## Execution order

| Task | Scope | Depends on |
|---|---|---|
| 25 | [Reliability engine and contracts](25-reliability-engine-and-contracts.md) | None (existing tasks 01–24). |
| 26 | [Evidence and claim tracking](26-evidence-and-claim-tracking.md) | 25. |
| 27 | [Deterministic validators](27-deterministic-validators.md) | 25, 26. |
| 28 | [Semantic verification](28-semantic-verification.md) | 25–27. |
| 29 | [Corrective generation and routing](29-corrective-generation-and-routing.md) | 25–28. |
| 30 | [Chat and streaming integration](30-chat-and-streaming-integration.md) | 25–29. |
| 31 | [Reliability preferences and UI](31-reliability-preferences-and-ui.md) | 25, 30. |
| 32 | [External application integration](32-external-application-integration.md) | 25–30. |
| 33 | [Model evaluation and adaptive routing](33-model-evaluation-and-adaptive-routing.md) | 25–32. |

## Release gates
- Foundation (25–27): no new model calls required for fast checks; raw API remains compatible.
- Managed chat (28–30): semantic checks, bounded repair, no draft leakage in verified-only mode, no side-effect replay, privacy and capacity tests.
- Product integration (31–32): settings, reports, app-scoped managed endpoint and contract tests.
- Evaluation (33): measured false acceptance and rejection, latency and abstention; review before default changes.

## Design decisions and limitations
Initial deployment defaults to off for backward compatibility; balanced is the target managed-chat default after evaluation. Proposed endpoint and type names are subject to repository conventions. Verified means configured checks passed, not proof of truth. Cross-device verification is opt-in and permission checked. Do not implement domain-specific validators in core; expose extension points. No benchmark results or compiled implementation are included. No repository files were modified by creating this archive.

Agents should implement in dependency order, inspect current source and completed-task conventions, keep changes scoped, and record real test results. Copy numbered files into `tasks/` if desired; merge this README guidance with the existing task index rather than overwriting it blindly.
