# R08 implementation report (pre-deployment)

Date: 2026-12-17. Status: P0 fixes prepared and locally tested; production acceptance is pending deployment and authenticated smoke tests.

## Findings and changes

| Regression | Evidence and root cause | Change |
| --- | --- | --- |
| Two of five installed library widgets missing | The installed `/home/n9s/.config/lma/plugins/darlinggoose-library.yaml` is valid v1, version 1.4.0, with five widgets and 17 tools. Its component lock also names 1.4.0. `video` and `recent-videos` both use `update_video_progress` as an unconfirmed background progress action. `MCPWidgetSummaries` rejected any unconfirmed MCP mutation, so these two definitions disappeared during connector advertisement, before API registration or frontend filtering. | Permit a nondestructive background progress action in the advertisement check. Keep ordinary unconfirmed mutations rejected. Log each rejected widget, property, and reason, including failures after component expansion. |
| Book cover 404 | Production API logs show repeated `recent-books/resources/book-cover` requests returning `resource unavailable`, but the deployed handler does not log the failed substage. The exact upstream cause is unconfirmed. The installed manifest uses `last_read_books.items`, `book_id`, and internal `resolve_media_resource`; these declarations validate offline. `MEDIA_SIGNING_SECRET` is present in the MNManager deployment environment, but its value and effective operation were not inspected. | Add safe stage diagnostics correlated with the existing `X-Request-ID`; preserve opaque browser errors and never log signed URLs or tokens. Browser failures show the request ID on the retry control. The upstream failure still needs an authenticated post-deployment trace. |
| Video detail image and playback | Installed `video` resources declare `path: items`, while video nodes bind top-level `details.video_id`; the checked-in video fixture also has a top-level `video_id`. The resource resolver previously required an `items` array. | Accept a single top-level video only for resolver-backed `items` resources with a declared item key, then require the requested ID to match the authorized snapshot before invoking the resolver. A focused test covers acceptance and rejection. The manifest should use a corrected source contract in its next revision. |
| Resource request storm | A sampled production log window contained 1,450 book-cover 404 responses with a 33-byte body, 73 other 404 responses, and four 400 responses. The image component watched reactive value identity, released an image before each reload, and had no shared in-flight request lease. | Give images stable identities based on authorization owner, connector, plugin, widget revision, parameters, resource and item. Deduplicate concurrent loads, bound requests through the existing queue, cancel when the last reference leaves, and revoke private object URLs. A failed mounted image waits for explicit retry. |
| Destructive dashboard refresh | The named dashboard's Refresh button changed the `WidgetInstance` Vue key. This unmounted the entire host, discarding media, selected rows, scroll position, inputs and images. Collection pagination also reset whenever source rows changed. | Keep the instance key stable and pass a refresh generation to the mounted host. Preserve successful data when instance refresh returns an error envelope. Reset pagination only for filter or sort changes. Clear private data when the authorization owner changes. |
| Agent presents raw links | The installed 1.4.0 instructions explicitly ask for Markdown links and do not direct the agent to discover or show widgets. The widget discovery and `show_widget` contracts already exist. | Pending until P0 production functionality is verified. The installed package instructions and missing presentation widgets require a reviewed package revision. |

## Files changed

`internal/plugins/plugins.go`, `internal/plugins/component_composite.go`, `internal/plugins/widget_references_test.go`, `internal/connector/agent.go`, `internal/apiserver/widget_resources.go`, `internal/apiserver/widget_resource_resolver.go`, `internal/apiserver/widget_resources_test.go`, `ui/app/components/widgets/WidgetImage.vue`, `WidgetHost.vue`, `WidgetCollection.vue`, `WidgetInstance.vue`, `ui/app/pages/dashboards/[id].vue`, `ui/app/types/widgets.ts`, `ui/app/utils/widgetImageResources.ts`, `ui/tests/browser/widget-image-queue.fixture.ts`, `ui/tests/browser/widget-reactive.fixture.ts`, and `examples/plugin-sdk/darlinggoose-library/darlinggoose-library.yaml`.

## Tests actually executed

- `npm run typecheck` and `npm run build`: passed.
- `npm run test:widget-browser`: passed, including six-resource request counts, shared image requests, cancellation, and state preservation through refresh. The fixture emits unresolved Nuxt component warnings but its assertions pass.
- `npm run test:playback-browser`: passed. It saved fixture screenshots at `/tmp/r07-screenshots/{idle,loading,active,error}.png`.
- `go run . plugin validate /home/n9s/.config/lma/plugins/darlinggoose-library.yaml`: valid v1 plugin, five widgets, 17 tools.
- `go run . plugin validate examples/plugin-sdk/darlinggoose-library`: passed after correcting its remote MCP declaration; this checked-in example is version 1.0.0 and has three widgets.
- `go test ./internal/plugins ./internal/connector ./internal/apiserver`: passed.
- Focused `go test -race` for plugin advertisement and resource delivery: passed.
- Focused `go test ./internal/mcp` authorization and sensitive execution: passed.
- `git diff --check`: passed.

## Production verification and remaining work

Before fixes, the deployed `lma-api` logs showed the book-cover request burst above. Production currently runs `ghcr.io/darlinggoose/lma:v0.6.0`, `ghcr.io/darlinggoose/lma-api:v0.6.0`, and `registry.mnlib.com/mnmanager:1.1.17`; the fixes in this report are not deployed. No authorized post-fix book cover, video thumbnail, playback, persisted progress, agent rendering, or after-fix request count has been observed. No production browser screenshot is available; the screenshots listed above are local playback fixtures.

The release gate remains open. Deploy the connector, API, and frontend together; confirm that the connector advertises all five 1.4.0 definitions and the API persists them; then use a signed-in account to test the ten requested production smoke cases. The new resource stage log will distinguish snapshot, resolver, origin, and upstream failures without exposing credentials. If the resolver returns HTTP 401 or 403, inspect the existing OAuth credential and scopes; `library.write` should be needed for playback progress, not for read-only image resolution. Complete the four additional presentation widgets and agent instructions only after P0 media delivery and refresh behavior pass in production.
