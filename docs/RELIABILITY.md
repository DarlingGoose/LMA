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
- Managed mode validator plans are resolved after scoped preferences. Fast schedules deterministic citation and receipt checks; Balanced schedules semantic checks for general and grounded profiles; Strict requires them for those profiles. Schema-bearing turns schedule a structural check. An explicit empty list remains distinct from an omitted list, except for mandatory schema and Strict factual checks. Server-disabled model verification yields a configuration conflict when a required semantic check is selected.
- Chat extracts bounded verbatim claim spans and completed first-person action assertions before validation, and extracts again after repair. The deterministic extractor reports incomplete recall; zero extracted claims is not a factual pass. Explicit fenced `reference`, `source`, or `document` blocks in the current prompt enter the turn ledger as user references. Successfully read attachment excerpts enter separately; denied attachment labels and error text do not. Other user assertions and prior assistant responses do not become independent evidence.
- The critic validates IDs and excerpts against the exact UTF-8-safe text serialized into each verifier batch. Excerpt matching is byte-exact after ledger truncation; whitespace or Unicode normalization is not applied. A source excerpt must be present and cited for a supported or contradicted verdict. A user reference establishes fidelity to supplied material, not independent external truth.
- Persisted reports add optional planned/executed/skipped checks and actual claim/evidence counters. Older reports without counters display unknown coverage. UI policy acceptance remains separate from factual assessment.
- `streamOllamaRoundWithOptions` accepts typed `ollamaRoundOptions` (`NumCtx`, `Temperature`, `MaxTokens`, `Format`) while keeping `streamOllamaRound` backward-compatible for all existing callers.
- A schema-only chat turn sends Ollama `format` during generation. When the caller explicitly enables tools, tool rounds retain their definitions and the schema validator still checks the final response; Ollama format is sent on a tool-free synthesis round when one occurs.
- Delivery modes:
  - `live`: streams deltas immediately, then emits post-hoc verification report (and `response_replaced` if repaired).
  - `provisional`: tags draft deltas with `provisional: true`, emits atomic `response_replaced` on repair/rejection, and strips stale provisional deltas from `ActiveTurnStream` replay buffers for reconnecting clients.
  - `verified_only`: buffers candidate output (bounded by `MaxVerifiedBufferBytes = 512 KiB`) and emits `text_delta` only if policy accepts the result; rejected candidates never leak to `text_delta`, final assistant answers, or memory.
- Versioned SSE events (`version: 1`): `verification_started`, `verification_check`, `repair_started`, `verification_finished`, and `response_replaced`. In `ModeOff`, zero reliability SSE events are emitted.
- Interrupted turns never silently become verified; assistant-derived memory capture is gated on accepted outcomes; follow-up queues pause on terminal reject or interruption.
- Queued follow-ups use live policy semantics: the UI sends each queued item as a new turn and the server resolves its scoped preferences at dispatch time. A later preference change therefore applies to waiting follow-ups; no policy snapshot is stored in queue items.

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
- **Current limits**: Deterministic extraction is conservative and cannot prove complete claim recall. Model-assisted entailment remains fallible for paraphrases and derived arithmetic. User-supplied references have no independent truth guarantee. The evaluation fixture suite is a smoke and regression tool, not a statistically significant accuracy estimate.

## Active Evidence Acquisition and Tool Availability Diagnostics (`REL-NEXT-01`)

- **Tool availability diagnostics (`internal/chat/tool_diagnostics.go`)**:
  - Every managed chat turn records privacy-safe capability diagnostics (`ToolAvailabilityDiagnostics` / `ToolAvailabilitySummary`) distinguishing `not_requested`, `disabled`, `unauthorized`, `unavailable_offline`, `model_lacks_tool_calling`, `exposed_not_invoked`, `invocation_attempted_failed`, and `success`.
  - Runtime diagnostics are derived strictly from actual tool resolution, provider acceptance/rejection (`does not support tools`), and real dispatch outcomes — never inferred from assistant prose.
  - `resolveBuiltinTools` enforces explicit `deny` and `off` policies; `SelectInitialTools` preserves authorized `web_fetch`/`web_search` definitions when prompts include URLs, domains, or web-lookup cues, even under small context windows.
- **Extended source ingestion (`internal/chat/source_refs.go`, `internal/reliability/evidence.go`)**:
  - Preserves existing fenced `reference`/`source`/`document` blocks and authorized attachment excerpts, and adds explicit structured `references` (`CallerReference`) on chat requests plus conservative parsing of clearly designated plain-prose reference labels (`[E1] ...`, `Source A: ...`, `Reference 1: ...`, and explicitly framed `Document:`/`Content:` pairs).
  - Caller labels are stored as sanitized `Alias` metadata mapped deterministically to server-generated ledger IDs (`ev-1`, `ev-2`, ...), with deterministic collision handling (`E1#2`). Bare user assertions, blockquotes, fenced code examples, and prior assistant text are never promoted to authoritative evidence.
