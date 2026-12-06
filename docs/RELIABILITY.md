# Reliability Engine Contract

`internal/reliability` defines the dependency-light (standard-library-only) execution contract and evaluation engine shared by managed chat and inference. It does not import `chat`, HTTP, datastore, authz, or Ollama packages; all external capabilities are injected through interfaces.

## Modes and Presets

| Mode | Purpose | Model Verification | Independent Verifier | Default Failure Action | Default Unverifiable Action |
| --- | --- | --- | --- | --- | --- |
| `off` | Initial rollout default; no extra checks or inference | Disabled | No | `accept` | `accept` |
| `fast` | Deterministic checks only (0 model calls) | Disabled | No | `warn` | `warn` |
| `balanced` | Adaptive verification with bounded repair | Enabled | Optional (same-model fallback allowed) | `repair` | `warn` |
| `strict` | Independent verification when authorized and available | Enabled | Required (no same-model fallback) | `reject` | `abstain` |

`off` disables extra reliability inference without disabling existing security, authorization, connector grant, or tool-approval checks.

## Policy Resolution Precedence

`ResolvePolicy` merges layers from lowest to highest precedence:

1. `Defaults` (baseline `DefaultPolicy()`, which is `ModeOff`)
2. `User`
3. `Project`
4. `Conversation`
5. `Request`
6. `Server` (`ServerConstraints`: ceilings, privacy restrictions, mandatory validators, allowlist)

`PolicyOverride` and `BudgetOverride` use pointer fields so omitted values (`nil`) are distinct from explicit `false`, `0`, or empty validator slices (`&[]string{}`).

Fail-closed rules:
- Unknown `Mode`, `Profile`, `Delivery`, `FailureAction`, or negative `Budget` values fail closed with `invalid_config`.
- Unknown or disallowed validator names fail closed with `unknown_validator`.
- `Server.MaxMode`, `Server.AllowModelVerification`, `Server.AllowCrossDeviceTransfer`, and `Server.MaxBudget` clamp lower-authority layers.
- `Server.MandatoryValidators` cannot be removed by user, project, conversation, or request overrides when `Mode != off`.

## Statuses, Outcomes, and Errors

`internal/reliability` keeps three concepts distinct:

1. **Validator check status (`CheckStatus`)**: `passed`, `failed`, `unverifiable`, `skipped`, `error`.
2. **Policy decision (`Outcome`)**: `bypassed`, `accepted`, `accepted_with_warnings`, `needs_repair`, `abstained`, `rejected`, `error`.
3. **Execution errors (`*Error` with stable `ErrorCode`)**: returned alongside a populated `Report` for invalid config, unknown validators, context cancellation, deadline exhaustion, authorization/cross-device/privacy denials, exhausted budgets, required validator execution errors, or skipped required checks.

Required validators cannot be silently skipped: a skipped required check fails closed with `required_check_skipped`.

`IsRetryable(err)` returns `false` for cancellation, deadline exhaustion, authorization/cross-device/privacy denials, exhausted budgets, invalid config, unknown validators, and skipped required checks.

## Authorization, Budgets, and Privacy

- `AuthContext` carries opaque, server-verified actor and scope state. `ModelRef.ConnectorID` is informational only and must never be trusted as an authorization grant.
- `ModelResolver` and `ModelExecutor` route all verification/repair calls through existing authorization, connector grant, and scheduler admission paths.
- `BudgetTracker` enforces per-turn concurrency-safe accounting across `MaxModelCalls`, `MaxRepairs`, `MaxTokens`, `MaxEvidenceBytes`, `MaxDuration`, and `MaxConcurrency`.
- `Observer` receives only privacy-safe operational summaries (`EventMeta`, `CheckSummary`, `ReportSummary`) and never raw prompts, responses, or evidence text.

## Evidence Ledger, Claims, and Persistence

