# Component registry contract (PLT-04)

Status: implemented, 2026-12-14.

## Current contract

Legacy `version: 1` plugins and built-in widget node types remain valid. A plugin that declares components or package dependencies opts into `component_contract_version: 1` and sets a semantic `package_version`. It can declare metadata-only `kind: component` packages. Each component has a stable `<plugin>/<name>` ID, exact semantic version, bounded input/output schemas, event/action names, accessibility role and keyboard metadata, and a `builtin`, `declarative`, or `sandbox` runtime description. Third-party declarative trees and their limits are described in [PLT-05](COMPONENT_PACKAGES_PLT05.md); arbitrary executable component exports remain unsupported.

Widgets declare `component_dependencies`; plugins declare `plugin_dependencies`; components may declare further component dependencies. A dependency has an ID and a version range: exact `1.2.3`, caret `^1.2.3`, `*`, or comparisons such as `>=1.2.0 <2.0.0`. The resolver rejects missing packages, cycles, incompatible plugin versions, and malformed declarations. Components from the same package may be pinned at two versions; a plugin itself has one selected installed version. Existing declarative node names are still accepted, and `builtin/<node>` resolves to the compatibility component at `1.0.0`.

`ResolveComponentLock` produces a reproducible version 1 lock with exact versions, hashes, origin, trust, permissions, direct edges, and reverse dependents. `PreviewComponentInstall` compares it with the installed lock and reports changed entries and new permissions. `InstallComponentBundle` accepts only explicit installed or offline-cached candidates, prevalidates package hashes and filesystem targets, commits assets before the root manifest, and restores prior files after a commit error. Installed manifest bytes are checked against the lock on reads. A dependency cannot be upgraded or uninstalled while another root lock pins it.

The CLI shows the plan before installing a contract-v1 plugin. The connector exposes `preview_install` and requires its exact `approved_lock_sha256` for `install`; the Plugin Store review UI displays that plan before the second install click. `inspect_components` returns the installed lock to the owner-only plugin inspector. The hosted Plugin Store includes eligible transitive dependency bundles in a bounded preview request. No plan is silently upgraded by the remote install request. Offline candidates may be placed under `component-cache/` with matching `component-cache/packages/<plugin>/<version>/<entry>` files.

## Example manifests

An independently published component package:

```yaml
version: 1
id: sample-library
name: Sample library
kind: component
enabled: true
component_contract_version: 1
package_version: 1.0.0
components:
  - id: sample-library/card
    version: 1.0.0
    accessibility:
      role: group
      keyboard: true
    runtime:
      kind: sandbox
      permissions: [snapshot]
```

A consuming plugin declares both its package and component dependency:

```yaml
version: 1
id: sample-app
name: Sample app
kind: component
enabled: true
component_contract_version: 1
package_version: 1.0.0
plugin_dependencies:
  - id: sample-library
    version: ^1.0.0
components:
  - id: sample-app/panel
    version: 1.0.0
    accessibility:
      role: group
      keyboard: true
    runtime:
      kind: sandbox
    dependencies:
      - id: sample-library/card
        version: ^1.0.0
```

## Current limits

- Version ranges use stable `major.minor.patch` numbers; prerelease and build metadata are not accepted.
- Hosted dependency discovery scans at most 128 published component manifests and sends at most 16 candidate bundles or 3 MiB per plan. An indexed catalog can replace this bounded scan as the Store grows.
- A plugin has one installed version on a connector. Component versions can coexist in a lock when their package owners permit it.
- Remote YAML editing of contract-v1 plugins is blocked in favor of reviewed installation; external manual file changes are detected as tampering.

The component registry records metadata and pinned assets. PLT-05 adds reusable declarative component trees; arbitrary executable component exports remain outside the contract.
