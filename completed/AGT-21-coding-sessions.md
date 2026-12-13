# AGT-21 — Coding sessions and isolated editing

**Status:** Completed\
**Dependencies:** completed AGT-01–20 (especially 02, 11, 13, 17)\
**Shared contract:** [README](../tasks/README.md)

## Completion
Completed 2026-12-07.

### Implementation references
- `internal/workflow/domains/coding/session.go`: Implemented `SessionManager` managing isolated temporary workspaces with pinned base commits, immutable `RepoIdentity`, explicit autonomy levels (`read_only`, `suggest` default, `implement`, `autonomous`), optimistic preconditions (`expected_base_hash`, `expected_session_revision`), create/edit/rename/delete operations, unified diff export, concurrent worker overlap detection, symlink/traversal/`.git`/`.env*`/`.github/workflows/` blocking, cancellation/cleanup, and redacted audit logging. Original repository (including dirty untracked files) is never mounted writable or mutated.
- `internal/workflow/domains/coding/capabilities.go`: Registered typed capabilities (`coding.session.open`, `coding.file.apply`, `coding.session.diff`, `coding.session.close`) into `capability.Registry` with `workflow.EffectStagedWrite` / `EffectReadOnly`.
- `internal/workflow/domains/coding/coding_test.go`: Verified create/edit/rename/delete + unified diff with original dirty repo untouched, autonomy boundaries, security path denials, cross-project rejection, stale base hash rejection, concurrent worker overlap conflict, cancellation, and generic registry invocation.

### Verification
- `go test -race -count=1 -v ./internal/workflow/domains/coding/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/domains/coding`).
- `go test -race -count=1 ./internal/opencode/... ./internal/files/...` — passed (legacy OpenCode apply/command behavior untouched).

### Limitations
- Optional LSP/AST symbol navigation adapters are deferred; existing AGT-17 lexical/inventory capabilities and deterministic file reads are used.
