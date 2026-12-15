# Plugin SDK v1

LMA accepts an existing single YAML manifest or a directory with `package.yaml`. A package is an authoring format: installation writes ordinary v1 plugin manifests, pinned widget assets, and a checksum protected component lock. No runtime package parser is needed.

```yaml
version: 1
plugin: catalog.yaml
dependencies: [dependencies/card.yaml]
fixtures: [fixtures/search.json]
requires: [widgets.v1, components.v1]
```

All paths are relative to the package directory. Files are size limited and symlinks and parent traversal are rejected. Dependency manifests are ordinary v1 plugins with `component_contract_version: 1` and semantic `package_version`. They may depend on other package or component versions. The installer resolves the full graph against the package, installed manifests, and the offline component cache. It pins exact versions and digests in `component-locks/<plugin-id>.json`. The [package schema](schemas/plugin-package-v1.schema.json) covers the wrapper; the runtime validates the plugin manifests and widget assets.

Fixtures are JSON objects with `name`, `widget_id`, and `sources`. Source values must match declared output schemas. Fixtures are local preview data and are never executed or published as live account data.

```sh
lma plugin validate examples/plugin-sdk/catalog
lma plugin test examples/plugin-sdk/catalog
lma plugin preview examples/plugin-sdk/catalog
lma plugin install examples/plugin-sdk/catalog
lma plugin doctor
lma plugin rollback sdk-catalog
```

`validate` and `test` work offline. `preview` prints the widget tree summary and fixture data. `install` shows exact graph changes and newly requested permissions before confirmation, then snapshots an existing version and commits the new graph atomically. `doctor` checks local manifests and lock integrity. `rollback` restores the last local snapshot; it does not remove unrelated shared dependencies. Use `--dir` to point these commands at a separate plugin directory.

The store exposes derived `capabilities` metadata (`tools`, `widgets`, `sources`, `actions`, `components`, `custom-view`, `versioned-package`) from validated manifests. Search with `lma plugin search --capability widgets` or `/v1/plugins/store?capability=widgets`. Tags remain author supplied and serve domain search. `lma plugin publish <package-directory>` uploads the root and its validated dependency bundles. Store installation resolves that graph on a clean target and writes the same local lock. Single YAML publishing still works.

Examples under [`examples/plugin-sdk`](../examples/plugin-sdk) include catalog search, telemetry, and account-backed task management. Catalog and telemetry use the same `sdk-shared/card@1.0.0` component. Their package directories include local copies of the pinned dependency so installation is reproducible offline. The task API uses an invalid example domain and `${TASKS_API_TOKEN}`; supply a real account endpoint and local secret before enabling it.

The disabled [HLS video package](../examples/plugin-sdk/hls-video) exercises a playlist resource and fixture through `validate`, `test`, and `preview`. Replace its example URL and origin with a real same-origin HLS stream before enabling it. See the [media widget contract](WIDGET_MANIFESTS.md#media-viewers-and-discovery) and the repository [plugin](../skills/lma-plugin-author/SKILL.md) and [widget](../skills/lma-widget-author/SKILL.md) authoring skills.

## Migrating existing plugins

Single YAML manifests remain supported by `lma plugin validate <file>` and `lma plugin install <file>`. To package one, put the YAML in a directory, add `package.yaml` pointing at it, and optionally add fixtures. Leave `component_contract_version` unset for a legacy plugin. When adding modular dependencies, set `component_contract_version: 1`, `package_version`, and exact or compatible `plugin_dependencies` / `component_dependencies`. Test a clean install with `--dir` in a temporary directory. A package wrapper does not change widget IDs, placement, OAuth storage, or MCP policies.

The package loader checks declarations and fixture structure. It does not contact a real API or prove that account credentials and external commands work. Use chat and dashboard integration tests against a configured service for those behaviors.
