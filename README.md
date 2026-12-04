# Local Model Anywhere (LMA)

Local Model Anywhere (LMA) is an open source, self-hostable service and Nuxt 4 web app for using remote Ollama models, MCP tools, and sandboxed local files through one authenticated Go CLI. The same `lma` binary runs the API server (`lma serve`) and acts as the outbound local connector on your machines.

## Goals

- Use a GPU at home from anywhere through an authenticated, outbound connection—no inbound port forwarding required.
- Keep model inference, MCP tools, and local files under the owner's control instead of requiring a third-party model provider.
- Offer optional storage on the user's own device for private chats, memories, search indexes, and personal instructions.
- Organize chats and memories in personal projects and intentionally shared workspaces.
- Let the owner decide which people and apps may use each connected model or tool, and under what limits.
- Make the same service useful from a browser, CLI, and external applications.

## What's implemented

Core server, CLI, and web UI functionality is implemented across [completed tasks 00–12, 21, and 23](completed/):

- **Web app & chat** — Nuxt 4 + Nuxt UI v4 app with theme parity, streaming SSE chat, live operational activity timeline, completed-turn generation speed (`tok/s`) and rolling averages, stop/cancel, automatic and manual context compaction, full-text chat search, global and per-chat custom instructions, opt-in memory, and per-user retention/deletion controls.
- **Replicated connector hub & routing** — Multi-pod Go API server with outbound WebSocket tunnels, presence and ownership across pods, Auto vs. pinned connector routing with verified model digest/capability checks, pre-output fallback, and optional sequential/parallel Divided Work mode.
- **Ollama model management** — Connector discovery, model catalog UI and APIs, loaded-model visibility, and model pull/delete operations.
- **MCP tools & local gateway** — Local MCP server registration (`lma mcp connect`), shared tool registry, per-chat tool allowlists, and a local MCP gateway (`lma mcp serve`; see [MCP gateway guide](docs/MCP_GATEWAY.md)).
- **Workspaces & projects** — Personal workspace with a Default project, additional personal projects, and shareable workspaces with project-scoped chats, memories, instructions, and explicit storage location visibility.
- **Optional local private data store** — Run `lma data connect` to keep chat history, search, memory, and instructions on your own device instead of the hosted database. When local mode is selected and its connector is offline, new chats stay strictly in the current browser session (visibly labeled unsaved) and are never persisted server-side.
- **Sandboxed local files** — Configure one approved local directory with `lma files setup` and `lma files connect`, enforcing type, quota, and operation policies with inline chat attachments/previews, a protected local audit log, and opt-in isolated execution (see [files threat model](docs/FILES_THREAT_MODEL.md)).

## Build and run locally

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

### CLI from source

Requires Go 1.27.4 or newer. With the API running, build the binary and connect your machine:

```sh
go build -o ./bin/lma .
./bin/lma version
./bin/lma auth login --server http://localhost:8080
./bin/lma ollama connect
```

Additional connector subcommands available on the same binary:

- `./bin/lma mcp connect` / `./bin/lma mcp serve` — expose local MCP servers or connect a local MCP client to remote tools.
- `./bin/lma data connect` — run a personal local data store connector.
- `./bin/lma files setup` / `./bin/lma files connect` — configure and expose a sandboxed local directory.
- `./bin/lma connect` — multiplex connectors in one process.

For native API setup (default port `8079`), account creation, TOTP login, and tests, see [local development](docs/DEVELOPMENT.md). Example configs live in [configs/](configs/).

### Nuxt UI development

```sh
cd ui
npm install
npm run dev
```

## Open roadmap

Remaining work is tracked in [`tasks/`](tasks/README.md):

| Task | Scope |
| --- | --- |
| [24 — Chat follow-up queue & background turns](tasks/24-chat-follow-up-message-queue.md) | Queue follow-up messages during streaming, per-conversation UI state isolation, detached server-side turn continuation, and cross-pod live reattach |
| [13 — Connector sharing](tasks/13-connector-sharing.md) | Invite friends to use selected models, tools, or files with time windows, lifespan, and daily runtime limits |
| [14 — External apps & OAuth](tasks/14-external-apps-and-oauth.md) | Delegated app consent and scoped external inference/tool API |
| [15 — Capacity queue & model residency](tasks/15-capacity-queue-and-model-residency.md) | Bounded cross-pod connector queue, owner priorities, fairness, and loaded-model recommendations |
| [22 — Private chat & memory sharing](tasks/22-private-chat-and-memory-sharing.md) | Invite another account to view exact chats or use selected memories as context |
| [20 — Headless connector enrollment](tasks/20-headless-connector-enrollment.md) | Device-code browser approval from another machine for Kubernetes or headless GPU hosts |
| [16 — Deployment & release](tasks/16-deployment-and-release.md) | Production Kubernetes/Helm packaging, two-pod validation, and GHCR release automation |
| [17–19 — Optional integrations](tasks/README.md#order) | [OpenCode remote coding](tasks/17-opencode-remote-coding-workspace.md), [opt-in web search MCP](tasks/18-opt-in-web-search-mcp.md), and [optional speech & media](tasks/19-optional-speech-and-media.md) |

## Release plan

Planned GitHub Container Registry images are `ghcr.io/darlinggoose/lma-api` (Go API) and `ghcr.io/darlinggoose/lma` (Nuxt UI), alongside downloadable CLI binaries. Both Dockerfiles ([`Dockerfile.api`](Dockerfile.api), [`Dockerfile.ui`](Dockerfile.ui)) and the local multi-pod [Compose stack](compose.yaml) are in place; image publishing and production deployment are tracked in [task 16](tasks/16-deployment-and-release.md).

## Inspiration

This started while building a Japanese translation app, [`jpn-learning`](https://github.com/DarlingGoose/jpn-learning), to use a home GPU from anywhere without sending data to a third-party model provider. The Ollama tunnel built there grew into a general self-hostable tool for connecting local models, MCP tools, and files—and selectively sharing them with friends or other apps. See [third-party reuse notes](docs/THIRD_PARTY.md).

## Documentation

- [Architecture](docs/ARCHITECTURE.md)
- [Local development](docs/DEVELOPMENT.md)
- [Connector protocol](docs/CONNECTOR_PROTOCOL.md)
- [MCP gateway](docs/MCP_GATEWAY.md)
- [Files threat model](docs/FILES_THREAT_MODEL.md)
- [Chat parity](docs/CHAT_PARITY.md) & [Theme parity](docs/THEME_PARITY.md)
- [OpenAPI specification](api/openapi.yaml)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md). New LMA source is licensed under [Apache-2.0](LICENSE).
