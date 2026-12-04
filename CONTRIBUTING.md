# Contributing

LMA accepts issues and pull requests for work listed in `tasks/`. Keep changes scoped to one task where possible, include a short explanation of the behavior, and add tests when the change affects authentication, routing, streaming, persistence, or authorization.

Before opening a pull request, run:

```sh
gofmt -w cmd/*.go main.go
go test ./...
go vet ./...
sh scripts/check-license.sh
```

When `ui/` exists, also run its typecheck and build scripts. CI runs the same checks. Do not paste secrets, device tokens, or private MCP output into issues or logs.

Once every acceptance criterion in a task passes, move its file from `tasks/` to `completed/` and add a `Completion` section with the files or commit and verification results. Open follow-up tasks for remaining work.

Contributions to new LMA files are submitted under the repository's Apache-2.0 license. Keep upstream copyright and attribution notices when an authorized upstream file is adapted. Check [docs/THIRD_PARTY.md](docs/THIRD_PARTY.md) before bringing in source or dependencies from the reference projects.
