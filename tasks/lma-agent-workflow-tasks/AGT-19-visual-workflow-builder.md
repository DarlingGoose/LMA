# AGT-19 — Visual workflow builder and template management

**Status:** proposed / open  
**Dependencies:** AGT-14, AGT-15, AGT-16  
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
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
