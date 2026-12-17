# Chat Parity Checklist (`jpn-learning` vs LMA)

This checklist audits reusable chat capabilities from `/home/n9s/go/src/github.com/DarlingGoose/jpn-learning` (`pkg/chat`, `pkg/handlers/chathandler`) against LMA's original Apache-2.0 implementation in `internal/chat/` and `internal/datastore/`.

## Ported / Adapted Capabilities

| Capability | Status in LMA | Notes |
| --- | --- | --- |
| Conversations CRUD (create, list, get, rename, archive, delete) | Implemented | Scoped to exact `project_id` (personal Default project by default); routes to hosted MySQL or local data connector (`StreamData`). |
| Persisted messages + idempotent turn IDs | Implemented | Stored as source Markdown + separate `AttachmentRef` metadata; deduplicated on `(conversation_id, turn_id, role)` across reconnects. |
| SSE streaming & truthful activity events | Implemented | `connection_selected`, `status` (`waiting_for_model`, `generating`, `calling_tool`, `compacting`, `finalizing`), `text_delta`, `tool_started/finished/failed`, `compaction`, `cancelled`, `final`, `error`. |
| Stop / cancel active turn | Implemented | `POST /v1/chat/turns/{turnId}/cancel` and client disconnect cancel upstream Ollama inference and MCP tool streams via yamux FIN; persists `interrupted: true` turn. |
| Completed-turn generation speed & rolling average | Implemented | Exact `eval_count / eval_duration * 1e9` tokens/sec; never fabricated for missing/zero duration or interrupted turns; rolling average includes sample count. |
| Context compaction (auto + manual "Compact now") | Implemented | Preserves original transcript; automatic budgeting reserves room for instructions, memories, attachments, and generation; `compact/preview` proposes checkpoint without applying; `compact/apply` saves deduplicated versioned checkpoints. |
| Context allocation and reply continuation | Implemented | Chat toolbar offers Ollama default, automatic 4k/8k/etc. growth up to a device and model based recommendation or a manual cap, or a fixed `num_ctx`; a separate 0-3 pass continuation limit handles explicit output-limit stops. The model's advertised maximum and running allocation are shown separately. `lma connect` forwards the selected per-request setting to Ollama; it does not reconfigure the Ollama service. |
| Global custom instructions + per-chat override/disable | Implemented | `GET/PUT /v1/chat/instructions`, `DELETE /v1/chat/instructions/history`, per-chat `instruction_override`/`instructions_disabled`, revision IDs recorded on turns. |
| Full-text chat search & reindex | Implemented | Project-scoped search with snippets and date/model/connector filters; independent of opt-in memory. |
| Opt-in long-term memory (`agentmemory`-compatible contract) | Implemented | Original Apache-2.0 adapter over `datastore.Backend` (hosted & local) while `agentmemory` upstream license remains pending in `docs/THIRD_PARTY.md`. Disabled until `memory_opt_in=true`; candidate review, provenance, forget, and retention supported. |
| Separate chat & memory retention + bulk purge | Implemented | `GET/PUT /v1/chat/retention`, `POST /v1/chat/retention/purge`; cascade-deletes derived memories unless `retain_on_chat_delete=true`. |
| Local-mode offline unsaved browser session | Implemented | When local data connector is offline, `POST /v1/chat/stream` streams from Ollama with `unsaved: true` and writes zero rows to hosted MySQL. |
| MCP tool calling | Implemented | Uses LMA's MCP registry (`internal/mcp`) with a small context-scaled initial tool set, turn-by-turn `find_tools` discovery ranked by a per-turn lexical index of authorized tool names, descriptions, and argument metadata, approval for tools not enabled in the chat, bounded rounds/output, and explicit untrusted-output framing. Full schemas are loaded into the model context only when selected. |

Tool execution statistics record tool discovery search counts, misses, selected aliases, and each recorded selection's outcome (`unused`, `attempted`, `succeeded`, or `failed`). Selection details are capped at 32 per turn; the total count remains exact. Search queries are not stored in these statistics or in `find_tools` call summaries.

History reads list recent messages with message IDs and an explicit marker when content is shortened. `read_conversation` can page a specific message with `message_id`, `offset`, and `byte_limit`; `preview_bytes` controls listed message excerpts. Defaults and per-call maximums scale with the active context: at 16k, previews default to 2 KiB per message (maximum 4 KiB) and pages default to 4 KiB (maximum 8 KiB); at 64k, those values become 8/16 KiB and 16/32 KiB. `read_tool_result` accepts a past `conversation_id` for its stored tool artifacts after the usual ownership and authorization checks, and artifact pages use the same context-scaled page limits. Explicit page reads are delivered directly to the model or return a request to retry with a smaller page when the remaining prompt cannot fit them. The tool meter shows current prompt size separately from cumulative inline tool output. Automatic 16k-context turns allow 12 tool rounds and 4,096 inline tool output tokens, while the full prompt still reserves room for model output.

## Explicitly Omitted `jpn-learning`-Only Features

The following domain-specific features from `jpn-learning` have no backing data in LMA and are intentionally omitted:

- **Course & lesson search (`course_search.go`)**: Tied to `jpn-learning` Japanese curriculum tables.
- **Notes, comments, and study-project sections (`pkg/note`, `pkg/project`)**: Replaced by LMA's general-purpose workspaces/projects (`internal/workspace`) and sandboxed file connector (Task 12).
- **Japanese dictionary / kanji / SRS flashcard tools**: Learning-app-specific tools; users can connect equivalent MCP servers via `lma mcp connect`.
- **External webhook message ingestion (`WebhookRequest`)**: Omitted in favor of authenticated browser sessions and delegated external app OAuth (Task 14).
