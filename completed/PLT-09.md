# PLT-09: Events and background execution

Status: Complete. The version 1 connector-side HTTP SSE adapter, source contract, server fan-out, fallback, resume, and browser cleanup are implemented. Explicit owner-enabled background checks, durable leases, notification inbox, quota, cancellation, revocation handling, and a combined API-to-connector SSE fixture are also implemented. See [implementation notes](../docs/WIDGET_EVENTS_PLT09.md). Socket.IO and metric adapters belong to WGT-09.

Dependencies: PLT-02, PLT-03, PLT-07

## Objective and implementation
Extend existing subscription infrastructure with bounded event/stream adapters, reconnect/backoff, sequence IDs, backpressure and stale status. Reuse workflow/scheduling infrastructure for authorized background jobs and notifications. Distinguish visible-widget subscriptions from explicitly enabled background jobs. Enforce quotas, cancellation, credential revocation and lifecycle cleanup. Start with one generic event adapter and fixture rather than every protocol.

## Acceptance criteria
Test disconnect/reconnect, duplicate/out-of-order events, hidden widgets, cancellation, revocation, quotas and no implicit background jobs.

## Shared implementation requirements
- Start by inspecting current code and tests; reuse existing capabilities and document gaps before coding. Baseline reviewed remotely: `3754aec` (PR #32); rebase assessment on actual checkout.
- Preserve v1 manifests, existing widget placements, OAuth storage, MCP policies and local/hosted behavior. Version new contracts and migrate explicitly.
- No provider-specific branches, UI components, credentials or CDN exceptions in core. Use generic fixtures, not Steam-specific implementation.
- Enforce server-side authorization, bounded execution, untrusted-data handling, audit and accessible errors. Never log secrets.
- Add unit/integration tests and relevant browser tests; run Go tests, UI typecheck/build and report actual results. Update documentation and examples. Do not claim unrun tests passed.
- Keep changes scoped to this task; document decisions, remaining limitations and dependencies. Do not push to main.
