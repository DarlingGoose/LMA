# Plugin Store widget listings and previews

The Plugin Store lists a package and each validated widget in that package as separate browse entries. A widget entry identifies its parent package; installing it uses the existing parent-package install and review flow. Store previews are public sample data. They never read a connector, start a subscription, or execute a widget action.

## Publishing

Publish with `POST /v1/plugins/store` using the existing `slug`, `name`, `description`, `tags`, and `yaml_manifest` fields. These optional fields add previews:

```json
{
  "summary": "A short card summary",
  "preview_image": "data:image/png;base64,...",
  "widget_previews": {
    "machine": {
      "metrics": { "cpu_usage": 0.42, "memory_usage": 0.61 }
    }
  }
}
```

The outer keys in `widget_previews` must match widget IDs in the validated manifest. Inner keys must match that widget's source IDs. Values are sample source results for the generic renderer. The preview is labeled as publisher supplied, and its controls are disabled. Omit a source to show its unavailable state. Do not publish personal data or real credentials in samples.

The server accepts PNG, JPEG, and GIF data URLs only. It decodes the image, verifies the format, limits the binary to 256 KiB and dimensions to 1600 × 1600 with at most two million pixels, stores the bytes in `lma_plugin_store_previews`, and serves them from `GET /v1/plugins/store/{slug}/preview` with `nosniff`. Publisher URLs and SVG are rejected. Samples are capped at 32 KiB, 100 items or keys per collection, eight levels deep, and 2000 characters per string. The pre-publish verify endpoint checks preview metadata as well as the manifest. Legacy packages without preview metadata get a short description and a store placeholder icon.

## Browsing and placement

`GET /v1/plugins/store?view=all|plugins|widgets&limit=24&offset=0` returns `entries`, `has_more`, `offset`, and `tags`. Each widget entry has `entry_type: "widget"`, `parent_slug`, a widget summary and its validated declarative definition. The package detail endpoint also includes all validated widgets, sample data and an optional store image URL. The existing list response without `view` is unchanged for older clients.

Search matches widget names and descriptions plus parent package metadata. Kind, trust and tag filters apply to the parent package. Popular sorts by parent install count, then publication time and slug; Newest sorts by publication time and slug. In mixed results, each package appears before its widgets, in manifest order. Widget entries share the parent's install count. Pagination runs over the final mixed entry sequence. Install counts are recorded for the parent package once per user, not per widget.

After install, the store offers a dashboard destination only when an owned online connector advertises the same plugin ID, widget ID and revision, and a project is selected. The dashboard API rechecks authorization before saving the block. A package with a removed, invalid or unavailable widget remains installable, but its widget is not offered for placement.

## Verification

On 2026-12-12, `go test ./internal/plugins ./internal/apiserver -count=1` passed; the API package took 172 seconds. The focused store tests, `node --experimental-strip-types --test tests/widgets.test.ts`, `npm run typecheck`, `npm run build`, and `git diff --check` also passed. Typecheck emitted an existing Volar plugin warning, and the build emitted a chunk-size warning. Tests cover image and sample rejection, mixed pagination, widget search and parent ownership, legacy fallback, removal, and authorized and unauthorized image responses.

On 2026-12-13, `TestStoreWidgetInstallDiscoveryAndOverviewPin` exercised the actual Store-to-connector path: owner-only remote install, manifest write and catalog advertisement, duplicate install count protection, authorized Overview pin and reload, cross-user isolation, and a live source snapshot. `go test ./internal/plugins ./internal/apiserver -run 'TestStore|TestReferenceWidget' -count=1` and `npm run typecheck` passed. This is a real connector/API integration test with fixture commands; a manual browser click-through on a deployed installation remains a release smoke check.
