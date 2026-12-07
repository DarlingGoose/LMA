# Local Model Anywhere — User Guide

## 1. Install the CLI

Download the archive for your OS/architecture from GitHub Releases and verify `SHA256SUMS`:
- Linux (`amd64`, `arm64`), macOS (`amd64`, `arm64`), Windows (`amd64`, `arm64`).

## 2. Sign In (`lma auth login`)

- **Desktop browser flow**: `lma auth login` (uses `https://lma-api.darlinggoose.com` by default; pass `--server <api-url>` if self-hosting)
- **Headless server / Kubernetes (RFC 8628)**: `lma auth login --device --profile prod` — open the printed URL on any signed-in device and approve the one-time user code.

## 3. Connect Local Services

- **Ollama models**: `lma connect --ollama` (or `lma ollama connect`)
- **MCP servers & local gateway**: `lma mcp add ...`, `lma connect --mcp`, `lma mcp serve` for local IDE/agent consumption, and `lma plugin auth login <id>` / `lma mcp auth login <id>` for per-user OAuth 2.1 + PKCE logins stored in encrypted hosted or local `lma data` storage (see [`docs/PLUGIN_OAUTH.md`](PLUGIN_OAUTH.md)).
- **Sandboxed local files**: `lma files setup` -> `lma files connect` -> inspect local tamper-evident audit with `lma files audit --verify`.
- **Private local data store**: `lma data setup --encrypt` -> `lma data connect` (or `lma connect --data`). Back up with `lma data backup` and restore with `lma data restore`. Note that backups created before a retention expiry or manual deletion may still contain older data until you rotate or delete those backup files.

## 4. Public Overview, Guided Setup, & Dashboard

- **Public Product Overview (`/about`)**: Anonymous visitors landing on `/` are redirected to `/about`, which explains LMA's four pillars (Compute, Context, Capabilities, Trust), architecture (local inference vs. gateway brokering), deployment options, and registration policy without requiring sign-in or connected hardware.
- **Resumable Setup Guide (`/onboarding`)**: Newly created accounts are offered an optional, skippable, account-scoped setup guide persisted via `/v1/user/onboarding`. Existing accounts are never forced through first-run setup after upgrades. You can revisit or explicitly **Restart guide** anytime from the account menu; restarting resets guide progress only and never modifies your actual workspaces, devices, memory, reliability, or tool settings.
- **Authenticated Overview (`/overview`)**: View live connector readiness, permitted model routes, workspaces, pending invitations, memory/storage/reliability status, and recent project conversations — even before connecting a local machine.
- **Default Start Page**: In **Settings → Appearance & Themes**, choose where ordinary sign-in lands: **Chat** (default), **Overview**, or **Last visited page**. Explicit deep links, invitation links, and navigating directly to `/` always preserve their direct destination.
- **Defaults & Security Boundaries**: Long-term memory is opt-in with automatic confirmation off by default. Reliability defaults to **Off** until explicitly changed (with **Fast** recommended as a zero-extra-call starting point); existing auth and security guards remain active in all modes. Selecting optional capabilities (OpenCode, MCP tools, plugins, sandboxed files, external apps) in the guide only bookmarks them as pending tasks and never grants permissions, installs plugins, or accesses local paths.

## 5. Chat, Routing, Sharing, & Retention

- **Model & Connector Routing**: Pin a specific connector/model or select `Auto (best permitted)` for verified-digest capacity fallback. Use **Divided work** for multi-model sequential/parallel roles with provenance.
- **Queued Follow-Ups**: Keep typing while a reply streams to enqueue ordered follow-ups; pause, resume, edit, reorder, or clear at any time.
- **Sharing**: Share selected connector capabilities in **Settings → Sharing & Apps**, or share exact conversations/memories (hosted or local live view).
- **External Apps**: Register and authorize OAuth + PKCE apps (such as `jpn-learning`) with per-app model allowlists, daily runtime budgets, and independent custom-instruction visibility.
- **Retention & Deletion**: Configure separate chat and memory retention periods and run bulk purges in **Settings → Storage & Retention**.

## 6. Supported CLI / API Version Matrix

| Component | Protocol / Schema Version | Compatibility |
| --- | --- | --- |
| Connector Tunnel Protocol | `v1` (`StreamModel` `0x01` .. `StreamData` `0x07`) | Forward-negotiated via `supported_versions` |
| MCP Protocol | `2025-03-26` (accepts `2024-11-05`) | Stdio & loopback Streamable HTTP |
| `files.yaml` / `data.yaml` | `version: 1` | Strict schema validation (`KnownFields`) |
| HTTP API | `/v1/*` (`api/openapi.yaml`) | Cookie browser auth + `lma_app_*` external OAuth |
