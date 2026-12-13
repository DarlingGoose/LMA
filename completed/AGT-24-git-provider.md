# AGT-24 — Git provider, feature branches and pull requests

**Status:** Completed\
**Dependencies:** AGT-21, AGT-22, AGT-23; completed AGT-11/13/14/17\
**Shared contract:** [README](../tasks/README.md)

## Completion
Completed 2026-12-07.

### Implementation references
- `internal/workflow/domains/gitprovider/policy.go`: Implemented `BuildRunBranchRef` (`refs/heads/lma/<run-id>-<slug>`), `ValidatePushTarget` (unconditionally denying `main`, `master`, custom default branch, protected/ruleset-matched patterns, release branches, non-run-owned branches, tags, force pushes, deletions, refspec injection, unverified protection, and bypass-listed agents), and `ValidateCandidateTreeForPublish` (secret scanning + `.github/workflows/` CI mutation blocking).
- `internal/workflow/domains/gitprovider/provider.go`: Defined provider-neutral `GitProvider` interface, `BrokerAdapter`, and deterministic `MockGitProvider` supporting post-acceptance timeout simulation.
- `internal/workflow/domains/gitprovider/service.go`: Implemented `GitBrokerService` (`PushFeatureBranch`, `CreateDraftPullRequest`, and `RegisterCapabilities` for `git.repo.inspect` / `git.branch.push`) with immutable repo identity checks, isolated tree reconstruction, single-use approvals (`security.ApprovalStore`), `security.MutationLedger` post-timeout reconciliation (`unknown_effect` if unresolved), draft-by-default PRs, and collaborator/CI visibility disclosure.
- `internal/workflow/domains/gitprovider/gitprovider_test.go`: Verified full feature-branch push + draft PR lifecycle with post-timeout reconciliation (zero duplicates, default branch untouched) and full adversarial denial matrix (including non-GitHub `forgejo` provider).

### Verification
- `go test -race -count=1 -v ./internal/workflow/domains/gitprovider/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/domains/gitprovider`).

### Limitations
- Tested against deterministic `MockGitProvider`; live GitHub App / PAT HTTP transport and disposable protected GitHub repository integration tests were not executed in this environment (`LiveProviderExecuted: false`).
