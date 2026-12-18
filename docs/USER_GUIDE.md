# Local Model Anywhere — User Guide

## 1. Install the CLI

Download the archive for your OS/architecture from GitHub Releases and verify `SHA256SUMS`:
- Linux (`amd64`, `arm64`), macOS (`amd64`, `arm64`), Windows (`amd64`, `arm64`).

## 2. Sign In (`lma auth login`)

- **Desktop browser flow**: `lma auth login` (uses `https://lma-api.darlinggoose.com` by default; pass `--server <api-url>` if self-hosting)
- **Headless server / Kubernetes (RFC 8628)**: `lma auth login --device --profile prod` — open the printed URL on any signed-in device and approve the one-time user code.

Device credentials expire after 90 days by default. **Devices & Models → Authenticated CLI Devices** shows the expiry and lets the owner choose a future date (up to ten years ahead), or `0` for no expiry with an explicit warning. No expiry is not recommended because a copied credential remains usable until revoked. Changing the expiry updates server policy immediately for new connections; active tunnels are rechecked within one minute. It does not replace a connector's token. A token that has expired or been revoked must be re-enrolled with `lma auth login` and the connector restarted. A running connector also keeps its token in memory, so signing in again does not hot reload it; restart `lma-connect.service` after re-enrollment. Docker and Kubernetes connector containers likewise need a restart after credential replacement.

## 3. Connect Local Services

- **Ollama models**: `lma connect --ollama` (or `lma ollama connect`)
- **MCP servers & local gateway**: `lma mcp add ...`, `lma connect --mcp`, `lma mcp serve` for local IDE/agent consumption, and `lma plugin auth login <id>` / `lma mcp auth login <id>` for per-user OAuth 2.1 + PKCE logins stored in encrypted hosted or local `lma data` storage (see [`docs/PLUGIN_OAUTH.md`](PLUGIN_OAUTH.md)).
- **Sandboxed local files**: `lma files setup` -> `lma files connect` -> inspect local tamper-evident audit with `lma files audit --verify`.
- **Sandbox code runs**: Approved Go and Python Docker runs show bounded stdout and stderr in a live terminal panel. In Live Canvas, **Run in Sandbox** shows the exact editor buffer and command for a one-run confirmation, then runs it directly without a model turn. Inline source stays temporary unless a direct execute request explicitly sets `save_source: true`; use **Save to Files** in Live Canvas to keep or update a named source file. Generated output artifacts can still be exported to sandboxed storage. The panel does not accept stdin.
- **Private local data store**: `lma data setup --encrypt` -> `lma data connect` (or `lma connect --data`). Back up with `lma data backup` and restore with `lma data restore`. Note that backups created before a retention expiry or manual deletion may still contain older data until you rotate or delete those backup files.

### Start the Linux connector automatically

After signing in and configuring local services, run `lma service install` (or `lma service install --profile <name> --capacity 1`). This installs a systemd **user** service for `lma connect`, enables it at login, and starts it immediately. It uses the same user credentials and connector configuration as an interactive `lma connect`; no token is copied into the service file. The default capacity is 4 concurrent requests; `--capacity` sets the connector limit and re-running install updates and restarts the service. Check it with `systemctl --user status lma-connect.service` and view logs with `journalctl --user -u lma-connect.service`. Run `lma service remove` to stop and remove it.

The user service starts when that user logs in. If it must start at machine boot before login, an administrator can enable lingering for that account with `loginctl enable-linger <username>`. Keep the installed `lma` binary at the same path: the service points to the binary used for installation. Re-run `lma service install` after moving the binary. This option requires Linux with systemd and a working user service manager; it does not install the hosted API or frontend.

