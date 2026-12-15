# Reference widgets and data contracts

The reference widgets use the ordinary plugin manifest and the generic widget renderer. The connector executes source tools locally. Browser refreshes, chat placement, pinning and direct actions use the same authenticated widget API; no source requires a model call after placement.

## Install

Build and install the current `lma` binary on the connector device, then copy only the examples you need into `~/.config/lma/plugins/`:

```sh
go build -o lma .
mkdir -p ~/.local/bin ~/.config/lma/plugins
install -m 0755 lma ~/.local/bin/lma
cp configs/plugins/system-widgets.example.yaml ~/.config/lma/plugins/system-widgets.yaml
cp configs/plugins/containers-widget.example.yaml ~/.config/lma/plugins/containers-widget.yaml
cp configs/plugins/mpris-player-widget.example.yaml ~/.config/lma/plugins/mpris-player.yaml
cp configs/plugins/audio-outputs-widget.example.yaml ~/.config/lma/plugins/audio.yaml
cp configs/plugins/mcp-widget-fixture.example.yaml ~/.config/lma/plugins/mcp-widget-fixture.yaml
lma plugin validate
```

Run `lma connect` with plugins enabled. MCP widgets also require the connector's MCP manager, which `lma connect` starts for `kind: mcp` plugins. The connector reloads changed local plugin manifests; installed binary changes require a connector restart. Use the Widgets catalog to place a live or snapshot instance, or ask chat to show one and pin it to Overview.

## Author a packaged widget

For a new widget, keep its tools, sources, actions, and declarative `root` in an ordinary version 1 plugin YAML. Add a `package.yaml` in the same directory to group the manifest, local component dependencies, and JSON fixture data. This wrapper is optional; the standalone YAML examples above continue to work. A minimal package looks like this:

```yaml
version: 1
plugin: catalog.yaml
dependencies: [dependencies/card.yaml]
fixtures: [fixtures/search.json]
requires: [widgets.v1, components.v1]
```

The [catalog example](../examples/plugin-sdk/catalog/package.yaml) shows a search widget using a reusable card component. The [telemetry example](../examples/plugin-sdk/telemetry/package.yaml) uses the same component, and the [task example](../examples/plugin-sdk/tasks/package.yaml) shows an account-backed HTTP widget with an environment variable token placeholder. Each fixture supplies sample values for declared widget sources; it does not call an external service.

```sh
lma plugin validate examples/plugin-sdk/catalog
lma plugin test examples/plugin-sdk/catalog
lma plugin preview examples/plugin-sdk/catalog
lma plugin install examples/plugin-sdk/catalog
lma plugin doctor
```

Validation and fixture testing work offline. The install preview lists pinned dependencies, changes, and new permissions before confirmation. Upgrade keeps a rollback snapshot; restore it with `lma plugin rollback sdk-catalog`. Use `lma plugin publish <package-directory>` to publish the root and its dependencies to the Plugin Store. The [Plugin SDK guide](PLUGIN_SDK.md) covers the package schema, capability requirements, Store search, migration from one YAML file, and the authoring skill. The [widget manifest contract](WIDGET_MANIFESTS.md) covers the node and data bindings inside the YAML.

| Manifest | Platform and requirements | Data |
| --- | --- | --- |
| `system-widgets` | Linux, `/proc/stat`, `/proc/meminfo`, `df` | CPU usage sampled over 200 ms, memory and root disk bytes/fractions |
| `containers-widget` | Docker CLI and existing daemon access | Up to 50 running containers, status and one-shot resource data |
| `mpris-player` | Linux session D-Bus, `playerctl`, `busctl` | Selected player, track, position and supported controls; set `player` parameter to an exact name such as Sidra |
| `audio` | PipeWire PulseAudio compatibility, `pactl`; RAOP sinks for AirPlay | Up to 100 sinks and streams, dynamic IDs, volumes and routing |
| `mcp-widget-fixture` | `lma` binary and MCP manager | A bounded counter through an MCP `tools/list` and `tools/call` provider |
| Cider v1/v2 | Cider local API and `CIDER_TOKEN` in connector process | Song and playback via fixed local HTTP origin |

Optional `nvidia-smi` is used for NVIDIA GPUs. AMD metrics come from Linux DRM sysfs; Intel devices are listed by DRM identity with unavailable metrics represented as `null`. A device with no supported GPU yields `available: false` and `gpus: []`. NVIDIA fields include identity, utilization, VRAM, temperature and power when reported. AMD sysfs may omit temperature or power. No metric is synthesized from another field.

## Manifest contract

A widget has a stable ID and revision, up to eight sources and sixteen actions. Sources name a read-only tool in the same plugin; manual sources may bind to `$params.*`, declared `$state.*`, or other bounded source results. Actions name a declared tool and may bind to `$sources.*`, `$state.*`, `$params.*`, or `$event.value`. A `choice` node stores a local selection for a later action. Mutating actions require `confirm: true` and a matching MCP approval. Source values render through bounded primitives such as `statistic`, `table`, `timer`, `select`, and `choice`; arbitrary HTML or JavaScript is not accepted. See [the full contract](WIDGET_MANIFESTS.md).

