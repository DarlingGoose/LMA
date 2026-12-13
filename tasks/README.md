# LMA task board

Status triaged against this checkout on 2026-12-13. A task belongs in [`completed/`](../completed/README.md) after its acceptance evidence is recorded and no required check is explicitly pending. Historical completion notes are retained as recorded; this pass did not rerun their tests. Partial code or a passing build alone does not close a task. The Markdown files are the working record; ZIP archives are source snapshots, not a second board.

| Workstream | Status | Next open work |
| --- | --- | --- |
| [Platform, PLT-01–11](#generic-plugin-and-widget-platform) | 3 complete, 8 planned | PLT-01 credentials, PLT-02 structured results, and PLT-03 reactive widget runtime complete; PLT-04 component registry is next. |
| [Activity, ACT-01–06](lma-activity-tasks/README.md) | 2 complete, 4 planned | ACT-01 durable activity events and ACT-02 compact panel complete; progress terminal and inspector remain. |
| [Widgets, WGT-01–11](lma-widget-tasks/README.md) | 8 complete, 3 planned | WGT-09 covers connector-native events; WGT-10/11 cover Canvas placement/actions and media viewers. |
| [Onboarding, ONB-01–08](lma-onboarding-tasks/README.md) | 7 recorded complete, 1 verification pending | ONB-08 rendered-browser and screen-reader checks. |
| [Kubernetes connector, K8S-01–09](lma-k8s-connector-tasks/README.md) | 0 complete, 9 planned | K8S-01 capability contract. |
| [Workflow fixes, WFX-01–04](lma-workflow-fix-tasks/README.md) | 0 complete, 4 planned | WFX-01 durable approvals and mutations. |
| [Reliability follow-ups, REL-01–04](lma-reliability-tasks/README.md) | 0 complete, 4 planned | REL-01 typed verification errors. Earlier reliability work is recorded in `completed/`. |
| [Tool result delivery](tool-resultsfix.md) | In progress | Finish retrieval/projection and the Cider regression matrix before closing. |
| [Agent workflows](../completed/README.md) | AGT-01–28 recorded in `completed/` | New gaps belong in new tasks; the old [source plan](lma-agent-workflow-tasks/README.md) is retained for context. |

## Generic plugin and widget platform

Goal: independently installable plugins and components, with human/agent interaction parity. Steam is only a motivating example; no Steam integration is requested. These PLT tasks were added as a proposed backlog, not a completed code audit. WGT covers the nearer-term widget implementation; reconcile overlapping contracts before coding either stream.

Start PLT-01, PLT-02 and PLT-04 independently. Follow dependency declarations; PLT-08 is required for the MVP. PLT-09 and PLT-10 are follow-up capabilities. PLT-11 begins with schemas and fixtures early and finishes after its dependencies. Custom declarative components are MVP; executable components require a separate security review.

### Sequence with the remaining widget tasks

Implement PLT foundations alongside WGT-09–11 rather than waiting until every widget task is complete:

1. Start PLT-01 (credentials), PLT-02 (structured results and artifacts), and PLT-04 (component registry). They have no PLT prerequisites. Reconcile their contracts with the existing widget implementation before changing shared schemas.
2. Design WGT-09 and the event transport portion of PLT-09 together. WGT-09 provides visible widget streams; PLT-09 also covers background execution. Use one subscription and event contract, while respecting PLT-09's declared prerequisites before closing that broader task.
3. WGT-10 can proceed after the completed widget foundations and dashboards. Coordinate its host actions and placement references with PLT-07 and PLT-08, but the full PLT backlog is not a prerequisite for Canvas placement.
4. Complete PLT-03 and PLT-07 before finishing WGT-11. Reactive source state, structured results, and secure resource loading should underpin media search and PDF access. This is a recommended implementation order, not an existing formal dependency in WGT-11. Use PLT-06's collection and accessibility contracts where WGT-11 result lists need them.
5. Continue PLT-05, PLT-06, PLT-08, PLT-10, and PLT-11 according to their own dependency declarations. WGT-08 supplies an isolated single-widget package path; PLT-05 still needs reusable components and cross-plugin dependency behavior.

| Task | Status | Depends on |
| --- | --- | --- |
| [PLT-01: Unified credentials and settings](../completed/PLT-01.md) | Complete | None |
| [PLT-02: Structured results and artifact retrieval](../completed/PLT-02.md) | Complete | None |
| [PLT-03: Reactive widget runtime](../completed/PLT-03.md) | Complete | PLT-02 |
| [PLT-04: Component registry and dependency resolution](PLT-04.md) | Planned | None |
| [PLT-05: Custom component packages and isolation](PLT-05.md) | Planned | PLT-04 |
| [PLT-06: Generic collections and accessible component vocabulary](PLT-06.md) | Planned | PLT-03, PLT-04 |
| [PLT-07: Unified actions and secure resources](PLT-07.md) | Planned | PLT-02, PLT-03, PLT-04 |
| [PLT-08: Human and agent widget interaction parity](PLT-08.md) | Planned | PLT-02, PLT-03, PLT-04, PLT-06, PLT-07 |
| [PLT-09: Events and background execution](PLT-09.md) | Planned | PLT-02, PLT-03, PLT-07 |
| [PLT-10: Bounded orchestration and transformations](PLT-10.md) | Planned | PLT-02, PLT-07 |
| [PLT-11: Plugin SDK, packaging and conformance](PLT-11.md) | Planned | PLT-04–08 |

Repository starting points: `docs/WIDGET_MANIFESTS.md`, `docs/WIDGET_REFERENCE_GUIDE.md`, `docs/PLUGIN_OAUTH.md`, `internal/plugins`, `internal/pluginoauth`, `internal/chat/widget_tools.go`, `internal/apiserver/widgets.go`, `ui/app/components/widgets`, and `ui/app/types/widgets.ts`.

The PLT definition of done is an unrelated third-party plugin that installs declared component dependencies, renders in chat and dashboards, and exposes the same authorized semantic actions to humans and agents. Users can inspect dependencies and permissions; existing plugins remain functional. No provider-specific core changes are needed.
