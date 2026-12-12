# Workflow Release Gates, Threat Model & Operations

## Overview
LMA's general-purpose agent workflow engine (`internal/workflow/...`) is domain-agnostic and reuses LMA's existing reliability, routing, scheduler, authorization, MCP, OpenCode, and hosted/local storage infrastructure.

## Staged Rollout & Feature Flag
1. **Default state**: Work API execution is controlled by `api.ServiceConfig.Enabled` (default `false` in production until operators opt in). Older clients discover availability via `GET /v1/work/capabilities`; disabled servers return `503 feature_disabled` without affecting Chat or OpenAI-compatible inference endpoints.
2. **Stage 1 (Read-only pilot)**: Enable hosted/local Work with pure + read-only capabilities only (`AllowExternalMutations: false`).
3. **Stage 2 (External mutations & apps)**: Enable external mutations only with `security.ApprovalStore` (single-use, expiring, argument-bound approvals) and `security.MutationLedger` (`unknown_effect` fail-closed).

## Threat Model & Mandatory Invariants
- **Untrusted model/tool inputs**: All planner drafts, tool responses, and repository/document text are untrusted data wrapped in injection-safe delimiters (`wcontext.NeutralizeUntrusted`) and validated against strict JSON schemas (`reliability.ValidateJSONAgainstSchema`) and fail-closed DAG checks (`engine.ValidatePlan`).
- **No privilege escalation**: Blanket shell (`shell.*`, `exec.*`, `bash.*`), unrestricted filesystem (`fs.unrestricted`), arbitrary HTTP (`http.arbitrary`), SSRF metadata/loopback targets, path traversal, and cross-project references are unconditionally blocked by `security.ExecutionGuard`.
- **Storage privacy**: Local-mode runs bind to `StorageConnectorID`; older connectors fail closed (`ErrCodeProtocolUnsupported`) and offline local storage pauses runs safely rather than spilling private content to hosted storage.
- **No fake artifacts or false verification**: Artifacts are staged privately, verified by SHA-256 and ZIP reopen/CRC, and only published atomically. Passing configured reliability checks is explicitly labeled as not factual certainty.
- **Recovery & budgets**: Budgets are bounded by the strictest of user/app/connector/server caps (`security.EffectiveBudget`), reconciled conservatively on missing provider reports, and never reset on retry or resume. Expired external mutations transition to `unknown_effect` and block blind replay until explicit human resolution.

## Rollback & Upgrade Strategy
- Schema versions (`workflow.SchemaVersion = "1"`, `template.TemplateSchemaVersion = "1"`, `tunnel.DataCapability.WorkflowSchemaVersion = 1`) fail closed on incompatible future versions.
- Rolling back Work simply disables `api.ServiceConfig.Enabled`; existing Chat, raw inference, MCP, and workspace tables remain untouched.

## Evaluation Results & Limitations
- **Deterministic CI release-gate suite** (`go test -race -count=1 -v ./internal/workflow/eval/...`): 4/4 fixtures passed (`repo_task_archive`, `research_and_dataset_numeric_oracle`, `security_adversarial_rejection`, `recovery_crash_fence_and_corrupt_checkpoint`), 0 false acceptances.
- **Live small-model hardware benchmark**: Not executed in this CI environment (`LiveHardwareExecuted: false`). Before enabling general production rollout for small models (4B–8B class), operators should run the fixture suite against target Ollama hardware and record actual model digest, quantization, latency, and human rubric scores.
