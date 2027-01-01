# Cargo plugin

Builds Rust packages with cargo: the packages of a Cargo workspace, each
a project of its own, or a single package at a repository's root.

## What it reads

A `Cargo.toml` with a `[package]` table is a project, which provides
`cargo/<name>`. A root manifest with no package is no project. Its
workspace's root is found as cargo finds it (`package.workspace`, else
the nearest manifest above with a `[workspace]` table that does not
exclude it), only to know the lock its crates are fetched from. What
else the package is, cargo says: an evaluation, `evaluate`, runs `cargo
metadata --no-deps` in the package's directory, with repository paths and
Cargo configuration. The metadata action can use empty placeholders for
`.rs`, `.md` and `.txt` files. Cargo still sees target paths, README
files and directories matched by workspace globs. Cargo prints absolute paths.
On a worker with a dynamic directory, the plugin locates the repository
by matching the unique workspace member name and its exact manifest path.
It checks all reported members and path dependencies against that root.
On a fixed worker, the host supplies the root directly. Cargo
says whether the package is a member (one that is not is refused in
cargo's words), where its workspace's root is (one other than the lock's
is refused, `workspace-unlike-cargo`), what it depends on by path, which
it then requires as `cargo/<name>`, with the line of its manifest that
says so, and what its library and examples are built as. A package
depended on by path that is no member of the workspace, which cargo
does not always read then, is asked of cargo too, by
`evaluate/path/<name>`; one outside the repository is refused
(`dependency-outside-repository`). A package's
files are its directory, except `target/` and any package nested in it,
and its own `.cargo/config.toml` and `.cargo/config`.

The workspace's `Cargo.lock`, `rustfmt.toml` and `clippy.toml`, and the
`.cargo/config.toml` and `.cargo/config` of each directory above the
package up to the repository's root, which cargo reads, are the
project's workspace files, read where they are. A
workspace with no `Cargo.lock` is refused: a package is built from its
lock alone.

## What it runs

Every action runs cargo in the package's directory, with the Rust the
repository pins, from the lock, offline. A package of a workspace whose
lock holds crates of crates.io alone is built in place: cargo runs in
the workspace as the repository holds it, every member's manifest and
the lock as they are, and resolves the workspace whole, as it does to
write the lock, whichever package it builds; the package is the one of
the directory it runs in. Each such action receives the whole
repository because macros and build scripts can read files outside the
package. On standard REAPI any change in that input can invalidate it.
Otherwise, before any action, the plugin writes the
workspace manifest narrowed to the packages present: the package and
the dependencies it was handed, each at its own root.

For native binaries and Rust libraries (`lib` and `rlib`), Cargo writes
Make-style dependency files beside its build products. Frontseat sets
`CARGO_BUILD_DEP_INFO_BASEDIR` to the repository root and collects the
reports privately. When a file confirmed by Cargo changes, Frontseat
can skip matching that action’s source patterns again. Other files still
follow the declared inputs because a report can omit reads by a macro or
build script. Reports are never packaged.

Frontseat sets both `CARGO_TARGET_DIR` and `CARGO_BUILD_BUILD_DIR` to
`.frontseat-cargo` beneath the package. Each action gets a fresh directory
for final outputs, intermediate files and fingerprints, even when the
project configures a separate `build.build-dir`. Repository listings
exclude this hidden directory.

Crates come from the lock alone. cargo cannot fetch one crate by itself,
so each crate of crates.io the package depends on, as `Cargo.lock` lists
it, is a shared fetch of its own, `fetch/<name>@<version>`, the same for
every package of the repository that locks it: it downloads the crate's
archive from `https://static.crates.io/crates/<name>/<version>/download`
through `SharedFetch.downloads`. A worker or the configured Remote Asset
service verifies the archive against the lock’s SHA-256. An offline action
unpacks it into `~/.cargo/vendor/<name>-<version>/`, beside the
`.cargo-checksum.json` cargo's directory source reads, which names the
same sha256, and a `~/.cargo/config.toml` that replaces crates.io with
that directory. The archive is unpacked over no file that is there
already: a crate whose archive carries a `.cargo-checksum.json` of its
own is refused by its fetch (`tar: File exists`), since that file is
the lock's to write. The actions that build wait for every crate of the
lock, which cargo reads to resolve the workspace, and read them from
there; cargo checks
each against the lock again (`--locked`). A change to one entry of the
lock fetches that crate again and no other; a change to the source
fetches nothing.

A lock that names a crate from a git repository or another registry, or
one with no checksum, is fetched whole by cargo instead, in one `fetch`
per package through the proxy's registry (`source.crates-io.replace-with`,
a registry the worker names), since only cargo fetches from those; and
since a fetch is given the package and not the workspace, such a
package is built under the workspace manifest and lock narrowed to the
packages present, and the closure of the lock it depends on is fetched.

| Action | Command | Kind |
|---|---|---|
| `fetch/<name>@<version>` | the host downloads and unpacks the crate | shared fetch, one per crate of crates.io; hands on `~/.cargo/vendor/<name>-<version>/` and `~/.cargo/config.toml` |
| `fetch` | `cargo fetch --locked` | fetch of the whole lock, where a crate comes from git or another registry; hands on `~/.cargo` |
| `compile` | `cargo build --locked --offline`, `--release` in production | named `compile/native` beside `compile/wasm32-wasip1-examples`, so that each is pointed at alone and `compile` is both |
| `test` | `cargo test --locked --offline` | test |
| `lint` | `cargo clippy --all-targets -- -D warnings` | check; findings `cargo/clippy` with file and line |
| `format` | `cargo fmt -- --check` | check; findings `cargo/format`; fix `cargo fmt` over `**/*.rs` |
| `package/wasm32-wasip1` | `cargo build --release --target wasm32-wasip1 --lib` | where the option `wasm` is set and the library is a `cdylib`; output `.frontseat-cargo/wasm32-wasip1/release/<lib>.wasm`, which is what the crate ships: a package, and so an artifact of a release |
| `compile/wasm32-wasip1-examples` | `cargo build --release --target wasm32-wasip1 --examples` | where the option `wasm` is set and an `[[example]]` is a `cdylib`; keeps `.frontseat-cargo/wasm32-wasip1/release/examples/<example>.wasm` for each such example that Cargo builds. A feature-gated example may be skipped. |

