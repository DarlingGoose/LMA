# LMA task board

Status last triaged against the checkout on 2026-12-13; this index has not been fully re-triaged since. A task belongs in [`completed/`](../completed/README.md) after its acceptance evidence is recorded and no required check is explicitly pending. Historical completion notes are retained as recorded; this pass did not rerun their tests. Partial code or a passing build alone does not close a task. The Markdown files are the working record; ZIP archives are source snapshots, not a second board.

| Workstream | Status | Next open work |
| --- | --- | --- |
| [Platform, PLT-01–11](#generic-plugin-and-widget-platform) | 11 complete | PLT-11 plugin SDK, packaging and conformance is recorded complete. |
| [Activity, ACT-01–06](lma-activity-tasks/README.md) | 2 complete, 4 planned | ACT-01 durable activity events and ACT-02 compact panel complete; progress terminal and inspector remain. |
| [Widgets, WGT-01–11](lma-widget-tasks/README.md) | 11 complete | WGT-11 video/PDF viewers and provider search are complete. |
| Onboarding, ONB-01–08 | 7 recorded complete, 1 verification pending | ONB-08 rendered-browser and screen-reader checks; its task file is absent from this checkout. |
| Kubernetes connector, K8S-01–09 | 0 complete, 9 planned | K8S-01 capability contract; the task files are absent from this checkout. |
| [Workflow fixes, WFX-01–04](lma-workflow-fix-tasks/README.md) | 0 complete, 4 planned | WFX-01 durable approvals and mutations. |
| [Reliability follow-ups, REL-01–04](lma-reliability-tasks/README.md) | 0 complete, 4 planned | REL-01 typed verification errors. Earlier reliability work is recorded in `completed/`. |
| Tool result delivery | In progress as of the last triage | Finish retrieval/projection and the Cider regression matrix before closing; the task file is absent from this checkout. |
| [Agent workflows](../completed/README.md) | AGT-01–28 recorded in `completed/` | New gaps belong in new tasks; the old source plan is absent from this checkout. |

## Generic plugin and widget platform

Goal: independently installable plugins and components, with human/agent interaction parity. Steam is only a motivating example; no Steam integration is requested. These PLT tasks were added as a proposed backlog, not a completed code audit. WGT covers the nearer-term widget implementation; reconcile overlapping contracts before coding either stream.

PLT-01–11 are recorded complete. Reusable declarative components are available; executable component exports require a separate security review.

### Sequence with the remaining widget tasks

Implement PLT foundations alongside the remaining widget tasks:

1. PLT-01 (credentials), PLT-02 (structured results and artifacts), and PLT-04 (component registry) are complete. Their contracts were reconciled with the existing widget implementation.
2. WGT-09's connector-native event and metric adapters use PLT-09's completed subscription and event contract. Explicit background checks remain separate from visible-widget subscriptions.
3. WGT-10 is complete. Its host actions and placement references build on the widget foundations and dashboards, with PLT-07 and PLT-08 contracts retained.
4. WGT-11 is complete. It uses PLT-03 reactive state, PLT-07 secure resources, and PLT-06 collection controls for media search and PDF access.
5. PLT-10 adds deterministic row transformations through the existing workflow engine. PLT-11 adds modular package authoring, fixtures, Store bundles, and compatibility checks. WGT-08 supplies an isolated single-widget package path; PLT-05 supplies reusable declarative components across plugins.

| Task | Status | Depends on |
| --- | --- | --- |
| [PLT-01: Unified credentials and settings](../completed/PLT-01.md) | Complete | None |
| [PLT-02: Structured results and artifact retrieval](../completed/PLT-02.md) | Complete | None |
| [PLT-03: Reactive widget runtime](../completed/PLT-03.md) | Complete | PLT-02 |
| [PLT-04: Component registry and dependency resolution](../completed/PLT-04.md) | Complete | None |
| [PLT-05: Custom component packages and isolation](../completed/PLT-05.md) | Complete | PLT-04 |
| [PLT-06: Generic collections and accessible component vocabulary](../completed/PLT-06.md) | Complete | PLT-03, PLT-04 |
| [PLT-07: Unified actions and secure resources](../completed/PLT-07.md) | Complete | PLT-02, PLT-03, PLT-04 |
| [PLT-08: Human and agent widget interaction parity](../completed/PLT-08.md) | Complete | PLT-02, PLT-03, PLT-04, PLT-06, PLT-07 |
| [PLT-09: Events and background execution](../completed/PLT-09.md) | Complete | PLT-02, PLT-03, PLT-07 |
| [PLT-10: Bounded orchestration and transformations](../completed/PLT-10.md) | Complete | PLT-02, PLT-07 |
| [PLT-11: Plugin SDK, packaging and conformance](../completed/PLT-11.md) | Complete | PLT-04–08 |

Repository starting points: `docs/WIDGET_MANIFESTS.md`, `docs/WIDGET_REFERENCE_GUIDE.md`, `docs/PLUGIN_OAUTH.md`, `internal/plugins`, `internal/pluginoauth`, `internal/chat/widget_tools.go`, `internal/apiserver/widgets.go`, `ui/app/components/widgets`, and `ui/app/types/widgets.ts`.

The PLT definition of done is an unrelated third-party plugin that installs declared component dependencies, renders in chat and dashboards, and exposes the same authorized semantic actions to humans and agents. Users can inspect dependencies and permissions; existing plugins remain functional. No provider-specific core changes are needed.
