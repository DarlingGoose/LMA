# WFX-02 — Local-only workflow storage and execution

**Status:** Planned\
**Priority:** P0 for local-storage projects\
**Dependencies:** Current hosted Work runtime; align approval persistence with WFX-01

## Objective

Run Work in a project whose storage mode is local while keeping run content, plans, attempts, tool inputs/outputs, artifacts, budgets and approvals on its designated connector. An offline connector must not trigger hosted fallback.

## Implementation plan

1. Inventory every `workflow.RunStore` operation used by planning, scheduling, artifacts, recovery and API reads. Define a versioned local workflow RPC/store adapter over the existing connector `StreamData` path, or a connector-owned worker if round-trip scheduling cannot preserve residency. Keep the same run, plan, attempt, event, payload and fencing semantics as SQLStore. Specify which opaque status/routing metadata, if any, may exist in hosted SQL.
2. Extend the connector's local data store with workflow schema and migration/backup/restore support. Use its single-writer generation/fencing rules. Keep encryption and project scoping consistent with local Chat/data. Never serialize private workflow content into hosted `lma_workflow_*` tables, queues, peer forwarding logs or error strings.
3. Route Work API create/read/list/events/control and artifact downloads to the selected local store after checking user, project and connector access. Verify connector identity and storage role on every request. Return a clear offline/read-only response when storage is unavailable. If a local project or preference changes, require an explicit migration contract; do not silently copy runs to hosted storage.
4. Execute plans with the current scheduler and capability registry against the local store. Define how model/tool calls on other devices can access context: explicit `allow_cross_device`, a bounded transfer authorization, and audit of what left the local connector. Default to no transfer. Handle connector disconnects without losing accepted attempts or double-running side effects.
5. Place durable local budgets, approvals and mutation records with the run. Coordinate their interfaces with WFX-01; use the local store's transactional operations rather than the hosted SQL budget table. Keep secrets on their authorized vault host.
6. Update readiness diagnostics, Work UI and OpenAPI for local storage online/offline, backup and restart behavior. Remove the current local-mode rejection only after the production path is covered by tests.

## Acceptance criteria

- [ ] A local project completes a model-only and read-only tool workflow through the normal Work API, including artifact download and event replay.
- [ ] Hosted SQL and logs contain no objective, prompt, plan, tool arguments/output, artifact bytes, approval binding or local secret from that run.
- [ ] Disconnect/reconnect, connector replacement and server restart preserve run status and prevent duplicate effects; offline requests never fall back to hosted storage.
- [ ] Cross-device context transfer is denied by default and succeeds only with an explicit run authorization plus current connector/project permissions.
- [ ] A wrong user, workspace, project or connector cannot list, control or download the run.

## Verification

Use a temporary local data directory, a real test connector and MariaDB-backed API pod(s). Exercise create → plan → tool → artifact, API reads on another pod, restart, disconnect/reconnect, backup/restore, local encryption, wrong-user/project access and cross-device opt-in. Inspect hosted database rows and captured logs for private payload leakage. Run local-store migration tests, focused race tests, full Go tests, and UI checks where changed. Record any unsupported local capability explicitly.

## Source anchors

`internal/apiserver/{work,work_runtime}.go`, `internal/workflow/{ports,store,security,artifact,recovery}`, `internal/datastore/{local,rpc,service}.go`, `internal/connector/agent.go`, `internal/tunnel/`, `internal/workspace/`, `api/openapi.yaml`.
