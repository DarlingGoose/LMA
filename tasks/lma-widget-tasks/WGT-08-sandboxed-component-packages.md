# WGT-08 — Sandboxed component packages and widget SDK

## Goal
Allow a plugin author to ship a custom widget UI, including HTML, CSS, and compiled Vue logic, while preserving the same source, action, ownership, approval, and audit boundaries as declarative widgets.

## Plan
1. Add an opt-in `view` reference in the widget manifest with package ID, entry asset, version, digest, and declared capabilities. Keep declarative `root` as the default and fallback.
2. Package UI files with the connector plugin. Pin immutable content hashes and serve them through an authenticated, connector-scoped asset endpoint. Reject remote URLs and mutable filesystem paths as executable entries.
3. Render custom code in a sandboxed iframe on a separate origin. Define a narrow `postMessage` protocol with origin and instance checks, bounded messages, and version negotiation. Do not give the frame the app's session cookie, local storage, or direct network API access.
4. Expose a typed widget SDK: `getSnapshot(sourceId)`, `subscribe(sourceId)`, `invoke(actionId, event)`, `getParameters()`, `setPreferredSize()`, and `emitNavigation(target)`. The host validates declared IDs and calls the existing widget API. Approval, grants, rate limits, and audit remain server enforced.
5. Support safe CSS inside the frame, CSP with no external scripts, and asset loading from the pinned package. Add an iframe loading, failure, and permission fallback to the declarative root.
6. Add an explicit install/enable screen that shows requested capabilities and package origin. Show package identity and version in the widget catalog and dashboard editor.
7. Test cross-origin isolation, forged messages, stale package digests, disconnection, revoked grants, duplicate subscriptions, and keyboard/screen-reader use.

## Acceptance
A packaged player can use custom Vue/CSS, album artwork, and SDK calls without exposing application credentials or bypassing the widget runtime. A user can disable it and fall back to the declarative view. Direct HTML/JS paths cannot run in the main Nuxt page.

## Dependency
WGT-01 through WGT-04. Coordinate package signing and discovery with WGT-06.

## Status (2026-12-13)
In progress. The connector serves a hash-pinned local HTML entry through an authenticated asset endpoint; the UI runs it in an opaque-origin sandbox with a bounded SDK bridge and declarative fallback. The sample Cider player demonstrates the path. The Plugin Store still installs YAML only, so the package file must be copied to the connector separately. A complete install/enable flow and rendered-browser keyboard and screen-reader checks remain open. See `docs/WIDGET_MANIFESTS.md`.
