# Build execution in Phase 1

With no [build settings](build-settings.md) file, the CLI runs ordinary
actions locally using the installed plugins and a private disk cache.
Local execution assumes a trusted checkout. Configuring a remote grid
selects REAPI execution and enables local caching of requested remote
outputs. Enterprise features below remain design work.

## Package boundaries

```text
cli/                      command parsing and output
build/
  daemon/                 service, directory, lifecycle, settings
  engine/                 catalog, evaluation, graph, plans, plugins, releases
  execution/              actions and executor interfaces
    cache/                shared in-memory action answers
    stage/  schedule/     input assembly and dependency ordering
    reapi/                request preparation, transport and results
    run/  tools/          execution and tool acquisition
    fix/  program/  publish/
  grid/
    embedded/  storage/   local runner and persistent Buildbarn storage
    internal/             embedded process lifetime and storage protocol
internal/testing/         private helpers shared across Go packages
grid/buildbarn/           optional Compose deployment
```

The daemon chooses where actions run. The engine can evaluate a project
without linking an executor. Both execution modes use the same action
definition and result cache. The cache and the REAPI client each depend
on the execution interfaces and can change independently.

The cache looks up an action before preparing its input tree, then by
the executor's prepared key. Both lookups include the requested evidence
through `answerOptions`. A request for changed files, observed reads or
a different stdout limit can require a new result even if the underlying
command is identical. Policy decisions are applied to the evidence after
lookup, so promoting a rule can reuse an existing result.

Frontseat prepares the same REAPI command and inputs for embedded and
remote execution. The optional Compose grid runs upstream `bb_runner`.
The toolchain image contains no Frontseat program. Standard workers need
a POSIX shell, env, mkdir, rm and the tools required by the action. The
daemon stages a setup script for working paths, environment and test
reports. The script participates in the input digest. The daemon checks
the action cache by exact key without requiring worker file-access reports.

