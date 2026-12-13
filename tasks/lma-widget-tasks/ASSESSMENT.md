# Widget work: repository assessment

**Historical assessment (2026-12-12).** Its implementation gaps describe the initial checkout. Current status and remaining work are tracked in [README](README.md).

The five WGT tasks in this directory were extracted from `lma-widget-tasks.zip` on 2026-12-12. The archive describes a proposed system, so package and endpoint names still need to follow the existing code.

## Current integration points

- `internal/plugins/plugins.go` parses local YAML with known fields and now accepts `mcp`, `command`, `http`, and `skill`. `CommandRunner` publishes command and HTTP tools as MCP summaries and executes typed arguments. `cmd/connect.go` loads these manifests into the local connector.
- `internal/mcp` and the connector tunnel provide existing remote tool registration and calls. Their authorization and confirmation checks should remain the execution boundary for widget actions.
- `internal/chat/plugin_tools.go` exposes plugin authoring tools. The UI has a plugin management page, but no generic widget definition, typed widget message block, subscription runtime, or shared renderer yet.
- `~/.config/lma/plugins/cider.yaml` declares `kind: http`, `base_url`, request methods, paths, headers, and bodies. The local HTTP adapter now parses and executes this format with a fixed origin, local environment-backed headers, bounded output and confirmation metadata. Live Cider service execution has not been exercised.

## First implementation slice (WGT-01)

1. Add versioned widget and data-source fields to the existing local plugin manifest without changing legacy tool parsing. Validate definitions at load time and retain immutable, connector-scoped revisions in a registry.
2. Define source references to existing registered tools and a small typed binding language. Reject polling from tools that are not read-only. Keep local command stdout as text unless a declared decoder and output schema validate it.
3. Add bounded component, instance-parameter, and action contracts. Resolve action tool references against the installed plugin catalog; UI declarations cannot grant access.
4. Expose scoped widget discovery and definition lookup only after authorization is checked. Add manifest round-trip and rejection tests using GPU and music fixtures.

The first WGT-01 slice is implemented in `internal/plugins/widgets.go` with Cider and controls examples. Enabled definitions are advertised in connector capabilities and rendered on `/widgets`; polling and actions use existing MCP calls and approval metadata. The revision registry is not yet connected to server discovery, and MCP widget tool resolution is explicitly unsupported pending a live catalog adapter. WGT-02 still needs server-managed subscriptions, a server-resolved action endpoint, strict data schema validation, and a safety guard for real audio routing. WGT-03 still needs the full component vocabulary, accessibility and responsive tests, and shared subscription state.
