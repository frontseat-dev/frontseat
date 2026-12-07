# Go plugin

It builds Go modules: it finds a module wherever a `go.mod` is, declares
the go command's actions for it (fetch, lint, format, compile, test, and
a program to run for each `package main`), arranges the modules it was
handed as a Go workspace, and reads what its checks found from what they
printed. What a module is made of (which files are built and embedded,
which packages have tests, which are programs and what they are named)
is the go command's to say: the plugin asks it (`go list`) and plans
from its answer. One Rust crate produces one wasm module. It serves
Describe, Analyze, Plan, Arrange and Report; the rest of the contract it
answers `UNIMPLEMENTED`.

It is the largest plugin, not the place to start writing one: the small
example is `sdk/plugin/examples/make.rs`, and how a plugin is written,
built, enabled and tested is in `sdk/plugin/README.md`.

## Ownership

| File | Responsibility |
|---|---|
| `src/lib.rs` | Private module declarations and SDK `serve!` registration |
| `src/plugin.rs` | Composition of the plugin methods; `arrange` writes the `go.work` bytes for inferred local dependencies |
| `src/manifest.rs` | `go.mod`, dependency origins, and archive/metadata entries from `go.sum` |
| `src/inputs.rs` | Named source sets: what the go command is asked of, what a module is linted, compiled and tested from, and what a module that requires it is given |
| `src/listed.rs` | The evaluations of a module (`go list`, offline, for each platform) and the reading of what they printed |
| `src/actions.rs` | Go fetch, metadata, lint, format, compile and test actions, a test for each package that has any, run with a program built apart; the format check's fix; profile choices; the findings `report` reads |
| `src/programs.rs` | The name of a package's test program, which programs are offered, and the action that runs each |
| `src/composition_tests.rs` | Native tests through the registered `served()` plugin |
| `src/go_command_tests.rs`, `src/evaluated.rs` | What is planned, held to the go command by a differential run with hard files: each evaluation run with the go command, and each action given only its inputs |
| `testdata/` | Independent valid and malformed ecosystem fixtures |

`plugin.rs` composes the other modules. They use contract types and repository
services from `frontseat-plugin`, the Rust SDK in `sdk/plugin/`. They never call another
plugin or a server implementation.

The SDK owns dispatch, encoding, ABI negotiation, repository reads, scoped globs,
profile and option access, and structured errors. The host owns authoritative
contract validation and tracking/invalidation of repository reads. Go supplies
only ecosystem behavior. Do not copy common logic into a new plugin.

The plugin ABI uses `PluginOption` declarations with `String`, `Bool`, `Int` and
`StringList` values. The SDK rejects unknown, missing and mistyped options
before ecosystem code reads source. Integer values remain exact signed int64s;
lists retain individual entries, including empty strings and commas.

The context must name development or production explicitly. `repo.profile()`,
`repo.read()` and `repo.glob()` return `Result`; propagate errors with `?`.
Use `repo.text()` for UTF-8 source, `repo.toml_table()` or `repo.toml::<T>()`
for TOML, `repo.yaml::<T>()` or `repo.yaml_stream::<T>()` for typed YAML and
`repo.json::<T>()` for JSON, each typed reader answering a `Document` of the
value and its text. These readers preserve absent files, track source reads, apply
shared validation/resource limits and return source diagnostics. YAML types
use Serde; common parser policy belongs to the SDK. Go does not replace bad
text bytes or treat a failed source operation as an absent file.

Return the SDK's `Error` with a canonical `Code`, a lower-kebab-case `reason`,
message and optional path/line/help. The SDK produces `ErrorInfo` and the shared
`Diagnostic`; the host validates them and binds the repository. Graph requests
and saved runs retain the same structured details. Error formatting and wire
encoding do not belong in a plugin.

## Served behavior

