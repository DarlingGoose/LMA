# WFX-04 — Work runtime end-to-end release matrix

**Status:** Planned\
**Priority:** P0 release gate\
**Dependencies:** WFX-01–03

## Objective

Prove the completed `work-flow-fix.md` behavior through public HTTP APIs, real server startup, connector tunnels and durable stores. Keep feature claims and diagnostics aligned with what the production path actually supports.

## Implementation plan

1. Turn the existing model-only live test into a reusable, isolated fixture with two API pods, one MariaDB, test users/workspaces/projects, fake Ollama devices and fake MCP servers. Wait on observable state/events rather than fixed sleeps. Make connector health, model inventory, delays, failures and response drops controllable. Do not use production credentials or services.
2. Cover each scenario below at API and persisted-state level. Assert model/tool call counts, task/attempt transitions, output/artifact hashes, event cursor replay, budget usage, error codes and project visibility. Use fixed seeds and bounded timeouts; clean up test servers and database processes.
3. Validate capability discovery before/after connector connect, model install/removal, health pause, permission revocation and local-storage offline state. Check direct `apiserver.Config` callers as well as CLI defaults so `enabled` and `execution_available` are truthful for each deployment path.
4. Run a security matrix for user, workspace, project, shared connector, MCP grant, approval actor, revoked permission and local data residency. Confirm no cross-user result, tool or artifact exposure via list, get, SSE, control or download endpoints.
5. Update OpenAPI, UI status/error text, operator notes and feature flags from observed support. Keep an explicit pass/fail/not-run release record; do not advertise approval, local mode or recovery behavior whose integration scenario fails.

## Required scenarios

| Scenario | Expected proof |
| --- | --- |
| Single model, single device | Run completes through HTTP and connector; artifact and audit match |
| Multi-step read-only MCP then model | Actual tool result reaches dependent task once; revoked grant blocks dispatch |
| Planner/model retry | Bounded retries with recorded attempts; invalid plans and budgets stop |
| Budget enforcement | Planning, task, tool, verification and repair calls share durable limits across restart/pods |
| Approval gate and external effect | Pending/approve/deny/expire/replay, exact binding, one effect, unknown outcome |
| Pause, cancel and resume | Same-pod and cross-pod control during each long stage, no stale commit |
| Disconnect and unavailable model | Readiness/error reason changes; queued work recovers after reconnect |
| API/connector restart | Safe attempt recovery, preserved artifacts/events/budgets, no duplicate mutation |
| Local project | No hosted payload spill; offline stays local; explicit cross-device transfer only |
| User/workspace isolation | Every read, control, event, artifact, connector and approval path respects scope |

## Acceptance criteria

- [ ] All applicable scenarios above pass against actual production handlers and storage adapters, not just in-memory fakes of the scheduler.
- [ ] Fresh and upgraded SQL/local schemas pass migration and rollback compatibility checks appropriate to the repository's release process.
- [ ] `GET /v1/work/capabilities`, Work UI and documentation match measured feature availability for hosted and local storage.
- [ ] The completion record lists exact commands, results, deployment/configuration tested and any unmet limits; blocking failures remain unadvertised.

## Required verification

Run `go test -short -count=1 ./...`, focused MariaDB/connector integration tests including two pods, `go test -race` on workflow/runtime packages where practical, `go vet ./...`, and frontend typecheck/build if UI or API types change. Exercise a disposable deployment if available; distinguish automated tests from manual checks. Capture failures and skipped environment-dependent cases in the release record.

## Source anchors

`internal/apiserver/{work_integration_test,work_runtime_test,workspace_integration_test,ollama_connector_integration_test}.go`, `internal/workflow/{api,security,store,recovery,wscheduler}`, `internal/connector/`, `internal/tunnel/`, `api/openapi.yaml`, `ui/app/pages/work/`.
