# External Apps & `jpn-learning` Integration Guide

LMA exposes a dedicated OAuth 2.0 + PKCE (RFC 9700) delegated access flow and public external API so third-party applications — starting with `jpn-learning` — can link each user's LMA account and route inference through LMA instead of running a separate direct Ollama tunnel.

## OAuth 2.0 + PKCE Flow

1. **Register App (`POST /v1/apps`)**:
   - Developer registers `name`, `publisher`, `client_type` (`public` or `confidential`), exact HTTPS `redirect_uris` (or loopback `http://127.0.0.1` / `http://localhost` for local development), and `requested_scopes`.
   - Confidential clients receive a one-time `client_secret` stored server-side strictly as a SHA-256 hash.
2. **User Consent & Authorization (`POST /v1/oauth/authorize`)**:
   - Authenticated LMA user reviews the app publisher, selects a connector, narrows `model_allowlist`, sets optional schedule/daily runtime/concurrency limits, and explicitly chooses whether `allow_instructions` is enabled (off by default).
   - Returns a short-lived (5 minute), single-use `code` bound to `redirect_uri` and `code_challenge` (`S256` required).
3. **Token Exchange & Refresh Rotation (`POST /v1/oauth/token`)**:
   - `grant_type: "authorization_code"` verifies exact `client_id`, `redirect_uri`, `code_verifier` (S256 PKCE), confidential `client_secret`, and single-use code consumption.
   - Issues scoped `lma_app_*` access tokens and `lma_rfr_*` refresh tokens (stored as hashes). CLI device tokens (`lma_dev_*`) and browser cookies are rejected on `/v1/ext/*`.
   - `grant_type: "refresh_token"` rotates the refresh token atomically; replay of an already-rotated refresh token revokes all tokens for the grant.
4. **Revocation (`DELETE /v1/apps/grants/{grantId}`)**:
   - Immediately revokes the grant and all associated tokens across all API pods and cancels active inference streams.

## Public External App API

- `GET /v1/ext/connectors` (`Authorization: Bearer lma_app_...`): Returns only the connector(s) and intersected `allowed_models` permitted by the app grant and (when shared) the owner's `allow_app_use` share.
- `POST /v1/ext/inference/stream` (`Authorization: Bearer lma_app_...`): Streams NDJSON Ollama chat completions for an allowed model on the granted connector. Charges BOTH the app grant's daily runtime budget and (for shared connectors) the underlying share's daily runtime budget.
- `POST /v1/ext/inference/managed` (`Authorization: Bearer lma_app_...`): Opt-in buffered (`verified_only`) managed inference with bounded JSON schema validation, caller-provided reference provenance, and typed reliability reports. Does not alter `/v1/ext/inference/stream` or `/v1/inference/stream`, never creates chat history, never expands permissions or accesses user chat/project data, and never returns rejected draft content (`422` on reject/abstain, `503` on fallback unavailable). V1 managed calls are tool-free (no external side effects).

### Managed Inference Examples

- **Structured Extraction** (e.g., vocabulary extraction in `jpn-learning`): pass `schema`, `references`, and `reliability: { mode: "fast", profile: "extraction", delivery: "verified_only" }`.
- **Source-Grounded Summarization**: pass `references` (bounded documents/snippets) and `reliability: { mode: "balanced", profile: "summary", verifier_model: "<permitted-model>" }`.
- **Translation Fidelity**: pass source text in `references` and `reliability: { mode: "strict", profile: "translation", verifier_model: "<permitted-independent-model>" }`.

## Staged `jpn-learning` Migration & Rollback Plan

1. **Stage 1 (Dual Provider Support in `jpn-learning`)**: Add an `LMAProvider` alongside the existing direct tunnel provider behind a per-user feature flag. Users link their LMA account via OAuth + PKCE, storing encrypted `lma_app_*` / `lma_rfr_*` tokens per user in `jpn-learning`.
2. **Stage 2 (Parity Verification)**: Verify model discovery (`/v1/ext/connectors`), streaming chat completions (`/v1/ext/inference/stream`), refresh rotation, and error mapping (`401` -> relink, `403` -> grant/budget exceeded, `503` -> connector offline).
3. **Stage 3 (Cutover & Rollback)**: Switch default provider to `LMAProvider`. Rollback is a config toggle back to the legacy provider until parity is confirmed across production sessions.
4. **Stage 4 (Retire Legacy Tunnel)**: Remove the legacy direct Ollama tunnel code from `jpn-learning` once all active users have migrated.
