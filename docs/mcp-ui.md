# MCP Apps and A2UI preview

## Model-composed chat cards

`lma_widgets__compose_ui` lets a model assemble a bounded chat card from trusted text and metric components plus exact widget references returned by `search_widgets`. The server validates every component, applies the normal widget parameter and authorization checks, stores the composition with the assistant message, and restores its widget instances when chat history is opened. Interactive controls remain inside the authorized widget runtime. The model cannot submit HTML, scripts, arbitrary component names, resource URLs, or tool calls as UI components.

The compose tool is available with the ordinary widget tools and does not depend on `LMA_MCP_UI_ENABLED`. To smoke test it after deploying compatible API and frontend builds, ask: “Show my recently watched videos in a card with a short introduction and a remaining-time metric.” Confirm that the card survives a chat reload, that the video widget still requires the user's authorization, and that its playback controls work without another model call.

The model-facing call requires a `title` and a `components` array. For example, after `search_widgets` returns a real widget reference, call `compose_ui` with `{"title":"Watch next","components":[{"type":"text","text":"Pick up where you left off"},{"type":"widget","widget_ref":"<exact reference from search_widgets>","parameters":{}}]}`. Text components require `text`; metric components require string `label` and `value`; widget components require `widget_ref` and may include a `parameters` object. A card is displayed only after the tool returns `displayed: true`. The API accepts JSON-encoded `components` arrays and widget `parameters` objects from model adapters, then validates the decoded values against the same contract. Malformed strings return a specific tool error.

This chat-card contract is an LMA bridge to dynamic composition, not the A2UI wire format. A2UI tool resources still use the gated preview below. A future step can translate these validated components to an A2UI surface once the action and data-model contracts are fully supported.

Set `LMA_MCP_UI_ENABLED=1` on both the API and the connector to enable the UI preview. Keep the flag off on production connectors until the API and frontend builds containing this feature are deployed together. Existing MCP tools and widgets continue to work with the flag off.

The connector advertises a tool's `_meta.ui.resourceUri` (`ui://`) and `_meta["org.a2ui/ui"].resourceUri` (`a2ui://`) to the API. The API exposes only an authorized tool's advertised UI resource through `POST /v1/mcp/servers/{serverId}/tools/{toolName}/ui`. Browser callers cannot supply arbitrary resource URIs. Caller credentials stay on the server and connector path. Tool policy, owner grants, project access, and connector trust still apply.

The chat stores an artifact pointer and UI format on a successful tool call. The browser fetches the authorized result and UI resource, then renders A2UI with the basic catalog or MCP App HTML inside a sandboxed iframe. UI-originated tool calls use the existing MCP call endpoint, including confirmation rules. Reserved A2UI transport tools and tools declared visible only to apps are hidden from model discovery.

This is an initial implementation. A2UI currently handles a single static `a2ui://` template, result messages, root structured data, and `a2ui_action`. Dynamic per-result templates, MCP catalog `callMcpTool`, renderer data model synchronization, and additional catalogs need follow-up work. The MCP App host supports tool calls and open links; resource and prompt requests from the app, declared network permissions, and richer host context are not yet implemented. Use self-contained app resources while testing.

## Smoke test

1. Enable the flag on a test API and connector with a test MCP server that advertises a `ui://` or `a2ui://` resource.
2. Verify the tool appears in the MCP catalog with a UI reference, while an app-only helper is absent from model tool discovery.
3. Open the tool on the MCP page, run it, and inspect the UI preview.
4. Invoke the tool in chat and reload the conversation. Verify the UI result reopens from its authorized artifact.
5. Confirm an unauthorized user cannot read the resource or call an app-only helper.
