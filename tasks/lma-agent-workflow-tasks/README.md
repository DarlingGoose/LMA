# LMA — General-purpose agent workflows / Work mode

## Objective
Build a durable, domain-agnostic execution engine capable of decomposing complex requests into bounded, evidence-backed tasks, running them on permitted local models and tools, adapting to results, and delivering actual downloadable artifacts or authorized actions. Make small models useful through constrained context, structured outputs, deterministic execution and independent review when available. Do not promise frontier-model equivalence.

Repository: [DarlingGoose/LMA](https://github.com/DarlingGoose/LMA). Source review: main tree `4bdf0cbbee255f3bda331da7356b8c49b22acd783e01373829a7b0e46bee9614` (tree identifier returned by GitHub, not asserted to be a commit). Existing completed tasks 00–33 include reliability 25–33. No implementation changes or live benchmarks are included in this archive. Proposed package/API names are contracts to reconcile with the actual repository. `AGT-` numbering avoids collisions with numeric reliability tasks and `ONB-` onboarding tasks. Copy files into `tasks/` and merge this index, not overwrite the existing task board. Follow `tasks/README.md`: after acceptance tests pass, move each task to `completed/` and append a Completion section with actual commands, results and references.

## User experience
Chat stays fast and backward compatible. Work is an explicit mode for multi-stage deliverables; users may opt in from Chat or open a dedicated Work view. Users can inspect a plan, set budgets, see evidence and validation status, approve sensitive actions, cancel/pause, resume interrupted work, and download artifacts. Basic workflows work with one permitted model sequentially; multiple devices can accelerate independent tasks only where grants, privacy and capacity permit. Fixed templates and dynamic plans share the same engine; templates are optional accelerators, not a required catalog of request types.

## Non-negotiable architecture
- Core is domain-agnostic: typed input/output references, bounded DAG, versioned plans, generic capabilities, execution attempts, validation, approval, artifact handles, and run lifecycle. Repository analysis, research, translation, curriculum and other domains live in adapters/templates, never core switch statements.
- Reuse LMA routing, scheduler, connector tunnel, MCP, OpenCode, files, project scopes, local/hosted datastore, and existing reliability contracts. Do not create parallel auth, tool grants or routing systems. See `internal/reliability/{engine,corrective,evidence,interfaces,policy,budget,types}.go`, `internal/chat/{reliability_coordinator,tool_guard,routing,approvals}.go`, `internal/scheduler/`, `internal/workspace/`, `internal/datastore/`, `internal/authz/`, `internal/apps/`, `api/openapi.yaml`.
- Reliability is a shared subsystem, not a single final critique. Use `reliability.Engine.Evaluate` and `Corrector.Resolve` on applicable model outputs at planning, stage and final boundaries. Reuse `EvidenceLedger`, `Report`, checked/unchecked scope and policy resolution. Mandatory structural, safety, permissions and artifact-integrity checks apply even in reliability Off. Fast adds zero model-based verification calls; Balanced can use bounded semantic checks/repair; Strict requires authorized independent verifier, otherwise abstain/reject as policy directs. No silent downgrade. Existing defaults remain unchanged; offer Fast for Work as an explicit choice; server constraints win.
- Workflow status (execution success), validation status (configured checks), and source coverage (what can be established) are separate. A generated report is not independent evidence; a successful tool receipt proves execution, not truth. Failed/rejected/interrupted outputs cannot become accepted evidence, feed accepted dependents, or promote durable memory. Reports must expose unsupported claims and limits. Repair must never replay a side effect.
- Reuse hosted/local project data binding. All private run inputs, outputs, evidence, drafts, checkpoints, artifacts, reports, logs containing content and embeddings must stay within authorized storage and execution boundaries. Local-offline never spills into hosted storage; durable Work pauses or is unavailable until local persistence is online. Do not promise durable browser-only jobs; no automatic backfill. Coordinate non-sensitive scheduling metadata with the existing privacy contract. No unapproved cross-device context transfer, even for validators. Use run-local working state, not implicit long-term memory opt-in.
- Database-backed multi-pod coordination, leases/fencing/CAS, transactional outbox or equivalent, durable idempotency and fail-closed uncertain effects. No assumptions of exactly-once remote execution. Tool responses and repository text are untrusted data. Model cannot grant permissions, increase budgets, select arbitrary host paths or run arbitrary code. No credentials in prompts, events, artifacts or logs.
- Artifacts are actual bytes from bounded deterministic tools, not model-invented links. Immutable/versioned hashes and scoped downloads. Stage, validate, then publish. Mandatory integrity and safe paths regardless of reliability mode.
- All API changes update `api/openapi.yaml`, frontend types, docs, compatibility tests and migrations using repo conventions. Older connectors and servers degrade explicitly; no breaking changes to Chat/raw inference endpoints.

## Task order and dependencies

| ID | Task | Dependencies |
| --- | --- | --- |
| AGT-01 | [Generic workflow and execution contracts](AGT-01-workflow-contracts.md) | Existing 00–33 |
| AGT-02 | [Capability registry and authorized tool adapters](AGT-02-capability-registry.md) | AGT-01 |
| AGT-03 | [Persistent workflow state and artifact references](AGT-03-persistent-state.md) | AGT-01 |
| AGT-04 | [Task dependency graph and execution engine](AGT-04-dag-execution.md) | AGT-01, AGT-02, AGT-03 |
| AGT-05 | [Dynamic planning and intent decomposition](AGT-05-dynamic-planning.md) | AGT-04 |
| AGT-06 | [Context engineering, working memory and evidence](AGT-06-context-working-memory.md) | AGT-03, AGT-04, AGT-05 |
| AGT-07 | [Model roles and capability-aware routing](AGT-07-model-roles-routing.md) | AGT-02, AGT-04, AGT-05, AGT-06 |
| AGT-08 | [Parallel execution and distributed scheduling](AGT-08-parallel-distributed-execution.md) | AGT-03, AGT-04, AGT-07 |
| AGT-09 | [Adaptive replanning and conditional execution](AGT-09-adaptive-planning.md) | AGT-05, AGT-06, AGT-08 |
| AGT-10 | [Workflow reliability, corrective execution and validation](AGT-10-reliability-integration.md) | AGT-04, AGT-06, AGT-07, AGT-09 |
| AGT-11 | [Permissions, approval gates and execution budgets](AGT-11-permissions-budgets.md) | AGT-02, AGT-03, AGT-04, AGT-07, AGT-08, AGT-10 |
| AGT-12 | [Generic artifact creation, deterministic rendering and storage](AGT-12-artifact-storage.md) | AGT-02, AGT-03, AGT-04, AGT-10, AGT-11 |
| AGT-13 | [Checkpointing, recovery, pause and cancellation](AGT-13-recovery-checkpoints.md) | AGT-03, AGT-04, AGT-08, AGT-09, AGT-10, AGT-11, AGT-12 |
| AGT-14 | [Workflow API and external application integration](AGT-14-workflow-api.md) | AGT-03, AGT-10, AGT-11, AGT-12, AGT-13 |
| AGT-15 | [Nuxt UI Work mode and execution timeline](AGT-15-work-mode-ui.md) | AGT-12, AGT-13, AGT-14 |
| AGT-16 | [Declarative workflow definitions and reusable templates](AGT-16-workflow-definitions.md) | AGT-05, AGT-09, AGT-11, AGT-14 |
| AGT-17 | [Repository and code intelligence reference capabilities](AGT-17-repository-intelligence.md) | AGT-06, AGT-12, AGT-16 |
| AGT-18 | [Research, document processing and data-analysis reference capabilities](AGT-18-research-document-capabilities.md) | AGT-06, AGT-12, AGT-16 |
| AGT-19 | [Visual workflow builder and template management](AGT-19-visual-workflow-builder.md) | AGT-14, AGT-15, AGT-16 |
| AGT-20 | [Small-model evaluation, benchmarking and release gates](AGT-20-evaluation-release.md) | AGT-10, AGT-11, AGT-12, AGT-13, AGT-14, AGT-15, AGT-16, AGT-17, AGT-18 |

## Phased delivery
1. **Core foundation (01–04):** pure/mock executor, state and typed capability contracts. Not exposed to production users.
2. **Intelligence (05–09):** dynamic plan, scoped evidence/context, routing, parallel/adaptive execution. Still gated behind development flags.
3. **Trust and deliverables (10–13):** existing reliability integration, shared budgets and approval enforcement, deterministic artifact creation, recovery. Required for production execution.
4. **Product and portability (14–18):** API, Work UI, declarative templates and two or more unrelated reference domains.
5. **Authoring and evidence (19–20):** optional visual editor and benchmark/release gate. 19 is not a prerequisite for initial core release; 20 is mandatory.

Tasks are numbered in topological order. 02 and 03 can proceed independently after 01; coordinate interfaces before 04. AGT-10 and 11 integrate hooks designed earlier; do not ship early executor paths without their gates. Do not delay baseline design of auth and budgets until task 11: all earlier implementations enforce existing permissions and run only authorized test fixtures while final durable enforcement is pending.

## End-to-end reference acceptance
User requests: “Inspect this repository, propose implementation tasks, create separate Markdown documents and ZIP them.” Work identifies authorized capabilities, persists objective and bounded plan, retrieves actual repository evidence, generates structured findings and task manifest, validates graph and source refs, generates individual documents, evaluates with existing reliability policy, renders Markdown deterministically and publishes a real downloadable ZIP only after validating bytes and required files. No hardcoded repo workflow in core. Repeat with a cited research report and numerical dataset report using the same engine. If a tool/model is absent, scope denied, or required checks cannot pass, provide a truthful blocked/partial/failed state, not an invented successful file.

## Integration decisions
- Maintain normal Chat and raw inference semantics. Work opt-in, existing reliability default Off unchanged. Recommend Fast for new Work only with explicit selection; do not claim semantic truth from deterministic validation.
- No automatic cloud fallback, cross-device transfer, long-term memory opt-in, file permission, repo access or command execution. Single-model sequential execution supported, Strict independent verification may be unavailable.
- Persistent local Work depends on extending the local datastore protocol and storage adapter; if unavailable disable durable local Work rather than weaken privacy. A hosted coordination plane may hold only authorized minimal opaque metadata, after threat-model review.
- Initial artifact formats are text, Markdown, JSON, CSV and ZIP. Other formats require separately implemented capabilities. Initial visual builder is optional. Provider-specific mutation idempotency is not guaranteed; unknown effects stop automatic replay.
- No benchmark claims. All requirements are proposed implementation work; inspect source at implementation time and record deviations and tests.
