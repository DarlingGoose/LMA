# Local development

## Supported platform plan

The API and CLI target Linux, macOS, and Windows on amd64 and arm64. The API deployment target is Linux containers. The Nuxt UI targets current desktop and mobile browsers. Task 04 added cross-platform CLI build automation; the local Compose stack builds a Linux API image.

## Local API and browser sign-in

Install Go 1.27.4 or newer and create an empty MySQL or MariaDB database named `lma`. Grant the development database user permission to create the `lma_rbac` and `lma_oauth` databases. Then run:

```sh
export LMA_DB_DSN='lma_user:password@tcp(127.0.0.1:3306)/lma'
export LMA_SESSION_SECRET="$(openssl rand -hex 32)"
go run . serve --public-url http://localhost:8079
```

In another terminal, request `http://localhost:8079/healthz` and `/readyz`. The API routes live at the root in local development; a production reverse proxy should publish them under `/api` and strip that prefix before forwarding to the Go server. Published mserve v0.0.43 binds on all interfaces even when the public URL is localhost, so keep the development port off untrusted networks until task 02 replaces that listener behavior.

Create a test account through the credentials registration endpoint:

```sh
curl -X POST http://localhost:8079/user/register \
  -H 'Origin: http://localhost:8079' \
  -H 'Content-Type: application/json' \
  -d '{"username":"localtest","password":"replace-with-a-strong-password"}'
go run . auth login --server http://localhost:8079
```

Open the printed authorization URL if a browser did not open automatically. Sign in on the page, approve the device, and return to the CLI. `go run . auth status` shows the selected profile without its token. `go run . auth logout` revokes the server token and removes the local credential. Credentials are saved only after successful browser approval and PKCE exchange in the OS config directory (`~/.config/lma/credentials.json` on a typical Linux installation), with `0600` permissions. The server URL is stored in `config.yaml` and can be changed with `auth login --server` for a self-hosted site.

The temporary browser sign-in page supports both password login and durable MySQL-backed TOTP verification across API pods. Session cookies use a deterministic rotating key ring derived from `LMA_SESSION_SECRET`. Operational metrics are exposed at `/metrics`, OpenAPI docs at `/openapi/v2.yaml`, and RBAC-protected platform audit events at `/v1/audit`. Use `go test ./...`, `go vet ./...`, and `sh scripts/check-license.sh` for checks (the live MariaDB multi-pod integration test runs automatically when `mariadbd` is installed and `-short` is not set).

## Local Docker Compose

The current Compose stack builds the Go API image and runs it with MariaDB. The Nuxt app is still planned in task 10. An optional Ollama service is available for local connector testing. Docker Compose and OpenSSL are required.

```sh
sh scripts/init-compose-env.sh
docker compose --env-file .env.compose up --build -d
curl http://localhost:8079/readyz
```

To start Ollama too, use `docker compose --env-file .env.compose --profile ollama up --build -d`. Its API is bound to `127.0.0.1:11434`; run the `lma` connector on the host against that address after browser sign-in. Models and database data live in named volumes. This optional Ollama container does not request a GPU by default; GPU-enabled deployment is part of the Kubernetes/release work.

The API is bound to the host's loopback port 8079. `.env.compose` is generated with mode 0600 and ignored by Git. The Compose database init file grants the local user access to the RBAC and OAuth databases created on first boot. It runs only when the database volume is initialized. To stop the stack, run `docker compose --env-file .env.compose down`; adding `--volumes` also deletes local database and model data.

Build and run the connector from another terminal after creating the test account above:

```sh
go build -o ./bin/lma .
./bin/lma auth login --server http://localhost:8079
./bin/lma ollama status
./bin/lma ollama connect
```

`ollama connect` uses `http://127.0.0.1:11434` by default. It makes an outbound tunnel to the API; it does not expose an inbound connector port. The current `auth login --no-browser` still needs a callback on this machine, so headless Kubernetes enrollment is tracked separately in task 20.

Future tasks add a fixture MCP stdio server and the Nuxt 4 app. The release task adds multi-pod Compose/Kubernetes validation and publishes the API and frontend images to GHCR.
