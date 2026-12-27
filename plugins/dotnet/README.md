# .NET plugin

Builds and tests .NET projects with the .NET SDK, planned from what MSBuild
says each project is made of. The Rust plugin reads nothing of MSBuild's
rules itself: what a project imports, what its wildcards and conditions
take, what it references and where it writes are said by MSBuild, in two
evaluations on the grid (the contract's action kind `Evaluate`), and the
project is planned from what they left (`Plan`). `project.rs` reads what the
plugin must know before any tool has run (the MSBuild SDKs a project file
names, global.json, NuGet's configuration files); `plan.rs` reads what the
evaluations left; `actions.rs` declares the actions; `plugin.rs` implements
discovery. The common real-Wasm conformance harness uses independent
fixtures under `testdata/`.

## What it builds

A directory that holds a C# or F# project file (`*.csproj`, `*.fsproj`) is a
project of kind `dotnet-project`, named as the file is without its
extension. Every action runs the .NET SDK the repository pins in mise
(`dotnet`), which the repository must pin; a directory of two project files
is refused by name.

A project is planned in three rounds, the first two of them evaluations:

1. **Analyze** declares
   - `fetch/sdk`, where the project names an MSBuild SDK that NuGet serves
     (`Sdk="MSTest.Sdk/4.5.3"`, an `<Sdk>` or an `Import` of one with a
     version, or one global.json's `msbuild-sdks` gives a version), it or a
     project it references by a literal path: `dotnet package download
     <name>@<version>…` into the project's packages folder of SDKs, a
     fetch, reading the NuGet configuration files beside and above the
     project;
   - `evaluate/restore`, an evaluation: `dotnet msbuild <project>
     -t:GenerateRestoreGraphFile`, which writes the restore graph NuGet
     would restore, every project the project references among it, each
     with where its lock is, its NuGet configuration and what it downloads
     whole, without restoring. It is given the whole repository and the
     SDKs fetched, and is kept by what MSBuild was seen to read.
2. **Plan**, given the restore graph, declares
   - `fetch/nuget/<scope>/<id>@<version>` for packages shared across
     projects using one worker feed. Each action runs `dotnet package
     download` for one exact pin and leaves its extracted directory.
     The scope identifies the SDK selection file. The action key includes
     its contents and the NuGet lock content hash. Each project receives
     only its restore graph's packages. NuGet verifies the pins again
     during the offline locked restore.
   - `fetch/packages` for any remaining downloads. An SDK can request
     an extra runtime pack through `PackageDownload`. Only that pack
     needs a project fetch when the locked packages can be shared.
     Graphs requiring repository configuration, local or multiple feeds,
     or locks without usable content hashes keep their packages together
     in this action. It runs `dotnet package download` for the remaining
     exact package and SDK versions, downloading them into the
     project's packages folder, reading those locks and the NuGet
     configuration the graph names. What it brings follows from them
     alone. When a package or SDK version includes a prerelease label,
     its download command includes `--prerelease` so NuGet accepts the
     exact pin. Every requested version stays explicit.
     A project of the graph that has packages and no
     `packages.lock.json` is refused by name (`no-lock`), with how to write
     one: set `RestorePackagesWithLockFile` to `true` and restore once;
   - `fetch/audit` for a strict NuGet policy. Each additional strict
     project in the graph gets a separate check (`fetch/audit/1`, etc.).
     A build runs these checks before compilation, including on a cache
     hit for the packages or compiled output. Planning stays offline
     after package retrieval. See [Strict NuGet audits](#strict-nuget-audits).
   - `evaluate/build`, an evaluation: `dotnet msbuild <project> -restore
     -t:GetTargetPath;ComputeRunArguments -getProperty:… -getItem:…
     -getResultOutputFile:…`,
     which restores the project offline from what was fetched, held to
     its lock, and then says what MSBuild makes of it restored: its output
     (`TargetDir`, `TargetPath`) and intermediates, whether it tests
     (`IsTestProject`, or `IsTestingPlatformApplication`, which a package's
     or an SDK's props set), and what it compiles and references.
3. **Plan**, given both, declares what the project builds:
   - `compile`: `dotnet build <project> -c Debug` (`Release` for the
     production profile), which restores offline first and builds the
     project and each project it references, as `dotnet build` does; it
     leaves the project's output and intermediates;
   - `test`, for a test project. VSTest uses `dotnet test <project> --no-build`
     so project-specific filters, adapters and settings apply. On standard
     workers the test restores offline into a separate intermediate
     directory. This regenerates NuGet imports for the current worker
     without overwriting the compile outputs.
     Where the nearest global.json chooses
     Microsoft.Testing.Platform (`"test": {"runner":
     "Microsoft.Testing.Platform"}`), the test project is a program of its
     own, which that `dotnet test` runs as the project says (`RunCommand`,
     `RunArguments`, in `RunWorkingDirectory`), adding a pipe it reports
     back by, beneath /tmp, where an action may not write: so the program
     is run as that, from what the compile left, and passes or fails by its
     own exit code, and by the TRX report it writes once its session ends,
     which it must leave (`dotnet test` fails a session that never ended).

   It says the whole of what the project provides, its project file
   (`msbuild:<path>`, so that two projects of one package id are two), and
   requires: each project of its restore graph, at the
   line of the project file that references it, and each package its lock
   pins, from outside, at its version and the lock's line.

Standard REAPI workers may choose a new directory for each action. The
plugin uses the restore graph and MSBuild's `MSBuildProjectFullPath` to
locate the project in each evaluation. Each worker resolves NuGet's
absolute package paths and the test launcher's paths when it starts
the command. No project-specific path settings are required.

MSBuild gets the whole repository so it can evaluate conditional imports
and wildcards. On a standard worker, changing an unread file in this
input can invalidate the action. Repeating the same request reuses the
cached result. A worker with input observation can also reuse results
across changes to files the action never accessed.

After the fetches, restores run offline with `RestoreLockedMode` enabled
and `RestoreForceEvaluate` disabled. A package whose content differs from
its lock fails the restore (NU1403). MSBuild reports evaluation failures
through its file logger on standard error.

MSBuild decides whether to write a native launcher (apphost), as required
for self-contained executables. The SDK maps memory through `shm_open`
on the worker's private `/dev/shm` mount. For Microsoft.Testing.Platform,
the plugin passes MSBuild's evaluated `NetCoreRoot` as `DOTNET_ROOT` so
the launcher can find the runtime installed with the pinned SDK.

What the plugin keeps beneath a project is in `.frontseat-dotnet/` (its
packages folders, its restore graph) and `.frontseat-dotnet.evaluation.json`,
which MSBuild's default items leave out, as they leave out every directory
whose name begins with a dot; the build's evaluation writes its file into
the project's own directory, as MSBuild writes what it was asked only into a
directory that is there.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  dotnet: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.

## Refused by name

- `unpinned-tool`: the repository pins no `dotnet`.
- `several-projects-not-served`: a directory holds more than one project
  file.
- `invalid-manifest`: a project file that is not MSBuild's XML, or names an
  SDK by what is no NuGet package's name and version.
- `no-lock`: a project of the restore graph has packages and no lock, or the
  project has none and a project it references has packages. A project
  whose graph has no package needs none.
- `ranged-download-not-served`: MSBuild downloads a package whole at a range
  of versions.
- `local-source-outside-the-repository-not-served`: a NuGet folder source
  outside the repository.
- `output-outside-the-project-not-served`: MSBuild writes the project's
  output or intermediates outside its directory (`UseArtifactsOutput`, an
  `OutDir` above it).
- `outside-the-repository-not-served`: the project compiles or references a
  file outside its repository, or MSBuild names one in its restore graph.
- `audit-not-served` for a strict project outside the supported
  [NuGet audit settings](#strict-nuget-audits).
- `vstest-project-under-testing-platform`: a test project of VSTest where
  global.json chooses Microsoft.Testing.Platform.
- `unrunnable-test-application`: a test of Microsoft.Testing.Platform whose
  RunCommand is none or a .dll.
- `launch-settings-not-served`: a test of Microsoft.Testing.Platform with a
  launch profile (`Properties/launchSettings.json`, `<project>.run.json`).
- `testing-platform-without-trx-report-not-served`: a test of
  Microsoft.Testing.Platform with no TRX report
  (Microsoft.Testing.Extensions.TrxReport).

## Licence of what a repository locks

The .NET SDK, MSBuild, Roslyn and NuGet are MIT-licensed, and so are
MSTest, Microsoft.Testing.Platform and its TRX report. `MSTest.Sdk` adds
`Microsoft.Testing.Extensions.CodeCoverage` to a test project by default,
which is under Microsoft's proprietary licence ("MICROSOFT SOFTWARE LICENSE
TERMS, MICROSOFT .NET LIBRARY"). The plugin neither ships nor refuses it: a
repository that locks it uses it under that licence.

## Not built yet

- An MSBuild SDK named by a project referenced through a property is not
  fetched (MSB4236).
- A format check. `dotnet format` cannot run on the grid's workers: on a
  project it loads it in a process of its own, which it reaches by a pipe
  beneath /tmp, where an action may not write; on a folder it lists every
  directory above it for `.editorconfig`, `/` among them, which the
  worker's sandbox lets no action list.
- `dotnet publish` and publishing to a feed;
  the artifacts layout; a project with
  packages and no lock where every version is exact; handing a referenced
  project's build to the project that references it (each compile builds
  what it references itself).
- Project-specific `fetch/packages` actions can still retrieve overlapping
  packages when NuGet configurations or download requirements differ.

## Prior art

Nx's `@nx/dotnet` evaluates each project with MSBuild's own API and plans
`dotnet build` and `dotnet test` from what MSBuild said, never from a guess;
here MSBuild is asked by its command line on the grid, and an evaluation is
kept by what it read. rules_dotnet downloads each package a lock pins
(Paket's) by itself; here NuGet's own lock, and `dotnet package download`.
The frontseat archive's .NET plugin chose Microsoft.Testing.Platform by the
nearest global.json, restored offline with `RestoreLockedMode` from a store
of the packages each lock pins, and kept the SDK quiet by its environment;
here its own MSBuild evaluator is replaced by MSBuild's.

## Release artifacts

Production runs `dotnet pack` offline for a non-test project where MSBuild reports `IsPackable` for every target framework. One pack covers all frameworks. Frontseat passes the release version as `Version` and `PackageVersion`. For a graph with project references, an MSBuild import sets those properties separately for each manifest. A referenced library held at its previous release keeps that version in the consumer’s NuGet dependencies. References outside the plan keep their declared versions. Packing with references overrides the MSBuild hooks `CustomBeforeMicrosoftCommonTargets` and `CustomBeforeMicrosoftCommonCrossTargetingTargets`. Projects that rely on custom imports at those hooks need a custom package action. The package action writes files locally without pushing to a feed.

## Strict NuGet audits

Frontseat omits the package audit when the entire evaluated restore
graph has no package dependencies, locked packages or explicit package
downloads. The NuGet format 1 graph must identify the requested root,
include matching framework tables and resolve every project reference.
Packages supplied by a local feed still count. An incomplete graph
does not qualify. This leaves the project's warning policy unchanged.

When a project makes an enabled NuGet audit warning an error, the
plugin runs `dotnet restore` on a generated project with exact versions
from that project's lock. It reads the shared packages or the project's
`fetch/packages` folder. Repository project files, targets and NuGet settings
are absent from this check. The generated project includes the ASP.NET
Core shared framework when the evaluated project uses it.

Configure the worker's NuGet mirror as its single explicit audit source
and as a package source. The local stack accepts `--nuget-source`.
The check reads the worker's machine configuration and requires NuGet
to report one audited project. A missing or mismatched source, NU1900,
NU1905 or an advisory at a severity the project treats as an error
blocks compilation. NuGet writes the audited count as the required
output. Each check runs fresh, even when the package folder is cached.
The mirror controls how recently it refreshed advisory data.

Supported strict projects have one `net10.0` lock target with packages,
audit mode `all`, no advisory suppressions and a single shared package
folder for the graph. A runtime target such as `net10.0/win-x86`
can repeat packages at versions already covered by `net10.0`. An additional
runtime package, a different version, another framework or separate feeds
requiring multiple folders cause the planner to refuse the strict audit.
Warning-only policies do not schedule this additional check.
