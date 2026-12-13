# PLT-04: Component registry and dependency resolution

Dependencies: None (may run in parallel)

## Objective and implementation
Create a versioned registry for built-in and third-party components with stable namespaced IDs, semantic versions, input/output schemas, supported events/actions, accessibility metadata and runtime requirements. Widgets declare component dependencies and version ranges; plugins declare widget and component package dependencies. Resolve transitive dependencies with cycle/conflict detection and a reproducible lockfile. Show direct/transitive dependencies, resolved versions, origin, trust, permissions and reverse dependents in plugin/widget/component inspectors. Installation previews dependencies and permission changes, then installs atomically; rollback on failure. Support side-by-side versions where safe; prevent removal of in-use dependencies or explicitly disable dependents. Built-in primitives remain available through compatibility mappings. No silent upgrades or privilege escalation.

## Acceptance criteria
Test shared dependencies, incompatible versions, cycles, missing packages, tampered hashes, atomic rollback, offline cached installation, upgrade and uninstall with dependents.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
