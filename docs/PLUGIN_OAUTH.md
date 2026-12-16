# Per-User OAuth2 for Plugins & MCP Servers

For API keys, bearer tokens, basic auth, connector-local references, and credential override precedence, see [Plugin credentials and settings](PLUGIN_CREDENTIALS.md).

LMA supports OAuth 2.1 + PKCE (S256) authentication for both **MCP servers** (`mcp.yaml` / `kind: mcp` plugins) and **command plugins** (`kind: command`), with two complementary modes and encrypted storage in either **Hosted MySQL** or **local `lma data`** for offline use.

## Supported Modes

1. **Owner-scoped OAuth2 (`credential_scope: owner`, default)**
   - Authenticates to remote `streamable_http` MCP servers or OAuth-backed plugins using the connector owner's token.
   - Supports RFC 9728 (`/.well-known/oauth-protected-resource`) and RFC 8414 (`/.well-known/oauth-authorization-server`) metadata auto-discovery.
   - Works **offline / locally** when `lma data` is enabled on the connector (`lma connect` reads and refreshes tokens directly from `~/.local/share/lma/data/lma-data.db`).

2. **Per-caller OAuth2 brokering (`credential_scope: caller`)**
   - On shared connectors, LMA resolves the **calling user's** OAuth2 token (never falling back to the connector owner's token) and forwards it ephemerally for that single tool call.
   - If the caller has not linked their account yet, LMA returns `401` with `code: "auth_required"` and the `integration_key` / `provider` metadata so the UI or CLI can initiate login.
   - **Shared-connector trust consent:** Before LMA forwards a caller's OAuth token to a connector owned by *another* user, the caller must explicitly trust that `connector_id` via `PUT /v1/integrations/oauth/{integrationKey}/trust` (otherwise LMA returns `403` with `code: "trust_required"`). Owners implicitly trust their own connectors.

## Plugin / MCP YAML Configuration

```yaml
version: 1
id: linear
name: Linear MCP
kind: mcp
enabled: true
transport: streamable_http
url: https://mcp.linear.app/mcp
allow_remote_http: true
auth:
  type: oauth2
  credential_scope: caller   # "owner" (default) or "caller"
  provider: linear           # OAuth provider/configuration ID (defaults to plugin/server ID)
  credential_key: linear-work # optional exact stored account key; defaults to provider/server ID
  inject: bearer_header      # "bearer_header" (HTTP MCP) or "env" (command plugins)
  client_id: "your-client-id"
  scopes: ["read", "write"]
```

To connect more than one account for the same provider, give each one a distinct `integration_key` (for example `linear-work` and `linear-personal`) in Settings and use `auth.credential_key` to select the intended account. `provider` remains the shared OAuth provider ID. Settings may also store an optional account label; the label is display metadata and does not select a token. Existing manifests without `credential_key` continue using their provider/server ID. Owner-scoped calls now require the owner's selected token; a missing or offline credential cannot silently run the tool without authentication.

For `kind: command` plugins, set `inject: env` and `env_var`:

```yaml
auth:
  type: oauth2
  credential_scope: caller
  provider: github
  inject: env
  env_var: GITHUB_TOKEN
  auth_url: https://github.com/login/oauth/authorize
  token_url: https://github.com/login/oauth/access_token
  client_id: "your-client-id"
  scopes: ["repo", "read:user"]
```

### Catalog bootstrap for caller-scoped servers

A `credential_scope: caller` server rejects `initialize`/`tools/list` until a user signs in, so the connector cannot discover its catalog. When that happens, the connector advertises the tools declared in the manifest (`tools:`) as the server catalog, marks the server available, and executes each `tools/call` with that caller's token (a short-lived per-call client; caller sessions are never reused or persisted). Keep `tools:` in sync with the real server, because widgets, grants, and store verification all rely on it.

For `mcp.yaml` servers the equivalent opt-in is `declared_tools:` on the server entry.

## Storage & `lma data` Offline Support

OAuth2 credentials are stored through `internal/datastore.Backend` (`OAuthCredential`):

- **Hosted mode (`ModeHosted`):** Stored in `lma_user_oauth_credentials` with AES-256-GCM encryption at rest (`HostedStore.EncryptionKey` derived from the server secret).
- **Local `lma data` mode (`ModeLocal`):** Stored inside the user's encrypted local `lma-data.db` snapshot (`LocalStore`) and accessed via `StreamData` RPCs (`RemoteStore`). When the user's `lma data` connector is offline, LMA fails closed (`ErrConnectorOffline`) rather than silently falling back to hosted storage.
- **Serialized refresh:** Token refreshes are serialized per `(user_id, integration_key)` with optimistic CAS (`expectedVersion`) in both `HostedStore` and `LocalStore` to prevent rotating refresh-token races.
- **Redaction:** Ephemeral per-call tokens are never logged, never persisted on the connector host, and are actively redacted from tool output and error messages.

## HTTP API Endpoints

- `GET /v1/integrations/oauth` — List connected OAuth2 credentials (redacted metadata only; raw tokens are never returned).
- `POST /v1/integrations/oauth/start` — Begin a browser OAuth 2.1 + PKCE S256 flow (auto-discovers endpoints when `resource_url` or `connector_id` + `server_id` is provided).
- `GET /v1/integrations/oauth/callback` — Exchange the authorization code + PKCE verifier and persist the credential in the user's active datastore (Hosted or `lma data`).
- `PUT /v1/integrations/oauth/{integrationKey}/trust` — Grant or revoke consent to forward this OAuth token to a specific shared `connector_id`.
- `DELETE /v1/integrations/oauth/{integrationKey}` — Delete stored OAuth2 tokens.

## CLI Commands (Local / Offline `lma data`)

Both `lma plugin auth` and `lma mcp auth` expose:

```sh
# Sign in via local loopback PKCE callback and store encrypted tokens in `lma data`
lma plugin auth login linear

# Inspect stored credentials (tokens are never printed)
lma plugin auth status

# Remove a stored credential
lma plugin auth logout linear
```
