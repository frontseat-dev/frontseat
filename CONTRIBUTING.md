# Contributing to Frontseat Build

Read [AGENTS.md](AGENTS.md) and the instructions for the area you change.
Run these commands from the repository root.

```sh
mise install
mise run build
mise run check
```

The build writes the CLI to `dist/bin/frontseat` and WebAssembly plugins
to `dist/plugins`. Use `mise run test` to run the Go and Rust suites.
Run `mise run protos` when changing the contracts. Review generated changes
with the contract edits.

The CLI hashes its entire executable when identifying the daemon. The
bootstrap build omits debug information and the symbol table to reduce
that startup cost. For a debugger build, run
`go build -o dist/bin/frontseat ./cli/cmd/frontseat` after the bootstrap.
`mise run build` restores the smaller binary.

For a live execution and cache test, follow the
[Buildbarn guide](grid/buildbarn/README.md). The default Go test run skips
tests that need an external grid. Set the grid variables only for the
tests your workers support. Some integration scenarios need extra tools,
input observation or service runners.

## Linux ARM64 dev container

Start the [local Buildbarn grid](grid/buildbarn/README.md#start-and-connect)
on the host first. Its Compose project provides the ARM64 runner image
and network. If the grid is already running, leave it running.
The default developer UID and GID are 1000. OrbStack maps the checkout
to that user. On Linux hosts that preserve ownership, export
`DEV_UID=$(id -u)` and `DEV_GID=$(id -g)` before creating the volumes
and launching the editor or Compose. Frontseat checks checkout ownership.

Choose **Dev Containers: Reopen in Container** in VS Code. The first
start installs the repository's pinned tools and builds the CLI and
WebAssembly plugins. Run `frontseat build //cli:go.package/frontseat-linux-arm64`
in the container terminal. To use the same environment from a shell
without an editor, run these commands from the checkout root.

```sh
docker compose -f .devcontainer/compose.yaml up -d --build
docker compose -f .devcontainer/compose.yaml exec dev sh .devcontainer/bootstrap.sh
docker compose -f .devcontainer/compose.yaml exec dev bash
```

The checkout is shared with the host. Linux volumes keep `dist/`,
`target/`, tools and caches separate from macOS. Run `mise run build`
after changing the CLI or plugins. The CLI, daemon and workers all run on
Linux ARM64. CI can reuse matching actions submitted to the same grid.
The container reaches Buildbarn over its Compose network, so host port
overrides do not affect it. Closing the dev container leaves the grid
and its cache running.

The [configuration reference](docs/configuration.md) describes project
settings. The [CLI reference](docs/command-line.md) explains action selection,
watch mode and exit codes.
