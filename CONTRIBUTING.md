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
on the host first. Its Compose project provides the ARM64 toolchain image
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
`target/`, tools and caches separate from macOS. The container uses
the Linux cache volume for temporary repositories so tests of hash
reuse run on storage with reliable change times. Its mise configuration
in `.devcontainer/config.toml` and `.devcontainer/mise.lock` supplies
Git with support for `sparse-checkout check-rules`. Rebuild the dev
container after changing either file. Run `mise run build`
after changing the CLI or plugins. The CLI, daemon and workers all run on
Linux ARM64. CI can reuse matching actions submitted to the same grid.
The container reaches Buildbarn over its Compose network, so host port
overrides do not affect it. Closing the dev container leaves the grid
and its cache running.

The [configuration reference](docs/configuration.md) describes project
settings. The [CLI reference](docs/command-line.md) explains action selection,
watch mode and exit codes.

## Linux recorder integration test

In the Linux ARM64 dev container with the stock Compose grid running,
compare fresh C and C++ compiles against the same commands with Frontseat's
experimental recorder. The test uploads its own Linux test executable
as an ordinary action input and retrieves the report as an output.
It requires a worker that permits tracing a child process. The report
is diagnostic only and cannot authorize a cache hit.

Each repetition runs both orders for a small C program, a C program with
256 extra headers and an optimized C++ program. The sample lines report
worker execution time in nanoseconds, excluding transfers. The test
compares predictions with fresh outputs after edits and checks that
failures and oversized reports leave no usable access record.

The same test runs a shell command that reads through a symlink it
creates. Repeating the identical action must retrieve both the result and
the recorder report from the ordinary REAPI action cache. Changing an
unused sibling or adding the missing target changes the exact action key.
Both actions must execute. The test checks the cached report's prediction
against fresh unrecorded runs. Only adding the target changes the output.

```sh
bin=$(mktemp -d)/action.test
CGO_ENABLED=0 go test -tags frontseat_observation -c -ldflags='-s -w' \
  -o "$bin" ./build/grid/internal/action
FRONTSEAT_TEST_GRID=frontend:8980 FRONTSEAT_TEST_COMPOSE=1 \
  go test -tags frontseat_observation -count=10 -v ./build/execution/reapi \
  -run '^TestRecorderTravelsAsAnActionInput$' -args -recorder-binary="$bin"
```

## Workspace checkout tests

Run `go test -race ./common/vcs/git ./common/record/manifest ./specs/checkout -run TestCheckout`
to exercise Git revision resolution, historical graph selection and restoration
against local repositories. The checkout spec supplies verified history directly.

The daemon tests matching `TestACommittedBuild` use the prepared modules
from `mise run check`. They cover the opt-in Build API, dirty and indirect
repositories, and the inferred edge between gateway and greet.
