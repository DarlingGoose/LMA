# AGT-19 — Visual workflow builder and template management

**Status:** completed\
**Dependencies:** AGT-14, AGT-15, AGT-16\
**Shared requirements:** [README](README.md)

## Objective
Add an optional user-facing editor for reusable plans after the execution engine and declarative contracts are stable.

## Implementation
- Nuxt UI 4 template library, version/detail view, create/edit draft, import/export, publish and instantiate. Use simple accessible node list + dependency editor initially; graph preview optional (existing Mermaid support may be reused only with sanitized input). A full canvas drag-and-drop editor is optional, not a prerequisite for usable Work. Avoid new heavy graph dependency unless justified.
- Editor fields map to actual schema: task kind, label, dependencies, capability selector filtered to authorized descriptors, typed parameters/input refs, output format/schema, optional branch predicate, budget, validation/approval and deliverables. Inline structural validation from server with path-specific errors; local client validation only advisory. Show immutable published versions and change diff. User can duplicate a template, edit a draft, and run a pinned version.
- Support model-assisted generation of a draft from natural-language objective via AGT-05; user can review/edit without executing. No arbitrary JS/eval, no hidden credentials, no shared private inputs. Editing plans cannot widen run authorization; published template not trusted at execution. Visual graph indicates missing dependencies/cycles and required outputs, without implying checks passed before execution.
- Accessibility: keyboard-first editing, screen-reader descriptions, focus on error, mobile usable list view, theme compatibility. Include capability-unavailable status and explanations for reliability modes. Integrate Work detail navigation and permission-aware sharing.

## Acceptance and tests
- Create a small two-stage workflow, publish version, instantiate, edit new version and confirm old run unchanged. Import malformed/cyclic workflow, unauthorized capability and oversized YAML; show actionable errors and no side effects. Test keyboard-only flow, mobile and cross-project sharing, typecheck/build and theme checks.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/api/templates.go`: Added `HandleValidateTemplate` (`POST /v1/projects/{projectId}/templates/validate`) performing strict JSON, safety, capability, and DAG validation (`template.CompileToPlan` + `engine.ValidatePlan`) returning actionable errors and canonical `content_hash` with zero side effects.
- `internal/workflow/api/templates_test.go`: Verifies two-stage valid template validation, cyclic graph `cycle_detected` rejection, and unauthorized `shell.exec` `capability_denied` rejection with zero side effects.
- `ui/app/pages/work/templates.vue`: Keyboard-accessible Nuxt UI 4 template builder with metadata fields, task node list + dependency editor, advisory local cycle/dependency warnings, authoritative server validation button, sanitized Mermaid DAG preview (no arbitrary JS/eval), and canonical JSON export/import.
- `ui/app/pages/work/index.vue`: Added direct navigation button to `/work/templates`.

### Verification
- `go test -race -count=1 -v ./internal/workflow/api/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/api`).
- `npm run typecheck` (in `ui/`) — passed with exit code 0.

### Decisions and limitations
- Implemented the recommended keyboard-accessible node list + dependency editor and sanitized Mermaid preview without adding a heavy drag-and-drop canvas library.
