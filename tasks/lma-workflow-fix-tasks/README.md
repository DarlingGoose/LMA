# LMA Work runtime — remaining implementation plan

**Status:** Planned. These tasks describe gaps left after the initial `work-flow-fix.md` wiring. They are specifications only; no behavior or test result is implied by this archive. Inspect the current checkout before implementation because the runtime and task documents may change.

## Baseline

`internal/apiserver/work_runtime.go` runs hosted general workflows through the connector tunnel, dynamic planner, scheduler, and SQL workflow store. It discovers authorized model and read-only MCP capabilities, uses a SQL budget accountant, polls unfinished runs, and holds a MariaDB named lock per run. `internal/apiserver/work_integration_test.go` proves one model-only run through HTTP and a live test connector. The CLI Work flag defaults on, while direct `apiserver.Config` callers set `WorkEnabled` explicitly. The API advertises only the implemented feature set.

The following gaps remain: approval and external mutation tasks are rejected; approval and mutation ledgers are process-local; local-storage runs are rejected; cross-pod cancellation and full restart behavior are not yet proven; and the production-path end-to-end matrix is incomplete. Keep existing safe rejections until the corresponding task's acceptance criteria pass.

## Tasks and dependencies

| Task | Scope | Depends on |
| --- | --- | --- |
| [WFX-01](WFX-01-durable-approvals-and-mutations.md) | Durable approval gates and authorized external mutations | Current Work runtime |
| [WFX-02](WFX-02-local-workflow-storage.md) | Local-only workflow state and execution storage | Current Work runtime; coordinate with WFX-01 for local approvals |
| [WFX-03](WFX-03-distributed-control-and-recovery.md) | Cross-pod cancellation, leases, restart and offline recovery | Current Work runtime; include WFX-01 mutation outcomes when available |
| [WFX-04](WFX-04-end-to-end-release-matrix.md) | Production-path tests and release evidence | WFX-01–03 |

WFX-01–03 can be designed in parallel after agreeing the run-store, control-event, and storage-boundary contracts. WFX-04 should add test fixtures early and finish after their implementations.

## Shared rules

- Reuse the existing workflow scheduler, store contracts, capability registry, security guard, connector tunnel, project access checks, and SQL budget accounting. Do not create a second workflow engine.
- An API pod, connector, or model cannot approve its own task. Revalidate principal, project, grant, tool schema/policy, arguments, target and budget immediately before each effect.
- Never move local-only run payloads, plans, artifacts, approvals or secrets into hosted SQL, logs or model-visible context. Hosted metadata may contain only the minimum opaque routing/status fields required by the chosen protocol.
- A timeout or disconnected connector does not prove an external mutation failed. Persist an unknown outcome and reconcile it before any retry. All writes require an idempotency key or operation receipt where the provider supports one.
- Preserve compatibility for ordinary Chat, model routing, existing Work API clients, and hosted runs. Update `api/openapi.yaml`, UI types/status text and operational docs when contracts or exposed features change.
- Move a task document to `completed/` only after its acceptance checks pass; record actual commands, results, and limitations.

## Source anchors

`work-flow-fix.md`, `internal/apiserver/{server,work,work_runtime,work_integration_test}.go`, `internal/workflow/{api,security,store,recovery,wscheduler,planner,capability}`, `internal/datastore/{local,rpc,service}.go`, `internal/connector/agent.go`, `internal/tunnel/`, `internal/workspace/`, `ui/app/pages/work/`, `api/openapi.yaml`.
