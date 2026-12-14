# Declarative component packages (PLT-05)

`component_contract_version: 1` packages may export reusable component trees. A declarative component sets `runtime.kind: declarative` and supplies `root`, typed `props`, optional named `slots`, and named `events`. Its tree uses the existing widget primitives, plus `type: slot` placeholders and references to declared component dependencies. The connector expands a pinned component tree into ordinary widget nodes before advertising it. The host renders no package Vue or JavaScript, and actions still use the widget's authorized action ID and existing server approval/audit path.

```yaml
version: 1
id: shared-ui
name: Shared UI
kind: component
enabled: true
component_contract_version: 1
package_version: 1.0.0
components:
  - id: shared-ui/card
    version: 1.0.0
    props:
      title: {type: string, required: true, max_length: 80}
    slots: [body]
    events: [activate]
    accessibility: {role: group, keyboard: true}
    runtime: {kind: declarative}
    root:
      type: card
      children:
        - {type: text, text: "{{props.title}}"}
        - {type: slot, slot: body}
        - {type: button, label: Open, action_id: activate}
```

A separate widget package can use that component:

```yaml
component_dependencies:
  - {id: shared-ui/card, version: ^1.0.0}
root:
  type: component
  component_id: shared-ui/card
  component_version: ^1.0.0
  props: {title: "Example"}
  events: {activate: open}
  slots:
    body:
      - {type: text, text: "Details"}
```

The widget must also declare an `open` action backed by its own authorized tool. Its plugin must declare a `plugin_dependencies` entry for `shared-ui`. A component tree can reference another component only through its own `dependencies`. Nested expansion has an eight-level and 128-node limit. Invalid props, undeclared dependencies, missing or tampered packages, unmapped events, and revoked versions produce an inert accessible fallback. Literal props are checked against their declared types; dynamic bindings are limited to string props and validated widget paths. Text and Markdown continue through the existing safe renderer.

Users can revoke a component version without changing its pinned manifest:

```sh
lma plugin revoke-component shared-ui/card@1.0.0
lma plugin restore-component shared-ui/card@1.0.0
```

Refresh the connector to publish the updated fallback or restored widget. Revocations are stored locally in `component-revocations.json` and are limited to 128 entries. Installation review and exact hash locks remain as described in [the registry contract](COMPONENT_REGISTRY_PLT04.md). Existing sandboxed HTML widget views remain opt-in through the WGT-08 bridge; third-party executable component exports are not part of this contract.
