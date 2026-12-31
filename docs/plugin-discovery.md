# Where plugin inputs come from

A plugin first finds enough of a project to run its tool. It can then
ask the installed tool for a plan, keep the answer as a build result,
and use that answer to declare actions. A narrow discovery action can
produce a compile action that needs the whole repository.

Use the [SDK discovery guide](../sdk/plugin/README.md#infer-inputs-with-the-native-tool)
when adding a plugin. The table records what the current plugins still
read directly. Some reads enforce fetch policy or establish ownership
before a tool can run. Others are heuristics worth revisiting.

| Plugin | Tool or source of truth | What Frontseat still reads and why |
| --- | --- | --- |
| angular | Angular DevKit resolves targets and default configurations | Package and workspace markers for discovery. Asset warnings inspect scripts and catalog YAML without running copy scripts. |
| apko | apko builds the image | Image configuration and lock entries identify architectures, keys and fetch inputs. |
| backstage | Backstage catalog and package conventions | Catalog documents, roles and scripts identify entities and actions. A Yarn resolution check guards SWC compatibility. |
| buf | Buf generates and checks schemas | Workspace and generator templates identify inputs and claimed output regions before generation. |
| cargo | Cargo metadata resolves packages and dependencies | Workspace manifests, configuration and lock checksums scope offline builds and fetches. |
| container | Service declaration | The declaration identifies the service to start. |
| crossplane | Crossplane validates resources | Project metadata and YAML resources identify packages and inputs. |
| dotnet | MSBuild evaluates projects and NuGet restores dependencies | Project and import locations, SDK selection, restore configuration and lock files prepare evaluation. The .NET plugin uses JSONC for its own configuration. |
| esbuild | esbuild bundles declared entries | Package metadata identifies the package. Arbitrary build scripts can choose entry points dynamically. |
| gib | Jib builds the image | YAML and substitutions identify base images and layer inputs before the image pull. |
| github | Host release metadata | The repository configuration enables publishing. |
| go | The bundled `x/mod/modfile` provider reports module paths, requirements, replacements and origin lines. `go work edit -json` reports workspace membership, replacements, Go version, toolchain and debug settings. Go lists packages, modules, environment and dependencies | The plugin reads checksum files to scope fetches before Go resolves the graph. Arrange preserves comments and quoting when relocating go.work paths, which the JSON omits. Import excerpts reduce evaluation inputs. Source directives identify generation. |
| helm | Helm checks charts | Chart metadata, dependency locks, subcharts and values identify inputs and fetches. |
| jest | Jest runs tests and reports JSON | Package and configuration markers locate the suite. |
| maven | Maven evaluates the reactor and reports tests | POMs, parents, Maven settings and Tycho files establish bootstrap inputs. |
| npm | npm resolves the virtual tree and installs it | Package and lock metadata identify the installation and its cache inputs. |
| openapi | The provider hands documents to consumers | Catalog entries, references and JSON pointers identify the document closure before a consumer runs. |
| openapi-generator | OpenAPI Generator writes sources | Templates, ignore rules and tool configuration establish ownership before generation. |
| playwright | Playwright lists nested suites and Node reports files accessed during discovery | Package and configuration markers locate suites. Runtime-only reads can escape discovery. |
| pnpm | pnpm installs and validates its lock | Importers, links, patches and tarballs scope installation and fetches. Workspace settings and manifests identify members. |
| postgres | Service declaration | The declaration identifies the database service. |
| pytest | uv reports what sync would install. pytest discovers tests and reports JUnit XML. | Workspace and lock entries identify candidates and local distributions. |
| release | Git supplies history and tags | Release policy interprets commit messages and versions. |
| storybook | Storybook builds the site | Package, hidden configuration and Angular markers locate the build. |
| tsdown | tsdown resolves the bundle configuration | Package metadata and configuration markers locate the tool. |
| typescript | TypeScript resolves projects and compiler configuration. DevKit identifies Angular targets. | Package and configuration markers locate candidate projects. |
| uv | uv sync resolves the installation | Workspace manifests, settings and lock sources identify members, local distributions and fetch inputs. |
| vite | Vite resolves the build configuration | Package and Vite or Vitest markers locate the project. |
| yarn | Yarn installs and validates its lock | Workspace definitions, Yarn settings and lock entries scope members and fetches. |

## Limits

The SDK decodes catalog YAML with a YAML library. The pnpm and Yarn
lock readers stream selected fields from the layouts those tools emit.
They do not implement general YAML. A new lock layout needs fixtures
from the package manager.

Discovery cannot predict every file a test will open. For example,
pytest's `testpaths` controls collection. A test can still open a fixture
outside those directories. The [Compose grid](../grid/buildbarn/README.md)
does not observe file reads, so a change to an unrelated file in a
whole-repository input can invalidate the test there.

Outside plugins, Frontseat reads its own configuration, ignore rules,
catalogs, tool pins and release policy. The host also decodes plugin
messages, snapshots, cache records, Git data and execution results.
These are separate from inferring a tool's project model.

## Repository-wide inputs

On standard REAPI, changing any selected file can change an action's
cache key. Check both repository inputs and project globs such as `**`
when the project is at the repository root. An excerpt keeps the path
and substitutes the bytes the plugin supplies. Adding or deleting a path
can still invalidate the action.

Use `placeholders` for paths that discovery needs only by name. The
engine stages empty, non-executable files before dispatch to either
executor. It skips the content read in this staging step. An overlapping
selection that needs the whole file wins, followed by an excerpt, then a
placeholder. The compile action still takes the contents of the files its
tool selects. Dynamic scripts that can open arbitrary files need full
inputs unless more precise dependencies can be established.

| Action | What it receives and why |
| --- | --- |
| Go module discovery | Module and workspace manifests, sums and vendor indexes across the repository. Local replacements can lead to other modules. |
| Go package discovery | Listings keep import excerpts, test declarations and line breaks from the embedded Go parser (whole files for examples, directives or parse errors), Go module and workspace metadata, vendor indexes and files whose headers can carry build constraints. Other matching paths are placeholders. Go identifies embedded files for compilation. |
| Cargo metadata | Workspace membership and implicit targets depend on paths. Cargo receives manifests, configuration (including TOML includes), lockfiles and tool settings in full. Other matching paths are placeholders. |
| Cargo in-place builds | Build scripts and macros such as `include_str!` can read outside the package. |
| pytest discovery | Lock, project manifests, local distributions and settings up to the repository root. Explicit uv workspaces also get their tree so uv detects directories missing a manifest. |
| pytest execution | Tests and fixtures can open files outside collection paths. |
| Angular, Playwright, Storybook, TypeScript, tsdown and Vite | The shared JavaScript evaluation and build helpers in `sdk/plugin/src/javascript.rs` include the repository for executable configuration, imports and assets outside the package. This includes TypeScript's configuration query through `path_evaluation`. |
| Maven | Reactor evaluation and lifecycle goals can read parent projects, profiles, resources and plugin inputs. |
| .NET | Restore and build evaluations, packing and build actions support MSBuild imports, conditions, globs and custom targets. |
| Buf | Templates outside a known workspace and custom generators may use external project paths. Known generators in a workspace use scoped inputs. |
| Frontseat's own tests | Only the architecture and checkout suites declare `/**` in `specs/catalog-info.yaml`. They inspect repository structure and reproduce the checkout for self-builds respectively. |

Project-wide patterns can also cover most of a checkout. Examples include
Helm charts, Go module listings and generators, Cargo packages, uv wheel
builds, Backstage packages and the shared JavaScript source set. The
scope follows the project root and each plugin's exclusions.

Before narrowing an executable action, compare its native tool's answer
with a full checkout. Include a newly added file that changes discovery,
a missing file and an edit outside the project. A list of files read on
a previous run alone cannot detect new glob matches.

## Source comparisons

| Source revision | File | Practice applied here |
| --- | --- | --- |
| Go 1.27.4 | src/go/build/build.go, matchFile and fileListForExt | Preserve build constraints in the source headers Go inspects during listing. |
| Cargo 25a58ceed4 | src/context/mod.rs, include_paths | Keep possible TOML includes available for native configuration resolution. |
| Go 1.27.4 | src/cmd/go/internal/modload/list.go and modcmd/graph.go | Separate module graph discovery from package imports. |
| Cargo 25a58ceed4 | src/workspace/workspace.rs and src/workspace/parser/targets.rs | Preserve workspace glob matches and implicit target paths. |
| cargo-chef dd01a86e74 | src/skeleton/mod.rs | Use placeholder files to preserve the project layout. |
| uv 9440111cba | crates/uv-workspace/src/workspace.rs | Keep directories visible for uv to validate workspace members. |
| Bazel 94776af184 | src/main/java/com/google/devtools/build/lib/bazel/bzlmod/BazelLockFileFunction.java | Read lock state as an input to resolution. |
| Buck2 903bfd7 | prelude/js/js_library.bzl | Group source inputs separately from dependencies. |
| Pants 511d4a7de5 | src/python/pants/backend/javascript/dependency_inference/rules.py | Infer dependencies using package context. |
| Please 1419d4aa | src/core/build_target.go | Keep target inputs explicit in the graph. |
| Nx 995f5ba0f9 | packages/nx/src/plugins/js/lock-file/pnpm-parser.ts | Share package manager lock interpretation. |
| moon 97113e0783 | crates/project-builder/src/project_builder.rs | Resolve project relationships during construction. |
| bob b7a57f2 | bob/build.go | Represent task dependencies before execution. |
| rules_go f9689452 | go/private/rules/library.bzl | Distinguish sources from library dependencies. |
| rules_rust d46392a | crate_universe/src/lockfile.rs | Use locked resolution as an input. |
| rules_js 272208f | npm/private/npm_translate_lock_state.bzl | Load pnpm lock state before installation. |
| angular-cli f1ac88214d | packages/angular_devkit/architect/node/node-modules-architect-host.ts | Ask the installed host for target options. |
| uv 9440111cb | crates/uv-lock/src/lock/mod.rs | Use one interpretation of local source variants. |
| NuGet.Client 5621ae8204 | src/NuGet.Core/NuGet.Configuration/Utility/SettingsUtility.cs | Resolve absolute paths for both global and fallback package folders. |
| MSBuild ee0352192e | src/Build/Evaluation/Evaluator.cs | Use the built-in project full path to locate each evaluation. |
| rules_dotnet 85816dffcf | dotnet/private/launcher.sh.tpl | Resolve the runtime directory when starting the launcher. |

## Local staging and archive reuse

Frontseat bounds concurrent input staging by the available Go parallelism.
On macOS with clone support, staging shares cached reads and gives actions
private file clones. Locked JavaScript archives go directly into the CAS.

| Source | Location | Relevant behavior |
|---|---|---|
| Bazel 94776af184 | src/main/java/com/google/devtools/build/lib/actions/LocalHostComputeResources.java | Reads the available processor count. |
| Buck2 903bfd7 | app/buck2_execute/src/execute/blocking.rs | Bounds blocking I/O with a semaphore. |
| Pants 511d4a7de5 | src/python/pants/option/bootstrap_options.py | Uses CPU count for process parallelism. |
| Please 1419d4aa | src/core/config.go | Allows two threads beyond CPU count. |
| Nx 995f5ba0f9 | packages/angular-rspack/src/lib/utils/max-workers.ts | Caps workers for this executor at four. |
| moon 97113e0783 | crates/action-pipeline/src/action_pipeline.rs | Sizes parallel work by CPU count. |
| bob b7a57f2 | bob/bob.go | Uses Go's CPU count. |
| rules_js 272208f | npm/private/npm_import.bzl | Delegates locked downloads to the build tool. |
| Buildbarn 1ff820109851 | hardlinking_file_fetcher.go | Reuses fetched files while staging inputs. |
| actiond 5a0335c | ARCHITECTURE.md, Input Filesystem | On macOS a Linux guest owns the cache. Its actiondfs kernel filesystem resolves inputs on demand from the CAS. |

## Reusing input lookups

During a build, the snapshot remembers a confirmed missing path. This covers
optional inputs of any plugin. A later snapshot checks the path again, even
when the file listing is identical. An empty directory in that place matters
because a file read would now fail. After a write the run checks ordinary
missing paths again. Hidden paths retain their existing snapshot rules.

An action definition can reuse a settled digest already read in this snapshot
whether it names the file from the project or repository directory. Execution
still validates live inputs. The lookup does not grant access to other files.

| Source | Implementation | Lesson for Frontseat |
| --- | --- | --- |
| Bazel 94776af184 | src/main/java/com/google/devtools/build/lib/vfs/DigestUtils.java caches digests using path fragments and file status | Keep the metadata checks. |
| Buck2 903bfd7 | app/buck2_common/src/file_ops/metadata.rs represents paths and tracked content digests | Keep file identity separate from content. |
| Pants 511d4a7de5 | src/rust/fs/src/lib.rs exposes directory digests and digest tries | Preserve directory dependencies. |
| Please 1419d4aa | src/fs/hash.go normalizes paths before consulting its memo | Resolve both spellings to one repository entry. |
| Nx 995f5ba0f9 | packages/nx/src/hasher/file-hasher.ts delegates file hashing to native code | Keep hashing in the shared engine. |
| moon 97113e0783 | crates/cache/src/hash_engine.rs stores hash manifests separately from outputs | Keep observations separate from artifacts. |
| bob b7a57f2 | pkg/filehash/hash.go opens the file and hashes its bytes | Read bytes when the snapshot lacks reliable evidence. |

For package inputs, rules_go f9689452 computes root-relative paths in
go/private/actions/compilepkg.bzl and Buck2 infers a package root from
artifacts in prelude/go/compile.bzl. Pants uses digests in
src/python/pants/backend/go/util_rules/build_pkg.py and rules_rust d46392a
collects transitive inputs in rust/private/rustc.bzl. Keep the tool's
package paths intact while resolving their content in the shared snapshot.

With test plugins prepared, measure daemon overhead with a simulated executor.

```sh
go test -run '^$' -bench 'BenchmarkAThousandModules(Unchanged|OneFileChanged)$' -benchmem -count=3 ./build/daemon/service
```

The macOS experiment mounts a private volume. Each iteration lists a fresh
directory, probes a missing name and reads 64 small files. Setup, teardown
and validation of the observation record are outside the timer. The measured
cost includes filesystem transport. It excludes input staging and compiler work.

```sh
go test -tags frontseat_observation -run TestMountScans -bench BenchmarkActionFileReads -benchtime=20x -count=3 ./build/grid/embedded
```

### Reusing directory listings

The snapshot records the directories its first walk entered. Skipping a hidden
directory marks its ancestors incomplete. A pattern asking for hidden files
can reuse a complete directory. The request remains in the snapshot so the
next build and watch can discover hidden files added later. In an incomplete
directory the extra listing contributes just the hidden paths. A write to
the repository invalidates cached extra listings, including walks still in
progress, because a link can point at a file changed elsewhere.

| Source | Implementation | Application |
| --- | --- | --- |
| Bazel 94776af184 | src/main/java/com/google/devtools/build/lib/skyframe/DirectoryListingStateFunction.java uses the syscall cache for eligible directory reads | Use the first scan across requests. |
| Please 1419d4aa | src/fs/glob.go stores completed walks by root in Globber.walkedDirs | Share the walk across patterns. |
| Buck2 903bfd7 | app/buck2_common/src/file_ops/dice.rs includes CheckIgnores in ReadDirKey | Check whether the first scan covers the requested visibility. |
| [Blaze 3ed4580](https://github.com/indexable-inc/blaze/blob/3ed4580eaf6df7d6ed1c618abfd6cf348feeee1f/crates/blaze-cli/src/build/walk_cache.rs#L674-L698) | record_verified_any separates verified compiler entries by whether workspace edits can affect them | Reuse only with evidence of coverage. Compiler entries and directory listings have different dependencies. |
| Pants 511d4a7de5 | src/rust/engine/src/nodes/scandir.rs returns a shared DirectoryListing from a graph node | Preserve the dependency on the listing even when satisfied in memory. |
| Nx 995f5ba0f9 | packages/nx/src/native/workspace/workspace_files.rs groups provided file data by project | Use the shared file inventory for project selection. |
| moon 97113e0783 | crates/file-group/src/file_group.rs walks globs with options | Respect pattern scope. |
| bob b7a57f2 | bobtask/target/resolve.go walks target paths with filepath.WalkDir | Keep a real walk for uncovered paths. |
