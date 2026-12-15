# WGT-11 — Video and PDF widgets with media discovery

**Status: complete (2026-12-15).** See the [media viewer contract](../docs/WIDGET_MANIFESTS.md#media-viewers-and-discovery).

## Goal
Support trusted video playback and PDF viewing as reusable widgets in chat, Canvas, the right side panel, and dashboards. Let authorized providers supply search results and optional file actions.

## Plan
1. Add versioned `video` and `pdf` primitives to the validated widget vocabulary. Accept provider IDs or authorized file references, bounded metadata and display options; reject raw HTML, scripts, unsafe URLs and unapproved iframe origins.
2. Implement a YouTube player adapter using a validated video ID and the official embed player. Load the remote player after a user action, show unavailable/embed-blocked states, and stop playback when hidden or unmounted. Keep provider requests and credentials out of the browser where the provider contract requires it.
3. Add a PDF viewer for connected files and approved remote PDFs with bounded size, access checks, page navigation, zoom, download/open controls where permitted, and useful fallback when embedding fails. Do not expose connector-local paths.
4. Model search as a separate authorized provider action. A YouTube search adapter may call the YouTube Data API server-side, return bounded result cards, and let the user select one to play in the same widget. Search and playback must not require a model call after the user acts.
5. Model download as a separate capability with a clear destination and explicit confirmation. Offer it only when the provider grants a permitted download path or the source is an authorized file. YouTube audiovisual download must not be inferred from an embeddable video ID; the player can offer Open on YouTube instead.
6. Test malformed IDs and URLs, revoked file access, iframe origin restrictions, search pagination and quotas, blocked embeds, hidden-player cleanup, PDF size limits, download permission, and mobile Canvas/side-panel layouts.

## Acceptance
An authorized YouTube search result can open and play in a widget; an authorized PDF can be viewed in Canvas or the side panel. A download prompt appears only for a source with an explicit permitted download action.

## Dependencies
WGT-01 through WGT-04 and WGT-10. WGT-08 is optional for richer isolated player components.

## Completion record

- Added validated version 1 `video` and `pdf` nodes. The YouTube node accepts only an ID binding, loads the official embed after a user click, removes it when hidden, and keeps an Open on YouTube fallback. PDF nodes use approved resources, bounded page/zoom controls, an Open in browser fallback, and an explicit `allow_download` capability with a second confirmation step and fresh resource fetch.
- The PDF resource proxy now accepts either an exact HTTPS origin or a `connector_file` resource. Connector files resolve through an internal source that public snapshot and instance endpoints cannot read, then through the existing file service's current connector and file-share checks. MIME signature and the 8 MiB maximum are enforced before bytes reach the browser. Connector-local paths remain server-side.
- Added an opt-in YouTube Data API search manifest with connector-side API key, bounded projected results and cursor, manual Search/Next actions, and direct result selection. YouTube downloads are not offered. The generic HTTP projection can preserve a bounded page cursor, and actions may share a `result_source` for pagination.
- `go test ./internal/plugins ./internal/files ./internal/chat -count=1`, focused `internal/apiserver` widget integration and PDF resource tests, `npm run typecheck`, `npm run test:widget-browser`, and `npm run build` passed on 2026-12-15. Browser checks cover lazy video/PDF loading, invalid IDs, confirmation, and mobile width. The API fixture verifies the private file source is unavailable through the public snapshot route.

The YouTube example is disabled until `YOUTUBE_API_KEY` is configured and the plugin is enabled. Embedded playback still depends on the video's current availability and the browser's embed policy; the fallback link remains visible. The standard video node also supports approved HTTPS video files through a byte-range proxy and native browser controls. File video sources currently require widgets without parameters and source tools without arguments; connector-local video files and other embed providers need separate adapters.
