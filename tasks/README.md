# LMA task board

LMA (Local Model Anywhere) is an open source, self-hostable service and Nuxt 4 app for using remote Ollama models and MCP tools through one authenticated CLI. The Go binary is both the server (`lma serve`) and the user's local connector (`lma ...`).

## Workflow

- Files in `tasks/` are open work. Each task has an ID, dependencies, deliverables, and acceptance criteria.
- Work in numeric order where dependencies require it. Tasks without a dependency can proceed independently.
- When a task's acceptance criteria pass, move its file unchanged to `completed/` and append a short `Completion` section with commit or file references and verification commands/results. Do not mark work complete only because code was written.
- Keep follow-up work as a new task in `tasks/`; do not hide unfinished criteria in a completed file.

## Product contract

- A signed-in user can run `lma auth login --server <url>` and `lma ollama connect`, then select one of that user's connected devices and models in the browser and chat with it.
- A headless GPU connector can request a short device code, receive browser approval from another machine, and keep its connector-scoped credential in a dedicated private volume or operator-managed Secret. Kubernetes ServiceAccount identity does not grant LMA account access.
- The same CLI can optionally run a personal data connector so chats, search, memory, instructions, and attachment references are stored on the user's device. The user chooses local or hosted persistence. If local mode is selected and its connector goes offline, saved data is unavailable and new chat exists only in the current browser session, without server persistence or automatic backfill.
- Each account has a private personal workspace and Default project. Additional projects group chats and memories; selected projects in a shared workspace can be offered to invited members. Each project has one explicit local or hosted storage location, visible to contributors.
- The same CLI can register local MCP servers with `lma mcp connect` and expose authorized remote tools to local MCP clients through `lma mcp serve`. One `lma connect` process may multiplex Ollama and MCP services after both paths work separately.
- `lma files setup` writes a validated `files.yaml` in the user's config directory (Linux default `~/.config/lma/files.yaml`), and `lma files connect` loads it or an overridden `--config` path. The connector exposes one selected local directory with strict type, quota, and operation policy. Chat uploads and AI file reads stay within that grant; execution is disabled unless an isolated container runner and per-run approval are configured. The CLI keeps a protected local audit log.
- The server supports more than one API pod. A request landing on any pod reaches the pod owning the selected connector; presence, ownership, and revocation are shared.
- Sessions, tokens, model access, tool discovery, and tool calls are scoped to the authenticated user or an explicitly granted workspace. A connected device or tool is never public by default.
- An owner can invite a friend to use selected capabilities of one connected client. The friend signs in with their own account, and the owner's grant controls models, tools, files, limits, expiry, and whether that friend may use the share through an external app.
- An owner can separately invite another account to view exact chats or memories, and explicitly allow selected memories as context for that person's chats. Sharing a connector never shares private data; local-mode content remains on the owner's online device.
- The owner can set each friend's or app's allowed hours, grant lifespan, active minutes per day, model list, and queue priority. The connector has a shared bounded queue across API pods; loaded permitted models are recommended to reduce switching, while explicit model choices remain exact.
- The top bar shows whether permitted GPU/CLI connectors are working, at capacity, queued, or offline. With a selected model and Auto connector routing, a new turn can use another permitted device with the same verified model when that is quicker; a pinned connector never changes silently.
- The Apps section lets each user approve a registered third-party app for selected LMA capabilities. An app such as `jpn-learning` calls LMA's API with its own delegated token; it never receives the CLI's device token or connects directly to a private tunnel.
- Chat has saved and searchable conversations in the user's selected data store, streaming text and activity, completed-turn generation speed, model and connection selection, tools, stop/cancel, automatic and manual context compaction, opt-in DarlingGoose agentmemory recall, and configurable routing among connections.
- A chat can queue multiple follow-up messages while the assistant is responding. They dispatch one per completed assistant reply; pending items can be edited, reordered, removed, or paused before sending.
- Each user can set global custom instructions for background and tone, then override or disable them for an individual chat. Shared connectors use the current caller's instructions, never the connector owner's private profile.
- Each user can delete their own chats and memories and choose separate retention periods for both in their selected local or hosted data store. The website can browse and preview only the files exposed by the user's approved CLI directory.
- An optional OpenCode integration can connect one explicitly chosen Git repository to a coding workspace in the website. Each command needs a single-use owner approval and runs inside an isolated container; ordinary file or model grants do not imply coding access.
- An optional web research MCP server can be enabled per connector. The owner chooses direct page retrieval or a configured local FlareSolverr instance, plus a separate search source, allowed sites, and tool grants.
- Optional local speech providers can supply chat transcription and spoken replies through the CLI with separate grants. Model capability labels are provisional before download and verified against the installed model afterward; future image output has a distinct capability from vision input.

## Reference map

Source of reusable patterns: `/home/n9s/go/src/github.com/DarlingGoose/jpn-learning` (read-only reference; do not depend on its `internal/` packages or copy its whole app).

| Concern | Reference |
| --- | --- |
| CLI, browser PKCE, device token | `cmd/isshoben-ollama/main.go`, `pkg/ollamatunnel/auth.go` |
| Tunnel protocol, agent, hub, persistence | `pkg/ollamatunnel/{protocol,agent,hub,store}.go` |
| Tunnel HTTP endpoints and peer proxy | `pkg/handlers/ollamatunnelhandler/handler.go` |
| mserve, credentials, RBAC wiring | `cmd/serve.go`, `internal/platform/authz/` |
| AI connections, agent priority and fallback | `pkg/aiconnection/`, `internal/platform/platformdb/migrations/0021_ai_agent_priority_fallback.sql` |
| Chat storage, streaming, tools, memory | `pkg/chat/`, `pkg/handlers/chathandler/`, `ui/composables/useChatSession.ts`, `ui/app/components/ChatTurnActivity.vue` |
| Nuxt UI theme | `ui/app/app.config.ts`, `ui/app/assets/css/main.css`, `ui/app/types/theme.ts`, `ui/app/plugins/theme.client.ts` |

## Order

1. **Foundation:** 00, 01, 02.
2. **Ollama path:** 03, 04, 05.
3. **MCP path:** 06, 07, 08.
4. **Workspaces and projects:** 23.
5. **Local private data store:** 21.
6. **Experience:** 09, 10, 11, 24.
7. **Sandboxed local files:** 12.
8. **Sharing and integrations:** 13, 14, 22.
9. **Capacity and scheduling:** 15.
10. **Headless connector enrollment:** 20.
11. **Release:** 16.
12. **Optional remote coding:** 17.
13. **Optional web research MCP:** 18.
14. **Optional speech and future media:** 19.

Tasks 00–24 are in `completed/`. Follow-up work can be added as new task files in `tasks/`. The Apache-2.0 project license is present; the DarlingGoose upstream license gaps recorded in `docs/THIRD_PARTY.md` remain release gates.
