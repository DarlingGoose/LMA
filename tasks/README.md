# LMA task board

Status triaged against this checkout on 2026-12-13. A task belongs in [`completed/`](../completed/README.md) after its acceptance evidence is recorded and no required check is explicitly pending. Historical completion notes are retained as recorded; this pass did not rerun their tests. Partial code or a passing build alone does not close a task. The Markdown files are the working record; ZIP archives are source snapshots, not a second board.

| Workstream | Status | Next open work |
| --- | --- | --- |
| [Platform, PLT-01–11](#generic-plugin-and-widget-platform) | 0 complete, 11 planned | PLT-01, PLT-02 and PLT-04 can start independently. Existing OAuth, artifact and widget code is a baseline, not acceptance of these broader tasks. |
| [Activity, ACT-01–06](lma-activity-tasks/README.md) | ACT-01 in progress; 5 planned | Versioned lifecycle metadata and call ID correlation started; persistence and reducer remain. |
| [Widgets, WGT-01–11](lma-widget-tasks/README.md) | 5 complete, WGT-05, 06 and 08 in progress, 3 planned | Finish WGT-05 streaming/browser validation, WGT-06 install/pin verification, and WGT-08 package install/accessibility checks. WGT-10/11 cover Canvas placement/actions and media viewers. |
| [Onboarding, ONB-01–08](lma-onboarding-tasks/README.md) | 7 recorded complete, 1 verification pending | ONB-08 rendered-browser and screen-reader checks. |
| [Kubernetes connector, K8S-01–09](lma-k8s-connector-tasks/README.md) | 0 complete, 9 planned | K8S-01 capability contract. |
| [Workflow fixes, WFX-01–04](lma-workflow-fix-tasks/README.md) | 0 complete, 4 planned | WFX-01 durable approvals and mutations. |
| [Reliability follow-ups, REL-01–04](lma-reliability-tasks/README.md) | 0 complete, 4 planned | REL-01 typed verification errors. Earlier reliability work is recorded in `completed/`. |
| [Tool result delivery](tool-resultsfix.md) | In progress | Finish retrieval/projection and the Cider regression matrix before closing. |
| [Agent workflows](../completed/README.md) | AGT-01–28 recorded in `completed/` | New gaps belong in new tasks; the old [source plan](lma-agent-workflow-tasks/README.md) is retained for context. |

## Generic plugin and widget platform

Goal: independently installable plugins and components, with human/agent interaction parity. Steam is only a motivating example; no Steam integration is requested. These PLT tasks were added as a proposed backlog, not a completed code audit. WGT covers the nearer-term widget implementation; reconcile overlapping contracts before coding either stream.

Start PLT-01, PLT-02 and PLT-04 independently. Follow dependency declarations; PLT-08 is required for the MVP. PLT-09 and PLT-10 are follow-up capabilities. PLT-11 begins with schemas and fixtures early and finishes after its dependencies. Custom declarative components are MVP; executable components require a separate security review.

| Task | Status | Depends on |
| --- | --- | --- |
| [PLT-01: Unified credentials and settings](PLT-01.md) | Planned | None |
| [PLT-02: Structured results and artifact retrieval](PLT-02.md) | Planned | None |
| [PLT-03: Reactive widget runtime](PLT-03.md) | Planned | PLT-02 |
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
