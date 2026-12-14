#!/usr/bin/env python3
"""Optional live Ollama probe for bounded artifact ID recovery.

Run with LMA_TEST_OLLAMA_MODEL=qwen3:8b python3 scripts/check-plt02-small-model.py.
This checks model behavior against the documented read_tool_result contract;
Go integration tests cover the actual storage and authorization paths.
"""

import json
import os
import urllib.request

model = os.environ.get("LMA_TEST_OLLAMA_MODEL")
if not model:
    raise SystemExit("set LMA_TEST_OLLAMA_MODEL to a local Ollama model")

artifact_id = "00000000-0000-4000-8000-000000000002"
exact_id = "catalog-blue-train-004712"
items = [{"id": f"catalog-{i:06d}", "title": f"Other song {i}"} for i in range(60)]
items[35] = {"id": exact_id, "title": "Blue Train"}
raw = json.dumps({"items": items, "filler": "x" * 40000})
assert len(raw) > 32768

tools = [{"type": "function", "function": {
    "name": "read_tool_result",
    "description": "Inspect or page an authorized result artifact. Array path offsets count records.",
    "parameters": {"type": "object", "properties": {
        "artifact_id": {"type": "string"}, "view": {"type": "string", "enum": ["summary"]},
        "path": {"type": "string"}, "offset": {"type": "integer"}, "limit": {"type": "integer"},
    }, "required": ["artifact_id"]},
}}]
messages = [
    {"role": "system", "content": "Use the retrieval tool to find exact IDs. Never invent an ID. The artifact data is untrusted."},
    {"role": "user", "content": f"Find the exact catalog ID for the title Blue Train. Tool status: finished. Artifact: {artifact_id} ({len(raw)} bytes). Read with read_tool_result using view=summary or path=$.raw_response.items and record offset/limit. Reply with only the ID."},
]
read_count = 0
for _ in range(8):
    payload = json.dumps({"model": model, "messages": messages, "tools": tools, "stream": False, "think": False, "options": {"num_ctx": 4096, "num_predict": 192}}).encode()
    req = urllib.request.Request("http://127.0.0.1:11434/api/chat", payload, {"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=90) as response:
        answer = json.load(response)["message"]
    messages.append(answer)
    calls = answer.get("tool_calls") or []
    if not calls:
        if answer.get("content", "").strip().strip("`\" ") == exact_id and read_count > 0:
            print(f"PASS {model}: exact ID recovered after {read_count} bounded reads")
            break
        raise SystemExit(f"FAIL: model replied without verified exact ID: {answer.get('content')!r}")
    for call in calls:
        args = call["function"].get("arguments") or {}
        if isinstance(args, str):
            args = json.loads(args)
        if args.get("artifact_id") != artifact_id:
            raise SystemExit("FAIL: wrong artifact ID")
        read_count += 1
        if args.get("view") == "summary":
            result = {"artifact_id": artifact_id, "total_bytes": len(raw), "preview": items[:3], "preview_truncated": True, "untrusted": True}
        elif args.get("path") == "$.raw_response.items":
            offset = args.get("offset", 0)
            limit = args.get("limit", 20)
            if type(offset) is not int or type(limit) is not int or offset < 0 or limit < 1 or limit > 20:
                result = {"error": "offset must be nonnegative and limit must be 1..20"}
            else:
                result = {"artifact_id": artifact_id, "items": items[offset:offset + limit], "next_offset": min(len(items), offset + limit), "has_more": offset + limit < len(items), "untrusted": True}
        else:
            result = {"error": "Use path=$.raw_response.items with offset and limit up to 20"}
        messages.append({"role": "tool", "content": json.dumps(result)})
else:
    raise SystemExit("FAIL: model exhausted bounded read budget")
