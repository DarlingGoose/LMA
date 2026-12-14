# WGT-09 — Event and stream widget sources

Platform progress: PLT-09 now has a generic connector-side HTTP SSE adapter and versioned source contract. WGT-09 remains open for Socket.IO/WebSocket, metric samplers, provider fixtures, and end-to-end connector validation. See [PLT-09 notes](../../docs/WIDGET_EVENTS_PLT09.md).

## Goal
Let widgets receive live updates from connector-side event providers, including Cider Socket.IO events and system metrics, without exposing local services to the browser.

The existing polling subscription has an authenticated SSE observation endpoint, and visible packaged widgets now use that feed with polling fallback. This task still owns connector-native event adapters, source refresh modes, and resume semantics. Cider's `API:Playback` Socket.IO feed is not yet connected to the LMA connector, so the current player receives polled Cider snapshots over SSE.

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
