# WGT-09 — Event and stream widget sources

**Status: complete (2026-12-15).** PLT-09 supplies the authenticated subscription and HTTP SSE base. WGT-09 adds Socket.IO, JSON WebSocket, and connector-local metric adapters. See [event transport notes](../docs/WIDGET_EVENTS_PLT09.md) and the [manifest contract](../docs/WIDGET_MANIFESTS.md).

## Goal
Let widgets receive live updates from connector-side event providers, including Cider Socket.IO events and system metrics, without exposing local services to the browser.

Visible widgets use the authenticated LMA SSE feed. The Cider v1 example now uses `API:Playback` Socket.IO events as a signal to refresh its authorized snapshots; the v2 example remains polling until its event API is verified. System and GPU examples use connector-local metric sampling. The browser never connects to those local providers.

## Plan
1. Extend source manifests with `refresh: event` and `refresh: stream`, a named connector-side adapter, event types, schema, reconnect policy, and a bounded snapshot fallback.
2. Add connector adapters for Socket.IO/WebSocket and metric samplers. Normalize messages into timestamped source envelopes; validate size and schema before forwarding.
3. Multiplex authorized subscriptions on the server by owner, connector, widget, source, parameters, and revision. Enforce rate and memory limits; tear down upstream streams after the last subscriber leaves.
4. Deliver updates to the browser through a same-origin authenticated SSE or WebSocket endpoint with heartbeat, sequence IDs, resume or resnapshot behavior, and backoff.
5. Pause delivery for hidden widgets, reconnect after device loss, and show stale data with last update time. Keep actions on the existing approved invoke path.
6. Add reference widgets for Cider track/state events and CPU/GPU metrics; document adapter permissions and supported data fields.
7. Test ordering, reconnects, duplicated widgets, revocation, oversized events, and event storms.

## Acceptance
Track changes and system metrics update promptly while visible, recover after disconnect, and never require the browser to contact Cider or other local APIs directly. Polling remains available as a fallback.

## Dependency
WGT-02 and WGT-03. The Cider adapter may use WGT-08 for a richer player view, but the event transport does not depend on custom UI code.

## Completion record

- Version 1 event manifests accept fixed HTTP SSE, JSON WebSocket, Socket.IO, and system/GPU metric adapters. They validate event types, endpoint paths, reconnect bounds, delivery mode, and the metric tool contract. HTTP streams use installed local credentials; hosted OAuth event streams remain unsupported.
- The connector caps frames at 16 KiB of JSON data, applies event allowlists, handles Socket.IO handshake and ping/pong, and closes streams on cancellation. The API validates payload schemas, or treats `delivery: snapshot` as a bounded invalidation signal and reads through the normal authorized source path. It retains the existing owner-scoped multiplexing, SSE sequence/resume, stale fallback, revocation checks, visibility cleanup, and memory bounds.
- The Cider v1 and system examples use the new adapters with revision 2. Compatibility with a real Cider installation and target hardware remains an installation check; no live Cider claim follows from the fixture.
- `go test ./internal/plugins ./internal/connector ./internal/apiserver -count=1` passed on 2026-12-15. The integrated fixture routes a Socket.IO event from connector to browser subscription, triggers an authorized snapshot, and checks cancellation. Focused tests exercise bounded frames, event ordering, and burst coalescing.
