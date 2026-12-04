# 22 — Share selected chats and memories with another user

Depends on: 09, 10, 13, 21, 23. Required before the release sharing acceptance in task 16.

Let a user invite a specific signed-in LMA account, such as a spouse, to view selected conversations or memories. This is a separate grant from sharing a model connector: access to someone's GPU never reveals their chats or memory. Support both hosted and optional local data stores without silently copying local private content to the hosted database.

Project membership from task 23 is the preferred way to share an ongoing set of chats and memories. This task covers narrower item-level shares, such as one private conversation or selected memories, without making the whole project visible.

## Deliverables

- Add owner-created, recipient-accepted invitations for exact conversation IDs, exact memory IDs, or an explicitly selected memory collection. Default to read-only, no reshare, no app access, and no automatic inclusion of future conversations or memories. Let the owner choose a start/end time or expiration, and revoke at any time. Display the recipient account and the exact items before approval. Do not provide public share links.
- Offer separate permissions to view a chat, view a memory, and use a shared memory as context in the recipient's own chats. Shared memory recall returns only granted items with source/owner attribution and does not expose unrelated memories or the owner's search index. A memory's source conversation is readable only if that conversation is separately shared. Global instructions, private files, credentials, and tool results remain private unless independently and explicitly shared.
- For hosted storage, authorize every list/read/search/recall request against the owner grant and recipient identity. For local storage, route the request to the owner's online data connector and recheck the same grant there. The API may keep only grant metadata and opaque item IDs in local mode; it must not persist shared content or create a hosted copy. When that connector is offline, the recipient sees an unavailable state and no cached private content. The recipient's own selected store remains separate.
- Support an explicit snapshot or live-view choice for a shared conversation. A snapshot is a deliberate export/copy into the recipient's chosen data store, with a clear warning that revocation cannot erase copies already received; it never silently copies local-mode content into hosted storage. A live view reads current owner data, can be revoked for future access, and does not grant write access. Any future collaborative editing requires a separate permission and conflict policy. If a recipient uses a shared memory as prompt context, resulting text in their own chat may retain information from it; explain that before enabling recall.
- Enforce owner deletion and retention on live shares: deleting or expiring a source chat or memory closes its grant and removes it from recipient discovery and recall. Keep recipient acceptance and grant metadata auditable without logging private content. Prevent a recipient from resharing or authorizing an external app without a separate owner grant and their own consent.
- Add UI to select items, invite/accept, inspect incoming/outgoing shares, see storage mode and online status, use a shared memory with provenance, and revoke. Add API contracts and two-pod tests for hosted and local modes.

## Acceptance

- User A shares one named chat and two memories with user B, while a third user sees none. B cannot browse A's other chats, memories, instructions, files, or model connector without their own grants.
- B can view a live shared chat and use only an explicitly recall-enabled shared memory in B's own chat. B cannot follow an unshared source-chat link or reshare the content through an app.
- Revocation, source deletion, expiration, or local data connector disconnect blocks new live reads and recall through either API pod. The service does not claim it can erase content B already saw, exported, or incorporated into B's own answers.
- A local-mode share leaves content on A's device at rest and does not create transcript or memory rows in the hosted database. A hosted-mode share follows the hosted retention and authorization policy.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/itemshares/store.go`, `internal/itemshares/itemshares_test.go`: Added `lma_item_shares` storing only grant metadata and exact opaque item IDs (never private chat transcripts or memory text), supporting owner-created / recipient-accepted invitations for exact conversations, memories, or memory collections, read-only `live` or `snapshot` modes, separate `can_view_chat`, `can_view_memory`, and `can_recall_memory` permissions, default no-reshare / no-app-use enforcement, start/end expiry, and `CloseForDeletedItem` automatic closure when an owner deletes a source chat or memory.
- `internal/itemshares/service.go`, `internal/apiserver/server.go`, `internal/chat/service.go`, `api/openapi.yaml`: Wired `/v1/item-shares`, `/v1/item-shares/{shareId}/respond`, `/v1/item-shares/{shareId}`, `/v1/item-shares/{shareId}/conversations/{conversationId}`, and `/v1/item-shares/memories/recall`. Routes live reads to hosted MySQL or the owner's online local data connector via `DataStore.ResolveBackend` (returning `503` with zero hosted copies when local storage is offline), attributes recalled memories without exposing unshared source conversations or the owner's search index, and hooks `chat.Service.OnItemDeleted` to close shares on owner deletion.
- `internal/apiserver/itemshares_integration_test.go`: Live two-pod MariaDB integration test verifying both hosted and local data-connector modes: exact-item isolation (Bob sees only granted chat and recall-enabled memory; Carol sees none), view-only vs recall-enabled separation, `source_conversation_shared: false` for unshared source chats, automatic closure on owner deletion, zero hosted MySQL rows for local-mode shared chats, and `503` unavailable when the owner's local data connector disconnects.
- `ui/app/pages/settings.vue`: Added **Share Selected Chats & Memories** UI for sending exact-item invitations, accepting/declining incoming shares, viewing storage mode (`hosted` vs `local`) & online status, and revoking shares.

### Verification
- `go test -count=1 ./...` — passed across all 17 Go packages (`cmd`, `internal/apiserver`, `internal/apps`, `internal/authz`, `internal/chat`, `internal/connector`, `internal/datastore`, `internal/deviceauth`, `internal/files`, `internal/itemshares`, `internal/mcp`, `internal/models`, `internal/peerauth`, `internal/routing`, `internal/shares`, `internal/tunnel`, `internal/workspace`).
- `go vet ./...` & `sh scripts/check-license.sh` — passed.
- `cd ui && npm run typecheck && npm run build` — passed.
