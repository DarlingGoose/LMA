# ONB-06 — Configure storage, agent memory, reliability and optional tools

Priority: P1 · Dependencies: ONB-04, ONB-05

## Objective

Introduce powerful optional capabilities in understandable terms and let users choose which ones to configure. Reuse existing settings and security policies rather than building a parallel configuration layer.

## Storage and memory step

Build `MemoryStorageStep.vue`. Load existing project storage and user/project memory settings (inspect `settings.vue`, `useWorkspaceContext.ts`, `api/openapi.yaml`). Display actual scope and effective values. Explain hosted project data on the LMA server vs local data on a configured connector. Local inference does not imply local-only storage or that requests never traverse the gateway.

- Keep the current project policy unless the user explicitly requests a supported change. For local storage, show prerequisites and explain offline availability, encryption and backup responsibilities. Use existing setup flow; never silently migrate, fall back to hosted, or copy data across residency boundaries. If no safe existing migration flow exists, direct to documentation and mark pending rather than invent one.

```sh
lma data setup --encrypt
lma data connect
```

- Memory is opt-in. Present Off or Enable memory, with separate review-candidates vs automatic confirmation option (review candidates recommended; auto-confirm off). Explain memory storage, scope, retention, recall and management. Existing code has `memory_opt_in`, `memory_auto_confirm`, `memory_retention_days`, `memory_extractor_model`; use real contracts and preserve unrelated values. Avoid enabling extractor or background inference implicitly beyond the explicit setting's documented behavior. If an extractor/model is needed but unavailable, display pending state.
- Link to `/settings?tab=memory`, storage settings, and instructions settings; verify actual tab IDs. Explain disabling future memory vs deleting previously stored memories, and separate chat/memory retention. Don't delete/migrate data during onboarding.
- Optionally offer custom instructions as a link or compact explicit editor, using existing API and preserving unrelated instructions. Do not require personal details.

## Reliability step

Build `ReliabilityStep.vue`; reuse `useReliabilityPreferences` and `/v1/chat/reliability/preferences` GET/PUT. Use user-level scope when choosing global defaults, clearly show inherited/effective project policy if relevant. Server constraints override user choice. Do not silently downgrade on unsupported API, auth, network or validation errors; distinguish unsupported version from transient error and display retry/skip.

| Mode | Explanation | Cost/constraint |
|---|---|---|
| Off | Normal inference, no additional reliability checks | Existing security and authorization still apply |
| Fast (recommended starting point) | Deterministic validation of configured evidence, structure and receipts | No additional model calls |
| Balanced | Adaptive model-assisted checks and bounded repair | More inference/latency; same-model fallback may be allowed |
| Strict | Independent authorized verifier, with rejection/abstention behavior | Requires eligible verifier; may abstain if unavailable |

- Actual initial server default remains Off. Present Fast as recommendation, not an automatic write. Explicitly confirm selected mode before saving. Skip leaves actual setting unchanged. Prefill current setting, and don't overwrite existing delivery, verifier or budget overrides.
- Explain checked scope, unchecked semantic/freeform truth limitations, and potential false acceptance/rejection. Do not call accepted output factually verified. Link `docs/RELIABILITY.md` and the existing reliability settings/report UI.
- Independent verifier and cross-device transfer remain separate; cross-device verification off unless explicitly authorized through existing policies. Show effective mode, server clamping and verifier availability. If strict prerequisites aren't satisfied, explain potential abstention and provide configuration link; don't falsely show ready.
- Advanced options (delivery, verifier strategy, budgets, repair) belong in existing Settings; onboarding remains short. Never replay side-effectful tool calls or weaken policy to make setup look successful.

## Tools & coding step

Build `CapabilitiesStep.vue` with shared feature registry. Feature selections are interest/pending tasks, not enablement. For each card show actual configured/available state separately and a setup action:

- **OpenCode:** local repository coding sessions, reviewed diffs and explicit command approvals; link `/opencode` or the actual Code chat controls. Use owner-only authorized repository capability; setup guide references `docs/OPENCODE_WORKSPACE.md`. Example with command execution disabled (verify current CLI): `lma opencode setup --repo /absolute/path/to/repo`, `lma opencode status`, `lma opencode connect`. Execution modes are an advanced explicit choice, disabled by default. Do not collect a repository path in the browser or grant access; no implicit diff application, command execution or network access.
- **MCP tools and plugins:** existing `/mcp`, `/plugins`, tool policy and OAuth flows; configured server is not blanket tool approval. Never install or authorize automatically.
- **Sandboxed files:** `lma files setup`, `lma files connect`; link `/files`. Explicit approved folder only; no host filesystem grants from guide.
- **External applications:** existing Settings → Sharing & Apps, OAuth authorization, model allowlists and budgets; no automatic app registration or authorization.

Show optional docs links and checklists; reuse actual status where available, otherwise label unknown/not checked. Never advertise unavailable features as ready. Preserve actual configuration and avoid automatic calls to local tools. All optional steps can be skipped without saving preferences.

## Acceptance criteria

- [ ] Memory defaults and existing preferences are preserved unless explicitly changed; candidate review and opt-in semantics work.
- [ ] Local storage selection never bypasses residency policy or triggers silent migration/fallback.
- [ ] All four reliability modes explain real behavior and limitations; saved preference/effective policy is shown, with unsupported and failed states distinct.
- [ ] No automatic cross-device verification, execution, file permission, MCP authorization, sharing or OAuth grant occurs.
- [ ] Capability interest persists independently from actual availability; pending configuration links work.
- [ ] Partial writes and retry show accurate state and never reapply successful side effects; skipping a step causes no actual settings writes.

## Tests

Test memory opt-in/off and existing settings preservation, local unavailable/project policy, each reliability mode and server clamp, strict with no eligible verifier, unsupported endpoint vs timeout, write error, skip, revisit, and selected tool interest without permission changes. Use backend mocks plus existing authorization tests where relevant. Verify setup commands with current CLI/docs.

## Completion — 2026-12-07

- Created `ui/app/components/onboarding/MemoryStorageStep.vue` loading `/v1/chat/retention` and `storageMode`, preserving all unrelated retention/extractor fields, keeping memory opt-in and candidate-review recommended, never silently migrating or falling back from local storage, and only writing on explicit user change + Continue.
- Enhanced `ui/app/composables/useReliabilityPreferences.ts` to distinguish unsupported server endpoints (404/405/501) from transient/network errors, and created `ui/app/components/onboarding/ReliabilityStep.vue` presenting all four modes (Off default, Fast recommended, Balanced, Strict with verifier prerequisites and limitations), showing `server_caps`, and preserving existing delivery/verifier/budget overrides.
- Created `ui/app/components/onboarding/CapabilitiesStep.vue` backed by `FEATURE_REGISTRY`, showing live capability status separately from bookmarked feature interest and never granting permissions, installing plugins, or collecting local repo paths in the browser.
- Verification: `node --test tests/onboarding-links.test.ts`, `npm run typecheck`, and `npm run build` passed.
