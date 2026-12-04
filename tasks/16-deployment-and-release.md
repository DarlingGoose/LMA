# 16 — Multi-pod deployment, documentation, and release gate

Depends on: 00–15, 20, 21, 22, 23, 24.

Package LMA for self-hosting, with repeatable two-pod validation rather than a single-process demo.

## Deliverables

- Container build, local compose stack, Kubernetes/Helm manifests or equivalent, migrations, rolling upgrade notes, environment/secret documentation, and ingress WebSocket/streaming settings.
- Extend the early `Dockerfile.api` and `compose.yaml` development stack with the Nuxt image, production-style routing, two API pods, upgrade/migration checks, and complete smoke coverage; keep local secrets out of version control.
- Publish exactly two container images to GitHub Container Registry under the repository owner: `ghcr.io/darlinggoose/lma-api` for the Go API server and `ghcr.io/darlinggoose/lma` for the Nuxt frontend. Keep the local `lma` CLI as a downloadable binary release artifact rather than a third container image.
- Add a tag-triggered release workflow that builds both images from the same commit, runs the release gates before pushing, grants only the required `packages: write` permission, and publishes matching immutable version and commit-SHA tags. Point Compose and Kubernetes/Helm defaults at these GHCR images; document how a self-hosted operator overrides the image registry and tag.
- Configuration for unique pod IDs, reachable internal peer URLs, peer authentication secret, shared database, resource limits, graceful drain, and readiness checks.
- A documented headless GPU connector deployment using the `lma-api` image's CLI command, local Ollama Service, device-code browser approval from another machine, connector-scoped credential storage or projected Secret, renewal, revocation, and restart recovery. Keep the credential out of manifests and Helm values.
- Documentation and smoke coverage for optional local or hosted storage, local connector offline behavior, backup/restore, and the fact that the API relays live content even when it does not persist it.
- Documentation and smoke coverage for invited sharing of exact chats and memories in both storage modes, including revocation and owner-connector offline behavior.
- Documentation and smoke coverage for personal Default projects, shared workspace/project membership, per-project memory isolation, and clear storage location for invited contributors.
- A chat smoke flow that queues multiple follow-up messages during streaming, dispatches one per completed reply, pauses on failure, and survives refresh without duplicate sends when persistence is available.
- Threat model and security review for token theft, cross-user and shared-connector access, app consent and delegation, malicious MCP output, file path escape, sandbox execution, arbitrary local URL/command abuse, peer proxy spoofing, prompt injection, queue starvation, quota bypass, and resource exhaustion.
- User docs: installation, `lma auth login`, Ollama connector, MCP publish/consume, sandboxed files and audit, model selection, connector sharing, external apps, chat/memory retention and deletion, backup expiry behavior, troubleshooting, and supported CLI/API version matrix.
- Release artifacts and checksums for supported CLI platforms, plus smoke scripts for a fresh user and upgrade.

## Acceptance

- A fresh deployment with two API pods and one UI pod completes login, remote Ollama chat, MCP tool publish/use, local MCP gateway use, a directory-scoped file upload and chat read, friend access to one shared connector, and one consented external app call with owner-set limits and queue priority.
- Killing the owning pod makes presence stale, routes no new calls to it, and allows the connector to rejoin another pod without duplicate active sessions.
- Release CI passes Go tests, UI typecheck/build, cross-pod integration tests, and security checks; documentation reproduces the tested setup.
- A tagged release produces exactly the `lma-api` and `lma` GHCR packages at the same version and commit, and both images boot in the documented two-API-pod/one-UI-pod deployment. A failed gate pushes neither image.
- A headless connector pod enrolls through a browser on another machine, reconnects after restart, and loses access immediately when its owner revokes it.
- A local-storage user can chat, search, retain/delete, and restore through either API pod while no private transcript, memory, or instruction text appears in the hosted database or logs.
- An owner shares one chat and one memory with a second signed-in user; a third user cannot discover either item, and revocation blocks further live access on both API pods.
