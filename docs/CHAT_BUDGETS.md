# Chat context, memory, and tool budgets

The chat Context control sets the model's context window. Compaction settings control how older history is summarized. The Tools control sets a per-turn tool budget and a memory recall count; browser choices are saved locally. The server applies its configured tool ceilings to every turn and reports the effective limits in the turn usage summary.

Optional API environment variables:

| Variable | Effect | Default |
| --- | --- | --- |
| `LMA_CHAT_CONTEXT_BUDGET_CHARS` | Upper bound on prompt context size, in estimated characters | Model window (roughly four characters per token) |
| `LMA_CHAT_KEEP_RECENT_MESSAGES` | Recent messages retained verbatim during automatic compaction | 4 |
| `LMA_CHAT_MEMORY_RECALL_LIMIT` | Memories recalled when the browser uses automatic recall | 2 at ≤4K context, 3 at ≤8K, 5 above 8K |
| `LMA_CHAT_TOOL_MAX_ROUNDS` | Server ceiling for tool rounds | 27 |
| `LMA_CHAT_TOOL_MAX_CALLS` | Server ceiling for tool calls | 108 |
| `LMA_CHAT_TOOL_MAX_PARALLEL_CALLS` | Server ceiling for parallel calls | 4 |
| `LMA_CHAT_TOOL_MAX_INLINE_TOKENS` | Server ceiling for inline tool output tokens | 16,384 |
| `LMA_CHAT_TOOL_MAX_TRANSPORT_BYTES` | Server ceiling for total tool transfer bytes | 16 MiB |

Invalid environment values stop API startup with the variable name and accepted range. Browser custom values above a server ceiling are clamped. Existing conversations and messages remain stored when the prompt is compacted.