| Method | Go behavior | Error/control |
|---|---|---|
| Describe | Names the plugin, interests, `test-timeout`, `test-shards`, `tags` and `version` options | Shared SDK refuses incompatible ABI; method reads no source |
| Analyze | Finds a module, provides/requires coordinates with origins and named inputs; declares its fetches and its evaluations, `go list -e -find` for each worker's platform (`linux/amd64`, `linux/arm64`) and each declared target platform, each given all of the module but what is nested in it, beneath every directory whose name begins with a dot too (`source_all`), and what is generated into it, its producer run first. It reads no Go file | Absent manifest yields no project; a malformed go.mod or go.sum is refused `invalid-manifest`, and a local replacement that names a missing, excluded or differently named provider is refused at its declaring line; version-qualified replacements, remote replacements and unsupported directives are refused `directive-not-served` (`UNIMPLEMENTED`), each with its path, line and help |
| Plan | Declares lint, format, compile, the test programs and tests, the packages and the programs to run from what the evaluations printed: what a package embeds is given by name; where a package's tests embed files, a further evaluation (`evaluate/tests/<os>-<arch>`, `go list -e -test`) says which. It keeps what Analyze said the module provides, what it compiles less its tests, and requires, and hands beside it, by name, what its packages embed (`KeepInterface.files`), so a module that requires it is handed those and nothing else of it. | What is printed otherwise than an evaluation writes is refused (`unread-evaluation`); a pattern that matches nothing fails as the go command fails it |
| Arrange | Writes a workspace using the pinned Go version and replacements for handed modules | Missing tool pin (`unpinned-tool`) or invalid handover is refused; valid calls work afterwards |
| Report | Reads `go vet`'s `path:line[:col]: message` lines and `gofmt -l`'s files into findings | A line that names no file beneath the module is no finding |

The host resolves project requirements. Users never write their own dependency
graph. Each module the `go.sum` locks is fetched by a shared
action of its own (`fetch/<module>@<version>`, or `fetch/<module>@<version>/go.mod`
where only its `go.mod` is locked), told that module's lines of the lock and
nothing of the project; Go fetches it through the proxy and verifies it
against those lines. A malformed `go.sum` line is refused where it is. Lint, format,
compile and test run offline. Lint and format are checks: `go vet` and
`gofmt -l` write nothing and fail on what they find, which `report` turns
into `go/vet` and `go/format` findings with their files and lines; format's
fix, `gofmt -w`, runs only where the checkout is, under `frontseat build
--fix`. A module's inputs stop at a nested module's `go.mod`. The development `compile` action disables optimization and inlining. The
production `compile` action uses Go’s default optimizations. Both trim worker
paths. Target-platform package actions use the same Go build flags in both
profiles.

A module's tests are an action for each package that has test files the go
command builds on a worker, `test/<directory>`, and `test/.` for the package
at the module's root. `compile-tests` builds their test programs together (`go
test -c -trimpath`), and each test runs its own program in its package's
directory as the go command runs it (`-test.paniconexit0`), given that
program, every file of its package's directory and its `testdata`, and
the modules its module's compile is given, for a test that runs the go
command itself. A test that opens a file anywhere else does not find it,
unless its Component's catalog file names it (`spec.frontseat.test.inputs`,
relative to it, or from the repository's root written `/…`). A directory with tests is handed to the
go command as a pattern where no package this reading sees is beneath it,
so one it has nothing to build of is passed by, and outright where
packages are beneath it, so that it never reaches one its evaluation was
not shown (generated source); what could write two test programs of one name is
built by an action each (`compile-tests/1`). A module with
no test file has no test action. Which packages have tests on a worker is
the go command's to say there: a test program it builds on every worker
is one `compile-tests` must leave, and its test always runs; one it
builds on some alone may be left, and a test whose program was not left
is not run and ends idle. Refused by name: a directory with test files whose name the go
command would refuse too. Every test program is started with
`test-timeout`, a length of time as the go command writes one (`90s`,
`1h30m`; `0` is no limit): one it would not read, or less than nothing, is
refused where the module is read (`invalid-test-timeout`). Where
`test-shards` is more than 1, a package's test is cut into that many actions
at most (`test/<directory>@1ofN`), each running a share of the package's
tests by name and the last everything the others were not told to. Not
served: shards of a package whose tests are one function, as a Ginkgo
suite's are.

What a module ships is its programs, made for each platform its entity
ships for (`spec.frontseat.platforms` in its catalog file): in development and production, an action `package/<program>-<os>-<arch>` for each
program and platform, the go command building that program for that
system (`GOOS`, `GOARCH`), which leaves `_package/<program>-<os>-<arch>`:
an artifact of a release. Without cgo, a program is made for any system
from any worker. A program is packaged for each platform the go command
says it is one on (the module's evaluation for that platform), and for
no other. Not served: `.exe` is not added for Windows; each package
compiles the module anew.

A module's programs say the version they were released at where the
`version` option names the variables that hold it, each
`<package>.<variable>=<what>`, a string variable of a package by its
import path (`main` for a program's own) and what of the release it is
set to: `version`, `tag`, `commit` or `unit`.

```yaml
plugins:
  go:
    version:
      - example.com/greet/internal/build.Version=version
      - main.commit=commit
