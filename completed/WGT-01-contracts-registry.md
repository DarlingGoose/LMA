# WGT-01: Generic widget contracts and registry

Dependencies: None

## Objective
Implement this layer of the generic LMA widget system without breaking existing plugin behavior.

## Requirements
- Inspect existing plugin manifest, validation, registry, store, connector discovery and authorization contracts before changing them. Extend them additively; existing manifests must remain valid.
- Define versioned data sources, widget definitions, instance parameters, component trees, actions and output schemas. Use JSON-compatible YAML and JSON Schema validation. Support command, MCP and native providers through a common adapter; unsupported capabilities must be explicit.
- Data sources reference registered read-only tools with validated arguments, JSON output, refresh mode (manual, polling, event or stream), interval, timeout, history limits and optional schema. Do not assume arbitrary command stdout is JSON; allow explicit adapters or structured output.
- Define a bounded component vocabulary: row, column, grid, card, tabs, text, markdown, image, badge, statistic, progress, gauge, chart, table, list, logs, button, slider, toggle, select and input. Specify required properties, types and limits. Permit collection item scopes and simple conditional visibility.
- Define safe path bindings such as `$sources.gpu.utilization`, `$params.device`, `$item.id`, `$event.value`; no eval, arbitrary expressions, scripts, HTML or network calls. Validate references and types where possible; runtime errors must be contained.
- Actions reference registered tools, typed argument bindings, confirmation requirements and refresh targets. UI metadata must never grant permissions or override tool safety.
- Registry exposes authorized searchable widget summaries and immutable definition revisions; scope identifiers to plugin, installation and connector. Validate on install/publish/update; reject unknown components, cyclic references, oversized trees and invalid action references.
- Document a complete example manifest and schema migration/versioning policy.

## Acceptance criteria
- Existing plugin fixtures pass unchanged; valid generic GPU and music manifests round-trip.
- Invalid references, write-tool polling, arbitrary code, excessive depth and malformed bindings are rejected.
- Registry filters unauthorized installations and resolves pinned definition revisions; missing capabilities produce explicit errors.

## Completion
Inspect repository first, reuse existing abstractions, add automated tests and documentation, run relevant checks, and report changed files, test results and unresolved limitations. Do not mark complete on scaffolding alone.


## Completion record (2026-12-13)

Implementation: `internal/plugins/widgets.go`, `internal/plugins/widgets_test.go`, `docs/WIDGET_MANIFESTS.md`.

Verification: `go test ./internal/plugins ./internal/widgetdata ./internal/chat` passed; focused widget API tests and UI build/typecheck were reported during implementation. Remaining hardware-specific and browser end-to-end coverage is tracked in WGT-05.
