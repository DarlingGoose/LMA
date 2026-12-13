# HTTP plugin tools

An HTTP plugin uses a fixed `base_url` and a fixed path for each tool. A tool may set its own fixed `base_url` for a different API origin. Base URLs cannot contain credentials, query strings, fragments, or template bindings.

## Read-only POST

GET tools must use `read_only: true`. POST tools are mutations by default. A POST endpoint known to perform only a read may use both `read_only: true` and `trusted_read_only_post: true`. This is a trust assertion by the plugin author. `require_confirmation: true` can still require approval for such a tool. A dangerous POST cannot use the trust flag.

```yaml
- name: search
  method: POST
  path: /amapi/run-v3
  read_only: true
  trusted_read_only_post: true
  body:
    path: "/v1/catalog/jp/search?term={{query|urlquery}}&types=songs"
  parameters:
    query: {type: string, required: true}
```

Use `{{name|urlquery}}` inside a body string that contains a nested URL, such as Cider's Apple Music proxy path. For a tool's own URL query, use `query:`; LMA encodes each value:

```yaml
query:
  term: "{{query}}"
  limit: "10"
```

An exact JSON body binding such as `volume: "{{volume}}"` retains the declared `number`, `integer`, or `boolean` type. Numeric parameters support `minimum` and `maximum`; LMA validates and enforces both bounds. Both appear in the tool's input schema.

## Response projection

Use `response` to select fields from a JSON response. Paths are dot-separated object keys. Arrays can be limited to 100 items. A selected array is returned as `items`; a selected object keeps its keys.

```yaml
response:
  path: data
  fields:
    id: id
    title: attributes.name
  limit: 10
```

Set `empty_if_missing: true` for an optional result list, such as a search category with no matches. It returns `items: []` when the selected path is absent. Other projection errors still fail.

The raw response limit is 256 KiB. A projected response must fit within 32 KiB. Missing fields or invalid JSON fail the tool call. On projection failure, the result includes an explicit error and a redacted preview capped at 2,048 characters; the redacted original remains available to saved chats for authorized artifact retrieval. In saved chats, projected tool calls retain the redacted original response in the conversation's tool-result artifact. The model sees a bounded preview and can call `lma_chat__read_tool_result` with a JSON path such as `$.raw_response.data` to page through the original records. Widget sources use the original response when a tool has projection, preserving existing bindings. Set `response_view: projected` on a widget source to bind to the projected result instead.

JSON paths begin with `$` and support dot-separated object keys and numeric array indexes, for example `$.raw_response.data[0].id`. Filters and wildcards are not supported. Selecting an array uses `offset` and `limit` as record counts (up to 100 records and 8192 response bytes); without `path`, they are byte counts. Missing fields, invalid paths, and oversized single records return explicit errors.

Tool-result artifacts persist with their conversation, including across compaction and supported exports. Deleting the conversation deletes its artifacts. Retrieval requires access to the project and ownership of the conversation.

For connector results, retrieval also checks the current project MCP allowlist, connector share, server and tool policy, and active tool grant. Revoking one of these permissions blocks access to the stored response. For legacy artifacts without source columns, LMA recovers source identity from saved tool-call receipts when available. Legacy artifacts with no recoverable source remain accessible only to their conversation owner.

## Playback volume safeguard

Playback tools can declare a volume guard. LMA reads the current volume before playback, sets it to the configured maximum if it is higher, reads again to verify, and aborts playback if either read or the set fails. The configured maximum must be at most 0.2. A lower existing volume is preserved. A guard can be restricted to an action with `when_parameter` and either `when_value` or `when_values`.

```yaml
safeguards:
  volume_guard:
    read_tool: get_volume
    set_tool: set_volume
    value_path: volume
    set_parameter: volume
    maximum: 0.15
```

The read tool must be read-only and take no parameters. The set tool must be an unguarded mutation with a numeric volume parameter. External changes to volume after the preflight read remain outside LMA's control.

See [Cider's RPC documentation](https://github.com/ciderapp/docs/blob/main/docs/1.client/rpc.md) for the v1 playback volume and Apple Music proxy request shapes. The player and discovery examples are separate manifests: [player](../configs/plugins/cider-v1-widget.example.yaml) and [discovery](../configs/plugins/cider-discovery.example.yaml).
