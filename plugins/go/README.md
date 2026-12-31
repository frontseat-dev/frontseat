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
| `src/plugin.rs` | Composition of the plugin methods; `arrange` writes a `go.work` only for what a module requires by its coordinate alone |
| `modfile/cmd/modfile` | Parses one `go.mod` with Go's `x/mod/modfile` library, preserving source positions |
| `src/manifest.rs` | Applies replacement policy to the provider result and reads archive and metadata entries from `go.sum` |
| `src/inputs.rs` | Named source sets: what the go command is asked of, what a module is linted, compiled and tested from, and what a module that requires it is given |
| `src/listed.rs` | The evaluations of a module (`go list`, offline, for each platform) and the reading of what they printed |
| `src/actions.rs` | Go fetch, metadata, lint, format, compile and test actions, a test for each package that has any, run with a program built apart; the format check's fix; profile choices; the findings `report` reads |
| `src/graph.rs` | The evaluation of what a module is built of, whole (`evaluate/graph/linux-amd64`, and, where the repository has a go.work, `evaluate/graph/<os>-<arch>` for each other worker or release platform, reusing the graph matching `go env GOOS GOARCH` from module discovery: `go list -e -deps -test` under that go.work, given the whole repository where there is one, after what `go env` says of the flags, levels, experiments and FIPS module the actions built apart do not repeat, the go command's version, and each file that says `//go:debug`), declared where the repository pins go 1.21 or later; its reading, and whether the module is built one package at a time or keeps today's actions, and why, by name |
| `src/link.rs` | The programs of an admitted module whose repository has a go.work, built one package at a time: what the go command compiled of every package from outside, laid out (`link-dependencies/<os>-<arch>[-unoptimized]`), each package a program is built of compiled as the go command compiles it (`compile/<dir>@<os>-<arch>[-unoptimized]`, or vet's `compile/<dir>`), and each program linked as it links it, told the `modinfo` it writes: `link/<name>` for the worker (left in `_go/bin/`, what `run/<name>` runs) and `package/<name>-<os>-<arch>` for each platform shipped; the module's `compile` and `go build` packages are then no more. And each package's test program, for the worker, as `go test -c -trimpath` builds it whatever the profile: the package with its tests, its external tests and the test main the graph's evaluation generated (`compile/<dir>@<os>-<arch>-test`, `-xtest`, `-testmain`), linked by `link/<dir>@test`, which `test/<dir>` runs; `compile-tests` is then no more |
| `src/vet.rs` | Vet one package at a time, for an admitted module: what is learnt once of what it imports from outside (`vet-dependencies`), each package's compile for its importers and facts (`compile/<dir>`, `vet-facts/<dir>`, with `@test` for a package with its tests), and the checks, lints `lint/<dir>` and `lint/<dir>@xtest`, each told the `vet.cfg` the go command writes |
| `src/programs.rs` | The name of a package's test program, which programs are offered, and the action that runs each |
| `src/composition_tests.rs` | Native tests through the registered `served()` plugin |
| `src/go_command_tests.rs`, `src/vet_tests.rs` | What is planned, held to the go command by a differential run with hard files: each evaluation run with the go command, and each action given only its inputs |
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
| Analyze | Finds a module, provides/requires coordinates with origins and named inputs; declares its fetches, the standard library compiled once for the repository (`compile/std…`, below), its evaluation of what it is built of, whole, for `linux/amd64` (`src/graph.rs`), given the whole repository, its own listed set and its fetches, each Go file but the module's own tests as far as its imports (`Excerpt`), and its evaluations, `go list -e -find` for each worker's platform (`linux/amd64`, `linux/arm64`) and each declared target platform, each given all of the module but what is nested in it, beneath every directory whose name begins with a dot too (`source_all`), and what is generated into it, its producer run first. It reads no Go file | Absent manifest yields no project; a malformed go.mod or go.sum is refused `invalid-manifest`, and a local replacement that names a missing, excluded or differently named provider is refused at its declaring line; version-qualified replacements, remote replacements and unsupported directives are refused `directive-not-served` (`UNIMPLEMENTED`), each with its path, line and help |
| Plan | Declares what lists and what compiles the packages the module is built with (below), lint (or, for a module the graph admits, a lint of each package, `lint/<dir>`, vetting it apart, `src/vet.rs`), format, compile, the test programs and tests, the packages and the programs to run from what the evaluations printed: what a package embeds is given by name; where a package's tests embed files, a further evaluation (`evaluate/tests/<os>-<arch>`, `go list -e -test`) says which. It keeps what Analyze said the module provides, what it compiles less its tests, and requires, and hands beside it, by name, what its packages embed (`KeepInterface.files`), so a module that requires it is handed those and nothing else of it. | What is printed otherwise than an evaluation writes is refused (`unread-evaluation`); a pattern that matches nothing fails as the go command fails it |
| Arrange | Writes nothing for a module of the repository, which is handed where its directory is (`{root}`). For what a module requires by its coordinate alone, which nothing locks, its go.mod does not replace and no go.work uses, writes a `go.work` replacing each by where it is handed: a generated workspace from `go work edit -json`, with local paths rebased from the module and the original go.work.sum beside it, where it has one; else one of the module alone for the pinned Go | A missing tool pin (`unpinned-tool`) or invalid handover is refused. If Go omits `toolchain` or `godebug` from its JSON (before Go 1.27), Frontseat refuses to generate a workspace that would lose those settings. Builds using the original workspace keep them. |
| Excerpt | Listings use import excerpts for regular Go files and the embedded Go parser for test declarations. Compilation and test execution receive full source. | The differential test compares native listings and generated test programs for full and excerpted source (`src/excerpt_tests.rs`). |
| Report | Reads `go vet`'s `path:line[:col]: message` lines (of a `lint/…` check, its path whole, made relative to the module) and `gofmt -l`'s files into findings | A line that names no file beneath the module is no finding |

The host resolves project requirements. Users never write their own dependency
graph. Each module the `go.sum` locks is fetched by shared actions of its
own, which read nothing of the project and are told the line of the lock
that locks what each fetches: its archive where the lock locks it
(`fetch/<module>@<version>`), told the archive's line alone, and its
`go.mod` (`fetch/<module>@<version>/go.mod`), where the lock locks that,
or in a workspace, whose go command reads the `go.mod` of each module of
its graph. Go fetches each through the proxy and verifies it against that
line. Every `go.mod` is verified against the project's own lock by the go
command that reads it, so a lock without a `go.mod`'s line shares the
archive's fetch with one that has it; built alone, its project is given
no `go.mod` of the module, and its go command refuses it before reading
one, as it does itself. A malformed `go.sum` line is refused where it is. Lint, format,
compile and test run offline. Lint and format are checks: `go vet -json -trimpath` and
`gofmt -l` write nothing and fail on what they find, which `report` turns
into `go/vet` and `go/format` findings with their files and lines; format's
fix, `gofmt -w`, runs only where the checkout is, under `frontseat build
--fix`. A module's inputs stop at a nested module's `go.mod`. The development `compile` action disables optimization and inlining. The
production `compile` action uses Go’s default optimizations. Both trim worker
paths. A module whose programs are built one package at a time
(`src/link.rs`) compiles and links them so too, each program the bytes
`go build -trimpath` makes but its build ID and the name it links it by, and its test programs as `go test -c -trimpath` makes them. Target-platform package actions use the same Go build flags in both
profiles.

What a module is built with is compiled once, apart from the module, by
two actions of a module that has a package.

`list-dependencies` asks the go command, where the module is built: with
the module's source, its tests too, what each fetch left and the modules
of the workspace it is handed, as its checkout builds it (below)
(`go list -e -deps -test`, with the module's tags). It leaves
`~/built-with/`, in the action's home, where no file of a repository is
(beneath the module it would be where a file of the module's may be,
which an action is handed and cannot write over), a module that stands
in for this one: `packages`, the
import path of each package of the standard library and of a fetched
module that the module's packages and their tests are built with, those
reached through a handed module among them, a line each; a `go.mod` that
requires each module one of them is of, at the version the go command
resolved it to there, which a handed module's `go.mod` may raise above
the module's own; and the module's `go.sum`, whole, so any change to
`go.sum` compiles what the module is built with again: which of its
lines the go command asks for is the go command's to know (the `go.mod`
of every module it reads to resolve the others, which for a module
written before Go 1.17 is all that module requires), and one line short
leaves packages out of the cache unseen. It holds no source, no path
and no time, and is sorted, so a change to the source that changes no
package the module is built with leaves the same bytes. Left out are a
package built again for a test, one the go command could not load or
that imports one, one the standard library keeps of another module
(`vendor/…`), and every package of the module, of a module of the
workspace and of a module its `go.mod` replaces with a directory.

The standard library is compiled once for every module of the
repository built alike, by shared builds (`SharedBuild`), which belong
to no module and reach no network: `compile/std`, `compile/std-unoptimized`
in a development build, and `compile/std-<os>-<arch>` for each platform
the module's entity ships for, each with `+<tag>` for each build tag the
module is built with, sorted (`compile/std+netgo`). Each runs `go build
-trimpath std` in the action's home, where no `go.mod` is, with the flags,
tags, system and architecture of the layer it is for, and leaves the go
command's build cache, made alike as a layer's is; each layer starts from
the one compiled as it is. The go command keeps each package of it by
all it was compiled from, which is the same for every module built with
the same flags whatever its `go.mod` says (Go 1.27.3: a cache made so
served modules of `go 1.21` and `go 1.27` with no package compiled
again, and one made with other flags, tags, `GOARM64` or `GOEXPERIMENT`
was compiled again), so a layer given a library made otherwise compiles
it again and never uses it. Analyze declares them; a build runs only
those a layer it needs reads. A tag no action's name may hold, or tags
that would make a name longer than 1024 bytes, leave the library to
each layer to compile. Not held: where a module ships for
the workers' own platform, `compile/std` and `compile/std-<os>-<arch>`
compile the same library under two keys, about 21 s of a worker once for
each toolchain and flags, since the plugin is not told which platform the
workers are (`WORKERS` names the two they may be).

`compile-dependencies` reads `~/built-with/`, the standard library
compiled as it is (above) and what each fetch left, and nothing of the
module or of the workspace. It runs `go build -trimpath`
in the module that stands in, over the packages by name (an internal
package is named as any other) that the go command can load there
(`go list -e`), and leaves the go command's build cache
(`~/.cache/go-build/`). Lint, compile and `compile-tests` are given it,
or, where the module is handed modules of the workspace, the cache
`compile-workspace` makes over it (below), and compile the module, and
what it is handed where they are given this one, and find the rest
compiled.

The dependency action prepares vet facts only for module-wide consumers.
It imports the loadable packages that an external module can import in
a temporary package, using the same build tags as the consumer. Module
lint needs `go vet -json -trimpath`. Module-wide `compile-tests` needs
`go test -c -trimpath`. A module with no tests skips that second command.
When the planner handles lint or test linking per package, it omits the
corresponding command. If neither consumer needs facts, it skips the
temporary package entirely. Package-level vet obtains its facts from
`vet-dependencies`.

The go command keeps facts by how a package was vetted: as
an import, and with vet's flags, which `go test` chooses otherwise than
`go vet`, and otherwise again for the standard library, and which hold
the tags as written (Go 1.27.3, `src/cmd/go/internal/work/exec.go:1349-1411`,
`action.go:874-877`), so each is run as the action it is for runs.
What vet finds is what it finds without it: the facts are those the
action would learn itself. A package (`package/…`) is built for a platform it names, and
that cache is of the platform of the worker that made it, which no
plugin is told: a module has one more for each platform it has a program
to package for, `compile-dependencies-<os>-<arch>`, compiled for that
platform (`GOOS`, `GOARCH`) with a package's flags, from the same list,
and each package of that platform is given it. The go command, building
for another system a package the worker listed, compiles what that
package imports for that system, listed or not, and one that is no
package there, or imports one, is passed by; what the module's own files
import for that system alone is not in the cache, and the package
compiles it. The version a package is told is the linker's, and no part
of what a package is compiled by. A development build has a second,
`compile-dependencies-unoptimized`, made of the same list with the
development compile's flags, which that compile is given: the go command
keeps a compiled package by the flags it was compiled with. A cache made
otherwise than an action would make it costs time and nothing else: the
go command keeps a package by everything it was compiled from, and
compiles what it does not find.

What a module is built with of the other modules of its workspace is
compiled once too, where the module requires one: one its go.mod
replaces with a directory, or one its go.sum does not lock, which the
workspace hands it. `list-dependencies` leaves beside the module that
stands in `~/built-with-workspace`: the import path of each package of a
handed or replaced module that the module's packages and their tests
are built with, a line each, sorted, so an edit that changes no import
leaves the same bytes; a file of its own, so that an import of the
workspace is no change to what `compile-dependencies` reads. Over each
cache compiled from outside, `compile-workspace` (and
`compile-workspace-unoptimized`, `compile-workspace-<os>-<arch>`)
compiles those packages with the same flags, and leaves the cache, the
one it was given with them in it, at the same place: its lint, its
compile, its `compile-tests` and its packages are given that one in its
place, and compile the module alone. It runs where the module is, as
its checkout builds it, as those actions do (the go command
keeps a package of a module of the workspace by the version the module
requires it at, so compiled as a module of its own, it would be found
by none of them), told `GODEBUG=goindex=0`, and the go command it runs
is told it trimmed the cache just now, so that it keeps what it did not
use. It reads what was listed of the workspace, the cache it is given,
the module's `go.mod` and `go.sum`, what each fetch left and the
modules it is handed, and no other file of the module: an edit to the
module is no change to it; an edit to a module of the workspace compiles
it again once for each cache, and every action of the module finds it.
It keeps nothing of what vet learns of those packages: lint and
`compile-tests` vet them themselves, as they do without it, which for
`cli` costs each about a second, where learning it in `compile-workspace`,
before either may start, cost about six. A cache compiled from a module of the
workspace as it was before a change is no wrong cache: the go command
compiles what it does not find, so the action given it compiles the
module that changed, and makes the same program
(`a_cache_of_the_workspace_compiled_before_it_changed_makes_the_same_program`).

Nothing the go command says of a module, or of a package, fails
either, and neither says what a module's own action would say. A go
command that cannot list, or cannot build or vet what was listed (it
ends with 1), is passed by: the list or the cache is then partial or empty, and
lint, compile and `compile-tests` say what is wrong, as they do without
a cache. A cache whose entries are not as the go command is known to
write one, as another release's may be, is left empty, and said. A fetch
that fails fails as an action, and what lists is not run, as the
module's compile is not.

Each fails where its go command ended otherwise: ended from outside (a
worker out of memory), ending with another status, or not there; and
where a tool its shell runs is not there (below). Nothing is kept of an
action that failed, so the next build runs it again; passed by, a list
or a cache of part of the packages would be kept and found for as long
as the module is built with the same, and nothing would say so. In the
build where one fails, the module's lint, compile and `compile-tests`
wait for it and are not run. What ends the go command there ends theirs
as well, which run the same go command over the same packages and the
module's own; a build that would pass but for these two actions is one
in which a worker ended this go command and would not have ended
theirs, and it passes when it is made again. Not held: a go command that
ends with 1 for want of something of the worker's (a disk that is full)
is passed by as any other is, and what it left in part is kept. No line
of either shell is a pipe, of which a shell says only how its last
command ended: xargs runs the go command through a shell of one line
that says which way it ended, whichever xargs it is.

Each is a shell's, since an action is one command and the go command
writes a list to its output and takes packages as arguments
(`plugins/go/src/actions.rs` says each line's reason): `mkdir`, `sort`,
`sed`, `printf`, `rm` and `cp` for the list; `mkdir`, `xargs`, which
hands the go command the packages in as many runs as their names need,
`cp`, `printf` and `sed`, which write the package vetted, `date`, which tells
the go command of `compile-workspace` when it trimmed its cache, and
`find`, `awk` and `rm` to normalize the compilation cache.

Limits and costs, each measured 2026-12-09 with the go command this
repository pins (1.27.3), for linux/amd64:

- **The cache of `cli` is 334 MB in 3,695 files, and takes 26 to 30 s to
  compile**; a development build makes two for each module, a production
  build one. A module built for the first time waits for its list, then
  its cache, then its compile, one after another: about 8 s more on the
  clock than compiling it alone, for less work in all, since its lint
  and its tests' compile find the same packages compiled.
- **One more action for each module, run again whenever a Go file of the
  module or of a module it is handed changes**: the go command reads each
  to say what it imports. For this repository's command line (`cli`,
  697 packages) the list took 2 s on the machine that measured it, and
  leaves 601 packages of 63 modules. A change that changes no import
  costs that list, before the module's compile, and compiles nothing the
  module is built with: what compiles that is the action it was, since
  what it reads is the same bytes.
- **Every package the module's builds are of that is not the
  repository's is in the cache**, for `cli`: 236 of the standard library
  and 381 fetched, of which 601 are listed (the rest are the standard
  library's copies of other modules, built for what imports them), and
  its compile, its lint and its tests' compile, each over a copy of the
  cache, compile 72, 74 and 78 packages of the workspace and none of the
  617 (`frontseat-probes/go-standin-2026-12-09`).
- **Not held: a go.mod that chooses versions by more than what it
  requires.** The module that stands in requires the modules its
  packages are of, each at the version resolved, and holds no `exclude`
  of the module's go.mod: where an exclusion, or a go.mod that is not
  tidy, had the go command resolve a module otherwise than its
  requirements alone do, the go command refuses to build in the module
  that stands in, or builds another version, and each action compiles
  what it does not find. A fetched package that imports a package of
  the repository, which the module that stands in does not hold, and
  whatever imports it, are left out of the cache alone, and compiled by
  each action. Each costs time and nothing else.
- **Not held: flags the environment gives the go command** (`GOFLAGS`
  with `-gcflags` for the packages named): a package named to the go
  command is given them where one it reaches is not, and is compiled
  again by what builds the module.
- **A module's `vendor` directory is not built from**, by any action:
  each runs in the workspace the plugin arranges, where the go command
  takes a module's packages from what was fetched and passes its vendor
  directory by.
- **What vet learns is kept in the cache lint and `compile-tests` are
  given alone**, and costs that cache's action two more go commands
  and the cache more entries. Measured 2026-12-09 on an Apple M-series
  laptop with the go command for darwin/arm64, for `cli`: the action
  took 17.2 s where it took 8.6 s (about 4 s of it the two go commands,
  the rest the shell making 4,308 entries the same where it made
  1,845), and the cache holds 391 MB in 5,562 files where it held 381 MB
  in 2,989. After an edit to `cli`, lint over it took 2.9 s where it
  took 4.5 s, and 20 s of processor time where it took 39 s; the tests'
  compile 4.3 s where it took 6.8 s, and 26 s where it took 48 s, and
  neither vetted any of the 609 packages of the standard library and of
  fetched modules it vetted before. Lint says `-trimpath` as each build
  does, since the go command finds nothing a build made with it
  otherwise (a module that imports `net/http` alone: 186 packages
  compiled for vet without the flag, none with it, and vet printing the
  same).
- **Not held: what makes a package unvettable apart.** A package
  compiled apart that does not compile, and whatever imports it, is
  vetted by lint and `compile-tests` themselves, as they would without
  the cache; one the go command cannot import from the module that
  stands in (a program, which no module imports) makes the whole
  package vetted apart fail to load, and lint and `compile-tests` vet
  everything. Each costs time and nothing else.
- **A module's tests built with the race detector**, where that is
  served, are built with cgo and other flags, find nothing in this cache,
  and need one made so, of the packages the go command names with cgo.

Go records when it compiled each package and when it last trimmed its cache.
Go has no command to export a reproducible compilation cache. The shared
script for the standard library, dependencies and workspace removes
`trim.txt` and checks each index file against the v1 layout in
`cmd/go/internal/cache`. It sets nonzero compilation timestamps to zero,
leaving normalized entries and package archives untouched. The script
checks file contents because a virtual filesystem can report the same
modification time for both staged inputs and newly written files.
If an entry has an unknown format, the action reports it and leaves an
empty cache so consumers can compile from source.

The go command reads that time for a test's result alone
(Go 1.27.3, `src/cmd/go/internal/test/test.go:1979`), of which a build keeps none. The
workers' image holds those and what the list needs as BusyBox's (frontseat-images,
`images/buildbarn-runner/apko.yaml`); nothing in this repository reads
that list, so an image without one is found by the action failing, which
says the tool the shell did not find. Not held: a release of the go
command that writes into its cache something else that differs between
two runs is found by the spec that runs the action under two instances
(`TestWhatAGoModuleIsBuiltWithIsOneCacheWhicheverInstanceCompiledIt`),
and by nothing in the action.

The cache is the same wherever it was compiled. The go command also
keeps in its build cache what it read of each directory of packages (its
module index), by the directory's path and, for its own library, by each
file's time, written in the time zone (`src/cmd/go/internal/modindex/read.go`,
`moduleHash` and `dirHash`): 336 of the 3,695 files of the cache of
`cli`, which would be others wherever the go command or the fetched
modules were at another path or dated otherwise. So
`compile-dependencies` alone is told `GODEBUG=goindex=0`, the go
command's own setting, with which it keeps none, reads each directory
itself and compiles the same; the actions given the cache are told
nothing, and index for themselves
(`what_is_compiled_apart_is_the_same_wherever_the_go_command_and_the_modules_are`).
On the local stack's workers every action that reaches no network runs
at one path (`/slot/build/action/root`), with the go command and the
fetched modules at one place beneath it, each file dated 2000-01-01, so
the index would have been the same there; it is not relied on.

An action given the cache trims its own copy, after it has used it. A
file an action is given is dated 2000-01-01, and the go command removes
from a cache that does not say it was trimmed within a day what it finds
older than five days. It does so as it ends, once everything it builds
is built (`src/cmd/go/internal/work/exec.go:80-88`,
`src/cmd/go/internal/cache/cache.go:375-436`), and each entry it read it
dated anew as it read it (`cache.go:363-372`): a compile, a vet and a
tests' compile, each over a fresh copy of a cache dated so, compiled the
module's own packages and none of the 199 it is built with
(`frontseat-probes/gocache-consumers-2026-12-09`). What it removes is
what it did not use (181 of 745 entries, for a program that imports
`net/http`), from its own copy, which it does not leave: the cache is
given to actions that leave none, and to `compile-workspace`, which
hands it on and so has its go command told, in `trim.txt`, that it
trimmed the cache just now, and removes that file after. That costs each action a look at every file of the
cache and the removal of what it did not use (for `cli`, 3,695 files).
No file of the cache stops it: the go command passes the trim by only
where `trim.txt` says a time within a day before now and an hour after
(`cache.go:391`), which nothing written once says for long, and the
command of every other action given it is the go command's alone, which
writes none before it builds.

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
compiles the module anew, and what it is built with once for each
platform.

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
for the Component that owns the module, with that Component's flavour
last where it says one (`spec.frontseat.release.flavour`): a program of
another Component nested in the module's directory says the module's
owner's version. The linker writes the version as it is given, whatever
the unit's scheme and marker (`109`, `4.2.24.Final`, `33.5.0-jre`).

What Go ships in a release is programs. A module as a library, released
for the go command to fetch, is not served: the go command finds a
module by a tag at the module's own directory, `<directory>/vX.Y.Z`,
with its major version in its path from 2 on, and a unit has one tag,
which names the unit and not a directory. A tag for each module is a
design of its own.

Pass a literal directory separately from glob patterns. `repo.glob(root,
patterns)` delegates selection to the host snapshot; it also records the scope
for dependency replay. A name such as `pkg[1]` is not a pattern.

## Test discovery

`go list -test` reads test signatures and examples to generate the test
program. The embedded provider uses `go/parser` to remove function body
contents and ordinary standalone line comments after the package clause.
It preserves newlines for diagnostics. Adding lines can still cause a
new listing. Files with examples, directives, cgo, parse errors or a
following declaration on the same line stay whole. Changes to imports,
test names and signatures remain visible to Go.

## go generate

Whether a module has a `//go:generate` directive is said by the listing
it has already: each first listing of a module (the graph of a
platform, and the plain listing of one no graph is listed for) runs a
search first, over every Go file beneath the module, a link to one too,
that names each file holding a line that begins `//go:generate` and a
space or a tab, the go command's own test of a line. Such a file is
given to the listing whole, never as an excerpt, so an edit of its body
lists its module again. The plugin never reads a command out of a
directive: the go command alone does, when the action below runs.

A module where one of those files is one `go generate ./...` reaches
(not beneath `testdata`, beneath a package of a `vendor` directory,
beneath a module nested in it, or a file or directory whose name begins
with `_` or `.`) gets one action, `generate`, which
runs `go generate ./...` (with its `tags`) at the module's root, as
`go generate` runs there: every directive, in file order, each seeing
what the one before left. `frontseat build` of what reaches the module
runs it and holds the checkout to it, `frontseat generate` runs it, and
a test never does. It changes files in place (the contract's
`Action.changes`): anything of the module, `**`, less each Go module
nested beneath it (`!<dir>/**`), in which the go command generates
nothing. It is told what the module's compile is told (offline,
`GOPROXY=off`, no cgo, the `go.work` above the module where there is
one), and given what the module's listing is given (what is generated
into it among it) and every file of the module whole, `testdata`
included, what the compile reads beside the module (what was fetched, the workspace's
files and the modules of the workspace it is built with), and every
module the lock locks, so that `go run` or `go tool` of a module the
module requires works as it does in a checkout: through what gathers
them for the module's tests where it has tests, and else each fetch, so
that no build has an action more. A directive may run any
program, so the action is given every tool the repository pins; one
that is not pinned is not there, and the directive fails in the go
command's own words, the build saying it was not run. `go run
pkg@version` fails offline: add a `tool` line to `go.mod`, or pin the
program.

It is planned for every build alike, so that a build and a generate are
one evaluation and one plan, and a test leaves it out. A module with no
directive gets no such action; one with a directive gets nothing else:
its other actions are what they are without it, and a directive the go
command cannot read fails the `generate` action alone, and so the build
that runs it. A file a build constraint always excludes, or
one in a directory the `go.mod` says to `ignore`, still gives a module
the action, which then runs and changes nothing.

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
| A program for each `package main`, run where the daemon is (`run/<name>`) | `cli/internal/cmd/run_test.go` |
| Real CLI and grid module builds and input invalidation | `specs/checkout/modules_test.go` |
| Confinement and input immutability | `specs/build/safety_test.go` |

Run `mise run check` for native, Wasm conformance, architecture and budget checks.
Run `mise run test` with the local stack for API/grid proofs. Acceptance tests
use standard Go tests with Gomega assertions. Independent build cases run
concurrently with bounded admission; the acceptance harness itself still runs
on the host while its builds execute on the grid.

Every other plugin (apko, Backstage, Buf, Cargo, container, Crossplane,
GitHub, Jest, npm, postgres, release) is held to the same real-wasm conformance harness; each
README says what it serves.

## Built as its checkout builds it

For package-level builds, the workspace versions reported by
`go list -m all` must agree with the packages reported by `go list -deps`.
This includes transitive modules and versions raised by a sibling.
The planner checks that each workspace member is present and each
selected external module has its metadata and archive staged.
A versioned replacement from `go.work` must
match the path and version that `go list` selected. The linker records
the original dependency and the replacement with its own checksum.
Directory replacements and unresolved version differences keep the
module on the Go driver's build path.

When a package includes generated Go files, its compiler reads the
files named by Go from the checkout and from the responsible producers.
Vet also receives the files Go listed as ignored. A file excluded by a
build tag therefore adds no producer dependency to the compile on its own.

For packages compiled directly, Go produces an export file (`.x`) and
a linker object (`.a`) in one invocation. Each compile reads its direct
imports' export files. Vet reads these files and the corresponding facts.
The linker consumes the objects. Imports built by the Go driver keep
their combined archives. Each link selects the individual standard and
module archives reachable through the imports reported by `go list`.
The same traversal collects Go build information. It includes the runtime
even for a program without imports, as Go's linker requires.

When Go lists a helper again for a package's tests (`ForTest`), that
copy has its own archive and vet facts. For example, `compile/helper@for/lib`
imports the version of `lib` built with its internal tests. A copy for
the module root uses `compile/helper@for`. The linker reuses the archive
when the worker and vet platforms match.

A module is built as the go command of its checkout builds it. Where its
repository has a go.work above it, within the repository, the module's
actions are given that go.work, its go.work.sum and the go.mod and go.sum
of each main module the go command names, and the go command builds it
there; where it has none, the go command builds it alone, in module
mode. Nothing above the repository is followed. Each module of the
repository the go command builds it with (a main module of the go.work,
or one replaced by a directory) is handed where its directory is
(`{root}`), so that a go.mod's `replace` and a go.work's `use` lead
where they lead in a checkout: the evaluation `evaluate/modules` asks
the go command for the graph of modules (`go list -m all`), in a
workspace or where the go.mod replaces a module by a directory.
It receives `go.mod`, `go.sum`, `go.work`, `go.work.sum` and
`vendor/modules.txt` across the repository. For downloaded modules it
receives only metadata (`.mod` and `.info` files). The separate package
graph evaluation receives the repository with Go excerpts. So do a
module's own listings for Go versions before 1.17, whose go command
reads every go.mod of its graph first, and a module
that requires one of those only through another is required, by its
Plan, at the line that replaces it.

What is fetched: built alone, what the module's go.sum locks; in a
workspace, what the go.work.sum and every go.sum of the repository lock.
In a workspace each action of a module is given what the go command
reads (`src/work.rs`, `narrowed`): the go.mod of each module of the graph
(`go mod graph`), through one action of the module that gathers them
(`gather-modules`); and the archive of each module that is a prefix of a
path its packages are or import, of every platform's graph, which is the
module that provides the package and each other the go command downloads
to see whether it holds it. Held to the go command by
`what_an_action_is_given_of_the_module_cache_is_what_the_go_command_reads`.
A test is given every go.mod and archive locked, narrowed by nothing: it
may run the go command over its module or the workspace, which reads
modules none of its packages imports
(`a_test_is_given_every_go_mod_and_archive_its_workspace_locks`). It is
given them through one action of its module that gathers them all
(`gather-modules/whole`), in a workspace or built alone, so what a test
waits for does not grow with the lock, and a build's plan grows with it
once for a module and not once for each of its tests
(`what_a_test_waits_for_of_the_fetches_does_not_grow_with_the_lock`). A module the go
command needs that nothing locks fails the action, and lint names it and
the `go mod download` that records its sum. A module the go command builds
from a vendor directory by default (its own, built alone, `go mod
vendor`; the one beside its go.work, `go work vendor`; for a go 1.14
and on, as `src/work.rs` ports the go command's rule) is given that
directory whole and fetches nothing, and nothing of what it is built
with is compiled apart. GOFLAGS holding `-mod=` or
`-modfile=` are refused `goflags-not-served`; and a module that requires one
of the repository by its coordinate alone while building with another its
go.mod does not require is refused `requirement-not-served`. Every action
finds its go.work as the go command does, and none the environment
names (`GOWORK` is set empty, so a repository whose environment sets it
is refused by name where the action runs).

