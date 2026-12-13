# WGT-05: Reference plugins, security and end-to-end validation

Dependencies: WGT-01 through WGT-04

## Objective
Implement this layer of the generic LMA widget system without breaking existing plugin behavior.

## Requirements
- Implement reference manifests and structured-output helpers for system CPU/RAM/disk, GPU metrics, Sidra media controls, PipeWire/AirPlay and container monitoring. Use generic primitives only. Document dependencies, install commands and supported platforms.
- GPU: use available vendor tooling via adapters (e.g. NVIDIA nvidia-smi, AMD/Intel where supported); normalize utilization, memory, temperature, power and device identity; missing metrics are null/unavailable, never fabricated. Support multiple GPUs and absent hardware.
- System: CPU sampling over time, memory and disk metrics with units and timestamps. Containers: bounded read-only status/resource tables; no privileged Docker access changes or mutation tools by default.
- Music: structured MPRIS metadata, playback state, progress and supported controls. PipeWire: dynamic sink/stream IDs, volume and routing; safe playback/routing guard at 15% maximum initial volume, preserve lower values, abort on guard failure, explicit increases only. Do not assume every player supports every MPRIS action.
- Demonstrate polling, snapshot, interactive controls and bounded streaming using fixtures or a safe test provider. Include an MCP-backed widget example using the same renderer and adapter; document unsupported subscription capabilities.
- Run end-to-end tests from plugin install through discovery, chat rendering, live updates, direct actions, pinning, reload and disconnect. Test cross-user isolation, malicious manifests/output, oversized payloads, revoked permissions, rate limits, unsafe audio actions and legacy plugins.
- Add developer guide with manifest schema, data contract, binding syntax, examples, security rules, troubleshooting and migration guidance. Record actual test commands/results and remaining limitations.

## Acceptance criteria
- Reference plugins render without domain-specific frontend components; unsupported hardware reports unavailable.
- Automated fixtures cover all lifecycle and security cases; hardware-dependent smoke tests are documented separately and not claimed unless run.
- Existing plugin/chat regression suites pass; demonstrate bounded resource usage with multiple subscribers and no inference during widget updates.

## Completion
Inspect repository first, reuse existing abstractions, add automated tests and documentation, run relevant checks, and report changed files, test results and unresolved limitations. Do not mark complete on scaffolding alone.

## Completion record (2026-12-13)

- Reference manifests and structured helpers: `configs/plugins/system-widgets.example.yaml`, `containers-widget.example.yaml`, `mpris-player-widget.example.yaml`, `audio-outputs-widget.example.yaml`, `mcp-widget-fixture.example.yaml`, and `internal/widgetdata`. The generic renderer is `ui/app/components/widgets/WidgetNode.vue`.
- Lifecycle and security fixtures: `internal/plugins/widget_references_test.go`, `internal/apiserver/widgets_integration_test.go`, `internal/apiserver/widgets_test.go`, `internal/chat/widget_tools_test.go`, and `ui/tests/widgets.test.ts`. These cover local installation/discovery, MCP catalog matching, chat widget blocks, dashboard persistence, direct actions and approval, source refresh, access isolation, malformed data, revocation, audio guard, and bounded polling history.
- Bounded stream: the authenticated SSE endpoint at `/v1/widgets/subscriptions/{subscriptionId}/events` reuses the authorized polling group. The integration test verifies ordered updates and cross-user rejection. A slow reader holds one pending sample.
- Real-browser renderer: `ui/tests/browser/widget-browser.mjs` launches headless Chrome against the Vue component and checks reactive updates, a direct button action, and safe markdown output.
- Verification: `go test ./internal/apiserver -count=1` passed (173 seconds); `go test ./internal/plugins ./internal/widgetdata ./internal/chat ./internal/connector ./cmd -count=1` passed; `node --experimental-strip-types --test tests/widgets.test.ts`, `node tests/browser/widget-browser.mjs`, `npm run typecheck`, and `npm run build` passed in `ui/`; `git diff --check` passed.

Native connector event/stream adapters, Socket.IO, and browser SSE adoption remain WGT-09. Browser tests use fixtures; hardware-specific service checks remain per connector and are not claimed by this completion record. See `docs/WIDGET_REFERENCE_GUIDE.md`.
