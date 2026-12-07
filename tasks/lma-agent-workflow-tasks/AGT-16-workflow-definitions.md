# AGT-16 — Declarative workflow definitions and reusable templates

**Status:** proposed / open  
**Dependencies:** AGT-05, AGT-09, AGT-11, AGT-14  
**Shared requirements:** [README](README.md)

## Objective
Allow users/developers to define reusable fixed or adaptive workflows using the same validated core contract.

## Implementation
- Versioned YAML/JSON definition with name, description, typed parameters, required capabilities, task DAG, output schemas, bounded condition predicates, deliverables, suggested reliability and budgets. Strict parser, safe YAML subset (no custom tags, alias bombs or unbounded nesting), unknown fields/version fail closed. Canonical serialization/hash, immutable published version, draft revisions and import/export. Template values are data substituted into typed inputs, not executable expressions, arbitrary commands or prompt-time authority.
- Template registry scoped to user/project or built-in catalog. Resolve required capabilities dynamically at run time, filter discovery, indicate unavailable tools. Template publisher cannot grant access to consumer; run under invoking principal and current server limits. Sharing copies definition only, not evidence, credentials, private artifacts or previous run results. Use existing workspace authorization and retention.
- Fixed templates compile to validated PlanRevision; dynamic templates constrain planner objectives/capabilities/schema but same engine validates. Allow bounded optional stages; no hardcoded domain condition in core. Add basic generic template using pure transform and artifact capabilities, plus structured examples for repo archive and research in AGT-17/18. Provide template inspect and instantiate APIs; validation returns actionable paths/errors.
- Keep server-authored built-in templates versioned in repository; do not automatically execute downloaded/imported templates. Migration/version compatibility documented; no visual builder required for first release.

## Acceptance and tests
- Import/export round-trip with pinned version, two different domains same engine, invalid schema, missing parameters, unsupported capabilities, YAML alias attack, cyclic graph, unsafe expressions, privilege escalation, template version change after run creation and project sharing denial. Run instantiation preserves original version and constraints.

## Completion
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
