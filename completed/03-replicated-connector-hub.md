# 03 — Replicated tunnel hub and connector registry

Depends on: 01, 02.

Adapt the proven `jpn-learning/pkg/ollamatunnel/{protocol,hub,store}.go` architecture to a service-neutral LMA hub. Its current MySQL store records heartbeats, preferred devices, replica ID/URL, active requests, and model inventory; its hub forwards to the owning replica over an authenticated internal HTTP endpoint.

## Deliverables

- Persist connector identity, advertised services, health, last heartbeat, capacity, active tasks, owning replica, and revocation in the shared database.
- Route a request from any API pod to the owning pod, then to the connector stream; authenticate peer forwarding and bind the forwarded identity and service to the original authorized request.
- Preserve both connector owner and acting user/app identity in routed requests so later recipient shares and external app grants can be checked again on the owning pod without treating the owner as the caller.
- Handle stale heartbeat cleanup, duplicate reconnects, owner changes, process shutdown, cancellation, stream backpressure, and bounded concurrency.
- Define status/subscription APIs for active connections and tasks without exposing peer-only replica addresses.

## Acceptance

- A two-pod integration test connects the CLI to pod A and sends a streamed request through pod B; response and cancellation both work.
- A stale or revoked connector is excluded from routing within the documented timeout, including after the owning pod dies.
- Concurrent requests respect connector capacity; one user's request cannot route to another user's tunnel.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/tunnel/wsconn.go`, `internal/tunnel/protocol.go`, `internal/tunnel/protocol_test.go`, `docs/CONNECTOR_PROTOCOL.md`: Froze Connector Protocol v1 wire framing (1-byte stream type, big-endian `uint32` length-delimited JSON envelope up to 1 MiB, big-endian `uint32` length-delimited payload chunks up to 4 MiB, 0-length EOF marker), versioned handshake negotiation matrix, `ContextForStream` cancellation helper, and `WSConn` WebSocket-to-yamux adapter.
- `internal/tunnel/store.go`: Shared MySQL/MariaDB `lma_connectors` registry persisting connector identity, capabilities, health, generation-fenced heartbeats/leases, capacity, active tasks, owning pod/peer URL, draining state, revocation (joined with `lma_devices`), stale lease cleanup, and `Sanitize()` views omitting peer metadata.
- `internal/tunnel/hub.go`: Service-neutral replicated `Hub` with `GET /v1/connectors/tunnel` WebSocket+yamux accept, `peerauth`-authenticated cross-pod forwarding (`POST /internal/peer/tunnel/forward`) preserving both `OwnerUserID` and acting `authz.Principal` for re-verification on the owning pod, bounded concurrency (`connector_busy`), duplicate reconnect/generation fencing, graceful `Shutdown` draining, stale lease sweeper, and sanitized browser status/SSE endpoints (`GET /v1/connectors`, `GET /v1/connectors/{connectorId}`, `GET /v1/connectors/events`).
- `internal/apiserver/server.go`, `internal/apiserver/observability.go`, `internal/deviceauth/device.go`, `cmd/serve.go`: Wired `tunnel.Hub`, `--pod-id`/`--peer-url` flags, `Hijack`/`Flush` support on `statusRecorder`, and immediate tunnel session teardown on device revocation.
- `internal/apiserver/tunnel_integration_test.go`: Live MariaDB two-pod integration test exercising protocol negotiation, unknown stream type resilience, sanitized status & SSE, cross-pod streaming and cancellation, cross-user & ungranted-app rejection, bounded capacity (`connector_busy`), duplicate reconnect generation fencing & stale heartbeat rejection, lease expiry, and revocation.

### Verification
- `go test -count=1 ./...` — passed (including `internal/tunnel` unit tests and live MariaDB two-pod `TestTwoPodTunnelStreamingCancellationCapacityAndRevocation`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
