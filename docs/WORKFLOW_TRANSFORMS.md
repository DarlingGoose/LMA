# Workflow row transformations (PLT-10)

Work plans already execute a bounded dependency graph through `internal/workflow/engine` and `internal/workflow/wscheduler`. Plans have at most 64 tasks, depth 16, and 16 downstream dependents per task. The coordinator enforces run, actor, and server concurrency limits and the run budget; it carries accepted upstream outputs by named `InputRef`s. Failed optional branches remain visible as failed or skipped task states. The approval gate and mutation ledger apply to external mutations. PLT-10 uses this engine instead of defining plugin-specific workflow syntax or a second scheduler.

`lma.transform.rows.v1` is a server-owned pure capability for deterministic JSON row transformations. A plan uses an ordinary `tool` task with `capability_id: lma.transform.rows.v1`, `effect_class: pure`, `version: 1`, and `expected_output.media_type: application/json`. For multi-tool flows, each `inputs` entry is an `upstream_output` reference to an accepted ancestor task. Validated literal inputs also work. The transform arguments select resolved inputs by their local names; no URL, plugin credential, or raw task ID is accepted in the arguments.

Operations:

| `op` | Required arguments | Result |
| --- | --- | --- |
| `project` | `input`, `fields` (1–16 simple field names) | Keep declared fields from each input row. |
| `filter` | `input`, `field`, scalar `equals` | Keep rows whose field equals the supplied value. |
| `join` | `left`, `right`, `left_key`, `right_key` | Inner join by scalar equality, returning `{left, right}` pairs. |

Each input is a JSON array of objects (up to 128 rows and 64 KiB). `path` selects a nested array in one input for project/filter; `left_path` and `right_path` do the same for joins. Paths use up to four dot-separated simple field names. `limit` caps output at 1–128 rows (default 128). A join rejects more than 16 matches for any left row, even when `limit` is lower. Output is at most 64 KiB and has `rows: []` plus `provenance`, a sorted list of input names and SHA-256 hashes of the accepted input bytes. The result contains no timestamps, so the same accepted inputs and arguments produce the same bytes.

Example transform task after `people` and `scores` tool tasks:

```json
{
  "id": "join",
  "name": "Join people with scores",
  "kind": "tool",
  "dependencies": ["people", "scores"],
  "inputs": [
    {"name": "people", "kind": "upstream_output", "task_id": "people", "output_name": "rows"},
    {"name": "scores", "kind": "upstream_output", "task_id": "scores", "output_name": "rows"}
  ],
  "capability": {"capability_id": "lma.transform.rows.v1", "version": "1", "effect_class": "pure", "required": true},
  "arguments": {"op": "join", "left": "people", "right": "scores", "left_key": "id", "right_key": "person_id"},
  "expected_output": {"output_name": "rows", "media_type": "application/json", "schema": {"type": "object", "required": ["rows", "provenance"]}},
  "retry_class": "none"
}
```

For model-authored drafts, use `capability_id`, `capability_version`, and `effect_class` fields instead of the compiled `capability` object. The planner resolves the effect class from the server catalog. The registry validates arguments, reauthorizes each call, applies a five-second timeout and rate limit, and records an execution receipt. The normal workflow budget accounts for the transform as a tool call. Mutating tasks still require their own explicit runtime approval.

Current scope is static DAG fan-out and row-level project, equality filter, and inner join. Dynamic task expansion, arithmetic, sorting, aggregation, and arbitrary expressions are outside this versioned capability. For partial failures, make independent branches optional and inspect their task states; a transform runs only after its declared inputs are accepted. Operators can combine multiple transforms in the same plan by referencing the previous result's `rows` path.
