# Local Buildbarn grid

Run a small REAPI service for development, CI experiments or a client
that needs a local execution endpoint. Docker Compose starts Buildbarn
storage, scheduler, frontend, asset service, worker and runner. The CLI
does not need access to Docker.

Use a trusted, single-user machine. The endpoints bind to loopback and
use plaintext without authentication. Actions share a persistent remote
cache. Each runner has a separate build directory.

| Linux target | REAPI ISA | Default | With `network=egress` |
|---|---|---|---|
| `linux/arm64` | `aarch64` | Offline | Network enabled |

The upstream Buildbarn installer supplies `bb_runner` on a read-only volume.
The image supplies the toolchain and mise. Frontseat stages the action setup
in the input root and invokes it through a standard REAPI command. Only the egress runners can download tools.
The ordinary offline and download queues use native directories. The
recording worker pinned by `go.work` serves five offline slots. Each has
its own FUSE mount, socket and runner, so concurrent actions see the same
path at `/slot/build/action/root` in separate containers.
Four slots share the `observe=v2` queue and record reads, missing paths,
links and directory listings. The `changes=v1` slot also records edits
to private copies of inputs. Writable actions use exact cache keys.

On Linux FUSE, a lookup of an immutable data file can be reused when
the file stays regular and its size and executable bit stay the same.
Opening, reading, hard-linking or moving the file requires matching
contents. Moving an input directory requires the original input root.
Workers without this distinction keep full content checks.

When upgrading from `observe=v1`, update the daemon platform settings
and restart the scheduler and recorder together. The new platform uses
different action keys. Existing CAS blobs remain available.

The recorder shares Buildbarn's in-memory caches for chunk data, chunk
mappings and chunking parameters across slots for up to a minute.
It also shares a 4 GiB disk read cache for immutable chunks. Concurrent
requests for the same missing chunk share a fetch from grid storage.
Writes and presence checks still go to grid storage. The recorder keeps
the cache index in memory, so the first build after a restart repopulates
the cache. Allow space for `/read-cache` in the recorder container in
addition to the action scratch space.

