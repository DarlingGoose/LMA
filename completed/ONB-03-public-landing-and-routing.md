# ONB-03 — Public product overview and authentication routing

Priority: P1 · Dependencies: ONB-01

## Objective

Create a public page explaining Local Model Anywhere before account creation. Keep login focused on authentication and preserve existing routes and links.

## Routes and layout

- Add `ui/app/pages/about.vue` with `layouts/public.vue`. `/about` is canonical and always publicly accessible, including signed-in users. Anonymous `/` redirects to `/about` only after auth is resolved; signed-in `/` continues rendering existing Chat. Avoid SSR/hydration flashes, login loops and connector initialization on public pages. Existing `auth.global.ts` allows `/about` but the reviewed tree has no page.
- Preserve `/login?mode=register`, invite parameters, `/workspaces/join`, TOTP flow, protected deep links, backend `/v1/*` and `/user/*` bypasses, and existing docs routes. Validate post-auth redirects using a shared helper: same-origin application paths only; reject protocol-relative, encoded bypasses, auth loops and non-app destinations. Explicit deep links take precedence over onboarding/start-page preferences. Do not accidentally discard invitation codes.
- Simplify login page copy and link to `/about`; use existing auth layout and flows. For signed-in visitors, CTA becomes Open LMA, not signup.
- Use existing registration policy API through `useAuth`. Open: create account CTA. Invite-only: sign in and explain invitation requirement (link to invite-aware signup only when appropriate). Disabled: sign in/self-host/docs, no unrestricted signup CTA. Unknown/unavailable: conservative messaging, no claim that open registration is available. Preserve actual server enforcement.

## Content and visual design

Use `BrandMark`, existing theme and semantic tokens; no separate hardcoded palette. Prefer Nuxt UI 4 `UHeader`, `UPageHero`, `UPageSection`, `UPageGrid`, `UPageCard`, `UPageCTA`, `UAccordion`, `UFooter` where available in installed version. Responsive, concise, developer-friendly, accessible.

Hero: **Your AI. Your hardware. Anywhere.** Supporting copy: connect local models to an AI workspace for chat, code, collaboration and tools. CTAs: Get started / Sign in (policy-aware), Self-host LMA, GitHub.

Sections in order:
1. Architecture: browsers/clients → LMA gateway ← outbound authenticated connectors on user machines. Clearly show inference runs on connected hardware, while server brokers requests; data and permissions depend on configuration. Use responsive SVG or CSS diagram with text alternative.
2. Features by pillar: Compute (Ollama, routing, capacity, divided work); Context (workspaces, projects, memory, instructions, storage); Capabilities (OpenCode, MCP, sandboxed files, plugins, authorized external apps); Trust (evidence, verification, policy, auditing). Create shared `ui/app/data/features.ts` for stable IDs, titles, icons, descriptions, verified docs links and in-app destinations; use it in later tasks. Do not include private state in public registry.
3. Product preview: real non-sensitive screenshots of chat/workspaces/coding if available, otherwise clearly labeled schematic; no fabricated real UI or metrics.
4. Reliability: Off/Fast/Balanced/Strict, evidence/claims, bounded repair and limitations; passing configured checks is not proof of truth. No benchmark claims unless verified by repository results.
5. Deployment: hosted gateway with bring-your-own compute vs self-hosting server via documented Docker Compose/Kubernetes. No assumption of hosted GPU inference. Explain hosted/local project storage and optional local encryption, not a blanket end-to-end encryption claim.
6. Quickstart: official CLI release link, SHA256SUMS verification, install/start Ollama prerequisite, copyable commands below. Self-hosted command variant must use operator's actual API URL or visibly marked placeholder.
7. FAQ: requirements, remote access, offline devices, data location, optional capabilities, registration, license; link to docs instead of guessing pricing or guarantees.
8. Footer: GitHub, Releases, docs, security policy, license.

```sh
lma auth login
lma connect --ollama
```

Documentation anchors: `/doc/getting-started`, `/doc/ollama-connector`, `/doc/private-data`, `/doc/workspaces-and-projects`, `/doc/self-hosting`, `/doc/mcp-tools`. Verify existing slugs; for reliability/OpenCode use existing repository docs or add verified public guides.

Use `usePageSeo` for title, description, canonical path, and social metadata; no duplicate canonical URLs. Respect site deployment and configured origin. Keep public content SSR-renderable without private APIs or sign-in.

## Acceptance criteria

- [ ] Guests see the product overview before logging in; `/about` works independently of device/backend connectivity.
- [ ] All registration modes, including policy-fetch error, render correct CTAs; direct registration remains server-enforced.
- [ ] Signed-in Chat route, TOTP, invite and deep-link behavior remain intact; malicious redirects rejected.
- [ ] Every visible feature is documented/shipped and links resolve; copy commands work and errors are surfaced.
- [ ] Landing layout works with existing dark/light themes, narrow screens, keyboard and reduced motion; no private data loads into public content.

## Tests

Test direct navigation, SSR/CSR auth resolution (same and separate API origins), registration modes, invite/TOTP, logout, canonical SEO, valid/invalid redirects and public page without API connectivity. Run UI typecheck/build and verify internal links.

## Completion — 2026-12-07

- Created `ui/app/layouts/public.vue`, `ui/app/pages/about.vue`, shared feature registry `ui/app/data/features.ts`, and redirect/routing helper `ui/app/utils/routing.ts`.
- Updated `ui/app/middleware/auth.global.ts` and `ui/app/plugins/auth.client.ts` so anonymous `/` redirects to `/about` after auth resolution while signed-in `/` continues rendering Chat, and all redirects are sanitized via `sanitizePostAuthRedirect`.
- Updated `ui/app/composables/useAuth.ts` to expose `registrationPolicyStatus` (`idle | loaded | error`) and updated `ui/app/pages/login.vue` and `/about` to handle open, invite-only, allowlist, closed, and unavailable policy states accurately.
- Implemented all 8 `/about` sections (Architecture SVG + textual equivalent, Four Pillars from `features.ts`, labeled workspace schematic, Reliability modes/limitations, Deployment/residency, Quickstart with copyable commands and error handling, FAQ `UAccordion`, and footer) with `usePageSeo` canonical metadata and zero private API calls.
- Verification: `node --test tests/routing.test.ts tests/onboarding-links.test.ts`, `node tests/verify-themes.mjs`, `npm run typecheck`, and `npm run build` passed.
