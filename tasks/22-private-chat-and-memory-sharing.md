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
