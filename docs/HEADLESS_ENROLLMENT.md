# Headless Connector Enrollment & Lifecycle Runbook

LMA supports RFC 8628 Device Authorization (`POST /v1/auth/device/authorize`, `GET/POST /v1/auth/device/verify`, `POST /v1/auth/device/token`) so headless GPU nodes and Kubernetes pods can enroll without a browser, loopback callback, or exposed inbound port.

## Enrolling a Headless Connector

1. Run `lma auth login --device --profile prod` (or apply the `lma-connector-enroll` Job in `deploy/k8s/headless-connector.yaml`). Pass `--server <api-url>` only if self-hosting.
2. Read the printed one-time `verification_uri` and `user_code` (e.g. `ABCD-EFGH`) from stdout / `kubectl logs`. **The final bearer credential is never logged.**
3. Open the verification URL in a browser on any machine where you are signed in to LMA, verify the requested connector name, canonical server origin, and capabilities, and click **Approve**.
4. The CLI receives an origin-bound `lma_dev_*` credential tied to one `connector_id` and saves it with `0600` permissions.

## Persistence Modes & Rotation

- **Mode A — Dedicated Writable Volume (PVC)**: Stores `config.yaml` and `credentials.json` (`0600`) on a single-writer volume (`replicas: 1`, `strategy: Recreate`). The connector restarts with the same device identity after pod replacement. Re-enroll before the device token expires; the CLI does not currently rotate it automatically.
- **Mode B — Read-Only Projected Secret (`--credential-file` or `LMA_CREDENTIAL_FILE`)**: Use [`headless-connector-secret.yaml`](../deploy/k8s/headless-connector-secret.yaml) instead of the PVC Deployment. Mount the whole Secret directory without `subPath` (`defaultMode: 0440`, `fsGroup: 10001`). The CLI validates regular-file type, permissions, canonical `server_origin`, and optional expiry. It re-reads the file before each reconnect, including when the server closes a tunnel after token rotation. A new `connector_id` needs a pod restart.

To create a projected credential from a local enrollment, run the following on the trusted machine that owns the CLI profile. The file contains a bearer credential; keep it out of Git and terminal output:

```sh
umask 077
mkdir -p connector-secrets
jq -e --arg profile prod '.profiles[$profile] | {connector_id, server_origin: .server_url, access_token, expires_at}' ~/.config/lma/credentials.json > connector-secrets/credential.json
chmod 0600 connector-secrets/credential.json
```

For Compose, set `LMA_CONNECTOR_SECRETS_DIR` to the absolute path of `connector-secrets` and `LMA_CONNECTOR_USER` to the file owner's numeric UID:GID (`id -u` and `id -g`). For Kubernetes, create the Secret from that file using your normal secret management flow, then apply the Secret-backed Deployment. Keep the Secret namespace restricted because its contents grant connector access. The `expires_at` field may be omitted if the server's device expiry policy is managed separately; server authorization remains authoritative.

## Revocation & Re-Enrollment

- **Revocation**: Revoking a device in `/devices` (`DELETE /v1/devices?id=...`) immediately drops the active WebSocket tunnel and rejects reconnection from every API pod.
- **Failed rotation or compromise**: Delete the old device in `/devices` and re-run the enrollment Job to issue a fresh `connector_id` and credential.
- **Single-active identity**: Keep `replicas: 1` per logical connector credential so a second pod cannot race or displace the active tunnel generation.
