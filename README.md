# Local Model Anywhere (LMA)

Local Model Anywhere (LMA) is an open source, self-hostable service and Nuxt 4 web app for using remote Ollama models, MCP tools, and sandboxed local files through one authenticated Go CLI. The same `lma` binary runs the API server (`lma serve`) and acts as the outbound local connector on your machines.

## Goals

- Use a GPU at home from anywhere through an authenticated, outbound connection—no inbound port forwarding required.
- Keep model inference, MCP tools, and local files under the owner's control instead of requiring a third-party model provider.
- Offer optional storage on the user's own device for private chats, memories, search indexes, and personal instructions.
- Organize chats and memories in personal projects and intentionally shared workspaces.
- Let the owner decide which people and apps may use each connected model or tool, and under what limits.
- Make the same service useful from a browser, CLI, and external applications.

## Features

All planned MVP tasks ([00–24](completed/)) are implemented:

- **Web app & chat** — Nuxt 4 + Nuxt UI v4 app with theme parity, streaming SSE chat, live operational activity timeline, completed-turn generation speed (`tok/s`) and rolling averages, stop/cancel, follow-up message queue during streaming, automatic and manual context compaction, full-text chat search, global and per-chat custom instructions, opt-in memory, and per-user retention/deletion controls.
- **Replicated connector hub & routing** — Multi-pod Go API server with outbound WebSocket tunnels, presence and ownership across pods, Auto vs. pinned connector routing with verified model digest/capability checks, pre-output fallback, and optional sequential/parallel Divided Work mode.
- **Ollama model management & capacity queue** — Connector discovery, model catalog UI and APIs, loaded-model visibility and recommendations, model pull/delete, and a bounded cross-pod capacity queue with owner priorities and fairness (see [capacity & residency guide](docs/CAPACITY_AND_RESIDENCY.md)).
- **MCP tools & local gateway** — Local MCP server registration (`lma mcp connect`), shared tool registry, per-chat tool allowlists, and a local MCP gateway (`lma mcp serve`; see [MCP gateway guide](docs/MCP_GATEWAY.md)).
- **Workspaces & projects** — Personal workspace with a Default project, additional personal projects, and shareable workspaces with project-scoped chats, memories, instructions, and explicit storage location visibility.
- **Optional local private data store** — Run `lma data connect` to keep chat history, search, memory, and instructions on your own device instead of the hosted database. When local mode is selected and its connector is offline, new chats stay strictly in the current browser session (visibly labeled unsaved) and are never persisted server-side.
- **Sandboxed local files** — Configure one approved local directory with `lma files setup` and `lma files connect`, enforcing type, quota, and operation policies with inline chat attachments/previews, a protected local audit log, and opt-in isolated execution (see [files threat model](docs/FILES_THREAT_MODEL.md)).
- **Sharing & external apps** — Invite friends to use selected connector capabilities with time windows, lifespan, and daily active-runtime limits; separately share exact chats or memories; and authorize external apps via delegated OAuth tokens (see [external apps guide](docs/EXTERNAL_APPS_INTEGRATION.md)).
- **Headless connector enrollment** — RFC 8628 device-code browser approval from another machine and projected credential file support for Kubernetes or headless GPU hosts (see [headless enrollment guide](docs/HEADLESS_ENROLLMENT.md)).
- **Optional integrations** — Remote OpenCode coding workspace (`lma opencode`), opt-in web research MCP (`lma web`), and optional local speech/media providers (`lma speech`).

## Install and run

### Install the CLI

Requires Go 1.27.4 or newer:

```sh
go install github.com/DarlingGoose/lma@latest
lma version
```

Or build from a local checkout:

```sh
go build -o ./bin/lma .
./bin/lma version
```

### Connect a local machine

With an LMA server running (for example the local Compose stack on `http://localhost:8080`):

```sh
lma auth login --server http://localhost:8080
lma ollama connect
```

Additional connector subcommands on the same binary:

- `lma mcp connect` / `lma mcp serve` — expose local MCP servers or connect a local MCP client to remote tools.
- `lma data connect` — run a personal local data store connector.
- `lma files setup` / `lma files connect` — configure and expose a sandboxed local directory.
- `lma connect` — multiplex connectors in one process.
- `lma opencode` / `lma web` / `lma speech` — optional remote coding, web research MCP, and speech connectors.

### Full stack with Docker Compose

Requires Docker Compose and OpenSSL. The Compose stack builds and starts MariaDB, two Go API pods (`api-1`, `api-2`), the Nuxt 4 UI (`ui`), and a Caddy reverse proxy on `http://localhost:8080`:

```sh
sh scripts/init-compose-env.sh
docker compose --env-file .env.compose up --build -d
curl http://localhost:8080/readyz
```

To include a local Ollama container, start with:

```sh
docker compose --env-file .env.compose --profile ollama up --build -d
```

Ollama listens on `127.0.0.1:11434` and stores models in a named volume (without requesting a GPU by default). Local secrets are generated into an ignored, user-only `.env.compose` file.

For native API setup (default port `8079`), account creation, TOTP login, and tests, see [local development](docs/DEVELOPMENT.md). Example configs live in [configs/](configs/), and Kubernetes manifests live in [deploy/k8s/](deploy/k8s/).

### Nuxt UI development

```sh
cd ui
npm install
npm run dev
```

## Release & deployment

Container images are defined for `ghcr.io/darlinggoose/lma-api` ([`Dockerfile.api`](Dockerfile.api)) and `ghcr.io/darlinggoose/lma` ([`Dockerfile.ui`](Dockerfile.ui)), alongside the multi-pod [Compose stack](compose.yaml), [Kubernetes manifests](deploy/k8s/), and tag-triggered [release workflow](.github/workflows/release-images.yml). See [deployment guide](docs/DEPLOYMENT.md) for self-hosting instructions.

## Inspiration

This started while building a Japanese translation app, [`jpn-learning`](https://github.com/DarlingGoose/jpn-learning), to use a home GPU from anywhere without sending data to a third-party model provider. The Ollama tunnel built there grew into a general self-hostable tool for connecting local models, MCP tools, and files—and selectively sharing them with friends or other apps. See [third-party reuse notes](docs/THIRD_PARTY.md).

## Documentation

- [User guide](docs/USER_GUIDE.md)
- [Architecture](docs/ARCHITECTURE.md)
- [Local development](docs/DEVELOPMENT.md)
- [Deployment](docs/DEPLOYMENT.md)
- [Connector protocol](docs/CONNECTOR_PROTOCOL.md)
- [Capacity & model residency](docs/CAPACITY_AND_RESIDENCY.md)
- [Headless enrollment](docs/HEADLESS_ENROLLMENT.md)
- [MCP gateway](docs/MCP_GATEWAY.md)
- [External apps integration](docs/EXTERNAL_APPS_INTEGRATION.md)
- [Files threat model](docs/FILES_THREAT_MODEL.md) & [Security review](docs/SECURITY_REVIEW.md)
- [Chat parity](docs/CHAT_PARITY.md) & [Theme parity](docs/THEME_PARITY.md)
- [OpenAPI specification](api/openapi.yaml)
- [Completed task board](completed/) & [Task workflow](tasks/README.md)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md). New LMA source is licensed under [Apache-2.0](LICENSE).
