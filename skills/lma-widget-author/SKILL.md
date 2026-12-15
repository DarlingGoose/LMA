---
name: lma-widget-author
description: Create or edit LMA plugin widgets, including source bindings, controls, galleries, video, HLS streams, and PDFs. Use for widget manifest authoring; use lma-plugin-author for plugin packaging and installation.
---

# Author LMA widgets

Read [the widget manifest contract](../../docs/WIDGET_MANIFESTS.md) for the current node vocabulary, bindings, resource rules, and limits. Widgets live in a version 1 plugin manifest. Keep a bounded declarative `root` even when adding a custom `view`; the standard view is the fallback. Increase `revision` when changing a published widget. Source and action tools remain in the same plugin and go through normal grants, approvals, and audits.

For HLS playback, start from [the HLS package example](../../examples/plugin-sdk/hls-video). Use a `video` root or child with `media_version: 1`, `provider: hls`, and a `resource_id` pointing to a playlist-only resource. Declare `origin` as the exact HTTPS origin, `source` and `path` for the playlist URL, and `mime_types: [application/vnd.apple.mpegurl]` or `[application/x-mpegurl]`. The widget and its playlist source must have no parameters or state-bound arguments. Keep playlist variants, segments, subtitles, and AES-128 keys on the declared origin and use supported HLS extensions and MIME types. The player loads hls.js where available and native HLS otherwise; DRM and external CDN references are unsupported. The API rechecks access when fetching each asset, so do not expose the provider URL or credentials to the browser.

Use `provider: file` and a video MIME resource for MP4/WebM/Ogg/QuickTime files; use `provider: youtube` and a validated video ID for YouTube. PDFs use a PDF resource. The [media section](../../docs/WIDGET_MANIFESTS.md#media-viewers-and-discovery) has the distinct contracts. For images or collections, use the approved image paths and `image`/`gallery` nodes described in the manifest contract.

Validate a single manifest with `lma plugin validate <manifest.yaml>`. For packaged widgets, add representative fixture source data and run `lma plugin validate <package-dir>`, `lma plugin test <package-dir>`, and `lma plugin preview <package-dir>`. Fixtures validate source shape and layout data offline; playback still needs a reachable, authorized stream and a browser check.
