# Context compaction

`internal/compaction` is the shared budget and strategy layer used by chat and
workflow context assembly. Budgets count protected instructions, tool schemas,
message framing, the current request, working state, memory, tool artifacts,
output reservation, and safety margin before assigning space to history.

The default high watermark is 80% of the available history budget; the target
is 55%; the safety margin is 5%. The default output reservation is one eighth
of the effective window, clamped to 128–2048 tokens. All can be changed with
`compaction` in a chat stream request or with `chat.Service.CompactionPolicy`.
`effective_window` may be smaller than the model's advertised capacity, but
cannot exceed the allocated or advertised window. Impossible fixed budgets
return `context_budget_impossible` with required and available token counts.

Counter implementations can be registered by exact model name or prefix with
`compaction.DefaultCounters`. Without a provider tokenizer, the conservative
fallback estimates ASCII and Unicode text separately; it is an estimate, not
an exact provider count. Strategies implement `CompactionStrategy` and register
with `compaction.Registry`. Chat chooses the configured `strategy` name without
changing the execution loop. Results are validated against protected items,
source IDs, role order, and tool call/result groups.

## Deterministic strategies

`sliding_window` drops the oldest complete message groups until the remaining
history and a recovery receipt fit. It is the fallback if another strategy
cannot produce a valid compacted view.

`extractive` scores historical passages with configurable BM25, TF-IDF,
TextRank, recency, importance and maximal marginal relevance. It quotes
selected passages verbatim with source IDs in chronological order. The request
may set `compaction.extractive` weights and `compaction.strategy`.

`structured` serializes a `StructuredState` provided by
`chat.Service.CompactionStateProvider`. That state records goals, requirements,
constraints, current and superseded decisions, completed and pending tasks,
failed attempts, tool receipts, modified files, artifact references and open
questions. The strategy does not infer state from chat text. If the runtime
does not provide state, chat uses `sliding_window`; if mandatory state itself
cannot fit, it returns an explicit budget error.

All three strategies are deterministic and make no model calls.

## Intelligent memory strategies

`rolling_summary` summarizes older messages while retaining recent messages.
Set `compaction.summary.allow_inference` to enable a compressor. The provider
can be `current` (the active authorized chat model) or `external` (a
`chat.Service.CompactionCompressor` implementation, local or remote). With
inference disabled or if compression fails, the strategy uses original
passages through deterministic retrieval or extractive compaction.
`max_tokens` bounds the summary; `max_input_tokens` bounds source material.
`rebuild_every` periodically summarizes from original messages instead of
compounding the previous summary. Source IDs remain in the summary and
checkpoint. Inference is disabled by default.

`retrieval` indexes original historical messages and selects passages with
BM25 without requiring embeddings. `compaction.retrieval` supports
`mode: "bm25"`, `"vector"`, or `"hybrid"`, `max_passages`, `vector_weight`,
and conversation, workspace, task, and source type filters. A runtime can
supply vectors with `chat.Service.CompactionVectorProvider` and additional
original sources with `chat.Service.CompactionSourceProvider`. Superseded
sources are omitted; duplicate passages are selected once. Retrieved passages
are quoted verbatim with source IDs.

`adaptive` selects deterministic strategies based on effective history
capacity, workload, runtime state, optional model capabilities, measured
performance, and user preference. It preserves supplied structured state
alongside selected history. Model-assisted summaries require both
`compaction.adaptive.allow_inference` and a positive `inference_budget`;
otherwise adaptive compaction makes no extra model calls. A user can select
any of the six strategies directly with `compaction.strategy`.

Large persisted chat tool outputs are stored as project and conversation scoped
artifacts before a short execution receipt is sent to the model. The original
response can be retrieved with
`GET /v1/chat/conversations/{conversationId}/tool-outputs/{artifactId}?project_id=...`.
The same authorized endpoint accepts `view=summary` for a bounded preview and
metadata, or `view=page&offset=0&limit=4096` for a UTF-8-safe page of at most
8192 bytes. Use the returned `next_offset` while `has_more` is true. Omitting
`view` preserves the original full response for existing clients.
Receipts carry observed execution status, errors and any exit code reported by
the tool output; they do not claim that the user's task was completed.

Chat stores immutable checkpoint snapshots alongside the untouched message
transcript. Each new snapshot records a format version, strategy, parent
checkpoint ID, and covered source message IDs. Hosted checkpoint writes lock
the conversation row in a transaction before assigning a version. Local writes
use the store's writer lock. The active snapshot is a separate pointer, so
rollback does not remove newer snapshots or original messages.

`POST /v1/chat/conversations/{conversationId}/compact/rollback` accepts
`{"project_id":"...","checkpoint_id":"..."}` and selects an earlier snapshot.
`GET /v1/chat/conversations/{conversationId}` includes
`active_checkpoint_id` and the full checkpoint list. Rollback and manual
checkpoint application return a conflict while a turn is running.

When a model changes, chat budgets the next round with the new model's window
and tool definitions. If a checkpoint made for a larger window cannot fit, it
rebuilds a temporary context view from the original messages. The persisted
checkpoint remains available for later turns or rollback.
