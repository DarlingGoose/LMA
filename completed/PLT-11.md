# PLT-11: Plugin SDK, packaging and conformance

Dependencies: PLT-04, PLT-05, PLT-06, PLT-07, PLT-08

## Objective and implementation
Extend existing CLI and plugin store with package manifests, dependency lockfiles, capability requirements, validation, fixture testing, preview, install/upgrade/rollback and diagnostics. Support single YAML and modular packages. Publish schema and authoring skill for humans and agents. Include searchable compact capability metadata and examples. Build unrelated generic fixtures: catalog search, telemetry, and account-backed task management; one shared custom component package must be consumed by at least two fixtures. Add migration guidance and compatibility tests for existing manifests. No provider-specific code in core.

## Acceptance criteria
Test clean installation with transitive components, offline validation, version mismatch, permission review, rollback, agent authoring and full chat/dashboard interaction without provider-specific frontend changes.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.

## Completion

- Added the versioned `package.yaml` loader, relative-path and symlink checks, declared host capabilities, fixture schema validation, local install previews, upgrade snapshots, verified rollback, and plugin diagnostics in `internal/plugins/sdk_package.go`, `internal/plugins/sdk_rollback.go`, and `cmd/plugin_sdk.go`. Existing single-YAML installs remain supported.
- Extended Store publication, detail, search, CLI install, and hosted connector install to carry validated dependency bundles and derived capability metadata. Local and Store installs use the existing exact component lock and permission review.
- Published the [SDK guide](../docs/PLUGIN_SDK.md), [package schema](../docs/schemas/plugin-package-v1.schema.json), and [authoring skill](../skills/lma-plugin-author/SKILL.md). The catalog, telemetry, and account task examples are under [`examples/plugin-sdk`](../examples/plugin-sdk). Catalog and telemetry consume the same versioned declarative card component.
- Verified clean transitive install, mismatched dependency rejection, permission preview, versioned and legacy rollback, tamper rejection, fixture validation, Store persistence, capability filtering, chat widget discovery and snapshot, and existing YAML compatibility with focused Go tests. `npm run test:component-browser` and `npm run build` passed. `npm run typecheck` exited successfully but logged a Vue language plugin load error, so its diagnostics are incomplete. A serial `go test -p 1 ./... -count=1 -timeout=3m` completed other packages but timed out in the large `internal/apiserver` suite; focused API tests passed.
- Fixture previews are textual in the CLI. Example account endpoints and tokens are placeholders; live external account behavior requires configuration and cannot be verified offline. No provider-specific core or frontend code was added.
