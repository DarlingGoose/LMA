# Headless Connector Enrollment & Lifecycle Runbook

LMA supports RFC 8628 Device Authorization (`POST /v1/auth/device/authorize`, `GET/POST /v1/auth/device/verify`, `POST /v1/auth/device/token`) so headless GPU nodes and Kubernetes pods can enroll without a browser, loopback callback, or exposed inbound port.

## Enrolling a Headless Connector

1. Run `lma auth login --device --profile prod` (or apply the `lma-connector-enroll` Job in `deploy/k8s/headless-connector.yaml`). Pass `--server <api-url>` only if self-hosting.
2. Read the printed one-time `verification_uri` and `user_code` (e.g. `ABCD-EFGH`) from stdout / `kubectl logs`. **The final bearer credential is never logged.**
3. Open the verification URL in a browser on any machine where you are signed in to LMA, verify the requested connector name, canonical server origin, and capabilities, and click **Approve**.
4. The CLI receives an origin-bound `lma_dev_*` credential tied to one `connector_id` and saves it with `0600` permissions.

## Persistence Modes & Rotation

- **Mode A — Dedicated Writable Volume (PVC)**: Stores `config.yaml` and `credentials.json` (`0600`) on a single-writer volume (`replicas: 1`, `strategy: Recreate`). Rotated credentials (`POST /v1/auth/cli/token/rotate`) are written atomically before expiry and survive pod restarts.
- **Mode B — Read-Only Projected Secret (`--credential-file`)**: Mount the Secret directory WITHOUT `subPath` (`defaultMode: 0440`, `fsGroup: 65532`). `LoadCredentialFile` validates regular-file type, strict permissions (`perm & 0027 == 0`), canonical `server_origin`, and expiry, and picks up kubelet's atomic `..data` symlink updates automatically on reconnect.

## Revocation & Re-Enrollment

- **Revocation**: Revoking a device in `/devices` (`DELETE /v1/devices?id=...`) immediately drops the active WebSocket tunnel and rejects reconnection from every API pod.
- **Failed rotation or compromise**: Delete the old device in `/devices` and re-run the enrollment Job to issue a fresh `connector_id` and credential.
- **Single-active identity**: Keep `replicas: 1` per logical connector credential so a second pod cannot race or displace the active tunnel generation.
