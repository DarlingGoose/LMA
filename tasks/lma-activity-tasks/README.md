# LMA — Chat activity and execution inspector

Six implementation tasks based on the supplied screenshot and approved rendered concepts. Execute ACT-01 first, then ACT-02 and ACT-03, followed by ACT-04 and ACT-05, and finally ACT-06. ACT-05 may proceed in parallel with ACT-04 after its dependencies.

**Status (2026-12-13):** ACT-01 and ACT-02 are complete and recorded in [completed/](../../completed/README.md). ACT-03 through ACT-06 remain planned.

| Task | Scope | Status |
| --- | --- | --- |
| [ACT-01](../../completed/ACT-01-execution-events.md) | Execution events and lifecycle states | Complete |
| [ACT-02](../../completed/ACT-02-activity-panel.md) | Compact activity panel | Complete |
| [ACT-03](ACT-03-progress-terminal.md) | Streaming and terminal states | Planned |
| [ACT-04](ACT-04-execution-inspector.md) | Execution inspector | Planned |
| [ACT-05](ACT-05-plugin-presentation.md) | Plugin presentation | Planned |
| [ACT-06](ACT-06-preferences-quality.md) | Preferences and quality gates | Planned |

## Design direction
Conversation first, expandable activity second, detailed diagnostics on demand. Preserve existing LMA theme and navigation; the mockups are illustrative, not exact implementation specifications. Their timings, milestone names, call indices and resource metrics are not authoritative. In particular, never show a stopped turn as still running.

## Shared constraints
- Inspect current code before implementation; repository was not inspected when these tasks were authored.
- Use existing Go/backend and frontend conventions, event transport, persistence, plugin and widget contracts.
- No extra model calls required for basic presentation; support small-context models.
- No private reasoning, secrets, unauthorized data or invented progress.
- Preserve backwards compatibility, user permissions and side-effect approval semantics.
- Each task should be independently reviewable with tests and a concise implementation report.

## References
See `references/` for the original screenshot and three generated visual concepts. Prefer compact activity by default and the right-hand inspector on demand.
