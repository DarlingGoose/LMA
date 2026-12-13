# AGT-25 — Agentic code review and review publication

**Status:** Completed\
**Dependencies:** AGT-21, AGT-22, AGT-24; completed AGT-06/07/08/10/11/16/17\
**Shared contract:** [README](../tasks/README.md)

## Completion
Completed 2026-12-07.

### Implementation references
- `internal/workflow/domains/review/review.go`: Implemented `ReviewFinding`, `ComputeFingerprint`, `EvaluateCISummary` (stale-SHA, pending, skipped, and failed checks never count as passed), `ValidateFindings` (exact path & line-bound verification at head SHA, evidence requirement, secret redaction, deduplication, incomplete-diff & scope reporting), `ReviewService.PublishValidatedReview` (separate `pr.review.create` grant, live head SHA staleness check, COMMENT-only publication, single-use approval, post-timeout reconciliation), and `PlanCorrectiveHandoff` (blocks direct edits to external contributor branches).
- `internal/workflow/domains/review/template.go`: Added reusable `CodeReviewTemplate` (`review.pr_evidence_audit`) compiled by the generic `internal/workflow/template` engine.
- `internal/workflow/domains/review/review_test.go`: Verified anchor/path/evidence validation, deduplication, stale CI handling, external contributor branch protection, separate publication grant enforcement, post-timeout review reconciliation, stale head rejection, and template compilation.

### Verification
- `go test -race -count=1 -v ./internal/workflow/domains/review/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/domains/review`).

### Limitations
- Live PR review quality metrics on small local models were not measured in CI (`LiveHardwareExecuted: false`).
