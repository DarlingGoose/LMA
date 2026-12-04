# 13 — Share connected clients with other users

Depends on: 02, 03, 05, 07, 10, 12, 23.

Let a connector owner invite another signed-in LMA user to use selected capabilities of a specific connected client. The recipient uses their own account; the connector token and local machine credentials never leave the owner or the server.

## Deliverables

- Owner-controlled invitation and grant records in the shared database, bound to owner ID, connector ID, recipient user ID, allowed capabilities, model/tool allowlists, access start/end timestamps, optional daily time windows, expiry or maximum grant lifespan in days, daily active-runtime minutes, and concurrency limits. Invitations require recipient acceptance; no public share link or implicit grant. An empty model allowlist grants no models, and an explicit "all current and future models" choice requires separate owner confirmation.
- Let the owner choose an IANA timezone for daily windows and quota resets. Count active execution time per request, including overlapping requests independently; waiting in the queue does not consume the daily allowance. Apply the stricter of share, app, and connector limits. Recheck limits at dispatch and while running, including when a time window closes or the daily allowance is reached.
- Let the owner set a bounded scheduling priority for each recipient grant and a separate priority for their own requests. Only the connector owner can raise those priorities. The scheduling task defines fairness, reservations, and global enforcement; priority never bypasses permissions or usage limits.
- Separate permissions for model inference, model management, MCP tool calls, file read/write, and executable file operations. Default to inference only. File access requires both an explicit share and the local connector's file policy; file execution requires the existing per-run approval and sandbox, even when shared.
- A distinct `allow_app_use` choice for each shared capability. A recipient cannot pass access to a third-party app or another user unless the owner explicitly permits that path. Sharing never grants connector management, device credentials, private chats, local paths, audit logs, or the owner's account settings.
- Project/workspace membership from task 23 may organize recipients, but it never grants connector access by itself. The connector owner must explicitly grant an exact connector capability to a person or project, and a member's effective access is the intersection of project membership and that connector grant.
- API and UI to invite by existing account, accept/decline, list incoming/outgoing shares, edit capabilities, access schedule, duration, model list, daily time budget, concurrency and priority, and revoke. Show the owner, source connector, remaining allowance and next available window when a recipient selects a shared model or tool. Keep the owner's private connection diagnostics and unrelated active tasks hidden from recipients.
- Enforce owner grant, recipient identity, capability, target model/tool/file, local policy, and remaining limits on every request at the ingress pod and again at the owning pod. Persist grants and usage counters so all API pods agree; audit invite, acceptance, use, change, and revocation.

## Acceptance

- User A shares one model on connector X with user B. B can discover and use that model from either API pod but cannot use A's other models, MCP tools, files, chats, or connector token. User C cannot discover or use X.
- A separate explicit MCP grant permits only the listed tools. File read/write and execution remain denied until their own grants and local policy checks pass.
- Revocation or expiry blocks new requests across pods and cancels active work using that grant. Owner disconnect, device revocation, or exhausted limits make the shared capability unavailable with a clear reason.
- B cannot re-share X or authorize an external app to use X unless A enabled `allow_app_use` for the exact capability.
- An expired grant, closed access window, disallowed model, exhausted daily runtime, or grant lifetime limit rejects a new call on either API pod; a running call stops when its effective time allowance ends. Queue wait does not reduce the daily runtime allowance.
