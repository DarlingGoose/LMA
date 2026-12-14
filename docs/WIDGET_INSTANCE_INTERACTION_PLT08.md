# Widget instance interaction (PLT-08)

Saved chat and dashboard widgets have stable `instance_id` values. The server registers those instances and stores their validated transient state with a monotonically increasing `state_version`. A dashboard save registers its widgets; `show_widget` registers a chat widget before returning its display block. Reading an older chat or dashboard registers its saved widget blocks for the connector owner. Existing v1 widget manifests remain unchanged.

The owner-scoped instance API is:

| Endpoint | Purpose |
| --- | --- |
| `GET /v1/widget-instances?offset=0&limit=6` | Discover current owner instances (maximum 10 per page). |
| `GET /v1/widget-instances/{id}` | Inspect placement, revision, parameters, state, state version, sources, actions, and semantic controls. |
| `GET /v1/widget-instances/{id}/sources/{sourceId}` | Read a declared source with persisted state, or a saved snapshot. |
| `POST /v1/widget-instances/{id}/state` | Replace validated state with an expected version and UUID idempotency key. |
| `POST /v1/widget-instances/{id}/refresh` | Refresh one declared source or all sources and advance the version. |
| `POST /v1/widget-instances/{id}/actions/{actionId}` | Invoke a declared tool action through the existing MCP grant, confirmation, approval, safety guard, and audit path. |

Mutation bodies use `expected_version` and `idempotency_key`. State updates supply `state`; refresh may supply `source_id`; actions may supply `event` and, for a human-approved action, `approval_id`. A stale version returns 409. Replaying the same key and request returns the saved status and result; using the key for a different operation returns 409. Operation records are retained for seven days and capped at 1,024 recent mutations per instance. The server resolves instance ownership and the current connector widget revision for every operation. It never accepts a tool name or arguments from the caller. Saved snapshots can be inspected and read but reject state, refresh, and action mutations with 409. Switching a dashboard placement explicitly to live resets its transient state.

The chat agent has two compact tools: `list_instances` and `use_instance`. The latter supports `inspect`, `read`, `state`, `invoke`, `refresh`, and `navigate`. Inspection omits the full manifest tree and exposes bounded semantic controls and action availability reasons. `navigate` returns `/widget-instances/{id}` for the UI to open. Agent tools retain the project's plugin allowlist and owner scope. The agent cannot supply an approval ID through these tools; actions requiring confirmation report that a human must approve them. Instance operations audit actor (`human` or `agent`) without state values, source data, or secrets.

The standard and custom widget hosts load instance state on mount and poll for version changes. Human state edits and tool actions use the same versioned instance API. A changed version refreshes visible sources, so agent edits appear in the current widget without a page reload. The standard renderer remains available if a custom package fails; saved snapshot controls are disabled. The existing accessible labels, keyboard collection controls, status text, and standard fallback remain in place.

Limits and follow-ups: instance discovery is capped at 110 recent records per agent call. A source read returned to an agent is capped at 16 KiB; larger results use the existing artifact inspection path. The live UI uses polling every two seconds; a later event transport can replace that polling. Dashboard removals prune instances unless another dashboard or hosted chat message still references them. A failed chat turn or a deleted locally stored chat can leave a registry entry until a later cleanup pass; discovery is therefore a list of recent saved instances, and the instance API checks current connector authorization at use time.
