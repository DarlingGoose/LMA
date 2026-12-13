# WGT-11 — Video and PDF widgets with media discovery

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