The four read-only recording slots also share up to 4 GiB or 150,000
verified files in the recorder's private `recorder-inputs` volume at
`/backing`. The first open fills the file. Linux FUSE passthrough then
serves reads and memory mappings directly. A recorder restart clears
these files. Budget space for both caches and filesystem overhead.
The writable changes slot retains writeback caching. On kernels without
passthrough, read-only slots use ordinary FUSE reads with writeback off.
Run trusted code only.
The default Compose runners provide no managed isolation. Service tests need a [native worker](#native-test-workers) or a compatible sandbox runner.

The runners provide Make and C/C++ compilers. Python comes from mise.
For Node dependencies that build with node-gyp, pin Python in the
repository’s `mise.toml` and include its lock entry. npm, pnpm, Yarn and
Backstage then receive Python during offline installation. The runners
do not include Mercurial, which depends on system Python.

## Start and connect

On AMD64 hosts, enable Linux ARM64 emulation in the container runtime.
The recording worker requires Linux FUSE, permission to mount with
`CAP_SYS_ADMIN` and shared bind mount propagation. The runner containers
remain unprivileged. Check the Docker host's mount and AppArmor policies
if the recorder cannot mount. Start from the checkout root with mise.
It builds the pinned scheduler and recording worker and prepares all five
mount directories before starting Compose.

### Worker capacity

`mise start` reads the Docker server's CPU count and memory with
`docker info`. The native Mac worker reads these from `sysctl`. Each
host advertises all but one CPU (at least one) and 75% of its memory.
The scheduler groups slots by the `host` in their worker IDs. Plain,
egress and recording slots on one host share its `cpu` and `memoryBytes`
budget. The Docker VM and the native Mac have independent budgets even
when they share physical hardware.

An action without an estimate reserves one CPU and 1 GiB. An oversized
request runs alone. These reservations control dispatch. A process can
still use more CPU or memory than estimated.

When upgrading an existing grid or changing Docker's allocation, wait
for builds to finish, then run `mise stop` followed by `mise start`.
This keeps cached data and recreates the frontend and workers with the
current configuration and capacity file. Restart the Mac script separately.

If you edit only the mounted Jsonnet configuration on an existing grid,
restart the affected services while the grid is idle. For example,
`docker compose -f grid/buildbarn/compose.yaml restart worker recorder`
reloads both worker configurations.

```sh
docker run --rm --platform linux/arm64 ubuntu:24.04 uname -m
mise start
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
platform: {OSFamily: linux, ISA: aarch64, observe: v2}
platforms:
  linux/arm64: {OSFamily: linux, ISA: aarch64, observe: v2}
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

## Run native macOS workers on Apple Silicon

For a local build, run `dist/bin/frontseat build` without a grid setting.
The embedded runner serves private NFSv4 mounts over Unix sockets on the
Mac. It needs no containers.

To run grid actions on the Mac, start the Compose grid with `mise start`
in OrbStack, then run this from the checkout root in a separate terminal.

```sh
mise run build
grid/buildbarn/macos.sh
```

The script builds the pinned worker and runner, then registers Darwin
ARM64 queues for plain, egress, recorded and native service actions. Storage and scheduling
stay in Compose. OrbStack must resolve the Compose services at
`storage.frontseat-buildbarn.orb.local` and
`scheduler.frontseat-buildbarn.orb.local`. The script publishes no ports.
Press Ctrl-C to disconnect the worker and unmount its private volume.

**Only use this on a trusted, single-user machine.** Anyone able to submit
jobs to the local grid can execute commands under your macOS account.
All native queues have the host's network access. Recording tracks reads
within the action root. It provides no security isolation. Stop the worker
before allowing untrusted grid clients.

Run `mise run build` and use the following settings in a separate shell
to try the Mac worker without changing your default configuration.

```sh
export XDG_CONFIG_HOME="$(mktemp -d)"
mkdir -p "$XDG_CONFIG_HOME/frontseat"
cat >"$XDG_CONFIG_HOME/frontseat/build.yaml" <<YAML
version: 1
plugins: "$PWD/dist/plugins"
platform: {OSFamily: darwin, ISA: aarch64, observe: v2}
grid:
  address: 127.0.0.1:8980
  assets: 127.0.0.1:8983
YAML
chmod 600 "$XDG_CONFIG_HOME/frontseat/build.yaml"
```

Use `dist/bin/frontseat build --verbose` in a project that supports macOS.
Use separate configurations for recorded Linux and Darwin builds. Planning
uses one fixed worker root per daemon. The Mac worker serves one recorded
action at a time and has no in-place generation queue.

### Native test workers

The Mac launcher starts Frontseat from `dist/bin` as a Buildbarn runner
and registers `frontseat-runner=native-v1` with the host OS and ISA.
This queue handles Darwin service tests, native applications and the
new probe blocks. A second queue, `frontseat-runner=native-v2`, handles
[service setup](../../docs/build-settings.md#service-setup) on the same
runner socket. Only advertise it with a setup-capable executable. The Mac
launcher uses the versioned runner entry point to check this before
registering. Other service tests keep the existing `sandbox-v2`
queue. A worker must explicitly advertise the requested platform.
Old workers cannot silently ignore lifecycle requirements.

For a trusted Linux or Mac host with an existing native `bb_worker`, run
this in Bash as the same unprivileged user. Give the worker a dedicated
private directory. Supply the installed Frontseat path and an absolute
directory in `cli` and `root` respectively.

```bash
umask 077
mkdir -p "$root/native"
cd "$root"
exec -a frontseat:native-runner-v2 "$cli"
```

Configure a native build directory at `$root/native` in `bb_worker`.
Use a separate cache directory and a runner with concurrency 1, endpoint
`unix://$root/services.sock`, and the platform properties above. See
[the Mac configuration](config/macos.jsonnet). Restart the runner when
upgrading Frontseat. Pre-pull private images on the worker host.
Keep the scheduler and its clients trusted. This worker executes test
code as its user and can reach that user's container engine. Never mount
an engine socket into an untrusted test runner.

The embedded runner uses a fresh mount for each recorded action. A
directory scan at its top sees only a Spotlight exclusion marker. The
action receives a private path and uses one-second NFS attribute caching.
The grid reuses a fixed action path and disables NFS attribute caching
there. Its parent is hidden from ordinary Finder browsing. Direct access
to known paths is still possible. Keep preview tools away from live
action directories because they can contribute reads to the recording.

The native Mac worker and each embedded runner reuse Buildbarn reads for
up to one minute. Each keeps up to 256 decompressed chunks, 32,768
chunk mappings and 16 sets of chunking parameters in memory. These are
entry limits. Memory use depends on chunk sizes, and expired entries may
stay allocated until eviction. Every action still records its own reads.

Run the native mount and grid tests from this checkout with the worker running.

```sh
go test -count=1 -race -tags frontseat_observation ./build/grid/embedded ./build/daemon/lifecycle
FRONTSEAT_TEST_GRID=127.0.0.1:8980 go test -count=1 -tags frontseat_observation \
  ./build/execution/reapi -run '^TestComposeMac(WorkersAndCache|WorkerBudget)$'
```

## Test Linux filesystem recording

Run these diagnostics in the Linux dev container with trusted inputs. They
exercise the embedded executor and its process adapter. They
use private test storage and leave the running Compose grid unchanged.

```sh
go test -race -tags frontseat_observation ./build/grid/internal/action ./build/daemon/lifecycle ./build/execution/reapi \
  -run '^(TestReadSpanning.*|TestWorker.*|TestLinuxRunnerObservations|TestFilesystemTrace.*|TestFilesystemPrediction.*)$' -count=1
go test ./build/grid/internal/action -run '^$' -bench BenchmarkWorkerRecording -benchtime=10x -count=5
go test -tags frontseat_observation ./build/grid/internal/action -run '^$' -bench BenchmarkWorkerRecording -benchtime=10x -count=5
```

The experimental build requires Linux 5.3 or newer on ARM64 or AMD64,
permission to trace child processes with ptrace and permission to install a
seccomp filter. The launcher sets `no_new_privs` for the command and its
descendants. The filter selects which calls stop for recording. If setup
fails, the runner reports an error. The worker probe also requires a kernel
that supports `openat2` and `faccessat2` (Linux 5.8 or newer) and a
filesystem that supports hard links and `copy_file_range`.
Run the benchmarks on an idle machine.
They measure a scan of 800 staged files and a small C++ compilation.

`TestFilesystemPredictions` uses Go, G++, Rust, Node.js and GNU coreutils.
It stages each baseline, projects the recorded names onto the original
inputs and calls `Observation.Holds` before executing each edit afresh.
It compares the digest of the designated output with the baseline. The
test fails on a predicted hit that changes that output. It also checks
expected misses, unnecessary rebuilds and cases where it declines to
predict reuse. The comparison holds both operands of a failed two-path
lookup absent when both were absent initially. Writable mappings require
initial absence too. A read with unknown ordering after a reported rename
retains the full initial file digest and mode. This does not establish the
order of those events. The recorder keeps successful one-way moves as
consecutive source and destination names in `renamed`. For example, after
`mv src moved`, a read of `moved/data` also holds `src/data`. A listing
holds the original membership and a failed lookup holds the original
absence. The comparison follows chains while retaining each intermediate
name. When a path contains `..`, the recorder opens the preceding directory
beneath the action root and records both its name and its resolved target
before climbing. The comparison retains the links and directory existence.
It abstains on unresolved parents, ambiguous or cyclic moves, nested
destinations, unresolved links and expansions beyond the report budget.
Directory removal holds the initial membership, including an empty listing,
or the initial absence of a scratch directory. Run the comparison separately
to see the counts.

```sh
go test -tags frontseat_observation ./build/daemon/lifecycle -run '^TestFilesystemPredictions$' -count=1 -v
```

In tagged embedded builds, the recorder sends a bounded summary
through a private socket. The runner attaches it to successful results as
`frontseat.filesystem.v1` in a protobuf Struct in auxiliary metadata.
The paths are relative to the input root. They can reveal filenames to
readers of the action cache. Keep experimental runs on private storage.

The report summarizes selected opens, lookups, missing names and successful
directory reads. Opened paths include in-root executable images and resolved
file descriptors when visible through procfs. It can miss intermediate links,
scripts executed through interpreters, inherited descriptors and accesses
racing with another thread. Oversized summaries are discarded. These diagnostics
never qualify a result for reuse across different action keys. Ordinary
builds run without the tracing helper.

When a client built with `frontseat_observation` records a `grid` span for
a successful uncached action, it compares reported paths with the input
directories available locally. It follows relative link chains within that
tree, resolving each component before applying `..`. It treats cycles,
absolute targets, escapes and dangling links as unknown. Only counts go
into the span.

| Attribute | What it counts |
| --- | --- |
| `filesystem.staged` | Successfully accessed names present before execution |
| `filesystem.unstaged` | Successfully accessed names absent before execution, including tool-created files |
| `filesystem.missing` | Failed lookups of names absent before execution |
| `filesystem.unknown` | Unresolved parents or links, remote-only directories and conflicting observations |
| `filesystem.read_before_write` | Paths with a positive byte read before any observed write, including read-only files |
| `filesystem.written` | Paths with a positive byte write or a successful descriptor truncation or truncating open |
| `filesystem.read_after_write` | Paths with a positive byte read after an observed write |
| `filesystem.mapped` | Paths with a successful file-backed mapping, even if no page was accessed |
| `filesystem.mapped_writable` | Mapped paths with a writable shared mapping |
| `filesystem.read_order_unknown` | Paths read with uncertain write order, including through a changed name or after a writable shared mapping |
| `filesystem.attempted_mutation` | Names involved in directory creation, removal, linking or renaming that succeeded or returned `EEXIST` |
| `filesystem.renamed` | Successful one-way moves between distinct recorded paths, counted by pair |
| `filesystem.missing_mutation` | Both names of a two-path operation returning `ENOENT` when both names were recorded |
| `filesystem.directory_mutation` | Directory removals that succeeded or returned `ENOTEMPTY`, and unlink attempts returning `EISDIR` |
| `filesystem.uncertain_mutation` | Names involved in other failures or unresolved renames |
| `filesystem.attempted_exec` | Requested executable paths, including attempts that failed |

Attempts are separate from successful opens. A rename or hard link can
depend on both names. Creating a symbolic link depends on its destination
name and does not look up the literal target text.

An absent name looked up before creation and opened afterwards contributes
to both missing and unstaged. A file read on both sides of a write
contributes to both read counts. The recorder orders selected descriptor
operations by their observed return stops and groups them by resolved path.
Positive transfers through `sendfile`, `splice` and `copy_file_range` count
as reads and writes for the endpoints inside the input root. A mapping
alone establishes neither. Device and inode comparisons flag possible
aliases and renames after a write. A read spanning the first observed
write has uncertain order. Concurrent operations can complete in a
different order from their stops. Descriptor reuse, permission changes
on mappings and unobserved I/O can still hide dependencies. The counts
cannot prove which bytes an action consumed.

## Measure worker file reuse

Both native queues stage toolchains, including the Go SDK used by each
module download. Each file cache holds up to 100,000 files. The byte
limits are 4 GiB offline and 1 GiB for egress. Each queue evicts least recently
used files when either limit is reached.

The two ordinary queues use Buildbarn's native hardlink cache. The worker links files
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

On each native queue the benchmark stages unique tiny files, changes
only the command and compares device and inode numbers of files with multiple links in both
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
a privileged worker with shared mount propagation. Only the recording worker
receives the FUSE device and mount capability.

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
