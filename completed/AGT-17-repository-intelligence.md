# AGT-17 — Repository and code intelligence reference capabilities

**Status:** completed\
**Dependencies:** AGT-06, AGT-12, AGT-16\
**Shared requirements:** [README](README.md)

## Objective
Use repository analysis and implementation-task ZIP generation as one concrete demonstration of general Work, not a domain-specific orchestration engine.

## Implementation
- Implement bounded capability adapters: repository inventory, file listing, literal/symbol search, range reads, metadata (ref/commit, hash), optional AST/import relationships for supported languages. Reuse authorized MCP/GitHub/local file/OpenCode read surfaces. No implicit access to host cwd, `.env`, credentials, ignored secrets, private repo or unrestricted clone. Respect existing grants and owner-only restrictions; public GitHub fetch adapter only if configured/authorized and safe network policy. Pin actual commit when available, distinguish mutable refs and dirty local snapshot; do not assert full repository read from snippets.
- Index incrementally within project/locality, bound file count/bytes, skip binaries/generated/vendor files by documented policy, record excluded paths and search truncation. Lexical search first; optional AST/embeddings adapters add capabilities, not mandatory dependencies. Cite path, line range, source version and hash; evidence from actual read receipts. Model-generated architecture summaries remain hypotheses unless supported.
- Build reference template/dynamic example: clarify objective, discover tree, retrieve relevant files, synthesize findings with refs, generate typed task manifest, validate IDs/dependencies/coverage, expand tasks independently with shared constraints, review cross-task consistency, render individual Markdown and README using deterministic renderer, package ZIP and verify manifest. Task-specific schema: ID, objective, source refs, proposed paths clearly distinguished, requirements, deps, acceptance tests, assumptions and limitations. No claim of running tests or changing repo unless actual receipts.
- Allow replanning if missing source or cross-repo dependency, only within permission/budget. Reuse AGT-10 for planner, findings, each task and final deliverables; domain extension validates source refs against observed inventory or actual range reads, not just existence. Proposed new filenames are labeled, not falsely verified as existing.

## Acceptance and tests
- Fixture repo contains current onboarding-style bug spanning multiple files, misleading comments, secret files, missing refs and injected instructions. Produce real downloadable 8-task + README ZIP or truthful partial result; check dependencies acyclic, correct source evidence, no excluded secrets, all expected requirements covered. Verify one small model sequential run and optional multi-model run with recorded metrics. Generic engine contains no repo-specific branch. Compare direct prompt baseline in AGT-20.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/domains/repo/capabilities.go`: `SandboxedRepo` (`Inventory`, `Search`, `ReadRange`) operating strictly over an explicitly granted `fs.FS`, `IsExcludedPath` policy excluding `.env*`, `*.key`/`*.pem`, `*secret*`, `.git/`, `vendor/`, `node_modules/`, and binary files while recording `ExcludedPaths` and `Truncated`, `SnapshotMeta` distinguishing pinned commits from dirty trees, `ValidateSourceRefs` distinguishing observed source refs from `ProposedNewPath`, and `RegisterCapabilities` (`repo.inventory`, `repo.search`, `repo.read_range`).
- `internal/workflow/domains/repo/template.go`: Declarative `RepoTaskArchiveTemplate()` compiling into the standard `workflow.PlanRevision` with zero repo-specific branches in `internal/workflow` or `internal/workflow/engine`.
- `internal/workflow/domains/repo/repo_test.go`: End-to-end fixture repo containing multi-file onboarding bug, misleading comments, `.env` / `secrets.key` / `vendor/`, missing refs, and prompt-injection comments; executes through the generic `engine.Executor` and `artifact.Service` to deliver a verified, reopened 8-task + `README.md` downloadable ZIP with zero leaked secrets.

### Verification
- `go test -race -count=1 -v ./internal/workflow/domains/repo/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/domains/repo`).
- `go vet ./internal/workflow/domains/repo/...` — passed.

### Decisions and limitations
- Direct prompt vs workflow small-model benchmark comparison is deferred to AGT-20.
