# AGT-18 — Research, document processing and data-analysis reference capabilities

**Status:** proposed / open  
**Dependencies:** AGT-06, AGT-12, AGT-16  
**Shared requirements:** [README](README.md)

## Objective
Prove that the same engine supports non-code work; add bounded adapters for research, documents and simple deterministic data operations.

## Implementation
- Adapt `internal/webmcp`, authorized MCP search/fetch and local files. Record actual source URL, title, retrieval date, source kind (snippet vs full document), range and truncation. Apply configured search/domain/network restrictions, SSRF protections and tool grants. Unavailable fetch is not evidence; stale source labeled. No invented citations or universal factual guarantees. Cross-source conflicts and unchecked claims explicit.
- Provide safe bounded parsers for Markdown/plain text, CSV/JSON and optional PDF/DOCX adapters only if dependencies and local/hosted policy permit. Do not execute macros/scripts or fetch embedded URLs; enforce file size, page/row count, decompression and timeout limits. Return typed extracted text/records and provenance; scanned/garbled unsupported content clearly reported, no guessed extraction. Sensitive data remains in authorized scope.
- Deterministic data capability: typed select/filter/group/count/sum/min/max/mean with finite numeric parsing, explicit missing values and units, safe CSV output. No model-generated shell, SQL or arbitrary eval; existing authorized database connector can be separate capability. Record input digest, operation parameters and output receipt; model may interpret but arithmetic comes from tool. Validate numerical claims against actual result.
- Reference templates: research report (questions, source discovery, evidence, synthesis, review, Markdown report); document comparison/translation (segmentation, terminology, structure preservation, cross-document provenance); dataset report (inspect, calculate, interpret, validate, package CSV/Markdown). Optional education/curriculum example using typed schema, generic generator and prerequisites; no Isshoben-specific code in core. Missing tools => blocked/partial, not simulated execution.

## Acceptance and tests
- Run at least two non-repo fixtures with same executor: research/document report with contradictory/failed sources and CSV summary with known exact results; assert real artifacts, honest coverage, no fabricated sources, no numeric hallucination accepted as verified. Test malicious document, oversized archive, permission denial and tool unavailable. Record actual model/tool calls and domain portability.

## Completion
Append actual implementation references, verification commands/results, decisions, and unresolved limitations only after implementing and testing this task. Follow the repository task-board conventions.
