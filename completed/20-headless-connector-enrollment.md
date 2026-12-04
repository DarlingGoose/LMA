# 20 — Headless connector enrollment for Kubernetes and servers

Depends on: 02, 03, 04. Required before the Kubernetes release acceptance in task 16.

The existing `lma auth login --no-browser` still uses a loopback callback inside the CLI process. Add a real headless flow so a connector on a GPU node can be approved from a browser on another machine, then restart without a browser or a human sign-in.

## Deliverables

- Implement a device authorization flow following RFC 8628: `lma auth login --device --server <api-url> --profile <name>` prints a short verification URL and user code, then polls with the server-provided interval. A signed-in owner opens that URL on any device, sees the requested connector name, server origin and capabilities, and explicitly approves or denies. The CLI receives a connector-specific credential only after approval. The user code expires, is rate limited, cannot be reused, and is never itself a bearer credential. Never require an exposed pod port or callback URL.
- Bind the resulting device credential to the approving user, one connector ID, the canonical LMA API origin, and connector operations. Keep it distinct from the Kubernetes ServiceAccount token, browser session, and app tokens. Expose connector expiry, last use, rotation, and revocation in the user's device settings. On revocation, stop the live tunnel and reject reconnection from any pod.
- Support two secure persistence modes for noninteractive restarts: a dedicated writable volume holding the CLI's existing private credential store, or a read-only projected credential file managed by the operator or secret controller. Add a `--credential-file`/config setting for the latter, with strict regular-file/owner-or-authorized-group permissions and origin binding; never accept a bearer token in command arguments, Helm values, or a plain environment variable. Define rotation behavior for both modes, including atomic replacement and reload for projected Secret updates. A missing, expired, mismatched, or revoked credential fails closed with a clear status.
- Provide Kubernetes/Helm examples using one `lma-api` image with its command overridden to `lma ollama connect`, pointed at the local Ollama Service, with one distinct credential per logical connector. Use a non-root UID, scoped Secret or dedicated persistent volume, outbound HTTPS/WebSocket access to the configured LMA API, and no inbound public port. Document how to retrieve the one-time verification code from a setup Job or connector logs without logging the final credential. Do not make Kubernetes cluster credentials sufficient to impersonate an LMA user.
- Cover token rotation before expiry, failed rotations, pod restart, projected Secret updates, owner revocation, and intentional re-enrollment. Avoid multiple replicas using one connector credential unless the deployment explicitly supports a single active owner and makes the standby behavior clear.

## Acceptance

- A connector pod with no browser or inbound Service starts enrollment, an owner approves it from another computer, and the tunnel connects to the selected self-hosted or default LMA origin.
- The pod restarts and reconnects with the same connector identity; a second pod cannot silently claim that identity as an extra connector. The owner can revoke it, after which both existing and new tunnel attempts fail across API pods.
- A user code cannot be replayed or used as a tunnel token. The final credential is absent from logs, Pod specs, ConfigMaps, and Helm values. A wrong-origin or overly permissive credential file is rejected.
- A rotated credential survives restart in writable-volume mode; an operator-updated projected Secret is reloaded without using a `subPath` mount.

## References

- [OAuth 2.0 Device Authorization Grant (RFC 8628)](https://www.rfc-editor.org/rfc/rfc8628)
- [Kubernetes Secrets](https://kubernetes.io/docs/concepts/configuration/secret/)

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/deviceauth/rfc8628.go`, `internal/deviceauth/device.go`, `internal/apiserver/server.go`, `api/openapi.yaml`: Implemented RFC 8628 Device Authorization (`POST /v1/auth/device/authorize`, `GET/POST /v1/auth/device/verify`, `POST /v1/auth/device/token`) backed by `lma_device_authorizations`. Issues short-lived, single-use, rate-limited `XXXX-XXXX` user codes (never usable as bearer credentials), displays connector name/capabilities/origin to the signing-in owner, atomically consumes approved device codes to issue connector-bound `lma_devices` credentials, and enforces revocation across all pods.
- `cmd/auth.go`, `cmd/credfile.go`, `cmd/credfile_test.go`: Added `lma auth login --device --server <url> --profile <name>` (no browser or loopback listener, never logging the final credential) and `LoadCredentialFile` for read-only projected Kubernetes Secrets (strict regular-file check, rejects world-accessible or group-writable modes, enforces canonical `server_origin` and expiry, and reloads across atomic `..data` symlink rotations without `subPath`).
- `deploy/k8s/headless-connector.yaml`, `docs/HEADLESS_ENROLLMENT.md`: Added non-root Kubernetes manifests using the single `lma-api` image overridden to `lma ollama connect` (outbound-only, no inbound Service, `replicas: 1`, `strategy: Recreate`, PVC & projected Secret modes) and lifecycle/rotation/revocation runbook.
- `internal/apiserver/device_enrollment_integration_test.go`: Live two-pod MariaDB integration test verifying headless RFC 8628 start -> `authorization_pending` -> browser owner approval on Pod B -> token poll on Pod A -> replay rejection & `user_code` rejected as tunnel token -> WebSocket connect + pod-restart reconnect with same connector identity -> owner revocation blocking authentication across pods.

### Verification
- `go test -count=1 ./...` — passed across all 18 Go packages.
- `go vet ./...` & `sh scripts/check-license.sh` — passed.
