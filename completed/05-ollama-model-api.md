# 05 — Ollama model catalog and operations

Depends on: 03, 04.

Expose a user-scoped model interface based on `jpn-learning/pkg/handlers/ollamatunnelhandler` and `pkg/aiconnection/models.go`.

## Deliverables

- List connected devices, models, version, capacity, health, active requests, and current model loads; select a preferred device or explicit device per request.
- Stream Ollama chat/generation through the tunnel; support model pull progress and delete with separate RBAC permissions and clear confirmation in the UI.
- Pull models **on the selected remote connector's Ollama host**, never into the LMA API pod. Before pull, offer a preflight view of the selected model/tag, estimated total and additional download bytes, available disk space in Ollama's model store, and a safety margin. Prefer verified registry manifest layer sizes and account for blobs already stored locally; if the registry or local Ollama version cannot provide a trustworthy estimate, report `unknown` rather than guessing. Recheck disk space at pull time and stream actual per-layer progress and errors.
- Report an advisory memory fit assessment using the connector's available system RAM, VRAM, model size/quantization, configured context length, parallelism, and current loaded models. Distinguish disk fit from ability to run the model; memory demand varies and CPU offload can make a model runnable but slow. Show `likely fits`, `may offload/slow`, `likely too large`, or `unknown` with the reason and confidence. Never claim an exact VRAM requirement from download size alone.
- Require explicit user confirmation after showing the preflight estimate. Block a pull when known required disk bytes plus headroom exceed free space, unless the local owner explicitly changes the storage policy; allow an owner to proceed past an uncertain or adverse memory warning with clear acknowledgment. Serialize or reserve disk capacity for concurrent pulls, and let the owner cancel a pull. Limit model-management access to the connector owner or an explicitly granted `model.manage` principal.
- Keep model inventory per connector. Avoid assuming identical model names on different devices are the same route.
- Show pre-pull capability hints from the selected model/tag's catalog metadata when available. Mark them provisional and show `unknown` when missing; never infer tool calling, vision, audio, or image generation from the model name or download size. After installation, query the connector's Ollama `/api/show` for the exact installed tag and record its reported capabilities with source and verification time. Recheck when the model digest or Ollama version changes. Distinguish image input/vision from image output and an audio label from specific transcription or synthesis support. Gate feature controls on verified API/runtime support, with a clear unsupported or unknown state.
- Record the actual connector and model used in response metadata and usage/activity records.

## Acceptance

- Two devices owned by one user show distinct inventories, and an explicit selection routes to the correct one from either API pod.
- Pull progress and streamed inference survive cross-pod forwarding; a missing/offline model returns a specific recoverable error.
- A remote pull shows estimated size and remote free disk before confirmation, then progress and the actual installed size. A model that clearly exceeds disk capacity is blocked before downloading. A model with uncertain or excessive memory demand gets an honest warning without treating its disk size as a precise RAM/VRAM requirement.
- Two concurrent pull requests cannot both pass the disk check by spending the same free space. Cancellation and a failed pull release reservations and report any partial download state clearly.
- Unauthorized users cannot invoke, pull, or delete another user's models.
- A catalog-listed model shows provisional capability labels before pull. The exact installed tag shows `/api/show` capabilities afterward; missing or conflicting metadata remains visible as unknown rather than silently enabling unsupported controls.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/models/preflight.go`, `internal/models/preflight_test.go`: OCI/registry manifest `RegistryEstimator` (reporting `unknown` rather than guessing), `AssessDiskFit` with safety headroom and active pull reservations, advisory `AssessMemoryFit` (`likely_fits`, `may_offload_or_slow`, `likely_too_large`, `unknown` with confidence and reasoning), and `ParseShowCapabilities` normalizing Ollama `/api/show` capabilities (`vision` -> `vision_input`) without inferring from model name/size.
- `internal/models/store.go`: Shared MySQL/MariaDB tables for per-connector verified capabilities (`lma_model_capabilities`, invalidated on digest or Ollama version change), single-use preflight tokens (`lma_model_preflights`), row-locked cross-pod disk reservations (`lma_pull_reservations`), user preferred connector (`lma_user_preferences`), and usage records (`lma_inference_usage`).
- `internal/models/service.go`, `internal/apiserver/server.go`: Wired `GET /v1/connectors/{connectorId}/models`, `PUT /v1/connectors/{connectorId}/prefer`, `POST /v1/connectors/{connectorId}/models/pull/preflight`, `POST /v1/connectors/{connectorId}/models/pull` (streaming remote NDJSON progress, serializing/reserving disk space, releasing on cancellation/failure, and automatically verifying `/api/show` + `/api/tags` digest post-pull), `DELETE /v1/connectors/{connectorId}/models/{modelName}` (requiring `model.manage` and explicit confirmation), and `POST /v1/inference/stream` (explicit or preferred connector routing, per-connector model availability checks, `X-LMA-Connector-ID`/`X-LMA-Model` response metadata, and usage recording).
- `internal/apiserver/models_integration_test.go`: Live two-pod MariaDB integration test with two real `OllamaAgent` connectors verifying distinct per-connector inventories, explicit and preferred cross-pod routing, `model_unavailable` errors, oversized disk blocking, concurrent pull disk reservation across pods, post-pull `/api/show` capability verification, confirmed delete, and cross-user 403 isolation.

### Verification
- `go test -count=1 ./...` — passed (`cmd`, `internal/apiserver`, `internal/authz`, `internal/connector`, `internal/deviceauth`, `internal/models`, `internal/peerauth`, `internal/tunnel`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
