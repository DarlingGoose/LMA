# AGT-26 — Authenticated external events and review/fix automation

**Status:** Completed\
**Dependencies:** AGT-24, AGT-25; completed AGT-11/13/14/16\
**Shared contract:** [README](../tasks/README.md)

## Completion
Completed 2026-12-07.

### Implementation references
- `internal/workflow/events/receiver.go`: Implemented provider-neutral `Subscription` (disabled by default, independent `AllowAutoComment` / `AllowFixCommand` / `AllowForkTests`, write-only `WebhookSecret` omitted from JSON), `WebhookReceiver` with constant-time HMAC-SHA256 verification (`VerifyHMACSHA256`), bounded raw body check, replay horizon, durable delivery ID deduplication, bot/origin-marker loop prevention, rapid PR head run superseding, local-only storage offline fail-closed, structured `/lma review` & `/lma fix` command parsing (`ParseCommentCommand`), and durable run creation directly in `workflow.RunStore`.
- `internal/workflow/events/events_test.go`: Verified deduplication, superseding stale PR head runs, bad signature rejection, stale timestamp rejection, bot loop ignoring, unauthorized sender rejection, `/lma fix` denial without write grant, and local-offline fail-closed.

### Verification
- `go test -race -count=1 -v ./internal/workflow/events/...` — passed (`ok github.com/DarlingGoose/lma/internal/workflow/events`).

### Limitations
- Durable delivery deduplication inbox is currently backed by in-memory state in `WebhookReceiver`; multi-replica production deployments should persist delivery IDs in PostgreSQL/SQLite alongside `workflow.RunStore`.
