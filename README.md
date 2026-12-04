# Local Model Anywhere (LMA)

## Goals

- Use a GPU at home from anywhere through an authenticated, outbound connection.
- Keep model inference and local files under the owner's control, with a self-hostable service instead of requiring a third-party model provider.
- Offer optional storage on the user's own device for private chats, memories, and personal instructions.
- Keep chats and memories organized in personal projects and intentionally shared workspaces.
- Let the owner decide which people and apps may use each connected model or tool, and under what limits.
- Make the same service useful from a browser, CLI, and other applications.

## Summary

LMA is an open source service for connecting a local Ollama instance to a remote website. One Go binary runs the API server or acts as an outbound Ollama/MCP connector. The API supports browser sign-in, device approval, revocation, connector presence, model management, MCP registration and calls, and routing across API pods. A Nuxt 4 and Nuxt UI frontend, chat, files, and sharing are being built. The [task board](tasks/README.md) distinguishes completed work from planned features.

## Inspiration

This started while I was working on a Japanese translation app, [`jpn-learning`](https://github.com/DarlingGoose/jpn-learning). I wanted to use my GPU at home while away from the house without sending my data to an outside model provider. The Ollama tunnel built for that app suggested a more general tool: connect my own models to a site I can use from anywhere, then let me choose when to share them with friends or other apps. `jpn-learning` is a design reference; see [third-party reuse notes](docs/THIRD_PARTY.md).

## Build and run locally

### API with Docker Compose

Requires Docker Compose and OpenSSL. These commands build the Go API image and start MariaDB; no published container image is needed:

```sh
sh scripts/init-compose-env.sh
docker compose --env-file .env.compose up --build -d
curl http://localhost:8079/readyz
```

To include a local Ollama container, start with `docker compose --env-file .env.compose --profile ollama up --build -d`. Ollama listens on `127.0.0.1:11434` and uses a named volume for models. The optional container does not request a GPU by default. The API is available only on the host's loopback port 8079. Local secrets are generated into an ignored, user-only `.env.compose` file.

### CLI from source

Requires Go 1.27.4 or newer. With the API running, build the same binary for connector use:

```sh
go build -o ./bin/lma .
./bin/lma version
./bin/lma auth login --server http://localhost:8079
./bin/lma ollama connect
```

Create a local account before `auth login` using the steps in the [development guide](docs/DEVELOPMENT.md). Browser approval saves a connector credential to a private file on the CLI machine. `ollama connect` needs Ollama running locally, either through the Compose profile above or another local installation. Press Ctrl+C to disconnect. The browser chat UI and model-management pages are still pending.

For a native API run, database setup, sign-in, and checks, see [local development](docs/DEVELOPMENT.md). Server settings, CLI profiles, and file policy have separate [example configs](configs/).

## Planned feature stubs

### Web app and chat

_Stub — Nuxt 4 UI, saved chat, activity, model picker, and memory are tracked in [tasks 09–11](tasks/README.md). Queued follow-up messages are tracked in [task 24](tasks/24-chat-follow-up-message-queue.md)._

### Model catalog UI

_Stub — model management APIs are implemented in [completed task 05](completed/05-ollama-model-api.md); the browser experience is tracked in [task 10](tasks/10-nuxt-ui-and-theme.md)._

### MCP tools and local files

_Stub — MCP registration, shared registry, and the local MCP gateway (`lma mcp serve`, see [MCP gateway guide](docs/MCP_GATEWAY.md)) are implemented in [completed tasks 06–08](completed/). Sandboxed local files are tracked in [task 12](tasks/12-sandboxed-files-and-execution.md)._

### Sharing and external apps

_Stub — grants for friends, app consent, limits, and queue priority are tracked in [tasks 13–15](tasks/README.md). Invited sharing of exact chats and memories is tracked separately in [task 22](tasks/22-private-chat-and-memory-sharing.md)._

### Workspaces and projects

_Stub — each account will have a private Default project, with additional personal projects and selected projects in shareable workspaces. Chats and memories will follow project boundaries. See [task 23](tasks/23-workspaces-and-projects.md)._

### Headless GPU connector

_Stub — browser approval from another machine for a Kubernetes or server connector is tracked in [task 20](tasks/20-headless-connector-enrollment.md)._

### Optional local private data

_Stub — a CLI data connector for user-owned chat history, search, memory, and instructions is tracked in [task 21](tasks/21-local-private-data-store.md). Users may choose hosted storage instead. If local mode is selected and its connector is offline, new chat remains only in the current browser session and disappears on refresh; the server does not save it._

### Optional integrations

_Stub — remote coding, web research, and speech are tracked in [tasks 17–19](tasks/README.md)._

## Release plan

The two planned GitHub Container Registry images are `ghcr.io/darlinggoose/lma-api` for Go and `ghcr.io/darlinggoose/lma` for Nuxt. The CLI will also be a downloadable binary. The local [API Dockerfile](Dockerfile.api) and [Compose stack](compose.yaml) are available now; publishing and production deployment are tracked in [task 16](tasks/16-deployment-and-release.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), and [local development](docs/DEVELOPMENT.md). New LMA source is licensed under [Apache-2.0](LICENSE).