- **Bounded active evidence acquisition (`internal/reliability/acquisition.go`, `internal/reliability/corrective.go`, `internal/chat/evidence_retriever.go`)**:
  - Opt-in `RetrievalPolicy` (`disabled` default, `selective`, `required`) configurable via scoped preferences (`user`/`project`/`conversation`) and per-turn overrides, subject to `ServerConstraints` (`AllowExternalRetrieval`, `MaxRetrieval`, `MaxBudget`). `ModeOff` and `ModeFast` always clamp retrieval to `disabled`.
  - Preset cumulative retrieval ceilings (opt-in): Balanced (`2` rounds, `3` tool calls, `16 KiB` new evidence), Strict (`4` rounds, `8` tool calls, `64 KiB` new evidence), tracked cumulatively in `BudgetTracker` across initial verification and post-repair revalidation without reset.
  - Operates independently of generator native tool-calling support: when a small local model lacks tool calling (`model_lacks_tool_calling`), the orchestrator executes authorized read-only retrieval directly while the semantic critic remains strictly tool-free (`AllowTools: false`).
  - Verifier retrieval ranks the current turn's authorized, trusted read-only MCP tools and enabled built-in web tools with the same compact lexical index used by chat discovery. The critic receives no callable schemas. An open Live Canvas document is included as bounded user-supplied reference material, with its title and linked path in the verifier task context; it can establish fidelity to that document, not independent external truth.
  - Unattended verifier-driven retrieval requires explicit `allow` policy (never `ask`, `deny`, or `off`), enforces project/turn scope boundaries, respects closed-source/no-browse instructions (`IsClosedSourcePrompt`), applies `validatePublicWebURL` SSRF/DNS/redirect guards, redacts secrets/PII/private IPs from search queries (`SanitizeSearchQuery`), and requires server-owned classification for MCP read-only tools (`LMA_VERIFIER_MCP_READ_TOOLS="server__tool=search,server__fetch=fetch"`).
  - Post-generation retrieved evidence is tagged with `OriginVerifierRetrieval` and `GeneratorVisible: false` (`critic-only` in UI) so reports never pretend the generator saw post-generation sources.
- **Honest reporting and UI (`internal/reliability/validator_semantic.go`, `ui/app/components/ReliabilityReportCard.vue`)**:
  - Distinguishes verdict assignment (`CheckedClaims`) from substantive model evaluation (`SubstantiveEvaluation`, `EvaluatedClaims`). A zero-model-call no-evidence early return is never labeled as a model-assisted self-check; reports surface `NoEvidenceReason`, `SourceFidelityOnly`, `Retrieval`, and `ToolAvailability` summaries while preserving unknown-coverage display for legacy reports.
- **Configuration example (opt-in Balanced with selective retrieval)**:
  ```json
  {
    "model": "qwen2.5:3b",
    "content": "What changed in Go 1.24?",
    "allowed_tools": [
      { "server_id": "lma_builtin", "tool_name": "web_search", "policy": "allow" },
      { "server_id": "lma_builtin", "tool_name": "web_fetch", "policy": "allow" }
    ],
    "reliability": {
      "mode": "balanced",
      "profile": "factual",
      "retrieval": "selective"
    }
  }
  ```

- **Manual local check**: Set Reliability to Balanced and Active evidence retrieval to Selective in Settings. In the chat Tools menu set Web Search and Web Page Fetch to Auto, select an online local model, then ask a dated release or API question. Inspect the `tool_availability` SSE event, the final reliability card's retrieval calls and evidence IDs, and the critic check. Repeat with both web tools Off, then with a model that rejects native tool definitions. The latter should still retrieve through the orchestration path when retrieval and web tools remain explicitly allowed. An MCP read capability additionally needs an operator classification such as `LMA_VERIFIER_MCP_READ_TOOLS="docs__search=search,docs__fetch=fetch"`, a current workspace grant, an Allow selection, a server tool policy allowing unattended use, and a registered read-only tool without confirmation or destructive hint.
- **Remaining limits**: Search snippets are labeled as snippets; a promising public result may be fetched within the remaining call budget. Heuristic claim extraction and topical gap detection cannot prove complete factual coverage. MCP read-only hints are untrusted until combined with the operator classification and current grants. No live Ollama hardware or public-provider accuracy benchmark was run for this task. The full chat API integration suite uses local test infrastructure; real remote MCP behavior still requires an operator-side manual check.

## Corrective integration test status & release gate (2026-12-07)

- **CI regression suite**:
  - `internal/chat/reliability_regressions_test.go` covers all 15 `REL-FIX-07` production-path fixtures (saved Balanced preference, Strict without independent verifier, infrastructure total contradiction/repair, qualified inference, fabricated academic search repair, failed tool claim without replay, conflicting references, false Go 1.24 GC premise with and without release notes, fabricated critic excerpt, repair adding a new false claim, budget exhaustion, Fast/Off zero extra calls, verified-only non-leak + legacy report compatibility, and cancellation/single-slot admission cleanup).
  - `internal/apiserver/chat_integration_test.go` exercises MariaDB-backed HTTP streaming with saved Balanced/Strict/Off preferences, Fast+schema forwarding, schema+tools compatibility, and queued follow-ups inheriting live conversation preferences.
- **Release gate**:
  - All deterministic production-path regression fixtures and MariaDB API integration tests pass with zero P0 leakage, deadlock, or leaked admission leases.
  - Reports and UI (`ReliabilityReportCard.vue`) honestly distinguish policy acceptance from factual assessment, surface planned/executed/skipped checks, verdict counts, self-check vs. independent verification, budget exhaustion, and legacy unknown coverage.
  - Default chat policy remains `ModeOff` until an opt-in real-model comparison (e.g., a 4B-class and 9B-class local Ollama model across `off`, `fast`, and `balanced` on fresh conversations, recording exact digest, quantization, context, sampling settings, prompt version, hardware, false acceptance, false rejection, abstention, latency, and tokens) demonstrates net improvement without unacceptable false rejection or latency.
- **Opt-in local model evaluation**:
  - Run deterministic fixture baselines offline (no internet or model download required):
    ```bash
    go test -race ./internal/reliability/... ./internal/chat/...
    go run . eval run --split held_out --mode fast --json
    ```
  - For live local Ollama comparison, start a local Ollama connector with the target models (e.g., 4B-class and 9B-class), record `ollama show <model>` digest/quantization and hardware details, run identical prompts in fresh conversations under `off`, `fast`, and `balanced`, and keep evaluation prompts/results separate from private user conversations. No live real-model comparison was executed in this change.