The client sends resource estimates as optional `frontseat-cpu` and
`frontseat-memory-bytes` gRPC metadata on Execute. Changing an estimate
leaves the action digest intact. Other REAPI services can ignore the
metadata. The [Compose grid](../grid/buildbarn/README.md#worker-capacity)
forwards both values to the scheduler for admission across queues.

### Test inputs and cache reuse

Keep package tests and their local fixtures beside the implementation. Use
`testdata/` for package fixtures. Declare extra files and generated outputs
under [`test.inputsByAction`](configuration.md) on the consuming package.
For example, only `go.test/settings` in the daemon reads the settings guide.
Shards share their package's declared inputs.

| Go test package | Runtime inputs beyond its package and dependencies |
|---|---|
| `specs/build` | Tool pins, Go SDK module files, plugin outputs, SDK examples and the valid apko, Cargo, Crossplane and gib fixtures |
| `specs/checkout` | Repository files and the plugins selected by the root `frontseat.yaml` |
| `specs/architecture` | Repository files for structural checks |

Keep tests that copy the checkout in `specs/checkout`. The other acceptance
tests build small workspaces from fixtures. Editing an unrelated document
then leaves their inputs unchanged.

In an isolated copy of the confinement module on Buildbarn, repeating
`fs test //common/confine:go.test/. --output json` reused all five actions.
Editing only the repository README kept all five cached. Editing the Go
source reran test compilation and execution and reused the three dependency
actions.

### Local dependencies discovered during planning

When a plugin replaces a project's requirements, Frontseat verifies each
same-repository dependency against the provider's manifest. On workers
that report file access, the evaluation must have read it. On plain
workers, the plugin must read the exact file through the host during
planning. The host records the content digest and checks it on reuse.
Listing a directory or looking up an absent file does not qualify.

### Source comparisons

| Project and revision | Source | Design applied here |
|---|---|---|
| Bazel 94776af184 | `src/main/java/com/google/devtools/build/lib/remote/BUILD` | Separate shared remote types from specialized storage code. |
| Buck2 903bfd7a61 | `app/buck2_build_api/src/actions/execute/action_executor.rs` and `prelude/go/compile.bzl` | Select an executor separately from Go package compilation. |
| Pants 511d4a7de5 | `src/python/pants/backend/go/goals/check.py` | Let checks reuse compilation work. |
| Please 1419d4aa2f | `src/cache/async_cache.go` | Wrap an executor with reuse logic in a separate package. |
| Nx 995f5ba0f9 | `packages/nx/src/native/cache/cache.rs` | Keep output handling separate from cache lookup. |
| moon 97113e0783 | `crates/action-pipeline/src/action_runner.rs` | Give execution a declared action and a run context. |
| bob b7a57f2f9b | `pkg/nix/cache.go` | Isolate persistent storage from command handling. |
| rules_go f9689452ce | `go/private/actions/archive.bzl` | Compile against package inputs and dependencies. |
| rules_rust d46392a2c9 | `rust/private/clippy.bzl` | Collect inputs for checks through the same machinery used to build. |

The same boundary applies to test data. Bazel binds runfiles in
`TestActionBuilder.java` at 94776af184. Buck2 passes resources to the
test command in `prelude/go/go_test.bzl` at 903bfd7a61. Pants merges test
inputs into a digest in `src/python/pants/backend/go/goals/test.py` at
511d4a7de5. Please separates runtime data in `src/core/build_target.go`
at 1419d4aa2f. The Go and Rust rules supply runtime files through
`go/private/rules/test.bzl` at f9689452ce and `rust/private/rust.bzl`
at d46392a2c9. Frontseat gives each test package its own runtime inputs.
Nx tracks task inputs in `packages/nx/src/hasher/hash-task.ts` at 995f5ba0f9
and moon matches them in `crates/task/src/task.rs` at 97113e0783. Like
bob's store in the table above, cache lookup relies on the caller to
choose the key. The test action selects the files before lookup.

## Worker admission

The [local worker budget](build-settings.md#local-worker-resources) is
shared across checkout daemons using the same storage socket. The owner
admits actions in FIFO order after a cache miss. Each action holds a
stream until its working tree has been released. A disconnected daemon
loses its reservations. Execution stays in the checkout daemon.

The following sources informed the design at the revisions above.

| Project | Source and behavior | Frontseat decision |
|---|---|---|
| Bazel | `src/main/java/com/google/devtools/build/lib/actions/ResourceManager.java` checks multiple resources together. | Reserve CPU and memory atomically. |
| Buck2 | `app/buck2_action_impl/src/actions/impls/run.rs` assigns a weight to shared actions. | Let plugins estimate the cost of their own actions. |
| Pants | `src/rust/process_execution/src/bounded.rs` bounds process concurrency by available capacity. | Admit oversized estimates alone to ensure progress. |
| Please | `src/please.go` configures concurrent build operations. | Keep capacity in machine settings. |
| Nx | `packages/nx/src/tasks-runner/tasks-schedule.ts` checks whether running tasks allow concurrent work. | Check against active reservations before admitting more work. |
| moon | `crates/action-pipeline/src/action_pipeline.rs` shares a semaphore among jobs. | Use a shared queue for competing builds. |
| bob | `bob/bob.go` defaults parallelism from the host CPU count. | Derive defaults locally with headroom. |
| rules_go | `go/private/rules/binary.bzl` sets `GOMAXPROCS` for the Go wrapper. | Set parallelism in the command where it participates in cache identity. |
| rules_rust | `rust/private/rustc_resource_set.bzl` defines compiler CPU estimates. | Pair the Cargo estimate with its native job count. |

Buck2's `prelude/go/package_builder.bzl` and Pants's
`src/python/pants/backend/go/util_rules/build_pkg.py` invoke the Go
compiler directly. Their compiler flag `-p` names a package. Frontseat's
Go driver actions use `GOMAXPROCS` to control the driver's default
parallelism.

## Shared storage implementation

The [storage client](../build/daemon/lifecycle/storage_client.go) starts a dedicated
[owner](../build/daemon/lifecycle/storage.go) of a private cache directory on first
use. The owner runs in the same executable, serves Buildbarn's CAS, ByteStream
and action cache on a Unix socket, and shuts down after the last client has
been disconnected for the idle interval. Callers in one trust boundary can
share a directory. Each caller keeps its connection until it has finished
using the cache. Each local checkout daemon connects when it starts.

The [grid module](../build/grid/storage/storage.go) registers storage services on the
daemon’s gRPC server. It uses Buildbarn’s local disk backend and completeness
checks. The daemon owns the lock, socket, file permissions and idle shutdown.
A missing output makes the action result a miss. Buildbarn stores chunks,
chunk mappings and action results in private directories. The sparse data
and index files fit within 10 GiB. Tests write a multi-chunk file and read
it through another connection and again after restarting the owner.

Buildbarn uses [go-cdc](https://github.com/buildbarn/go-cdc) to find
reusable chunks by content. With the current 256 KiB minimum, files under
512 KiB stay whole. The remote client still transfers complete missing
blobs. Chunk reuse in storage alone does not reduce those transfers.

### Updating Buildbarn

The [Grid workflow](../.github/workflows/grid.yml) checks weekly and on
manual dispatch from the default branch. It resolves the newest published
timestamp tag for each upstream repository. The [Go libraries](../build/grid/go.mod)
and their corresponding [Compose images](../grid/buildbarn/compose.yaml)
use the same upstream base. Published images are pinned by digest.
The scheduler and recording worker are built from the fork pinned in
`go.work`. The ordinary worker and runner installer stay on its upstream
base until the fork is rebased. The asset service has its own release.

The workflow proposes changes for review. When a candidate patch exists
but verification fails, it opens a draft. Merging is manual. An unresolved
release or a requirement for a newer Go compiler stops the update. The
repository needs permission for GitHub Actions to create pull requests.

To prepare a change locally with the repository’s Go toolchain, Git and
Docker Buildx, run these commands from the root. The updater modifies the
checkout and never publishes it.

```sh
python3 -B grid/buildbarn/update.py
python3 -B -m unittest discover -s grid/buildbarn
go test -race ./build/daemon/lifecycle -run 'Test(Storage|Checkouts|Embedded|RemoteOutputs)'
FRONTSEAT_TEST_SRCDIR="$PWD" go test ./specs/architecture
```

Use the [Compose smoke tests](../grid/buildbarn/README.md#test-and-stop)
to verify execution, cache hits and asset permissions on a fresh grid.

#### Update policy references

| Source reviewed | Practice and decision |
|---|---|
| Bazel `94776af184` and Pants `511d4a7de5`, `.github/dependabot.yml` | Both group GitHub Actions updates. Group the grid releases for review. Omit Pants’s cooldown so the newest tags qualify immediately. |
| bob `b7a57f2` and Nx `995f5ba0f9`, `.github/dependabot.yml` | bob schedules monthly Go updates. Nx excludes fixtures and disables update PRs. Check weekly, keep fixtures out of scope and open review requests. |
| Buck2 `903bfd7`, `.github/actions/setup_reindeer/action.yml` and Please `1419d4aa`, `.github/workflows/dependabot-sync.yml` | Reindeer regenerates Rust targets and Puku synchronizes Go targets. Run Go’s workspace tools to update the dependent modules together. |
| moon `97113e0783`, `ecosystem/renovate.json` | Match structured pins in known files. Limit image edits to the Compose provider set. |
| rules_go `f9689452`, `MODULE.bazel` and rules_rust `d46392a`, `crate_universe/private/crates_repository.bzl` | rules_go reads the SDK version from go.mod. rules_rust supports explicit repinning. Keep one Go version under mise and refresh dependencies in a dedicated job. |

## Open-source offering

The [core offering](cli-distributions.md#what-qualifies-as-core) defines what stays in Build. Everything outside that scope moves to Enterprise.

Frontseat Build includes the CLI, build daemon and SDK, graph, plugins, rule evaluation, embedded execution, persistent local caching, remote cache support and the standard REAPI client. All of these capabilities should work without an Enterprise account. An organization can operate its own compatible remote service. That service may require its own credentials.

Frontseat Enterprise operates the managed grid and platform. Enterprise adds managed workspaces, identity, credential brokering, centralized governance and optimized worker capabilities. The open-source client should interoperate with this grid. All Enterprise implementation code, private protocols, deployment assets and associated tests belong in `frontseat-enterprise`. The [migration inventory](cli-distributions.md#current-implementation) covers mixed packages. This describes a product boundary and makes no licensing changes.

## One command, different execution environments

```console
$ fs build gateway
$ fs test gateway
$ fs status
Build root      /work/payments
Execution       Embedded
Cache           Local disk
```

The example assumes a trusted local checkout. A local build runs with the user's permissions. An action directory separates files for staging and cleanup. It provides no security boundary. Dependencies and toolchains may still require network access or credentials.

| User choice | Where actions run | Cache | What the user supplies |
|---|---|---|---|
| Default | Host processes through embedded Buildbarn components | Local disk | Checkout and local tools |
| Remote cache only | Same local execution | Local and approved remote cache | Cache endpoint and access policy |
| Standard remote | Compatible REAPI executor | Local disk plus provider CAS and action cache | Endpoint, instance, worker platform and any required credentials |
| Frontseat Enterprise | Frontseat grid | Local disk where policy permits plus managed cache | Enterprise connection and applicable policy |

Remote cache is an independent setting. A cache hit can supply executable artifacts. Only use a trusted cache, never upload source or results without authorization, and keep writes disabled unless approved. Never switch to host execution after a remote refusal, outage or missing capability. Missing, unreadable or invalid managed settings must fail closed. A repository cannot grant itself permission to run on the host or send source elsewhere.

## One local cache across execution modes

The [remote output cache](../build/execution/reapi/output_cache.go)
connects to the local store on the first requested output file or
digest-backed log. Intermediate files stay on the grid until needed.
Inline logs arrive with the action result. The grid remains responsible
for action results, fresh execution and checking which inputs to upload.

The local CAS shares verified content by digest. A private record in
the local action cache binds the digest to the grid address, instance,
TLS configuration, trust roots and credential identity that supplied it.
This record cannot answer a build action. On a disk hit the daemon reads
the final byte from the provider with current credentials, checks the
response against the local file and verifies its digest. The final byte
requires a real read even on servers that accept an empty read without
checking the file. Files of one byte or less go directly to the grid.

An absent or unusable local copy triggers a normal remote download.
A remote refusal or eviction cannot be answered from disk. A server that
rejects ranged requests can still return the whole blob. Local storage
is optional on this path. A stalled connection consumes only part of the
remaining deadline and the daemon can continue with remote storage alone.

The [Buildbarn client daemon](https://github.com/buildbarn/bb-clientd/tree/4b20a85af5675feca9e9af0bca1a7f9db150be42) demonstrates the split. Its [example configuration](https://github.com/buildbarn/bb-clientd/blob/4b20a85af5675feca9e9af0bca1a7f9db150be42/configs/bb_clientd.jsonnet) uses local storage for local action results, routes other action-cache requests to their clusters, reads through a persistent local CAS and briefly remembers remote blob presence. The [Buildbarn read cache](https://github.com/buildbarn/bb-storage/blob/ae61334ea7982155ceb317e286e2a462d875477d/pkg/blobstore/readcaching/read_caching_blob_access.go) can satisfy a local hit without rechecking the provider. Frontseat adds the authorization check before serving cached bytes. Frontseat already [remembers successful actions](../build/execution/remember.go) while the daemon lives and [tracks remote directory presence](../build/execution/reapi/stored.go).

Run the restart and eviction test from the repository root.

```sh
go test -count=1 -v ./build/daemon/lifecycle -run TestRemoteOutputsUseLocalStorageOnlyWhileReadable
```

The test measures response payloads from a test REAPI grid and uses the
actual local storage service. A file and a log transferred 37 bytes cold
and 2 bytes after restarting the clients and local storage. Removing
the local CAS restored the cold behaviour. These counts exclude metadata,
RPC framing and action lookups.

## Responsibilities

- The CLI discovers the source root and invokes the build daemon.  A local source tree needs no platform resource.
- The daemon owns the graph, plugin evaluation, scheduling and execution selection. A managed environment supplies its source root and trusted settings. Platform identity, sandbox provisioning and fleet capacity stay outside the engine.
- Reuse [the executor interfaces](../build/execution/executor.go) for action execution, materialization and consumption of previous outputs. Keep the build plan and target language consistent. Bind cache entries to actual tools, platform, inputs, trust and execution semantics. Host processes can read undeclared state, so keep their results private by default and bypass caching when the inputs cannot be established.
- The Enterprise deployment retains managed workspaces, sandboxed workers and credentials, governance and telemetry. Remote execution does not require a managed developer workspace.

## What the code already does

| Evidence | Implication |
|---|---|
| [REAPI client](../build/execution/reapi/reapi.go) calls GetCapabilities and requires execution to be enabled. | Separate cache connection checks from execution checks. Validate digest support and platform requirements. |
| [Observed inputs](../build/execution/observed.go) and [action staging](../build/execution/stage/stage.go) select workers with Frontseat-specific properties. | Plan portable actions before computing cache keys. Omit extension properties on standard servers. Do not retry a refused action with stripped properties. |
| [In-place generation](../build/execution/changes.go) requires a record of modified paths. The optional [Buildbarn grid](../grid/buildbarn/README.md) uses stock workers. | Test a portable implementation that compares staged files before and after execution, including deletions. Until equivalent behavior is proven, refuse unsupported generators before running them. |
| Tests can request isolated services. | Ordinary tests are the first portability target. Require a matching service and isolation capability for tests that declare services. |
| Buildbarn revision `582d07ff2acc` provides `NewLocalBuildExecutor`, `NewLocalRunner` and `NewNaiveBuildDirectory`. | Prototype an in-process runner bridge and disk-backed storage. The regular directory implementation copies inputs eagerly. Measure staging cost before committing to the design. |

Use standard capability discovery for standard features. A server accepting REAPI does not prove support for observed inputs, writable roots, service orchestration or managed credentials. Define an explicit trusted extension handshake or worker capability configuration before enabling these. A feature required for safety or output correctness must be verified before dispatch. When only input observation is unavailable, use complete declared inputs where sound. Preserve the existing Enterprise path until parity tests pass.

## Implementation and acceptance order

1. **Embedded feasibility first.** Use the existing Go fixture on macOS with the grid stopped and no Frontseat login. Reuse the daemon and stage a real compile, link and test through Buildbarn libraries. Check cold execution, a warm cache hit after a daemon restart, a one-file edit, failure output, cancellation and cleanup. Verify unchanged checkout files. Measure time and disk usage. No new dependency or production default until review.
2. **Portable actions.** Trace tool acquisition, environment, input materialization, output trees, working directories and platform constraints. Compare results with the existing grid. Verify that a required feature cannot be silently dropped. Keep end-user configuration syntax open until the prototype establishes which settings are needed.
3. **Standard REAPI and cache.** Exercise a cache-only endpoint and an unmodified REAPI executor with no Frontseat extensions. Repeat on an independent implementation. Test missing blobs, incompatible digests, unsupported platforms, unavailable services, authentication failures, read-only caches and cancellation. Verify that no command contacts Frontseat Platform.
4. **Enterprise parity.** Run the same fixture with observed inputs and managed execution. Verify writable generators, service tests, isolation, credential boundaries, telemetry and cache trust. Prove a failed Enterprise connection cannot cause a local execution. Resume managed platform certification in Frontseat Enterprise after the portable path is established.

Record the exact commands, revisions and results for each case. Existing Docker stack measurements in Frontseat Enterprise establish a comparison point only. They provide no evidence of embedded or third-party execution.