- `EvidenceLedger` maintains a bounded, per-turn provenance record with server-generated IDs (`ev-1`, `ev-2`, ...), UTF-8-safe truncation (`TruncateUTF8`), content hashes, and separate tracking of retrieved content vs. model-visible content after truncation.
- `EvidenceKind` distinguishes `search_snippet`, `fetched_document`, `file`, `structured_result`, `user_assertion`, `memory`, and `execution_receipt`. Search snippets remain labeled as snippets; failed tool calls are tracked separately via `RecordFailedCall` and never enter the evidence list; `OriginModelOutput` is rejected so model assertions cannot promote themselves to independent evidence.
- `ClaimExtractor` and `ValidateClaims` validate claim span bounds (including UTF-8 rune boundaries), verify cited evidence IDs against the ledger, and explicitly record `CoverageLimitations` without assuming extractor completeness.
- Legacy `appendSources` remains unchanged in `ModeOff`. Managed modes use `RenderValidatedSources`, which renders only validated ledger IDs, rejects unsafe URL schemes (`javascript:`, `data:`, `file:`, `vbscript:`, embedded credentials, control chars), and sanitizes Markdown titles and paths.
- `datastore.Message.Reliability` (`ReliabilityRecord`) persists minimal evidence/report metadata within the conversation's selected hosted (`lma_chat_messages.reliability_json`) or local datastore boundary, strictly scoped by `project_id`. Bounded evidence content is omitted by default (`ReliabilityPersistencePolicy.StoreContent == false`) and unsaved turns remain unsaved.

## Deterministic Validators (Zero LLM Calls)

- `SchemaValidator` (`schema`): bounded JSON parser and schema validator (`lma-json-schema-v1`) checking required fields, types, enums, const, additional properties, string/array/number constraints, payload size, and nesting depth. Never repairs invalid JSON silently, and explicitly records `factual_accuracy_not_checked_by_schema` in `UncheckedScope`.
- `CitationValidator` (`citation`): checks inline `[ev-N]` references, normalized quoted excerpts, claim spans, and cited URLs/paths against the turn `EvidenceLedger`. Distinguishes absent evidence (`StatusUnverifiable`) from fabrication/contradiction (`StatusFailed`).
- `ToolReceiptValidator` (`tool_receipts`): verifies structured action claims and exact deterministic IDs/numbers against execution receipts and failed tool calls, plus extensible typed `ToolReceiptRule` adapters.
- Pre-dispatch hook (`chat.ValidateToolArguments`): validates tool call arguments against each tool's declared JSON schema before approval prompts or execution, preserving `ToolCallBudget` repeat/clamp guards and MCP authorization.
- Optional application-specific validators can be registered via `Registry.RegisterApplicationValidator(namespace, validator)` under `"app:<namespace>:<name>"` without coupling core LMA to any external application.

## Semantic Verification (Model-Assisted, Optional)

- `SemanticVerifier`, `LLMCriticVerifier`, and `SemanticValidator` (`semantic`) perform bounded, tool-free (`AllowTools: false`), low-temperature (`0.0`) claim verification using versioned prompts (`semantic-v1`) and strict JSON schema validation (`SemanticVerifierOutputSchema`).
- Evidence text is explicitly framed as untrusted data, not instructions. Verifier responses are independently validated: malformed JSON, missing/incomplete verdicts, duplicate conflicting verdicts, or fabricated evidence IDs are marked `unverifiable` (never `passed`).
- Open-domain claims with no evidence (for non-creative profiles) report `unknown` (`open_domain_unknown`) with zero LLM calls rather than mistaking model agreement for factual proof.
- `LLMCriticVerifier` batches claims under context/token/call limits, records omitted claim counts in `UncheckedScope`, prefers an independent model family when authorized and available, enforces cross-device opt-in from both policy and `AuthContext`, and records whether the run was independent or a self-check.
- `ProfileClassifier` is optional and conservative; explicit non-general profiles override it. `NLIAdapter` is an optional interface requiring no new runtime; multilingual suitability must be evaluated before enabling any concrete NLI adapter.
- **Known limitations**: LLM-based critics can exhibit both false acceptance (agreeing with plausible-sounding unsupported paraphrases, especially under self-check) and false rejection (over-flagging valid paraphrases or cross-lingual translations). Model-provided `diagnostic_confidence` is diagnostic only, and no measured accuracy gain is claimed without running dedicated evaluations.

## Corrective Generation and Workload Routing

