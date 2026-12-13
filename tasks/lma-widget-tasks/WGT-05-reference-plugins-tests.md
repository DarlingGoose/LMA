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

## Status (2026-12-13)
In progress. Reference manifests and helpers cover system, GPU, containers, MPRIS and PipeWire/AirPlay; the developer guide records local hardware smoke checks. The required bounded streaming example and full browser end-to-end run remain open. Event and stream source modes are explicitly rejected until WGT-09 provides an adapter. See `docs/WIDGET_REFERENCE_GUIDE.md` and `docs/WIDGET_MANIFESTS.md`.
