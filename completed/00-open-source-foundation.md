# 00 — Open source foundation and reuse audit

Depends on: none.

Create an actual open source project foundation before copying code from `jpn-learning`. The current `LICENSE` is empty and the Cobra commands are placeholders.

## Deliverables

- Select and add an explicit license, copyright policy, contribution guide, code of conduct, security reporting instructions, and third-party notices as needed.
- Audit licenses of `jpn-learning` source and the `mserve`, `credentials`, `rbac`, Ollama, MCP, Nuxt, and other dependencies. Record which files can be adapted, which should be used as dependencies, and their attribution requirements.
- Replace scaffold help text with the LMA name and command map. Establish Go, Node, formatting, test, and CI conventions without importing the learning application's domain dependencies.
- Document supported platforms and the local development stack (API, UI, database, Ollama test instance, MCP test server).

## Acceptance

- `lma --help` and `lma serve --help` describe LMA and contain no placeholder text.
- `go test ./...` works on the foundation; CI runs Go tests, UI typecheck/build when UI exists, and license checks.
- The repository has a nonempty license and an auditable reuse/attribution record.

## Completion

Completed 2026-12-04. Added Apache-2.0 `LICENSE`, contributor/conduct/security guidance, a third-party audit, development instructions, CI, and a working Cobra server/health endpoint. The third-party audit records DarlingGoose upstream licensing gaps as release gates; no source from those repositories was copied.

Verified with `go test ./...`, `go vet ./...`, `sh scripts/check-license.sh`, `go run . --help`, `go run . serve --help`, and a `GET /healthz` smoke request returning `ok`. UI checks activate when `ui/` exists.
