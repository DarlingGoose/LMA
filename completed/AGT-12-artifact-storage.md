# AGT-12 — Generic artifact creation, deterministic rendering and storage

**Status:** completed\
**Dependencies:** AGT-02, AGT-03, AGT-04, AGT-10, AGT-11\
**Shared requirements:** [README](README.md)

## Objective
Deliver real downloadable files, not model-generated claims that a file exists. Support generic artifacts with an initial Markdown/JSON/CSV/text/ZIP implementation.

## Implementation
- Add scoped artifact service with opaque artifact IDs, run/project/attempt ownership, MIME, byte size, digest, sanitized filename, version, parent/input provenance and publication state. Integrate selected hosted/local storage, authenticated streaming reads, quota, lifecycle/retention and safe orphan cleanup. Never expose host paths, credentials, public object URLs or local connector endpoints. Local-offline means unavailable, not silently copied to server.
- Implement registered pure capabilities for bounded text/Markdown, JSON (schema-validated), CSV with documented escaping/formula-injection handling, and archive creation via Go `archive/zip`. Add a template-based renderer using typed data; Markdown is text, not executable templates supplied by a model. Provide a general document writer; task-archive formatting belongs to repo template, not core. Future PDF/DOCX/slides can be optional adapters; unsupported format explicitly blocked.
- Archive only explicitly authorized artifact IDs or staged accepted files. Normalize relative archive names; reject absolute paths, traversal, ambiguous duplicate/case collisions, unsafe symlinks and reserved names. Cap entry count, individual and aggregate uncompressed/compressed bytes. Stream with cancellation, verify ZIP listing and CRC by reopening; compute manifest with byte sizes/digests; deterministic ordering and timestamp policy. No arbitrary source filesystem access or command execution. Treat existing archives as untrusted; avoid decompression bombs if import is added.
- Stage output until deterministic verification and configured reliability gates finish; artifact bytes must match accepted content/version and manifest. Publish atomically with accepted run references; failed generation or mismatches cannot return successful downloads. Validate final artifacts against expected deliverable spec, not just filename. Partial output only if policy permits and explicitly labeled with missing parts. Use authenticated attachment downloads, safe preview/sanitization and content disposition; HTML/SVG untrusted active content not rendered in origin unsandboxed.

## Acceptance and tests
- Create nine actual Markdown files (eight tasks + README), render and zip, download and reopen; match content/hash and manifest. Repeat with unrelated CSV/JSON archive. Reject missing ref, cross-project ref, traversal, duplicate names, oversized inputs, cancellation and injected file paths.
- Verify stage/publication atomicity, local mode no hosted content, deletion/retention, rejected drafts inaccessible, wrong MIME and hash mismatch. Integration tests assert files physically exist and can be downloaded with authorized session; fake URLs in generated text never become artifact links.

## Completion

Completed 2026-12-07.

### Implementation references
- `internal/workflow/artifact/render.go`: `ValidateSafeArchivePath` (rejecting absolute paths, `..` traversal, backslashes, control chars, and Windows reserved names), deterministic `RenderMarkdown` (data-only, non-executable), schema-validated `RenderJSON` (via `reliability.ValidateJSONAgainstSchema`), formula-injection-safe `RenderCSV` (`SanitizeCSVCell` neutralizing `=`, `+`, `-`, `@`, `\t`, `\r`), deterministic `CreateZIP` (sorted paths, fixed UTC timestamp, case-insensitive collision rejection, size/entry caps, cancellation, reopen + CRC + SHA-256 manifest verification), and `RegisterPureArtifactCapabilities`.
- `internal/workflow/artifact/service.go`: Scoped `Service` backed by `workflow.RunStore` and `security.DurableBudgetLedger` implementing private `StageArtifact`, validated `PublishArtifact` (checking `DeliverableSpec` and SHA-256 digest), authenticated `DownloadArtifact` (blocking unpublished/rejected drafts and returning `Content-Disposition: attachment` + `X-Content-Type-Options: nosniff`), and `ZipAuthorizedArtifacts` (strictly scoping inputs to `(projectID, runID)`).
- `internal/workflow/artifact/artifact_test.go`: Renders, stages, ZIPs, publishes, downloads, and reopens 9 actual Markdown files (README + 8 tasks) verifying byte/hash/manifest equality; verifies CSV formula-injection neutralization + schema-validated JSON archive; verifies rejection of cross-project refs, missing refs, traversal, case collisions, reserved names, unsupported HTML MIME, wrong deliverable MIME, unpublished downloads, and canceled ZIP creation.

### Verification
- `go test -race -count=1 -v ./internal/workflow/artifact/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/artifact`).
- `go vet ./internal/workflow/artifact/...` — passed.

### Decisions and limitations
- Initial supported MIME types are strictly `text/plain`, `text/markdown`, `application/json`, `text/csv`, and `application/zip`; future PDF/DOCX/slides formats require separate adapters.
- HTTP download endpoint wiring onto `api/openapi.yaml` and `internal/apiserver` lands in AGT-14.
