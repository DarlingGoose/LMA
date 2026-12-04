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
