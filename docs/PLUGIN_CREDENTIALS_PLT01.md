# PLT-01 credential and settings audit

Status: implemented (2026-12-14). The [credential contract](PLUGIN_CREDENTIALS.md) describes the finished v1 behavior and documented transport limits.

## Baseline boundaries before PLT-01

| Path | Current storage and injection | Current scope |
| --- | --- | --- |
| MCP/command OAuth2 | `OAuthCredential` in encrypted hosted or local `lma data`; `pluginoauth.Resolver` refreshes with a per-user/key lock and version compare-and-swap. API resolves caller or owner token, then forwards it for one MCP call. | Caller or connector owner; shared connector caller tokens require explicit trust. |
| HTTP plugin headers | Connector-local `${ENV_NAME}` values in fixed plugin headers; origin fixed by plugin/tool `base_url`, redirects disabled. | Connector owner process; no per-caller account selection. |
| Command/MCP local environment | Connector-local environment, plus optional OAuth token injected into a declared command environment variable. | Connector owner process or ephemeral caller OAuth token. |
| Workflow credential vault | `internal/workflow/broker` encrypts scoped secrets and executes typed provider operations, with destination, target and operation checks. | Workflow actor and project; currently a separate API from plugin OAuth. |

Before PLT-01, the OAuth Settings screen was a dedicated form; plugin command and HTTP settings had no general typed, generated connection form. Manifest tool `parameters` describe call inputs, not secret setup fields. The OAuth key identifies a stored credential and can now be selected explicitly through `auth.credential_key`; optional labels distinguish accounts in Settings.

## Implemented

- Add an optional `auth.credential_key` to the v1 OAuth contract and safe tunnel metadata. It selects an exact stored account key, independent of provider ID, in API and local token resolution. Existing manifests retain their provider/server-ID lookup.
- Accept an optional OAuth `account_label` in the browser connection flow and show the label with its exact key in Settings. The existing hosted/local encrypted credential stores and callback flow remain in use.
- Fail closed when an owner-scoped OAuth call cannot resolve a token or local credential storage is offline, and when a local command plugin declares OAuth but has no token.

- Added a separate encrypted plugin credential store for API key, bearer, and basic credentials in hosted and keyed local storage, with a redacted browser API, schema endpoint, account labels, create/rotate CAS, and revocation.
- Added a schema-generated accessible setup form in Settings and a Chrome browser fixture for conditional fields, password masking, and labels.
- Added caller/owner selection and project/connector override precedence; shared connector caller credentials require explicit trust.
- Bound HTTP injection to the plugin's fixed origin and a declared header, and command injection to a declared environment variable. Added connector-local secret references. HTTP OAuth now uses the same brokered path and origin binding.
- Added hosted MariaDB and local encrypted-storage tests, cross-user and override tests, missing/revoked/offline tests, redaction tests, and existing OAuth refresh-race coverage.

## Limits and follow-up

- Persistent stdio MCP processes use connector-local references at startup. Per-caller OAuth or static credentials require streamable HTTP because a running stdio process cannot receive a new process environment per call.
- The schema-generated form covers credential setup. Plugin-specific non-secret settings remain in local manifests; a broader plugin settings registry belongs with PLT-04's component and package contracts.
- Runtime account choice is the manifest's exact `auth.credential_key`. A plugin that wants a user-facing account switch can expose separate named tools or use a later account-picker contract.
- For HTTP OAuth credentials created before origin binding, reconnect the credential to record the resource URL before calling that integration.
