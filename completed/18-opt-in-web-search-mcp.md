# 18 — Opt-in web search and fetch MCP server

Depends on: 02, 03, 06, 07, 08, 09, 10. This is an optional integration after the core release in task 16.

Let a user enable a web research MCP server for their own LMA connector. The user chooses direct website requests or a separately running local FlareSolverr instance for page retrieval. FlareSolverr retrieves pages; web-wide search requires a separately configured search provider or a site's own search endpoint.

## Deliverables

- Add a built-in MCP server exposed by the existing `lma` CLI, with bounded `web.search` and `web.fetch` tools. Keep it disabled by default and absent from tool discovery until the owner enables it. Configure it through the selected CLI profile and a versioned user-only config file, with CLI setup/status/disable commands and matching website settings. Show the effective mode, allowed sites, search source, and limits before enabling.
- Support **direct** retrieval of explicitly permitted HTTP(S) pages and an optional **local FlareSolverr** mode that sends retrieval requests only to the user-configured FlareSolverr endpoint. Accept an endpoint URL in setup/config/CLI flags, for example `lma web setup --flaresolverr-url http://127.0.0.1:8191/v1`, validate it, and test connectivity from the local CLI. The endpoint is relative to the CLI's machine or container, never the remote LMA website or API pod. It defaults to no value; do not start FlareSolverr automatically or expose its API publicly. Do not silently switch from direct mode to FlareSolverr after a failed request. Return the final URL, title, extracted text, source URL, and retrieval status with clear attribution.
- Support `web.search` through an explicitly configured search source, such as a user-run search service or an allowed site's search endpoint. Treat search results as URLs to validate before fetching. If no search source is configured, disable `web.search` while allowing `web.fetch`; do not imply that FlareSolverr itself is a search index.
- Let the owner choose allowed domains or URL patterns, maximum requests per minute/day, response byte and text limits, timeout, redirect limit, user-agent setting, and whether each call needs approval. Apply the same limits in both retrieval modes. Reject loopback, private/link-local/metadata addresses as target pages, including after redirects and DNS rebinding; the configured local FlareSolverr endpoint is the sole narrowly validated local-service exception. Prevent proxy environment variables from broadening access.
- Route calls through the authenticated MCP registry and connector tunnel, with exact tool grants for chats, shared users, and external apps. Enabling the server locally does not grant other users or apps access. Keep owner settings and local FlareSolverr address private. Audit enable/disable, policy changes, requests, target host, actor, mode, result, and byte counts without storing page bodies by default.
- Treat fetched pages as untrusted tool results. Sanitize and bound HTML/text, identify the source in chat activity, and keep page instructions from changing tool permissions. Surface rate-limit, blocked-site, timeout, and FlareSolverr-unavailable errors clearly. Document user responsibility for site access rules and any external search provider terms.

## Acceptance

- With the feature disabled, neither tool is advertised or callable. The owner enables direct mode and a domain allowlist, searches via a configured source, and fetches an allowed public page from the website chat and a local MCP client. A disallowed domain, private address, redirect to a private address, and oversized response fail.
- With an existing local FlareSolverr instance configured at `http://127.0.0.1:8191/v1`, the owner explicitly selects that mode and retrieves an allowed test page through the local CLI. The LMA website works without being able to reach that loopback address itself. Disconnect or FlareSolverr failure produces a bounded error; LMA does not silently retry through another mode.
- A shared user or external app cannot discover or call the tools without a separate exact MCP grant and app consent. Revoking that grant stops new calls across API pods.
- Request counts and audit records agree across simultaneous calls, and a malicious page cannot trigger an extra tool call or override the connector's permissions.

## Reference

- [FlareSolverr API and local deployment](https://github.com/FlareSolverr/FlareSolverr)
- [MCP reference servers and transports](https://github.com/modelcontextprotocol/servers)

## Completion

Completed 2026-12-04.

### Implementation references
- `internal/webmcp/webmcp.go`, `webmcp_test.go`: Implemented the disabled-by-default web search & fetch MCP server with versioned `web.yaml`, explicit `direct` or local `flaresolverr` retrieval modes (never silently switching modes on failure), optional configured `search_endpoint` (keeping `web.search` disabled if unconfigured), strict domain allowlisting, SSRF/loopback/private/link-local/metadata IP blocking (including across redirects, with proxy env vars disabled), HTML-to-text sanitization, bounded response size, rate limiting, and local audit logging without storing page bodies.
- `cmd/optional.go`, `cmd/root.go`: Added `lma web setup --flaresolverr-url ... --allow-domain ...` and `lma web disable`.

### Verification
- `go test -v -count=1 ./internal/webmcp ./cmd` — passed.
- `go vet ./... && sh scripts/check-license.sh` — passed.
- 6-platform cross-compilation (`sh scripts/build-release.sh`) — passed.