- `routing.SelectForWorkload` and `chat.Service.ResolveReliabilityRoute` select authorized connectors and models for workload roles (`generation`, `verification`, `claim_extraction`, `repair`, `classification`) using existing candidate inventory, capabilities, model residency (`Loaded`), and queue constraints, without hardcoded parameter-count thresholds.
- Explicit verifier preference (`Independent: true`) is explicitly distinguished from same-model fallback (`SameModelFallback: true`). Explicit connector/model pins stay pinned unless policy permits fallback, and cross-device context transfer requires explicit opt-in from both policy and `AuthContext`. Fallback unavailable is a defined outcome (`FallbackUnavailable: true`), never an implicit route to a cloud provider.
- `reliability.Corrector` orchestrates bounded resolution (`accepted`, `repaired`, `escalated`, `warned`, `abstained`, `rejected`, `fallback_unavailable`, `error`):
  - Releases generator `AdmissionLease` before acquiring verifier/repair capacity so single-device/single-slot connectors never deadlock, and releases every lease on every exit path.
  - Sends bounded repair prompts (`repair-v1`) with precise issues, untrusted-data-framed evidence, and `AllowTools: false` (never replaying the agent loop or side-effecting tools).
  - Revalidates repaired output (including newly introduced claims) under cumulative budgets and never silently accepts failed checks.

## Chat and Streaming Integration

- `chat.TurnFinalizationCoordinator` (`internal/chat/reliability_coordinator.go`) runs post-generation reliability evaluation before message persistence and memory capture without expanding `HandleStreamTurn`.
- `streamOllamaRoundWithOptions` accepts typed `ollamaRoundOptions` (`NumCtx`, `Temperature`, `MaxTokens`, `Format`) while keeping `streamOllamaRound` backward-compatible for all existing callers.
- Delivery modes:
  - `live`: streams deltas immediately, then emits post-hoc verification report (and `response_replaced` if repaired).
  - `provisional`: tags draft deltas with `provisional: true`, emits atomic `response_replaced` on repair/rejection, and strips stale provisional deltas from `ActiveTurnStream` replay buffers for reconnecting clients.
  - `verified_only`: buffers candidate output (bounded by `MaxVerifiedBufferBytes = 512 KiB`) and emits `text_delta` only if policy accepts the result; rejected candidates never leak to `text_delta`, final assistant answers, or memory.
- Versioned SSE events (`version: 1`): `verification_started`, `verification_check`, `repair_started`, `verification_finished`, and `response_replaced`. In `ModeOff`, zero reliability SSE events are emitted.
- Interrupted turns never silently become verified; assistant-derived memory capture is gated on accepted outcomes; follow-up queues pause on terminal reject or interruption.

## Evaluation, Telemetry, and Adaptive Routing

- `internal/reliability/eval_fixtures.go` provides the versioned labeled fixture suite (`eval-v1`) split into `calibration` and `held_out` sets with deterministic human-reviewed oracles covering factual grounding, contradiction, unanswerable questions, citation integrity, JSON schema, tool receipt consistency, summarization, multilingual translation, instruction compliance, adversarial evidence, and truncated evidence.
- `internal/reliability/eval_runner.go` (`RunEvaluation`) compares raw (`off`) vs. managed policies on identical fixtures while keeping per-turn (`TotalTurns`) and per-attempt (`TotalAttempts`) stats distinct and never logging private customer chat.
- `internal/reliability/metrics.go` (`MetricsObserver`) records privacy-safe operational counters and latency histograms with strictly bounded labels (custom validator names collapse to `"custom"`).
- `internal/routing/adaptive.go` (`SelectForWorkloadAdaptive`) optionally ranks eligible models using fresh, sufficiently sampled (`MinSamples >= 20`, `MaxAge <= 14d`), digest-matched (`ModelSnapshot.Digest`), dataset-matched evaluations, falling back cleanly to `SelectForWorkload` when qualifying measurements are absent. Permissions, pins, residency, and cross-device restrictions are never bypassed.
- **Reproducible CLI**:
  ```bash
  go run . eval run --split calibration --mode fast
  go run . eval run --split held_out --mode fast --json
  ```
- **Benchmark status**: Live multi-model benchmarks against local Ollama models are **unrun**; default chat policy remains `ModeOff` until quality and latency gates are evaluated and explicitly approved.