## Options

| Option | Kind | Default | Set by | What it does |
|---|---|---|---|---|
| `wasm` | bool | `false` | the repository or an entity | Builds a library and the examples that are a `cdylib` to wasm32-wasip1 modules too (`package/wasm32-wasip1`, `compile/wasm32-wasip1-examples`), with the `rust-std-wasm32-wasip1` the repository pins beside Rust; a package that has one, where the option is set and that standard library is not pinned, is refused (`unpinned-tool`). |

```yaml
# frontseat.yaml
plugins:
  cargo:
    wasm: true
```

## Reusing compiled dependencies

On recording workers with a fixed root, Frontseat can prepare dependencies
separately for a native library or a Wasm library. The native action is
`compile-dependencies/native`. The Wasm action is
`compile-dependencies/wasm32-wasip1`. Each belongs to one package and uses
its consumer's toolchain, profile, configuration and input files.

The producer runs `cargo rustc --lib` with the build flags and passes
`--version` only to the final compiler invocation. Cargo compiles the
dependencies in their normal role. The consumer copies the resulting
immutable snapshot into its private build directory. The grid can reuse
the snapshot while the producer's observed inputs still match. This
includes missing paths and file sizes observed during target discovery.

When workspace metadata leaves a registry dependency unresolved, a graph
query shows the candidate producer. Selecting the library or that producer
runs `cargo metadata --locked --offline --format-version 1` against the
crates already fetched from the lock. The query and a format-only run
need no registry fetch for this check. The metadata counts toward the
16 MiB limit on a project's planning results.

Frontseat follows Cargo's resolved package IDs from the selected package.
A build script or procedural macro on a non-development dependency path
keeps compilation together because its effects may extend beyond the
build directory. The final plan then omits the candidate producer.
A Cargo configuration in the package or its ancestors and workspace
`[patch]` or `[replace]` tables can override dependency paths, so these
builds also stay together. Dynamic roots, narrowed registry workspaces,
dependencies requiring a whole-lock fetch, native builds
with binaries, tests, lint and examples also keep their ordinary Cargo
invocations. No action imports a checkout's `target/` directory.

## Catalog keys

| Key | Read by | What it does |
|---|---|---|
| `spec.frontseat.plugins.cargo` | the host | A Component's own setting of an option above, for its directory and what is beneath it, in place of the repository's. |
| `spec.frontseat.test` | the host | What the Component's tests are given beyond what the plugin gives them: `inputs` (files, each relative to the catalog file, or from the repository's root written `/…`), `tools` (pinned tools) and `environment` (variables). |

```yaml
# catalog-info.yaml
spec:
  frontseat:
    plugins:
      cargo:
        wasm: true
```

## Not built yet

Where the lock holds a crate from a git repository or another registry,
a lock is narrowed to a package by leaving entries out, each kept as
cargo wrote it. Where one member of the workspace turns on a feature of
a shared crate that brings that crate a dependency (`memchr`'s
`logging` and `log`), the entry says so for every member, and a package
that does not turn it on is refused by cargo under `--locked`. Such a
workspace does not build yet.

A package built in place is given the whole repository, which holds no
generated region: a member whose manifest or the file at the root of a
target is generated (`spec.frontseat.generated`) is not there, cargo
cannot load the workspace, and every other package of it fails. Such a
workspace does not build yet.

A package that is also its workspace's root with members, as cargo
says them, is refused as not served
(`package-at-a-workspace-root-not-served`): its manifest would have to
be both the package's and the workspace's narrowed one. That holds of
one whose `[workspace]` names no member and which depends on a package
beneath it by path, which cargo makes a member: it was not built
before either, its member refused as no member (`not-a-member`), and
is now refused at the root, by name. A path dependency outside the
repository is refused (`dependency-outside-repository`). Frontseat
identifies a Cargo package by crate name in its repository. Two path
dependencies with the same name and different paths are refused
(`ambiguous-path-dependency-not-served`). `[patch]` of a path and features
chosen per build are outside the plugin's scope. A git dependency, or
one from a registry other than crates.io, has the whole lock fetched by
cargo; a registry other than crates.io is not fetched crate by crate,
since its download address is not in the lock. This repository's own crates are built by it
(`specs/checkout/self_test.go`): the plugin SDK's contract types are
committed (`sdk/plugin/src/gen`), so its build runs no build script and
reads nothing outside the package. Each action compiles its dependencies from
the lock.

Specs: `specs/build/cargo_test.go`. Conformance fixture:
`build/engine/pluginhost/cargo_test.go` over `testdata/`.

## Release artifacts

In production, `package/native` copies binaries from the native release build. Targets with required features are excluded. The existing WebAssembly package remains independent. Neither action publishes to crates.io.

## Using a file built by another project

When Cargo cannot infer a file dependency such as an embedded executable,
declare the producer manifest and its output relative to the package.

```toml
[package.metadata.frontseat]
artifacts = [{ manifest = "modfile/go.mod", path = "modfile/_package/modfile-wasip1-wasm" }]
```

Frontseat asks Cargo for this table, verifies the producer manifest and
binds the path to a file provided by the graph. The file must be absent
from checkout inputs.
