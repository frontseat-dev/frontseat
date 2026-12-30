# Frontseat

Build orchestrator for the AI age

Frontseat reads your project files and builds a dependency graph. By default,
it runs actions on your machine and caches their results across checkouts.
Local actions run with your permissions. Only build code you trust.

## Get started

Install the pinned tools with `mise install`, then run `mise run build`.
Keep `dist/bin/frontseat` and `dist/plugins/` together. From a trusted
checkout containing `frontseat.yaml`, run the following commands with
`dist/bin` on your PATH.

```sh
frontseat build
frontseat test
frontseat query
```

For remote execution, point [build.yaml](docs/build-settings.md) at your
REAPI service or [run Buildbarn with Docker Compose](grid/buildbarn/README.md).
A configured grid failure stops the build.

`frontseat build` and `frontseat test` show live progress in your terminal.
See [build output](docs/command-line.md#following-a-build-or-test) for CI logs,
per-action details and JSON events.

Everything a repository writes for Frontseat is in the [configuration reference](docs/configuration.md).

Workspace integrators can read about [restoring pinned checkouts](common/record/manifest/README.md).

## Community

- **Go SDK:** Calling Frontseat from your own programs? See the [Go SDK](sdk/go/README.md).
- **Contributing:** Want to help build Frontseat? See [CONTRIBUTING.md](CONTRIBUTING.md).
- **Security:** Found a vulnerability? Please report it privately following [SECURITY.md](SECURITY.md), not through public issues.
- **License:** [Apache License 2.0](LICENSE).