```

The compile is then versioned (`-ldflags=-X …`), and it alone: the host
fills in what a release planned, and `0.0.0-dev` and nothing for any
other build. The linker sets a variable where its package is linked in
and says nothing where it is not, so one list serves a repository. A
Component's catalog file may set a list of its own, which is then the
whole list for its modules, in place of the repository's. Refused by
name (`invalid-version-variable`): what names no variable of a package,
what is set to nothing a release has, and a variable set twice.

A module is compiled by one action, so `main.<variable>` is set in every
program of the module alike, and each is given what the release plans
for the Component that owns the module: a program of another Component
nested in the module's directory says the module's owner's version.

Pass a literal directory separately from glob patterns. `repo.glob(root,
patterns)` delegates selection to the host snapshot; it also records the scope
for dependency replay. A name such as `pkg[1]` is not a pattern.

## Options

| Option | Kind | Default | Set by | What it does |
|---|---|---|---|---|
| `test-timeout` | string | `10m` | the repository or an entity | How long each action that runs tests may take, a package's tests or one shard of them: every test program is started with it (`-test.timeout`). It is written as the go command writes a length of time, a number and a unit (`90s`, `10m`, `1h30m`); `0` is no limit. |
| `test-shards` | int | `1` | the repository or an entity | Into how many actions a package's tests are cut at most (`test/<directory>@1ofN`); a package with fewer tests has fewer. Less than 1 is refused (`invalid-test-shards`). |
| `tags` | string list | `[]` | the repository or an entity | The build tags a module is linted, compiled and tested with (`-tags`), and by which its programs are found. |
| `version` | string list | `[]` | the repository or an entity | The variables a module's programs say their version by, each `<package>.<variable>=<what>`, where what is `version`, `tag`, `commit` or `unit`, as said above. What names no variable, or is set to nothing a release has, or twice, is refused (`invalid-version-variable`). |

```yaml
# frontseat.yaml
plugins:
  go:
    test-timeout: 2m
    test-shards: 4
    tags: [integration]
    version:
      - main.version=version
```

## Catalog keys

| Key | Read by | What it does |
|---|---|---|
| `spec.frontseat.plugins.go` | the host | A Component's own setting of any option above, for its directory and what is beneath it, in place of the repository's. A list set there is the whole list. |
| `spec.frontseat.platforms` | the plugin | The systems a Component ships for, each `<os>/<arch>`: in development and production each program of its modules is packaged for each (`package/<program>-<os>-<arch>`). Where it says none, nothing is packaged. |
| `spec.frontseat.test` | the host | What the Component's tests are given beyond what the plugin gives them: `inputs` (files, each relative to the catalog file, or from the repository's root written `/…`), `tools` (pinned tools) and `environment` (variables). |

```yaml
# catalog-info.yaml
spec:
  frontseat:
    platforms: [linux/amd64, linux/arm64]
    plugins:
      go:
        test-timeout: 30s
```

## Tests

Its own logic is tested natively, beside each module, and through
`served()` with the testkit (`frontseat-plugin-test`) in
`src/composition_tests.rs`. The built module is held to the real-wasm
conformance harness every plugin is (`build/engine/pluginhost`,
`conformance_test.go`), with the fixtures in `testdata/`; what it builds
on the grid is held by the API specs below.

## Capability evidence

| Capability | API spec |
|---|---|
| Go source, assembly, embeds, literal project names, test fixtures | `specs/build/go_test.go` |
| A test for each package, run again only where a change reached it | `specs/build/tests_test.go` |
| Local dependency inference and handover | `specs/build/requires_test.go` |
| Locked archive/metadata fetch and checksum refusal | `specs/build/dependencies_test.go` |
| Profiles and plugin options | `specs/build/profiles_test.go`, `configuration_test.go` |
| Structured plugin diagnostics through graph and run APIs | `specs/build/diagnostics_test.go` |
| Programs consumed by other actions | `specs/build/programs_test.go` |
| A program for each `package main`, run where the daemon is (`run/<name>`) | `specs/sandbox/runs_test.go` |
| Real client/server module builds and input invalidation | `specs/build/modules_test.go` |
| Confinement and input immutability | `specs/build/safety_test.go` |

Run `mise run check` for native, Wasm conformance, architecture and budget checks.
Run `mise run test` with the local stack for API/grid proofs. Acceptance tests
use standard Go tests with Gomega assertions. Independent build cases run
concurrently with bounded admission; the acceptance harness itself still runs
on the host while its builds execute on the grid.

Every other plugin (apko, Backstage, Buf, Cargo, container, Crossplane,
GitHub, Jest, npm, postgres, release) is held to the same real-wasm conformance harness; each
README says what it serves.
