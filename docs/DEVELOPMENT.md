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

The Compose stack builds the Go API and Nuxt UI images and runs them with MariaDB. An optional Ollama service is available for local connector testing. Docker Compose and OpenSSL are required.

```sh
sh scripts/init-compose-env.sh
docker compose --env-file .env.compose up --build -d
curl http://localhost:8080/readyz
```

To start Ollama too, use `docker compose --env-file .env.compose --profile ollama up --build -d`. Its API is bound to `127.0.0.1:11434`; run the `lma` connector on the host against that address after browser sign-in. Models and database data live in named volumes. This optional Ollama container does not request a GPU by default; GPU-enabled deployment is part of the Kubernetes/release work.

The Compose proxy is bound to loopback port 8080 by default; set `LMA_HTTP_PORT` to choose another local port. `.env.compose` is generated with mode 0600 and ignored by Git. The Compose database init file grants the local user access to the RBAC and OAuth databases created on first boot. It runs only when the database volume is initialized. To stop the stack, run `docker compose --env-file .env.compose down`; adding `--volumes` also deletes local database and model data.

To check the current UI in Chrome with an isolated, temporary admin account, run `sh scripts/check-local-ui.sh`. The script creates a separate Compose project with random credentials, closes registration, signs in through Playwright, and saves desktop and mobile screenshots in a printed `/tmp/lma-visual-*` directory. It removes only that temporary project's containers and database afterward. Set `LMA_VISUAL_PORT` if port 18080 is occupied, and `LMA_TEST_CHROME` if Chrome is installed elsewhere. Run `npm ci` in `ui/` first if its dependencies are absent.

Build and run the connector from another terminal after creating an account:

```sh
go build -o ./bin/lma .
./bin/lma auth login --server http://localhost:8080
./bin/lma ollama status
./bin/lma ollama connect
```

`ollama connect` uses `http://127.0.0.1:11434` by default. It makes an outbound tunnel to the API; it does not expose an inbound connector port. The current `auth login --no-browser` still needs a callback on this machine, so headless Kubernetes enrollment is tracked separately in task 20.

### Strata as the local model server

Start a model with `strata launch`, then run `lma connect --strata` using an authenticated LMA profile. The connector reads Strata at `http://127.0.0.1:8080` by default; use `--strata-url` if its port differs. Non-loopback URLs require `--allow-remote-strata`. If Strata has an API key, set `LMA_STRATA_API_KEY` in the connector process environment. LMA keeps this key on the local connector and sends it only to the configured Strata server. Each LMA connector uses one model server, so start a separate connector with its own device credential for Ollama if you want both available at the same time.

Strata's loaded model appears in LMA's model picker and supports streamed chat, reasoning, and tool calls. Install, switch, and unload Strata models with `strata launch`; LMA's Ollama pull/delete/unload controls are hidden for Strata connectors. Strata's configured context size is advertised to LMA, but changes to the engine context still happen in Strata. If the Compose proxy and Strata run on the same host, give LMA a different `LMA_HTTP_PORT` and matching `LMA_PUBLIC_URL` because both default to port 8080.

The release task adds multi-pod Compose/Kubernetes validation and publishes the API and frontend images to GHCR.
