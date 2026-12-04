# 10 — Nuxt 4 app and jpn-learning theme parity

Depends on: 02, 05, 07, 09.

Build the frontend with Nuxt 4 and `@nuxt/ui` v4. Use `jpn-learning/ui/app/app.config.ts`, `ui/app/assets/css/main.css`, `ui/app/types/theme.ts`, and `ui/app/plugins/theme.client.ts` as references for semantic tokens, light/dark behavior, and the user's selectable themes. Keep the theme choices consistent, including `vintage-paper` as the reference default.

## Deliverables

- `ui/` project with `UApp` root, SSR-safe authentication, typed API client, semantic Nuxt UI colors, responsive layout, and persisted theme selection without hydration flash.
- Use the supplied `ui/public/local-model-anywhere.svg` as the primary brand mark, with its PNG counterpart available where SVG is unsuitable. Set `ui/public/favicon.png` (copied from `Teal Globe House Icon.png`) as the site favicon via an explicit `image/png` head link; preserve its transparency and provide an accessible text name wherever the mark appears in the UI.
- Sign-in, onboarding/connect instructions, active devices/models, MCP servers/tools and grants, chat history, chat panel, model/connection picker, status/activity timeline, settings, and clear empty/error/offline states.
- Put a compact connector activity indicator in the top bar, visible on desktop and mobile. Show authorized connections as available, working, at capacity, queued, or offline, with an accessible label and count; opening it shows sanitized per-connector model, active-request count/capacity, the user's own queued work, and the current chat's actual route. Update from live status events, with a stale-state label after disconnect. Shared recipients see only their permitted connection's aggregate state and their own requests, never another user's prompt, task details, local address, or private model inventory.
- Show the user's selected local or hosted data-store mode and its status. If local mode is configured but offline, label new chats as unsaved browser-session-only, explain that refresh or tab close loses them, and never silently switch to hosted persistence. Offer an explicit reviewed choice to save the current session after reconnect.
- Provide workspace and project navigation with the private Default project selected on first use. Show project membership, the project's storage location, and where new shared content will be saved before an invited member contributes.
- Chat search with highlighted snippets, per-turn average tokens/second and usage details, a visible compaction status/event in the chat timeline, a **Compact now** control with checkpoint preview, and opt-in agentmemory settings for reviewing, searching, and forgetting memories. Show when automatic or manual compaction starts, completes, or fails; opening the event shows its trigger, time, checkpoint revision, retained-turn count, and token impact without implying that the original transcript was deleted.
- A **Custom instructions** settings page for global background, tone/style, and other guidance, plus a per-chat override/disable control and a concise preview of the effective user instructions before sending.
- Self-service chat and memory retention settings, single and bulk deletion with clear scope and status, and a folder-based browser for files exposed by the user's CLI connector.
- Render user and assistant messages as sanitized Markdown, including headings, lists, links, tables, blockquotes, and fenced code blocks with copy controls. Keep streaming output readable while Markdown is incomplete and render the final message consistently after refresh. Treat raw HTML, unsafe links, and model-supplied markup as untrusted.
- Show attached file cards directly in chat with name, type, size, connector, and authorization state. Preview permitted images and bounded text/Markdown inline; support PDF preview only when a bounded safe renderer is available, otherwise show metadata and download. Allow open/download/attach actions through existing file permissions, with clear offline and revoked-access states. Do not fetch a preview until the user opens it.
- Navigation and account context that can later show owner shares, incoming shared connectors, and an Apps section; the actual sharing and app consent flows are tasks 13 and 14.
- Stream rendering for text and truthful activity events; accessible stop button, focus management, keyboard use, and mobile layouts.
- Keep the chat composer usable during a response and show editable pending follow-up messages in order. Task 24 supplies sequential dispatch, pause/resume, failure states, and durable or browser-session storage behavior.
- Theme parity inventory and component-level visual checks for each copied theme in light/dark modes where applicable.

## Acceptance

- `npm run typecheck` and `npm run build` pass; desktop and mobile manual flows complete sign-in, connect, select model, chat, call approved tool, cancel, and change theme.
- Theme tokens are semantic and the selected theme survives refresh without flash.
- The browser tab requests `/favicon.png` and displays the supplied teal globe house icon; the UI uses the supplied brand mark without distorting its aspect ratio.
- Screen reader labels and keyboard focus work for the chat composer, tool approvals, selectors, and connection status.
- The top-bar activity indicator announces busy/queued/offline changes accessibly and matches the connector list after reload; no private work details leak to shared recipients.
- Streaming and persisted Markdown produce equivalent readable content; unsafe HTML or script URLs do not execute. An allowed image or text attachment previews in chat, while a revoked file grant or offline connector shows a safe placeholder.
- A compaction event is visible during the turn and after refresh, with a failed state when applicable. The user can inspect the checkpoint and still read the original messages.

