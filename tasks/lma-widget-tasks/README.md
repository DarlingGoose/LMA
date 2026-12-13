# LMA generic plugin widgets

**Status (2026-12-13):** WGT-01–04 and WGT-07 are recorded in [`completed/`](../../completed/README.md). WGT-05, WGT-06 and WGT-08 have implemented slices but remain open against their acceptance criteria; WGT-09–11 are planned. The [initial assessment](ASSESSMENT.md) is retained as historical context.

| Task | Scope | Status |
| --- | --- | --- |
| [WGT-01](../../completed/WGT-01-contracts-registry.md) | Contracts and registry | Complete |
| [WGT-02](../../completed/WGT-02-data-runtime.md) | Data and action runtime | Complete |
| [WGT-03](../../completed/WGT-03-frontend-renderer.md) | Generic renderer | Complete |
| [WGT-04](../../completed/WGT-04-chat-dashboard.md) | Chat and dashboard lifecycle | Complete |
| [WGT-05](WGT-05-reference-plugins-tests.md) | Reference plugins and validation | In progress |
| [WGT-06](WGT-06-plugin-store-discovery.md) | Plugin Store discovery | In progress |
| [WGT-07](../../completed/WGT-07-user-dashboards.md) | User dashboards | Complete |
| [WGT-08](WGT-08-sandboxed-component-packages.md) | Isolated components | In progress |
| [WGT-09](WGT-09-event-stream-sources.md) | Event streams | Planned |
| [WGT-10](WGT-10-canvas-placement-actions.md) | Canvas placement and actions | Planned |
| [WGT-11](WGT-11-media-viewers-discovery.md) | Video, PDF and discovery | Planned |

Finish WGT-05's streaming and browser validation, WGT-06's install/pin check, and WGT-08's package installation and accessibility checks. WGT-09 adds connector-side event streams. Inspect the actual code before choosing package paths, endpoint names or migrations.

WGT-10 extends widget placement and contextual actions into Live Canvas and the right side panel. WGT-11 adds trusted video and PDF viewers plus provider-backed media discovery. A plugin declares widget data and actions; the host controls placement, permissions and confirmation. Core actions such as Canvas sandbox execution can use the same host surfaces without becoming a third-party plugin.

Goal: plugins provide reusable structured data and declarative interactive widgets rendered in chat, Overview, user-created dashboards and sidebar. Model discovers and displays registered widgets; live updates and direct user actions never require inference. Existing command plugins remain compatible.

MVP excludes arbitrary plugin JavaScript in the main app, model-generated component trees, unrestricted expressions, permanent telemetry storage and full MCP Apps compatibility. WGT-08 proposes an isolated opt-in package path for custom Vue/CSS logic. Prefer polling first; WGT-09 event/stream adapters must advertise actual capabilities.

Example flow: user asks about GPU -> search_widgets -> show_widget -> server emits typed widget block -> frontend subscribes -> connector executes authorized read-only source -> generic renderer updates. User pins or operates controls without model involvement.

Global constraints: enforce authorization server-side, bound all resource usage, preserve connector isolation, never fabricate live data, and enforce audio safety in tool execution.
