# PLT-01 credential and settings audit

Status: in progress (2026-12-13). This is an audit of the current checkout and the first implementation slice; it does not claim the full PLT-01 acceptance criteria.

## Existing boundaries

| Path | Current storage and injection | Current scope |
| --- | --- | --- |
| MCP/command OAuth2 | `OAuthCredential` in encrypted hosted or local `lma data`; `pluginoauth.Resolver` refreshes with a per-user/key lock and version compare-and-swap. API resolves caller or owner token, then forwards it for one MCP call. | Caller or connector owner; shared connector caller tokens require explicit trust. |
| HTTP plugin headers | Connector-local `${ENV_NAME}` values in fixed plugin headers; origin fixed by plugin/tool `base_url`, redirects disabled. | Connector owner process; no per-caller account selection. |
| Command/MCP local environment | Connector-local environment, plus optional OAuth token injected into a declared command environment variable. | Connector owner process or ephemeral caller OAuth token. |
| Workflow credential vault | `internal/workflow/broker` encrypts scoped secrets and executes typed provider operations, with destination, target and operation checks. | Workflow actor and project; currently a separate API from plugin OAuth. |

The OAuth Settings screen is a dedicated form; plugin command and HTTP settings have no general typed, generated connection form. Existing manifest tool `parameters` describe call inputs, not secret setup fields. The existing OAuth key identifies a stored credential and can now be selected explicitly through `auth.credential_key`; optional labels distinguish accounts in Settings.

## First implementation slice

- Add an optional `auth.credential_key` to the v1 OAuth contract and safe tunnel metadata. It selects an exact stored account key, independent of provider ID, in API and local token resolution. Existing manifests retain their provider/server-ID lookup.
- Accept an optional OAuth `account_label` in the browser connection flow and show the label with its exact key in Settings. The existing hosted/local encrypted credential stores and callback flow remain in use.
- Fail closed when an owner-scoped OAuth call cannot resolve a token or local credential storage is offline, and when a local command plugin declares OAuth but has no token. HTTP plugins reject unsupported `auth` configuration rather than giving the impression it is enforced.

## Remaining PLT-01 work

1. Define a typed, versioned credential requirement and settings schema for API key, bearer, basic-auth, OAuth, and local secret references. Separate non-secret settings from secret fields and specify approved injection destinations.
2. Extend the durable hosted/local encrypted storage interface for non-OAuth credentials. Reuse the existing vault/encryption conventions; avoid placing secrets in manifests, capabilities, widget state, model output, or artifacts.
3. Define account selection and override precedence across user, project and connector scopes, including shared-connector owner/caller behavior and revocation. Currently only an exact OAuth credential key and owner/caller scope are available.
4. Generate accessible setup/connection forms from typed schemas, with masked write-only secret fields and redacted status. Add an explicit account picker where a plugin permits multiple accounts.
5. Bind injection to an allowlisted origin, header or environment target and tool requirement. Extend HTTP OAuth/bearer injection safely; the current HTTP plugin uses connector-local environment references only.
6. Add full acceptance coverage for non-OAuth missing credentials, multiple-account switching, refresh races, revocation, redaction, cross-user isolation, and offline behavior across hosted/local modes.

PLT-01 stays open until these paths and tests are implemented. Optional fields added to the v1 manifest are backward compatible; a broader typed credential contract should carry its own explicit version and migration rules.
