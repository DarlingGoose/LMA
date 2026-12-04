# 11 — Model/connection routing and divided tasks

Depends on: 05, 07, 09, 10.

Let users choose an exact model and connector for a chat or let LMA choose from permitted live connections. Build on `jpn-learning/pkg/aiconnection` priority/fallback ideas, but distinguish a single turn's fallback from splitting work across multiple models.

## Deliverables

- Per-chat default and per-turn override for model, connector, and allowed MCP tool set; show the effective route before sending and the actual route afterward.
- Automatic selection policy that considers model availability, user preference, connector capacity/health, loaded-model state, estimated wait, and explicit priority. When a model is selected but the connector is set to Auto, choose among live, permitted connectors with the exact installed model tag and a compatible digest/capability set; prefer an available or already loaded instance when that reduces wait without violating owner priority or fairness. Never treat the same display name with a different model digest or unsupported capability as an equivalent replacement. If no eligible alternative exists, queue on an allowed connector or report why none can run it. A recoverable failure may fall back only before any response or side effect is emitted.
- Suggest an already loaded permitted model when its expected wait is shorter, with the reason visible in the UI. An explicit connector pin is never silently replaced; an explicit model choice remains the same model when Auto chooses another connector. Show the chosen connector before dispatch when possible and the actual connector after each turn, including a later queued turn that used a different eligible connector. The shared admission queue, owner priorities, model residency policy, and fairness are implemented in task 15.
- Optional divided work mode: user chooses roles (for example planner/reviewer or parallel independent subtasks), explicit model/connection per role, orchestration budget, cancellation, and a provenance trail showing each subtask's output.
- Prevent duplicate side-effectful tool calls during retries and make the final answer identify which model produced it.

## Acceptance

- Tests cover explicit route, preferred route, capacity fallback, disconnect before output, disconnect after partial output, and tool side effects.
- With connector Auto and two permitted devices carrying the same verified model, a new turn can use the available device while the other is at capacity. Pinning the busy device keeps that pin and queues or fails clearly. A different digest or missing permission is not chosen silently, and an active stream is never moved mid-turn.
- A two-model divided task visibly shows subtask status and model/connection provenance; cancel stops all active subtasks.
- The UI never silently changes a user-pinned model or connector.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/routing/router.go`: Implemented `SelectRoute` with strict explicit-pin preservation (never silently replacing a pinned connector), Auto connector selection across live permitted connectors with exact model tag + digest + capability compatibility, loaded-model residency and wait ranking, already-loaded faster-model suggestions (`LoadedModelSuggestion`), `CanFallback` (strictly before any output token or tool side effect), and `SideEffectGuard` to prevent duplicate side-effectful tool calls during retries.
- `internal/routing/divided.go`: Implemented `RunDividedTask` for optional multi-model divided work (`sequential` and `parallel` modes), explicit model/connector assignment per role, orchestration budget (`max_subtasks`, `timeout_seconds`), unified context cancellation stopping all active subtasks, and model/connector provenance in subtask events and final answers.
- `internal/routing/router_test.go`: Unit tests covering explicit pin (available & busy), preferred route, Auto capacity fallback, digest/capability/permission rejection, disconnect before vs after output, tool side-effect duplicate prevention, and two-model divided task + parallel cancellation.
- `internal/chat/routing.go`, `internal/chat/service.go`, `internal/apiserver/server.go`, `api/openapi.yaml`: Wired `POST /v1/routing/preview`, `POST /v1/chat/divided`, Auto connector selection with pre-output fallback and `SideEffectGuard` in `HandleStreamTurn`, unified turn cancellation via `POST /v1/chat/turns/{turnId}/cancel`, and `actual_route` provenance on final SSE events.
- `internal/apiserver/routing_integration_test.go`: Live two-pod MariaDB integration test verifying Auto capacity fallback to an identical-digest available device, pinned busy refusal without silent switch, two-model sequential divided task with provenance, and cancelling a parallel divided task.
- `ui/app/types/api.ts`, `ui/app/pages/index.vue`: Added `Auto (best permitted)` connector option, pre-send effective route preview bar, optional faster already-loaded model suggestion button (never silently changing a user-pinned model/connector), actual-route provenance badges on messages, and the Divided Work modal with live subtask provenance and unified cancellation.

### Verification
- `go test -count=1 ./...` — passed across all 13 Go packages (`cmd`, `internal/apiserver`, `internal/authz`, `internal/chat`, `internal/connector`, `internal/datastore`, `internal/deviceauth`, `internal/mcp`, `internal/models`, `internal/peerauth`, `internal/routing`, `internal/tunnel`, `internal/workspace`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
- `cd ui && npm run typecheck && npm run build && node tests/verify-themes.mjs` — passed.
