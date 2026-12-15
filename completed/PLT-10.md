# PLT-10: Bounded orchestration and transformations

Dependencies: PLT-02, PLT-07

## Objective and implementation
Audit existing workflow engine and reuse it for declarative multi-tool operations, projections, joins, filtering and bounded fan-out. Validate typed inputs/outputs, dependency graphs, concurrency, budgets and permissions. Do not create a second workflow engine or arbitrary scripting language. Preserve provenance and partial failures; require explicit approval for mutations.

## Acceptance criteria
Test bounded fan-out, cycles, timeout, partial failure, cancellation, authorization and reproducible transformations.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.

## Completion (2026-12-15)

- Reused the existing workflow DAG, coordinator, budget accountant, capability registry, approval gate, and mutation ledger. The platform already bounded task count, depth, static fan-out, concurrency, and run budget; it preserved accepted output references and optional-branch failures. No second scheduler or plugin-specific execution path was added.
- Added the server-owned pure `lma.transform.rows.v1` capability in `internal/workflow/capability/transform.go` and registered it in the Work runtime. It projects fields, filters scalar equality, and inner-joins named immutable inputs. It validates operation arguments, JSON rows and paths; caps input rows, input/output bytes, join matches, result rows and time; and includes deterministic SHA-256 input provenance.
- Added unit tests for projection, filter, join, empty results, fan-out, missing input, invalid path, cancellation, reproducibility, authorization, schema validation and deadline. A scheduler integration test verifies two tool outputs are accepted and joined through ordinary DAG input references. A static fan-out test verifies the existing DAG limit. The existing engine, scheduler, and security tests cover cycles, concurrency, budgets, optional partial failures and mutation approval.
- Documented the plan contract, example, limits and remaining operations in [`docs/WORKFLOW_TRANSFORMS.md`](../docs/WORKFLOW_TRANSFORMS.md). Dynamic task expansion, aggregation, sorting and arbitrary expressions remain outside this capability version.
- Verification: `go test ./internal/workflow/... ./internal/apiserver -count=1` passed; `npm run typecheck` and `npm run build` in `ui/` passed (with the existing Volar plugin warning and bundle-size warning). Focused transform tests passed. No browser test was needed because this task changes no UI surface.
