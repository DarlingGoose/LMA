# 23 — Personal projects and shared workspaces

Depends on: 02. Required before local data storage, chat, sharing, and the release acceptance in tasks 21, 09, 13, 22, and 16.

Give each user a private personal workspace with a Default project. A workspace is the collaboration and membership boundary; a project within it groups chats, memories, files/attachment references, and project instructions for one purpose. Users can create more personal projects and invite another account, such as a spouse, into a separate shared workspace and selected projects. Existing `workspace:<id>` RBAC scope is groundwork, not a complete workspace/project implementation.

## Deliverables

- Create one private personal workspace and one Default project for each account, idempotently on account creation or migration. The personal workspace is owner-only by default. A project belongs to exactly one workspace; every saved chat, memory, memory candidate/provenance record, compaction checkpoint, and attachment reference has an immutable project ID. Existing unscoped data migrates into that user's Default project without becoming shared.
- Add workspace create/rename/archive, member invite/accept/remove, and project create/rename/archive/move operations. Define owner, editor, and viewer roles, but require explicit project membership or an explicit all-projects grant before a workspace member can read project content. A workspace invitation alone reveals only the shared workspace's safe metadata. The owner can invite a spouse into one project without exposing personal projects, other shared projects, private instructions, or connectors.
- Bind each project to one data store: hosted or one designated local data connector controlled by the project/workspace owner. Show that location and owner to every invited editor before they contribute; their new shared content will live there even if their personal default is elsewhere. A disconnected local store makes saved project content unavailable and leaves any new chat unsaved in the current browser session under task 21. Changing a project's storage location requires an explicit reviewed migration, not a silent fallback or copy. Define backup, recovery, ownership transfer, and deletion behavior before shared local storage can be enabled.
- Scope chat listing, search, memory capture/recall, compaction, retention, deletion, file attachment grants, export, and activity to the selected project. Default recall uses only that project's approved memories. Cross-project recall, copying/moving a chat or memory, and using a shared memory in a personal project each require explicit action or grant with provenance. A memory's source-chat link does not grant access to an unshared source chat.
- Support user-global instructions for personal chats and separate, visible project instructions managed by permitted project members. Do not silently expose a member's private global instructions in a shared project or inject them into turns saved for other members. Define a clear, previewable precedence for system policy, project instructions, and the current user's opted-in private instructions.
- Keep connector ownership and model/MCP/file grants separate from workspace/project membership. A project may select only connectors explicitly granted to its members or the project. A member's ability to read a project does not grant them the owner's GPU, file root, app token, or local data connector credential.
- Add project/workspace APIs, UI navigation and picker, migration paths for existing user-scope chat APIs, and authorization tests through two API pods. Record membership and role changes in bounded audit metadata without prompt or memory content.

## Acceptance

- A new account sees a private personal workspace and Default project. New chats and memories are bound to it. Creating a second project isolates search and automatic memory recall by default.
- User A invites user B into a shared workspace and one project. B can see that project, contribute only with editor permission, and cannot discover A's personal projects, another shared project, ungranted memories, or connector credentials.
- A shared project backed by A's local data connector shows B where their contributions will be stored before B writes. If A's data connector disconnects, saved project data becomes unavailable and no server persistence occurs; reconnect restores access without a hidden copy.
- Revoking project access blocks reads and writes across API pods. Retention, deletion, export, source provenance, and project movement respect project policy and do not leak data into another project or the recipient's personal store.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/workspace/store.go`, `internal/workspace/store_test.go`: Added shared MySQL tables (`lma_workspaces`, `lma_workspace_members`, `lma_workspace_invitations`, `lma_projects`, `lma_project_members`) with race-safe unique keys (`personal_owner_key`, `default_workspace_key`) for idempotent personal workspace + Default project creation across pods; explicit workspace invitations and per-project membership checks (`owner`, `editor`, `viewer`); explicit storage binding (`hosted` or `local` with mandatory `StoragePolicy` confirmation before enabling shared local storage); explicit reviewed storage migration (`confirm_migration: true`); and safe project movement.
- `internal/workspace/instructions.go`: Implemented `ValidateInstructions` and `ResolveEffectiveInstructions` with ordered precedence (`system_policy`, `project_instructions`, `user_global_instructions`) that omits private global instructions by default in shared projects and never saves them for other members.
- `internal/workspace/service.go`, `internal/apiserver/server.go`: Wired browser-session-only `/v1/workspaces/*` and `/v1/projects/*` endpoints, live local-connector online status & contributor `storage_notice` via `tunnel.Store`, automatic personal workspace + Default project provisioning on `/user` and `/v1/projects`, bounded audit logging (without prompt/memory/instruction text), and strict separation between workspace/project membership and connector ownership.
- `api/openapi.yaml`: Documented `/v1/workspaces/*` and `/v1/projects/*` endpoints.
- `internal/apiserver/workspace_integration_test.go`: Live two-pod MariaDB integration test verifying personal Default project creation, personal-workspace invitation rejection, shared workspace invitation & acceptance across pods, explicit project membership isolation, strict separation from connector ownership, shared local-storage policy confirmation & live offline detection across pods, instruction privacy in shared projects, reviewed storage migration, and immediate cross-pod revocation.
- Note: Frontend workspace/project navigation and storage-location UI surfaces are tracked and delivered in `tasks/10-nuxt-ui-and-theme.md`.

### Verification
- `go test -count=1 ./...` — passed (`cmd`, `internal/apiserver`, `internal/authz`, `internal/connector`, `internal/deviceauth`, `internal/mcp`, `internal/models`, `internal/peerauth`, `internal/tunnel`, `internal/workspace`).
- `go vet ./...` — passed.
- `sh scripts/check-license.sh` — passed.
