# Deploying Local Model Anywhere (Multi-Pod Compose & Kubernetes)

LMA's tagged release workflow publishes three container images to GitHub Container Registry:
- `ghcr.io/darlinggoose/lma-api:<version>` — Go API server
- `ghcr.io/darlinggoose/lma:<version>` — Nuxt 4 web frontend
- `ghcr.io/darlinggoose/lma-connector:<version>` — outbound connector CLI, configured at startup with `LMA_*` variables and mounted files

The local `lma` CLI is also distributed as cross-platform release binaries (`SHA256SUMS` verified). The connector image is published by `.github/workflows/release-images.yml` when a `v*` tag passes the release gates.

## Overriding Registry & Tag

- **Compose**: Set `LMA_REGISTRY=registry.example.com/myorg` and `LMA_IMAGE_TAG=v1.0.0` in `.env` (never commit `.env` or secrets).
- **Kubernetes**: Update `image:` fields in `deploy/k8s/lma-stack.yaml` and `deploy/k8s/headless-connector.yaml` to your registry and immutable version tag.

## Outbound Connector Image

The image runs as UID/GID `10001`, exposes no inbound port, and defaults to `lma connect --no-remote-update`. `LMA_SERVER_URL`, `LMA_OLLAMA_URL`, `LMA_ALLOW_REMOTE_OLLAMA`, and `LMA_CAPACITY` configure startup. Other connector flags also accept their `LMA_*` environment form. Mount service configuration files read-only and point `LMA_FILES_CONFIG`, `LMA_MCP_CONFIG`, `LMA_WEB_CONFIG`, or `LMA_OPENCODE_CONFIG` at their paths as needed.

Pass the registered device credential as a file using `LMA_CREDENTIAL_FILE=/run/secrets/lma/credential.json`; do not place the bearer token in an environment variable. The JSON fields are `connector_id`, `server_origin`, `access_token`, and optional `expires_at` (RFC 3339). The CLI checks the origin, expiry, and file mode (`0600`, `0400`, or `0440`) before connecting and before each reconnect. A rotated token for the same connector ID is picked up on reconnect. The server rechecks active tunnel authorization and closes a tunnel when its old token is revoked. Re-enrollment that changes the connector ID requires a connector restart.

For Compose, see [`deploy/compose/connector.yaml`](../deploy/compose/connector.yaml). First enroll from a trusted machine with `lma auth login --device --server <API URL> --profile prod`, approve in the browser, and export its saved profile credential into the mounted JSON format (see [`HEADLESS_ENROLLMENT.md`](HEADLESS_ENROLLMENT.md)). Set `LMA_SERVER_URL`, `LMA_CONNECTOR_SECRETS_DIR`, and optionally `LMA_CONNECTOR_USER` to the UID:GID that can read the private file. Then run `docker compose -f deploy/compose/connector.yaml up -d`. Use a version tag rather than `latest` for production.

## Local Two-Pod Compose Stack

```sh
sh scripts/init-compose-env.sh
docker compose up -d --build
```

This runs MariaDB (`db`), two API pods (`api-1`, `api-2`) with unique `LMA_POD_ID` and internal `LMA_PEER_URL`, one Nuxt UI pod (`ui`), and Caddy (`proxy` on `http://127.0.0.1:8080`) with unbuffered streaming (`flush_interval -1`) and WebSocket support.

## Kubernetes Deployment (`deploy/k8s/lma-stack.yaml`)

1. Create namespace `lma` and Secret `lma-secrets` with `db_dsn`, `session_secret` (>= 32 bytes), and `peer_secret` (>= 32 bytes).
2. Apply `deploy/k8s/lma-stack.yaml` (2 API pods via StatefulSet with stable per-pod peer DNS `lma-api-0.lma-api-headless...`, 1 UI pod, readiness/liveness probes on `/readyz` & `/healthz`, `terminationGracePeriodSeconds: 30` for graceful drain, and Ingress with `proxy-buffering: "off"` and `proxy-read-timeout: "3600"`).
3. For headless GPU nodes, apply `deploy/k8s/headless-connector.yaml` and follow `docs/HEADLESS_ENROLLMENT.md`.

## Rolling Upgrades & Migrations

- All database schema migrations (`EnsureSchema` / `Migrate`) are idempotent and forward-compatible.
- Perform rolling updates one API pod at a time; graceful drain closes active connector tunnels cleanly so connectors reconnect to the remaining healthy pod without duplicate sessions.

## Storage Modes, Sharing, & Workspaces

- **Hosted vs Local Storage**: Users may keep chats/memories in hosted MariaDB or on their own device via `lma data setup && lma connect --data`. Even in local mode, the API relays live model/chat/storage traffic while online without persisting private transcripts or memories to hosted MySQL. When a local store is offline, new chats run in explicit unsaved browser-session-only mode.
- **Item Sharing & Workspaces**: Personal `Default` projects isolate private chats/memories by default. Shared workspaces require explicit per-project membership and show where content is stored before invited contributors post. Exact-item shares (`internal/itemshares`) enforce live read-only access, owner deletion closure, and zero hosted copies for local-mode shares.