All structured helpers emit one JSON object with an RFC 3339 `timestamp`. CPU, memory and disk use fractions in `[0,1]` for display with `format: percent`; byte values use raw bytes. GPU utilization is a fraction and absent fields are `null`. Container CPU is `cpu_percent` because multi-core workloads may exceed 100%. Source output is capped at 32 KiB, command capture at 128 KiB, GPU lists at 16, container lists at 50, and audio lists at 100. Polling intervals in the examples are 2–10 seconds. The MCP fixture's counter changes only on authorized reads.

The audio helper reads a current sink volume before default routing or stream moving. A volume above 15% is lowered to 15%, read back, and routing aborts if any step fails. Volumes already at or below 15% are preserved. Explicit volume changes use a separate mutating tool. The server repeats this safety check for widget actions on the `audio` plugin. Output and stream IDs are revalidated against the current local catalog by the helper; the widget's sink dropdown is also checked server-side against a fresh source snapshot.

For MCP-backed widgets, the manifest declares the tool contract and the connector advertises the widget only when the live MCP catalog is healthy, each source has `readOnlyHint`, and action confirmation metadata matches. Calls still go through normal MCP schema validation, ownership, grants, rate limits and audit.

## Troubleshooting

- If a widget is unavailable, check that the connector is online, the plugin is enabled, and the saved widget revision is still advertised.
- If a source is offline, run `lma widget-data system`, `gpu`, `containers`, `mpris`, `audio-outputs`, or `audio-streams` on the connector device. A missing optional GPU utility yields `null` metrics or no devices. Docker access uses existing permissions; the example does not grant access to the Docker socket.
- If Cider returns 404, check whether that installation exposes `/api/v1` or `/api/v2` and install the matching example. A 403 from Cider usually means its `apptoken` header is missing or invalid; set `CIDER_TOKEN` for the connector process.
- If MPRIS controls are absent, check that the player exports `CanPlay`, `CanPause`, `CanGoNext`, or `CanGoPrevious`. The widget hides unsupported buttons, and the helper refuses unsupported calls.
- If audio routing fails, read sink volume and confirm the destination is still present. The guard intentionally aborts when volume is unknown.
- Widget subscriptions can be observed as an authenticated SSE stream at `GET /v1/widgets/subscriptions/{subscriptionId}/events`. It sends the current snapshot, then sequenced updates from the shared polling or connector event loop. Each watcher holds at most one pending update; slow readers receive the newest sample. The stream checks access again on each heartbeat and closes after revocation. Close the stream and delete the subscription when leaving the widget.
- The Cider v1 example uses `API:Playback` Socket.IO events to refresh its normal read-only song and state snapshots. Its installed connector must expose a compatible Socket.IO endpoint; set `engine_io: 3` on the event if that installation uses Engine.IO 3. The v2 example still polls. The system and GPU examples use connector-local metric streams at five-second intervals. All event sources retain bounded snapshot fallback.

## Verification record

On 2026-12-12, these checks passed in the development workspace:

| Command | Result |
| --- | --- |
| `go test ./internal/plugins ./internal/widgetdata ./internal/chat ./internal/apiserver ./internal/connector ./cmd -count=1` | All six packages passed; the API package took 168 seconds. |
| `go test ./internal/plugins -run 'TestReference|TestMCPWidget' -count=1` | Reference manifest install/discovery and live MCP fixture tests passed. |
| `node --experimental-strip-types --test tests/widgets.test.ts` (in `ui/`) | Widget browser tests passed. |
| `npm run typecheck` and `npm run build` (in `ui/`) | Passed; emitted existing Volar and chunk-size warnings. |
| `go build -o /tmp/lma-widget-reference .` | Passed. |

Read-only local smoke calls to `/tmp/lma-widget-reference widget-data` returned structured responses for `system`, `gpu`, `containers`, `mpris`, and `audio-outputs`. This machine reported one AMD GPU, three Docker containers, six audio outputs, and a paused MPRIS player; these observations depend on the local environment. No playback or audio routing was changed during smoke testing. The MCP fixture was started through the actual MCP manager, advertised in its live catalog, and answered a tool call.

Tests exercise manifest validation, local install/discovery, CPU and GPU parsing, bounded output, MCP catalog/protocol behavior, the 15% audio guard, source subscriptions, action approval, chat placement, dashboard persistence, cross-user isolation, stale data, revocation, malformed and oversized responses, and legacy plugin paths. Browser rendering is covered by component tests and the generic renderer; a full browser session against each hardware plugin was not run. On 2026-12-15, focused WGT-09 tests passed for Socket.IO, JSON WebSocket, metric sampling, event ordering, and the API-to-connector subscription route. Hardware-dependent smoke checks must be repeated on each target connector; a local result does not establish support on another device.

The widget route integration fixture also opens the polling subscription's SSE endpoint, verifies two ordered samples, and rejects another user's attempt to open that stream. The stream shares the existing bounded subscription group and introduces no additional connector reads.

On 2026-12-13, `go test ./internal/apiserver -run '^TestWidgetRoutesThroughMCPAndAudit$' -count=1`, the focused widget API test set, and the plugin, widgetdata, chat, connector, and CLI package tests passed. `node tests/browser/widget-browser.mjs` (in `ui/`) launched headless Chrome against the real Vue renderer and verified reactive updates, a direct button action, and safe markdown output. The fixture uses local sample data; it does not claim that Cider, Sidra, or audio routing was exercised in a browser.
