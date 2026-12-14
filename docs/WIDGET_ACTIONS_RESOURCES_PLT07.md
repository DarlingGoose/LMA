# Widget actions and secure resources (PLT-07)

A version 1 widget can declare typed actions. An action without `kind` keeps the existing tool behavior and still uses the ordinary MCP grant, confirmation, approval consumption, rate limit, and audit path. New local actions use `kind` and cannot declare a tool or bypass that path.

| Kind | Manifest fields | Behavior |
| --- | --- | --- |
| `tool` (or omitted) | `tool`, `arguments`, optional `confirm`, `result_source`, `refresh_sources` | Calls a declared plugin tool through MCP. Mutations require confirmation. |
| `refresh` | optional `refresh_sources` | Refreshes named sources or all sources. |
| `state` | `target` input ID, `value` | Changes transient widget state; reactive sources use the existing state path. |
| `navigate` | fixed local `target` path | Opens an in-app route. |
| `dialog` | short `value` | Shows a native dialog containing text. |
| `copy` | short `value` | Copies text through the browser clipboard. |
| `download` | resource `target`, optional `value` item ID | Downloads through the authorized resource endpoint. |
| `link` | fixed public HTTPS `target` | Opens a new tab with `noopener,noreferrer`. |
| `auth` | no target | Starts OAuth for the current connector and plugin/server identity. |
| `send_to_chat` | short `value` | Opens chat with a prefilled draft; it does not send automatically. |

`value` may be a literal or a simple `$sources`, `$params`, `$state`, `$event.value`, or item-scoped `$item` binding. Tool action arguments are resolved on the server. A keyed collection action may use `$item.<field>`: the server fetches the source again, verifies exactly one row with the selected ID, and resolves fields from that row. A stale or forged ID is rejected. Local actions use the already authorized browser state; they cannot name tools or supply tool arguments. Server tool actions still reject arbitrary browser-supplied tool names and arguments. The sandboxed HTML view invokes declared action IDs through its existing host bridge; the host executes local kinds and mediates tool kinds.

## Resource declarations

```yaml
resources:
  - id: cover
    origin: https://assets.example.com
    source: catalog
    path: items
    item_key: id
    url_field: cover_url
    mime_types: [image/png, image/jpeg]
    max_bytes: 4194304
root:
  type: list
  items: $sources.catalog.items
  item_key: id
  children:
    - {type: image, label: Cover art, resource_id: cover, value: '$item.id'}
    - {type: file, label: Download art, resource_id: cover, value: '$item.id'}
```

`source` must be a declared read-only widget source. `path` selects a simple field path from its result. For an array, `item_key` and `url_field` are required together. Singleton resources omit both fields and the node's `value`. The browser sends only a declared resource ID and optional item ID. The API resolves the current widget revision and owner, re-runs the authorized source, requires exactly one matching row, and reads the URL from that row. If the row, widget, or permission disappears, the resource is unavailable even if bytes were cached.

Only exact declared HTTPS origins on port 443 are accepted. Every redirect is checked against that origin, and each network connection resolves DNS and pins a checked public IP before dialing. Local/private/metadata addresses and mixed public/private DNS answers are rejected. The response must be 200, have an allowed MIME type matching the sniffed bytes, and fit within the declared byte limit (default 4 MiB, maximum 8 MiB). Supported types are PNG, JPEG, WebP, GIF, PDF, and plain text. SVG, HTML, scripts, arbitrary hosts, and browser-provided URLs are excluded. The API holds at most eight resource byte entries for 30 seconds, scoped by owner, connector, plugin, widget revision, resource ID and URL; it checks source membership before each cache hit. Responses use `nosniff` and `no-store`, and audit metadata omits URLs and resource bytes.

The standard renderer loads approved images and file downloads as short-lived browser blob URLs. Existing same-origin image URLs and Cider artwork URL handling remain for v1 compatibility. Large videos, range streaming, and PDF preview UI are work for WGT-11. Resource bytes are not exposed directly to custom HTML packages; packages can request declared downloads through host actions. PLT-08 will finish richer agent and custom-view interaction parity.

Tests include malicious URL and manifest rejection, mixed/private DNS answers, DNS rebinding at dial time, cross-origin redirects, MIME/size mismatches, forged and stale item IDs, ownership and resource removal, approval replay, and the existing audio volume guard. The browser fixture verifies approved image/file nodes use blob URLs and refresh when their item ID changes.
