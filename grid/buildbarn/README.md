# Local Buildbarn grid

Run a small REAPI service for development, CI experiments or a client
that needs a local execution endpoint. Docker Compose starts Buildbarn
storage, scheduler, frontend, asset service, worker and runner. The CLI
does not need access to Docker.

Use a trusted, single-user machine. The endpoints bind to loopback and
use plaintext without authentication. Actions share a persistent remote
cache. Each queue has its own runner, build directory and local file cache.

| Linux target | REAPI ISA | Default | With `network=egress` |
|---|---|---|---|
| `linux/arm64` | `aarch64` | Offline | Network enabled |

The ARM64 runners use Buildbarn's local runner library with Frontseat's
action environment and mise. Only the egress runners can download tools.
Run trusted code only. The grid does not offer managed isolation,
fixed roots, input observation, in-place generation or service-backed tests.

The runners provide Make and C/C++ compilers. Python comes from mise.
For Node dependencies that build with node-gyp, pin Python in the
repository’s `mise.toml` and include its lock entry. npm, pnpm, Yarn and
Backstage then receive Python during offline installation. The runners
do not include Mercurial, which depends on system Python.

## Start and connect

On AMD64 hosts, enable Linux ARM64 emulation in the container runtime.
Verify the runtime and start the grid from the checkout root.

```sh
docker run --rm --platform linux/arm64 ubuntu:24.04 uname -m
docker compose -f grid/buildbarn/compose.yaml up --build -d
docker compose -f grid/buildbarn/compose.yaml ps
```

The initializer exits after preparing the volumes. Allow the worker a few
seconds to register. The defaults are `127.0.0.1:8980` for execution and
caching and `127.0.0.1:8983` for remote assets. If another stack already
uses these ports, export `GRID_PORT=18980` and `ASSETS_PORT=18983` before
starting Compose and use those ports in the settings and tests below.

Select the native Linux ARM64 worker on Apple Silicon. When running the
repository's integration tests against this grid, set
`FRONTSEAT_TEST_COMPOSE=1` so they use the same architecture.

## Try a Frontseat build

After `mise run build`, run this example from the root of the checkout.
It uses a separate temporary configuration and leaves your settings alone.

```sh
(
  set -eu
  root=$PWD
  example=$(mktemp -d)
  export XDG_CONFIG_HOME="$example/config"
  mkdir -p "$XDG_CONFIG_HOME/frontseat" "$example/project"
  cat >"$XDG_CONFIG_HOME/frontseat/build.yaml" <<YAML
version: 1
plugins: "$root/dist/plugins"
platform: {OSFamily: linux, ISA: aarch64}
platforms:
  linux/arm64: {OSFamily: linux, ISA: aarch64}
grid:
  address: 127.0.0.1:8980
  assets: 127.0.0.1:8983
YAML
  cd "$example/project"
  git init -q
  echo 'plugins: {backstage: {}}' >frontseat.yaml
  echo hello >input.txt
  cat >catalog-info.yaml <<'YAML'
apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: example}
spec:
  type: service
  lifecycle: experimental
  owner: team
  frontseat:
    actions:
      copy:
        command: [/bin/sh, -c, "cat input.txt > output.txt"]
        inputs: [input.txt]
        outputs: [output.txt]
YAML
  git add .
  git -c user.name=Example -c user.email=example@example.org commit -qm example
  "$root/dist/bin/frontseat" build --verbose
  "$root/dist/bin/frontseat" build --verbose
)
```

The second build should report `cached` for `//:custom.copy`. For your
own projects, put the same settings in `~/.config/frontseat/build.yaml`
or `$XDG_CONFIG_HOME/frontseat/build.yaml` with an absolute plugin path.

## Measure worker file reuse

The offline queue stages toolchains and unpacked dependencies for many
actions. Its file cache can hold up to 100,000 files or 4 GiB. The egress
queue keeps up to 10,000 files or 1 GiB. Each queue evicts least recently
used files when either limit is reached.

Each queue uses Buildbarn's native hardlink cache. The worker links files
from the cache into action directories on the same volume. Starting
the worker clears those links. The remote action cache and content store
survive a worker restart. See Buildbarn `1ff820109851`,
`cmd/bb_worker/main.go` and `pkg/cas/hardlinking_file_fetcher.go`.

Run on an idle Compose grid. Set the port to your local frontend port.

```sh
FRONTSEAT_TEST_COMPOSE=1 FRONTSEAT_TEST_GRID=127.0.0.1:8980 \
  go test ./build/execution/reapi -run '^$' \
  -bench '^BenchmarkComposeInputReuse$' -benchtime=1x
```

The benchmark stages unique tiny files, changes only the command and
compares device and inode numbers of files with multiple links in both
runs. It then repeats the command to check the action cache separately.
The 1,000-file case is a control. The 12,000-file case exercises the
original 10,000-file limit. A sequential scan can evict the remaining
files before reaching them. `matching-hardlinks/op` estimates retained
file reuse. Elapsed time includes the entire incremental request.
This probe measures file count pressure. Large toolchains may exhaust
the separate byte limit in `config/worker.jsonnet`.

### Why measure staging separately

The Compose setup follows the native worker in `bb-deployments`
(`a354856`, `docker-compose/config/worker-hardlinking-ubuntu22-04.jsonnet`).
The FUSE example in that deployment loads inputs lazily and requires
a privileged worker with shared mount propagation. The native worker
keeps this development grid unprivileged.

| Source | Relevant behavior and choice here |
| --- | --- |
| Bazel `94776af184`, `remote/AbstractActionInputPrefetcher.java` | Tracks downloads by path. Use Buildbarn's existing concurrent file fetcher. |
| Buck2 `903bfd7a61`, `buck2_execute/src/materialize/materializer.rs` | Supports deferred materialization. Measure file staging independently of action reuse. |
| Pants `511d4a7de5`, `engine/src/nodes/execute_process.rs` | Separates immutable inputs. Keep those inputs constant between actions. |
| Please `1419d4aa2f`, `src/cache/dir_cache.go` | Cleans by size thresholds. Check byte pressure separately from file counts. |
| Nx `995f5ba0f9`, `native/cache/cache.rs` | Bounds cache size. Account for each queue's capacity separately. |
| moon `97113e0783`, `crates/cache/src/cache_engine.rs` | Cleans stale artifacts by age. The worker's file cache instead evicts on capacity. |
| bob `b7a57f2f9b`, `bob/build.go` | Builds dependencies before the pipeline. Keep dependency preparation outside the timed loop. |
| rules_go `f9689452ce`, `go/private/rules/library.bzl` and rules_rust `d46392a2c9`, `rust/private/rustc.bzl` | Declare source and dependency inputs. Keep input selection in plugins and file reuse in the worker. |

## Test and stop

```sh
FRONTSEAT_TEST_COMPOSE=1 FRONTSEAT_TEST_GRID=127.0.0.1:8980 go test -count=1 ./build/execution/reapi
FRONTSEAT_TEST_ASSETS=127.0.0.1:8983 go test -count=1 ./build/execution/download -run '^TestNothingPushesAnAssetToTheService$'
docker compose -f grid/buildbarn/compose.yaml down
```

The named volumes keep the cache across restarts. Add `--volumes` to
`down` only if you intend to delete this grid's data. To investigate a
failed build, use `docker compose -f grid/buildbarn/compose.yaml logs`.
