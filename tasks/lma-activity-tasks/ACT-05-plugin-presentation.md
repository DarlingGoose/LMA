# ACT-05: Plugin and widget presentation contracts

Priority: P1

Dependencies: ACT-01, ACT-02

## Objective
Plugin and widget presentation contracts for LMA chat without changing authorization or execution semantics.

## Implementation requirements
Inspect current plugin manifests, widget registry, credential handling and tool discovery. Extend their existing versioned schemas with optional declarative presentation metadata: title, activity label, allowlisted icon, grouping policy and optional registered result-widget reference. Use generic defaults for all tools including MCP.
- Presentation metadata must never alter tool permissions, execution semantics or credential access. Validate lengths, icons, schema versions and references; render text safely and reject arbitrary executable markup.
- Resolve widget dependencies through existing plugin install/registry mechanisms. Missing, incompatible or uninstalled widgets fall back to generic tool output. Avoid introducing a separate dependency manager; coordinate with existing plugin dependency work.
- Render result widgets separately from lifecycle activity. Provide structured data, accessible labels and actions usable by humans and agents through the same authorized tool/action contracts. Do not require a model to parse rendered pixels or generate UI markup.
- Support user-defined metadata overrides if consistent with existing settings; preserve stable IDs and permissions. Keep presentation optional and backward compatible.
- Document examples for sandbox, music search and generic MCP tools; no hardcoded domain-specific UI.

## Acceptance criteria and tests
Test legacy manifests, malformed metadata, unknown icons, missing widget dependency, uninstall, untrusted output, permission denial, agent/human action parity and generic fallback. Confirm no additional model tokens or model calls are required for basic activity rendering.

## Agent handoff
Inspect the current repository and identify affected files first. Reuse existing abstractions, implement the smallest compatible change, add tests, run relevant lint/build/test commands, and report changed files, test results, migration impact and unresolved issues. Do not invent paths or replace working infrastructure unnecessarily.
