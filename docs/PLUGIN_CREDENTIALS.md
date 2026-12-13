# Plugin credentials and settings

Plugin authentication uses `auth.version: 1`. Existing OAuth manifests can omit the version. Set `auth.credential_key` to select one named account. The key never contains the secret.

## Supported requirements

| `auth.type` | Storage | Injection |
| --- | --- | --- |
| `oauth2` | Existing encrypted OAuth store and refresh broker | `Authorization: Bearer …` for HTTP, or declared command environment variable |
| `api_key` | Encrypted plugin credential store | Declared HTTP header (default `X-API-Key`) or declared command environment variable |
| `bearer` | Encrypted plugin credential store | `Authorization: Bearer …` or declared command environment variable |
| `basic` | Encrypted plugin credential store | HTTP `Authorization: Basic …` |
| `local_ref` | Connector process environment | Declared HTTP header or command/stdio environment variable |

For static credentials, save an account in **Settings → Integrations → Plugin credentials**. The form is generated from `GET /v1/integrations/credentials/schema`; its secret field is write only. The API returns redacted summaries from `GET /v1/integrations/credentials`. `PUT` creates or rotates with `expected_version`; `DELETE /v1/integrations/credentials/{key}` revokes a scoped account. Local `lma data` storage must have an encryption key configured before saving a static credential.

Example HTTP API key plugin:

```yaml
version: 1
id: example-search
name: Example search
kind: http
enabled: true
base_url: https://api.example.com
auth:
  version: 1
  type: api_key
  credential_scope: caller
  credential_key: example-work
  inject: header
  header: X-API-Key
tools:
  - name: search
    description: Search the account
    method: GET
    path: /v1/search
    read_only: true
    parameters:
      query:
        type: string
        required: true
    query:
      q: "{{query}}"
```

Save the `example-work` credential with **Allowed origin** `https://api.example.com`. HTTP credentials require an exact scheme and host match, and authenticated tools may not override the plugin's origin. Redirects remain disabled. The connector injects the secret only into the declared header for that call. Tool results are redacted before reaching models, widgets and artifacts.

For connector-local references, set `type: local_ref`, `local_ref: EXAMPLE_TOKEN`, and a destination. For HTTP, use `inject: header` with a fixed `header`, or `inject: bearer_header`. For commands and stdio MCP, use `inject: env` with `env_var: EXAMPLE_TOKEN_FOR_TOOL`. The referenced variable must exist in the connector process and contain at least four characters. A local reference is always owner scoped.

## Scope and precedence

- `credential_scope: caller` uses the caller's credential. Sending it to another user's shared connector requires that connector ID in the credential's trusted connector list.
- `credential_scope: owner` uses the connector owner's credential. Shared callers cannot choose an owner's project-specific account.
- Records can be user-wide, connector-specific, project-specific, or both project and connector specific. Resolution order is **project + connector → project → connector → user-wide**. A missing credential fails the call.
- Account selection uses the exact `credential_key` from the manifest. Different accounts use different keys and optional display labels. Secret values never appear in capability metadata.
- Static credentials for HTTP origins must have an `allowed_origin` that matches the advertised resource URL. OAuth HTTP credentials must likewise be connected to the same origin.

## Limits

Persistent stdio MCP servers cannot accept a different caller token on each call. Their supported authenticated path is a connector-local reference injected at process start. Use streamable HTTP for brokered OAuth or stored static credentials. Non-secret plugin-specific settings remain in plugin manifests; the schema endpoint covers credential setup fields.
