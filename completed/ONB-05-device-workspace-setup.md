# ONB-05 — Device and workspace onboarding

Priority: P1 · Dependencies: ONB-04

## Objective

Help people reach their first usable model and understand personal/shared workspaces without requiring either device configuration or a new workspace.

## Device step

Build `DeviceStep.vue` using `useConnectors`, existing device page and documentation. Explain LMA CLI vs Ollama vs LMA gateway. Let users select desktop/laptop, headless server/Kubernetes, already connected, or configure later. Include official Releases and checksum instructions; do not invent package-manager commands or download URLs. Explain that Ollama must be running and a model installed; link to the existing Ollama guide for model installation.

Desktop commands:

```sh
lma auth login
lma connect --ollama
```

Headless:

```sh
lma auth login --device
lma connect --ollama
```

For self-hosting include the correct `--server <api-url>` argument for login using current CLI docs and configured API origin; never assume UI and API URLs are interchangeable. Explain browser approval and headless code approval. If documenting profiles, consistently use the chosen profile for all relevant commands, verified against CLI help. Copy individual commands, provide device setup guide and external docs links. No tokens/passwords shown or stored.

- Show live readiness via existing connector API/events: checking, no devices, connected but no models, model ready, offline, busy/queued and status unavailable. Require authorized usable model capability rather than generic connector count. Shared models should appear where permitted and distinguish owned/shared; do not require a personal device if a shared model is sufficient.
- Show connector/device name, permitted model list/count and status; no private details from unauthorized scopes. Offer Refresh and Devices link. Don't auto-advance the step or finish based on an SSE event. Poll only if needed; avoid duplicate event streams. Device state is live, not inferred from onboarding progress.
- Optional test action may perform a clearly labeled user-initiated test prompt with known model/route; do not send inference silently or store unnecessary conversation data. If no safe existing test endpoint, omit test and link to Chat.
- Continue/Skip is available while disconnected. Selected setup intent becomes a pending checklist item, not a claim that a connector exists.

## Workspace step

Build `WorkspaceStep.vue` using `useWorkspaceContext` and existing workspace APIs/page. Explain the hierarchy: personal or shared workspace → projects → conversations and scoped context. Show actual existing personal/default project and any eligible shared workspaces; use server-returned permissions. Default to existing personal workspace rather than creating duplicates.

- Options: use existing workspace/project, create a named personal project, optionally create a named shared workspace/project via existing flow, or defer. Clarify sharing is not implied by a shared workspace: membership and resource grants follow existing policies. Invite management remains explicit and optional.
- Use existing create/select APIs and storage constraints; no fabricated routes. Validate names, permissions and local storage availability. Handle duplicate submissions and partial creation: retain successful IDs and retry only failed operations, or deep-link to existing form instead of recreating workflows.
- Preserve pending invitations and their dedicated acceptance flow. Do not accept invitations automatically, add collaborators, expose a model, or change project storage because the user chose a tour option.
- Explain active workspace/project and how the switcher works. Reuse existing `WorkspaceProjectSwitcher` where appropriate. If no project can be loaded, show retry and skip rather than assuming a default exists.

## Acceptance criteria

- [ ] A desktop or headless user can follow verified CLI instructions and see live readiness.
- [ ] No device, offline device, no model, MCP-only connector, shared permitted model, at-capacity and failed status request display correctly.
- [ ] Device-free users can finish onboarding; no automatic inference or device authorization is triggered.
- [ ] Existing workspace/project is reused by default; explicit creation works without duplicates or unintended sharing.
- [ ] Workspace invitations, permissions and storage boundaries are preserved.
- [ ] All actions are available on mobile, and setup can be continued later from Overview.

## Tests

Mock connector snapshots, stale cache, delayed events, permissions and offline transitions; test copy commands and self-host URL handling. Test workspace load failure, existing default, new project/shared workspace, partial failure, retry, duplicate click, forbidden operations and deferred setup. Validate CLI examples against current docs/help.

## Completion — 2026-12-07

- Created `ui/app/components/onboarding/DeviceStep.vue` with desktop, headless (`--device`), already-connected, and configure-later modes, optional `--server <api-url>` self-hosting flag, verified CLI commands (`lma auth login`, `lma connect --ollama`), GitHub Releases & `SHA256SUMS` references, copy-with-error feedback, and live readiness display distinguishing owned vs shared models, non-model connectors, offline/busy/unreachable states without auto-advancing on SSE.
- Created `ui/app/components/onboarding/WorkspaceStep.vue` reusing `useWorkspaceContext` and existing `/v1/workspaces` + `/v1/workspaces/{id}/projects` endpoints, defaulting to existing personal workspace/project, displaying pending invitations without auto-accepting them, and tracking created workspace/project IDs to prevent duplicates on partial-failure retry.
- Verification: `node --test tests/connectors.test.ts`, `npm run typecheck`, and `npm run build` passed.
