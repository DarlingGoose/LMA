# Deploying Local Model Anywhere (Multi-Pod Compose & Kubernetes)

LMA publishes **exactly two** container images to GitHub Container Registry:
- `ghcr.io/darlinggoose/lma-api:<version>` — Go API server & CLI binary (`lma serve`, or overridden to `lma ollama connect` for headless connectors)
- `ghcr.io/darlinggoose/lma:<version>` — Nuxt 4 web frontend

The local `lma` CLI is distributed as cross-platform release binaries (`SHA256SUMS` verified), not a third container image.

## Overriding Registry & Tag

- **Compose**: Set `LMA_REGISTRY=registry.example.com/myorg` and `LMA_IMAGE_TAG=v1.0.0` in `.env` (never commit `.env` or secrets).
- **Kubernetes**: Update `image:` fields in `deploy/k8s/lma-stack.yaml` and `deploy/k8s/headless-connector.yaml` to your registry and immutable version tag.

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
