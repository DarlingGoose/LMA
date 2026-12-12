# LMA Coding, Git Provider & Agentic Review Release Gates (AGT-21–28)

## Architecture Summary
AGT-21 through AGT-28 extend the existing domain-agnostic Work workflow engine (`internal/workflow/...`) via typed capability adapters, an encrypted generic credential broker, declarative templates, and Nuxt UI 4 Work pages. Core `internal/workflow` remains dependency-light and domain-agnostic (only Go stdlib + `internal/reliability`), and legacy OpenCode, Chat, and noncoding Work behavior remain unchanged.

## Staged Feature Flags & Kill Switches (All Off by Default)
1. `work.enabled` (`api.ServiceConfig.Enabled`): Master Work API gate (default `false`).
2. `work.coding.local`: Enables isolated local coding sessions (`suggest` default; `implement`/`autonomous` opt-in).
3. `work.git.remote_write`: Enables feature-branch commit/push and draft PR creation through `gitprovider.GitBrokerService` (requires verified branch protection rulesets and single-use approvals).
4. `work.review.publish`: Enables COMMENT-only remote PR review publication (independent of read-only PR review).
5. `work.events.webhooks`: Enables signed GitHub webhook receivers (each subscription defaults to `enabled: false`, `allow_auto_comment: false`, `allow_fix_command: false`, `allow_fork_tests: false`).

## Mandatory Security Invariants & Owner GitHub Setup
- **Zero raw credential exposure**: `broker.SecretVault` encrypts credentials with AES-256-GCM + scoped AAD and key rotation. `broker.CredentialBroker` executes typed operations inside the trusted process boundary, scrubs secrets from responses/errors, and never exposes `get_secret` or raw tokens to models, sandboxes, UI, or logs.
- **Unconditional branch protection**: `gitprovider.ValidatePushTarget` enforces run-owned `refs/heads/lma/<run-id>-<slug>` branches and unconditionally blocks `main`, `master`, custom default branches, protected/ruleset-matched branches, release branches, tags, force pushes, deletions, and refspec injection.
- **Owner-side GitHub rulesets**: Before enabling remote writes on a repository, repository owners MUST configure GitHub branch protection or rulesets requiring PRs for default/protected branches and ensure the agent token/App is NOT on any bypass list. Unknown or unverifiable protection fails closed.
- **No CI workflow mutations**: `.github/workflows/`, `.gitlab-ci.yml`, `.circleci/`, `.git`, and `.env*` are blocked from agent edits and publication.
- **Local storage privacy**: Local-mode sessions, secrets, and webhooks fail closed (`storage_offline`) when the designated local connector is offline and never spill private code or payloads to hosted storage.
- **Recovery & reconciliation**: Network timeouts after remote push, PR creation, or review publication reconcile via exact commit SHA or correlation marker before retrying; unresolved outcomes record `unknown_effect` in `security.MutationLedger` and block blind replay.

## Evaluation Results & Explicit Limitations
- **Deterministic CI release-gate suite** (`go test -race -count=1 -v ./internal/workflow/eval/...`):
  - AGT-20 baseline suite: `4 / 4` passed, `0` false acceptances.
  - AGT-28 coding/Git/review/webhook suite: `5 / 5` passed (`local_coding_corrective_loop`, `mock_github_branch_pr_and_security_matrix`, `agentic_code_review_precision_and_stale_gates`, `webhook_automation_dedup_supersede_and_loop_guard`, `reliability_mode_matrix_coding`), `0` false acceptances.
- **Live small-model hardware & live GitHub provider tests**: NOT executed in this CI environment (`LiveHardwareExecuted: false`, `LiveProviderExecuted: false`). Remote write automation must remain disabled in production until operators validate live disposable repository protection/reconciliation and record real small-model quality/latency baselines on target hardware.

## Rollback & Operator Recovery Runbook
1. Disable the specific feature flag or toggle `Subscription.Enabled = false` to halt new runs immediately.
2. Revoke affected credentials via `DELETE /v1/projects/{projectId}/secrets/{secretId}` (immediately wipes ciphertext from memory and rejects new broker dispatches).
3. Inspect `MutationLedger` for any `unknown_effect` records and reconcile against remote refs/PRs before manually resolving.

## Work UI mode contract

The Work form only offers `coding` and `review` when the Work API advertises them in `supported_workflow_modes`. The host must explicitly set `ServiceConfig.CodingEnabled` or `ReviewEnabled` and provide the authorized capability catalog and corresponding execution services. The main server mounts the general Work API and runner, but does not register production repository, coding-session, or live Git-provider capabilities. Saving a GitHub credential does not register those services, so these modes remain unavailable in the deployed UI.

`coding` currently compiles and executes an isolated **suggest** plan that inspects repository content and publishes a proposed patch. It does not apply the patch or run software checks. `review` reads the selected PR snapshot and produces a draft JSON report; model findings require human review before publication. The run page displays only recorded software check results and scoped pending approvals, and previews published text outputs up to 128 KiB. Full implement/autonomous coding, live check execution, and review publication require separate operator wiring and are not implied by selecting a mode.
