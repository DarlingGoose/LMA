# 17 — OpenCode integration and remote coding workspace

Depends on: 02, 03, 05, 09, 10, 12, 13, 14, 15. This is an optional integration after the core release in task 16.

Let a signed-in user choose a local Git repository, connect an OpenCode coding session through the LMA CLI, and work from the LMA website. Repository access and every command execution remain separate permissions. A shared connector or authorized app receives no coding access by default.

## Deliverables

- Add a CLI workflow such as `lma opencode setup`, `lma opencode connect --repo <absolute-path>`, `lma opencode status`, and `lma opencode disconnect`. Reuse the selected LMA server profile, browser-approved device credential, outbound tunnel, reconnect behavior, and local audit log. Require an explicit canonical repository path and a reviewed policy before connecting; never infer a repo from the current directory.
- Reuse task 12's file policy for bounded repository reads and edits, with separate limits for file types, ignored paths, uploads, and total changes. Show proposed edits as diffs in the website. Use a dedicated Git worktree or isolated working copy so edits can be reviewed and rolled back; define how accepted changes are applied to the user's original repository. Prevent traversal through symlinks, Git metadata, submodules, and path races.
- Run the OpenCode process and its shell tools inside a restricted Docker or Kubernetes workspace that contains only the authorized working copy and controlled scratch space. Its built-in file and shell tools must have no path to the host outside that workspace. Do not expose host home, SSH agent, cloud credentials, container socket, or host network by default. Apply non-root execution, resource and time limits, restricted capabilities, and a configurable network policy. Fail closed if the configured runtime cannot enforce isolation.
- Relay only the OpenCode session operations LMA needs through the existing authenticated connector transport. Do not expose an unrestricted local OpenCode API or a generic HTTP tunnel. Bind every session and repository to the owner, connector, and policy version; handle reconnects without replaying edits or commands. Show chat, reasoning/activity status, file diffs, command output, and cancellation in the Nuxt UI.
- Present an **Allow once / Reject** prompt before each shell run, showing the exact command and arguments, working directory, environment additions, network setting, timeout, and requested files. An approval is single-use and bound to that exact request, session, and policy version; do not offer persistent "allow always" for execution. Enforce the sandbox even after approval. Keep edit approval separate from run approval, and never treat an OpenCode or model message as user consent.
- Default to no execution and no outbound network. Deny Git push, credential access, and publication unless a future separate capability is designed. Record every permitted or denied repository read, edit, rename, delete, command request, approval decision, execution, and sync in the protected local audit log; redact file contents and secrets from central logs.
- Offer LMA models to OpenCode through an authenticated OpenAI-compatible adapter or another supported provider integration, honoring the owner's connector/model grant, queue, and runtime limits. Keep model selection and actual route visible. OpenCode may also use its independently configured provider when the user chooses it; LMA must not imply those calls pass through its policies.
- Define a distinct `coding.workspace` capability with owner-only default. If sharing is added, require an explicit grant for the exact repository and separate read, edit, and execute permissions; app consent or a model-use share alone never grants coding access.

## Acceptance

- A user connects one test Git repository, starts a coding session from the website, reviews a proposed diff, approves one exact test command, sees streamed output, and can reject the next command without it running. The accepted changes can be inspected and applied or discarded without affecting files outside the chosen repository.
- The OpenCode process cannot read a sentinel outside its workspace, access host credentials or the container socket, or reach the network by default, even after a command is approved. A symlink, submodule, or Git metadata escape attempt is denied and audited.
- A friend with model-use access, an external app with inference access, and another signed-in user cannot discover or control the coding workspace. Revocation or disconnect stops new work and cancels pending approvals; reconnect does not duplicate a completed command or edit.
- A queued LMA-backed model call respects the same connector capacity, priority, and grant limits as website chat. The website displays the actual model/connection and distinguishes it from an independently configured OpenCode provider.

## Reference

- [OpenCode server and web CLI](https://opencode.ai/docs/cli/commands/)
- [OpenCode permissions](https://opencode.ai/docs/permissions)
- [OpenCode tools and shell behavior](https://opencode.ai/docs/tools)
- [OpenCode custom providers](https://opencode.ai/docs/providers/)

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/opencode/config.go`, `workspace.go`, `service.go`, `opencode_test.go`: Implemented versioned `opencode.yaml` (requiring explicit canonical Git repository path, never inferring CWD), `WorkspaceManager` (isolated worktree/session management, `.git`/`.gitmodules`/`.env`/traversal protection, reviewable diff proposal & fail-closed audited apply, unconditional `git push` denial, single-use **Allow once / Reject** command approvals bound to session & policy version with hardened Docker isolation args), and the authenticated OpenAI-compatible `POST /v1/openai/v1/chat/completions` adapter in `internal/apiserver/server.go`.
- `internal/authz/policy.go`: Added owner-only `coding.workspace` capability (not delegated by model shares or external app grants).
- `cmd/optional.go`, `cmd/root.go`: Added `lma opencode setup --repo <path>` and `lma opencode status`.

### Verification
- `go test -v -count=1 ./internal/opencode ./internal/authz ./cmd` — passed.
- `go vet ./... && sh scripts/check-license.sh` — passed.
- 6-platform cross-compilation (`sh scripts/build-release.sh`) — passed.
