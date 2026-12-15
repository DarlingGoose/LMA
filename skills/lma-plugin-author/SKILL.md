---
name: lma-plugin-author
description: Author, validate, test, and package LMA v1 plugins, including HTTP or command tools and optional widgets. Use for LMA plugin creation or migration; use lma-widget-author for widget layout and media details.
---

# Author LMA plugins

Read [the SDK contract](../../docs/PLUGIN_SDK.md) before creating a package. Start from the closest example in `examples/plugin-sdk/` and keep the provider-specific endpoint, credentials, and behavior in its manifest. Use `${ENV_NAME}` references for local secrets; never put real tokens in a manifest or fixture.

Create a v1 manifest and, for a modular plugin, a `package.yaml` with only relative paths. Declare each component and plugin dependency with a version. Pin custom view assets through the existing widget view manifest. Add fixture JSON for each representative widget using bounded, non-sensitive source values.

Run `lma plugin validate <path>`, `lma plugin test <package-dir>`, and `lma plugin preview <package-dir>`. Resolve validation failures before installation. For an upgrade, review `lma plugin install <package-dir>` output for changed versions and new permissions. Use `lma plugin doctor` after installation and `lma plugin rollback <plugin-id>` if the installed package fails. Legacy single YAML manifests can stay as they are.

For a video widget, read [the widget authoring skill](../lma-widget-author/SKILL.md) and [the media contract](../../docs/WIDGET_MANIFESTS.md#media-viewers-and-discovery). HLS uses a source-bound playlist resource and `provider: hls`; the browser receives only owner-authorized LMA resource URLs. Start from the [HLS package example](../../examples/plugin-sdk/hls-video) when authoring one. Keep provider credentials and playlist URLs in connector-side tools, and declare the exact HTTPS origin and playlist MIME in the resource.
