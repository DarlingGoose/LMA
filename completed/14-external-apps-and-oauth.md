# 14 — External apps and delegated access

Depends on: 02, 05, 07, 09, 10, 13.

Add an **Apps** section so a user can authorize a registered third-party application to use selected LMA capabilities through the LMA API. `jpn-learning` is the first target integration: each of its users links their own LMA account, and its model/tool requests go to LMA instead of its current direct tunnel service.

## Deliverables

- Developer-facing app registration with app name, publisher, exact allowed redirect URIs, client type, and visible requested capabilities. Operator policy controls who may register apps. Store confidential client secrets as hashes; public clients have no shared secret. Require HTTPS redirects except approved loopback development clients.
- A separate OAuth authorization-code flow with PKCE, state, user consent, exact redirect binding, short-lived single-use codes, scoped access tokens, refresh-token rotation, expiry, revocation, and hashed server-side token storage. Do not reuse CLI device tokens or browser session cookies as app bearer tokens. Follow [OAuth security best current practice](https://www.rfc-editor.org/rfc/rfc9700.html).
- User-facing Apps section for pending consent, connected apps, selected connectors/capabilities, last use, access windows, grant lifespan, daily active-runtime allowance, model allowlist, scheduling priority, expiry, and one-click revoke. Consent shows the app publisher and exactly which models, tools, or other capabilities it can access. A user can narrow or revoke access without affecting their own CLI connection or other apps. A connector owner sets the priority and maximum policy for use of their connector; an app or recipient can only narrow it.
- Private global chat instructions never accompany an app inference request by default. If the product offers apps access to those instructions, require a separate visible consent toggle scoped to that app and revocable independently of model access.
- API authorization checks the intersection of the app's requested scope, the user's app grant, the user's own or received connector grant, the connector's live capabilities, and the local connector policy. Intersect model lists, access windows, grant expiry, active-runtime limits, and concurrency limits too, using the strictest applicable bound. For a connector shared by another owner, require that owner's `allow_app_use` permission for the exact capability. No app access to file execution, chat history, local files, or MCP tools by default; each needs its own explicit capability and existing approval rules.
- Stable external API for connector discovery and streamed model inference, with optional separately granted MCP tool calls. Include app/user/connector IDs in bounded audit and rate-limit records, without exposing device tokens, peer addresses, local paths, or another user's private data.
- A real `jpn-learning` provider integration in its own repository, using per-user LMA account linking, app token storage/refresh/revocation, model selection, streaming, and error mapping. Route its model requests through LMA's public API instead of its direct Ollama tunnel. Provide a staged migration and rollback path, and retire the old direct tunnel path after the replacement passes parity checks. LMA supplies the public API and integration fixtures; the `jpn-learning` changes are reviewed in that repository.

## Acceptance

- A user registers or selects an app, reviews a consent screen, authorizes one connector/model, and the app streams inference through LMA from either API pod. A second connector and all ungranted tools/files/chats remain inaccessible.
- A friend can use an app with a shared connector only when the owner allowed app use and the friend approved that app. Revoking either grant immediately blocks new calls and cancels affected streams.
- Tests reject redirect mismatch, PKCE mismatch, reused codes, expired or rotated tokens, token use for another app/user, forged scope changes, cross-user discovery, and attempts to use a CLI device token as an app token.
- An end-to-end `jpn-learning` test links a user's LMA account, selects that user's permitted connector/model, and streams a response through LMA's API. Its production provider does not connect to LMA's private tunnel or use another user's credentials; the old direct path is removed only after the migration is verified.
- A consented app cannot call a model outside its allowlist or run outside its approved time window. Its own runtime and the underlying shared connector's runtime are both charged; exhausting either stops the request. The app cannot raise the connector owner's priority setting.

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/apps/store.go`: Added shared MySQL tables (`lma_oauth_apps`, `lma_oauth_grants`, `lma_oauth_codes`, `lma_oauth_tokens`, `lma_oauth_daily_usage`) supporting public & confidential app registration (SHA-256 hashed secrets), strict HTTPS / loopback-only redirect URI validation, single-use short-lived PKCE authorization codes, hashed `lma_app_*` access tokens and `lma_rfr_*` refresh tokens with atomic rotation & replay detection, and per-grant daily active-runtime/concurrency tracking.
- `internal/apps/policy.go`, `internal/apps/apps_test.go`: Implemented RFC 9700 S256 PKCE verification, `EvaluateAppGrant` (scope, model/tool allowlist, IANA daily window, expiry/lifespan, daily runtime budget, concurrency), `AllowedApp` (`authz.AppGrantChecker`), and `ActiveTracker` for immediate stream cancellation on grant revocation.
- `internal/apps/service.go`, `internal/apiserver/server.go`, `api/openapi.yaml`: Wired `policy.AppGrants = appStore`, registered `/v1/apps`, `/v1/apps/grants/{grantId}`, `/v1/oauth/authorize`, `/v1/oauth/token`, `/v1/ext/connectors`, and `/v1/ext/inference/stream`. Enforces strict intersection of app grant + user ownership or owner's `allow_app_use` share, charges BOTH app runtime and underlying share runtime, rejects CLI device tokens (`lma_dev_*`) on `/v1/ext/*`, and keeps private global chat instructions excluded by default unless `allow_instructions=true`.
- `docs/EXTERNAL_APPS_INTEGRATION.md`: Documented the OAuth 2.0 + PKCE flow, public `/v1/ext/*` API contract, and staged `jpn-learning` provider migration & rollback plan (changes to the separate `jpn-learning` repository remain scoped to that repository).
- `internal/apiserver/apps_integration_test.go`: Live two-pod MariaDB integration test verifying confidential app registration, redirect URI mismatch rejection, PKCE mismatch & single-use code reuse rejection, refresh token rotation & replay rejection, CLI device token rejection on `/v1/ext/*`, model/connector allowlist isolation, shared connector `allow_app_use` intersection & instant revocation across pods, and a `jpn-learning` end-to-end streaming fixture.
- `ui/app/pages/settings.vue`: Implemented the **Connected Apps & OAuth Consent** UI for registering apps, inspecting connected app grants, toggling per-app custom-instruction visibility independently, and one-click revocation.

### Verification
- `go test -count=1 ./...` — passed across all 16 Go packages (`cmd`, `internal/apiserver`, `internal/apps`, `internal/authz`, `internal/chat`, `internal/connector`, `internal/datastore`, `internal/deviceauth`, `internal/files`, `internal/mcp`, `internal/models`, `internal/peerauth`, `internal/routing`, `internal/shares`, `internal/tunnel`, `internal/workspace`).
- `go vet ./...` & `sh scripts/check-license.sh` — passed.
- `cd ui && npm run typecheck && npm run build` — passed.