`--capacity` limits concurrent requests on the connector, not Linux processes. For interactive use, run `lma connect --capacity 1` (or `lma ollama connect --capacity 1`). Start with **1** for a CPU-only or single-GPU laptop; use **2** for a desktop with enough memory to hold the model and parallel context; increase to **4** only after measuring memory and latency on a workstation. Keep LMA capacity at or below Ollama's `OLLAMA_NUM_PARALLEL`. The per-device queue policy can further lower `max_active`, but cannot exceed the connector's advertised capacity. See [capacity guidance](CAPACITY_AND_RESIDENCY.md).

## 4. Public Overview, Guided Setup, & Dashboard

- **Public Product Overview (`/about`)**: Anonymous visitors landing on `/` are redirected to `/about`, which explains LMA's four pillars (Compute, Context, Capabilities, Trust), architecture (local inference vs. gateway brokering), deployment options, and registration policy without requiring sign-in or connected hardware.
- **Resumable Setup Guide (`/onboarding`)**: Newly created accounts are offered an optional, skippable, account-scoped setup guide persisted via `/v1/user/onboarding`. Existing accounts are never forced through first-run setup after upgrades. You can revisit or explicitly **Restart guide** anytime from the account menu; restarting resets guide progress only and never modifies your actual workspaces, devices, memory, reliability, or tool settings.
- **Authenticated Overview (`/overview`)**: View live connector readiness, permitted model routes, workspaces, pending invitations, memory/storage/reliability status, and recent project conversations — even before connecting a local machine.
- **Default Start Page**: In **Settings → Appearance & Themes**, choose where ordinary sign-in lands: **Chat** (default), **Overview**, or **Last visited page**. Explicit deep links, invitation links, and navigating directly to `/` always preserve their direct destination.
- **Defaults & Security Boundaries**: Long-term memory is opt-in with automatic confirmation off by default. Reliability defaults to **Off** until explicitly changed (with **Fast** recommended as a zero-extra-call starting point); existing auth and security guards remain active in all modes. Selecting optional capabilities (OpenCode, MCP tools, plugins, sandboxed files, external apps) in the guide only bookmarks them as pending tasks and never grants permissions, installs plugins, or accesses local paths.

## 5. Chat, Routing, Sharing, & Retention

### Live widgets and dashboards

- Ask Chat to **show an installed widget** with a specific item, for example “Show my recently watched videos in a live widget” or “Show the details and player for this video.” Chat searches the widgets advertised by your connected, authorized plugins, validates parameters, and displays the selected widget in the conversation. Its controls call the authorized widget runtime without another model turn.
- Ask Chat to **compose a card** when you want text or metrics beside existing widgets, for example “Make a card with my recently watched videos and a short introduction.” Chat can combine trusted card components and installed widget references. It cannot create arbitrary new executable widget code or install a plugin from a chat prompt.
- Open **Installed** (`/widgets`) to browse available plugin widgets. Use **Overview** (`/overview`) to add widgets to the current project's overview, or **My dashboards** (`/dashboards`) to create and open named dashboards. A widget shown in chat remains in that conversation; saving one to a dashboard is a separate placement action. A disconnected or unauthorized plugin may not appear as an addable widget.
- On Overview or a named dashboard, use **Add a widget** to choose an installed definition. Open a tile's management header to change its mode, parameters, device, or dashboard placement. Use **Arrange widgets** to reorder or resize tiles.

- **Model & Connector Routing**: Pin a specific connector/model or select `Auto (best permitted)` for verified-digest capacity fallback. Use **Divided work** for multi-model sequential/parallel roles with provenance.
- **Queued Follow-Ups**: Keep typing while a reply streams to enqueue ordered follow-ups; pause, resume, edit, reorder, or clear at any time.
- **Tool activity**: Open the activity badge on an assistant reply to see each tool's identity, duration, call ID, safe input field names, and a failure category. A short result preview appears when one was already saved with the chat message; larger stored outputs can be opened from the same panel. Activity history does not store raw argument values, credentials, signed URLs, or arbitrary upstream error text. Older conversations may have only the tool name and outcome.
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