## Completion

Completed 2026-12-04.

### Implementation references
- `ui/package.json`, `ui/nuxt.config.ts`, `ui/tsconfig.json`, `ui/app/app.config.ts`, `ui/app/app.vue`: Scaffolded Nuxt 4 + `@nuxt/ui` v4 app wrapped in `UApp`, with explicit `<link rel="icon" type="image/png" href="/favicon.png">`, inline no-flash theme bootstrap script defaulting to `vintage-paper`, and semantic Nuxt UI token configuration.
- `ui/app/types/theme.ts`, `ui/app/assets/css/main.css`, `ui/app/plugins/theme.client.ts`, `ui/app/composables/useTheme.ts`, `docs/THEME_PARITY.md`: Implemented original Apache-2.0 semantic CSS and state management for all 16 themes (`vintage-paper` default) with strict light/dark isolation and zero hydration flash.
- `ui/app/types/api.ts`, `ui/app/composables/useApi.ts`, `ui/app/composables/useAuth.ts`, `ui/app/middleware/auth.global.ts`, `ui/app/composables/useConnectors.ts`, `ui/app/composables/useWorkspaceContext.ts`: Built SSR-safe cookie-authenticated typed API client, SSE parser, live `/v1/connectors/events` subscription with stale-state detection, and workspace/project + storage-mode context defaulting to the personal `Default` project.
- `ui/app/components/`:
  - `BrandMark.vue`: Renders `/local-model-anywhere.svg` (or PNG fallback) with preserved aspect ratio and accessible text name.
  - `ConnectorActivityIndicator.vue`: Compact desktop/mobile top-bar indicator with `aria-live="polite"` announcements, `Stale` disconnect badge, sanitized per-connector capacity/model/queued view, and active chat route display.
  - `StorageModeBanner.vue`: Displays local vs hosted storage status, explicit unsaved browser-session-only warning when local storage is offline, reviewed post-reconnect save action, and shared-project contributor storage notice.
  - `MarkdownRenderer.vue` & `ui/app/utils/markdown.ts`: Sanitized isomorphic Markdown renderer blocking raw HTML and unsafe URLs (`javascript:`, `data:`), normalizing incomplete streaming fences, and providing copyable fenced code blocks.
  - `AttachmentCard.vue`: Lazy on-click preview for permitted images and bounded text/Markdown, metadata-only download for PDFs, and safe placeholders for revoked or offline connectors.
  - `CompactionEventCard.vue`, `ActivityTimeline.vue`, `ChatComposer.vue`, `WorkspaceProjectSwitcher.vue`: Visible running/completed/failed compaction events with expandable checkpoint inspection, truthful live activity timeline, editable pending follow-up queue while streaming, and workspace/project switcher.
- `ui/app/layouts/default.vue`, `ui/app/layouts/auth.vue`, `ui/app/pages/`:
  - `login.vue`: Sign-in, registration, and TOTP challenge flow with theme selector.
  - `index.vue`: Responsive chat workspace with search + highlighted snippets, connector/model picker, MCP tool allowlist, per-chat custom instruction override/disable + effective preview, **Compact now** preview/apply modal, Markdown + attachment cards, truthful tok/s metrics, stop/cancel, offline unsaved mode, and editable pending follow-ups.
  - `devices.vue`, `mcp.vue`, `files.vue`, `workspaces.vue`, `settings.vue`: CLI onboarding & model pull preflight/management, MCP server/tool policies & grants/audit, folder-based connector file browser, workspace/project & invitation management, and tabbed settings (16-theme picker, global Custom Instructions, opt-in Memory review/search/forget, Storage & Retention + bulk purge, and Sharing/Apps context prepared for Tasks 13–14).

### Verification
- `cd ui && npm run typecheck` — passed.
- `cd ui && npm run build` — passed (client, server, and Nitro bundles built cleanly).
- `cd ui && node tests/verify-themes.mjs` — passed (all 16 themes, `vintage-paper` default, and `/favicon.png` head link verified).
- Markdown sanitization & streaming verification (`node -e` against `ui/app/utils/markdown.ts`) — passed (raw HTML escaped, `javascript:` links blocked, incomplete streaming code fences normalized, copyable code blocks emitted).
- `go test -count=1 ./... && go vet ./... && sh scripts/check-license.sh` — passed across all 12 Go packages.
