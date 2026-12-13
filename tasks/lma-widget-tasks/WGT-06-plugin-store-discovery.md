# WGT-06: Plugin Store previews and widget discovery

Dependencies: WGT-01; widget previews that render real definitions also depend on WGT-03. Complete after WGT-05 for end-to-end validation.

## Objective
Make the existing Plugin Store useful for browsing both plugin packages and the widgets they provide, with visual previews and concise descriptions.

## Current state
- `ui/app/pages/plugins.vue` already shows descriptions, search, tags, trust and kind filters, and Popular/Newest sorting. Kind means MCP, command or skill; it does not distinguish widgets.
- `internal/plugins/store.go` stores package metadata and the YAML manifest, but no preview image or widget-specific listing metadata. The WGT-01 registry is not yet wired to store discovery.

## Requirements
- Extend store metadata additively with a short listing summary and optional bounded preview images. Provide a safe default icon/placeholder for older entries. Validate image format, size, dimensions and source; serve uploaded assets through a controlled store endpoint or another approved media path. Do not load arbitrary publisher URLs in the store UI.
- Show an image or preview in listing cards and a larger gallery/detail preview where available. Allow publishers to supply images; for declarative widgets, offer a preview generated from a validated example fixture using the generic renderer. Clearly label sample values as preview data, never live connector data.
- Add an All / Plugins / Widgets browse control. Treat widgets as discoverable entries belonging to a parent plugin package, with widget name, short description, preview and capabilities. Installing a widget installs its parent package and still requires the existing connector authorization and approval flow. Avoid duplicate package installs and make parent ownership obvious.
- For installed, authorized widgets, expose an Add to Overview action. If the parent plugin is not installed, complete the normal install flow before offering placement. WGT-07 adds placement on named dashboards.
- Keep MCP/command/skill, tags, trust, search and Popular/Newest controls available. Define sorting for widget entries and specify how mixed All results are ranked and paginated. Search widget names and descriptions as well as package metadata.
- Expose only publishable, validated widget summaries in the public store; do not expose private connector installations, credentials, live values or unauthorized widget definitions. Handle legacy manifests, missing images and removed/invalid widgets gracefully.
- Update publish/verify and API contracts, store migrations, frontend types and documentation. Include preview and widget metadata in the detail view without requiring installation.

## Acceptance criteria
- A visitor can browse All, Plugins or Widgets, search either type, sort results, and identify a widget's parent package before installing.
- Cards have a concise description and an image or clear placeholder; widget samples are labeled and no live data is fetched for public previews.
- Existing plugin and skill listings, installs and filters continue to work. Tests cover image validation, widget classification, mixed listing/pagination, legacy entries and authorization boundaries.

## Completion
Inspect repository first, reuse existing store and renderer contracts, run relevant backend and frontend checks, and report changed files, results and remaining limitations. Do not mark complete on a visual mockup alone.


## Status (2026-12-13)
In progress. Store discovery, preview metadata and pagination are implemented, but the task explicitly requires WGT-05 end-to-end validation before closure. The live install/pin path still needs verification.
