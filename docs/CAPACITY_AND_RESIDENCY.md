# Shared Capacity Queue, Owner Priorities & Ollama Model Residency

LMA admits model work through one bounded, durable MySQL-backed queue per connector (`internal/scheduler/`) so all API pods enforce the same concurrency, owner priority, fairness, and model residency policies before forwarding work to Ollama.

## Relationship to Ollama Settings

| Ollama Setting / API | Role in Ollama | How LMA Coordinates With It |
| --- | --- | --- |
| `OLLAMA_NUM_PARALLEL` | Max concurrent requests per loaded model inside Ollama. | LMA's `max_active` is validated against the connector's advertised `capacity` (which should match or stay below `OLLAMA_NUM_PARALLEL`) so LMA enforces priority/fairness before Ollama queues internally. |
| `OLLAMA_MAX_LOADED_MODELS` | Max models kept simultaneously in VRAM/RAM. | LMA reads `/api/ps` in connector heartbeats to learn which models are currently resident, applies a bounded `resident_bonus_points` preference, and recommends loaded models in `/v1/routing/preview` without ever silently replacing a pinned model. |
| `OLLAMA_MAX_QUEUE` | Ollama's internal unbounded-priority FIFO queue. | LMA caps its own durable queue via `max_queued` (returning retryable `429 capacity_full`) so requests never pile up blindly inside Ollama. |
| `keep_alive` | How long Ollama retains a loaded model after a request. | LMA's per-connector `keep_alive` policy defaults to `"5m"`, balancing reuse against local memory pressure without pinning every model indefinitely. |

## Recommended Defaults by Hardware Profile

- **CPU-only / Single-GPU Laptop (8–16 GB RAM/VRAM)**:
  - `OLLAMA_NUM_PARALLEL=1`, `OLLAMA_MAX_LOADED_MODELS=1`
  - LMA policy: `max_active=1`, `max_queued=16`, `owner_reserved_slots=0`, `keep_alive="5m"`, `aging_points_per_sec=2`, `resident_bonus_points=15`.
- **Workstation / Multi-GPU Host (24–96 GB VRAM)**:
  - `OLLAMA_NUM_PARALLEL=4`, `OLLAMA_MAX_LOADED_MODELS=3`
  - LMA policy: `max_active=4`, `max_queued=64`, `owner_reserved_slots=1`, `keep_alive="15m"`, `aging_points_per_sec=2`, `resident_bonus_points=15`.
