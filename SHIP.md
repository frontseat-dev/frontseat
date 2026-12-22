# One way to ship

Design proposal for the release-preparation worktrees. The public API, plugin
ABI, cache trust rules and mojo-io pin are unchanged.

## Caller

A caller chooses entities and can review a plan. One operation starts shipping
the whole selection, including a selection containing Go, Rust, Maven and .NET together.

    frontseat ship system:shop
    frontseat ship plan system:shop
    frontseat ship system:shop --plan <etag>

The first command obtains the plan itself. The last uses the reviewed plan.
Both use the same SDK Release call and ReleaseService.CreateRelease RPC with
entities and a required plan etag. Keep stale-plan refusal before side effects.
Return one release ID. Preview, status, cancellation and waiting remain
operations on plans and releases. No caller selects a mapper, a stamping
method, a lifecycle phase or a deployment sequence.

## Inside the daemon

1. Resolve the selected units and the versions of the units they require.
   Bind the reviewed inputs to one production build. Keep source untouched.
2. Give each action the release values it consumes. Include those values in
   its identity before lookup. Keep the current fresh-execution rule for
   moving units' versioned and Package actions. Reconsider trust separately.
3. Collect final files by owning entity, name, digest and size using Package.
   Fail preparation before tagging if the plugin cannot produce consistent
   files. An artifact changed by signing is a different artifact.
4. Tag and push, then run Publish from the daemon with its allowed credentials.
   A publisher must deliver the recorded bytes. A Maven execution that may
   still change them cannot be treated as a file upload. Keep such flows
   unsupported until their final bytes can be established before tagging.

## Plugin boundary

| Decision | Owner |
| --- | --- |
| Which units move, version, tag and source commit | Frontseat planning and release strategies |
| Action dependencies, lookup and execution | Frontseat engine |
| Which project paths consume which planned versions | Ecosystem plugin, using project ownership |
| Effective POM, interpolation, lifecycle state and replay | Maven through mojo-io |
| Linking Go version variables | Go plugin and linker |
| Destination and tool invocation | Publisher declared by the plugin |

Use the existing versioned, Package and Publish declarations first. A Go link
may consume only its owner's version and commit. A Maven invocation may need
the version of a parent, a BOM and a sibling. A versioned action can use
`{frontseat.version:go:example.com/greet}` for the release version of
the provider selected by the workspace graph. A provider can live in a
different repository. A reference to a missing or external requirement
fails planning. This uses the existing action command
and changes no wire fields. Keep Maven coordinates,
POM syntax and lifecycle state out of the public request and the engine.

## One contract for every plugin

Use capabilities already declared by actions. Keep the daemon free of
dispatch on language or plugin name. A plugin can contribute build inputs,
produce files, publish files from other plugins, or combine these roles.
The table describes declarations in this checkout, conditional on project
and profile. A build output alone does not imply registry support.

| Producer | Release artifact |
| --- | --- |
| Go | Programs with optional link-time version variables |
| Cargo | Native binaries without required features and opted-in WASI modules |
| Maven | Versioned packages with optional deploy-file publication |
| .NET | NuGet packages for packable non-test projects |
| uv | Wheels of buildable workspace members |
| Backstage | Backend bundle and skeleton, frontend archives, Yarn packages for CLI, library and plugin roles |
| Angular, Vite, tsdown | Application or required build output archives |
| apko | OCI layout per architecture |
| Helm | Chart archive, with optional OCI push |
| Crossplane and gib | Packages with destination-specific publishers |

GitHub can publish files contributed by other plugins. The release plugin
plans versions. Dependency installation, code generation, type checking,
services and tests contribute no release files by default. Use a catalog
package action for a deliverable specific to a repository.

## What the existing API covers

The daemon test in `build/daemon/build/ship_test.go` exercises a versioned
producer and an unversioned package with a recording publisher. It checks
the tag at the remote when publication begins. Failing the intermediate
generator leaves neither tags nor a publication.

The grid spec in `specs/build/ship_test.go` releases a single system using
the real Go, Cargo, Maven and .NET plugins. The Go executable reports the
planned version. Cargo packages a WebAssembly module. Maven contributes
a JAR and a POM already at the planned version. .NET produces a NuGet package.
A single local publisher receives all five files and
checksums. The spec compares each file with the grid output and its recorded
digest and size. It exercises no remote registry.

This case needs no new public operation, plugin action kind or per-language
dispatch in the daemon. Keep the test fixture's plugin loading separate from
production selection. Project version references are resolved before the action is keyed.

## Source dependencies

Each source component points to its repository and directory through
`backstage.io/source-location`. For example, a gateway can live at
`url:https://forge.example/acme/platform/tree/main/gateway/` and depend
on a library in `services/greet`. Backstage relations tell the workspace
which components to fetch. The workspace records each resolved component
reference, repository name and relative directory in its manifest.
Adding a component can widen a partial checkout. A conflicting location
for an existing component stops the update before fetching.

Frontseat infers dependencies from project requirements and action inputs.
It follows paths through projects without an owner until it reaches the
next owning component. If gateway uses greet and greet uses logging,
gateway has a direct edge to greet and a transitive dependency on logging.
Query and release planning share that traversal. Release planning uses
production actions and includes the owners of requested versions.
A change in the provider's repository, project or owner affects release
comparison even when the command text stays the same.

A requirement's coordinate selects source. The declared version is
informational for workspace resolution. A Go module can say `v0.0.0`
while its release package records a held provider at `1.0.7`. During
development, version placeholders receive `0.0.0-dev`. A version reference
adds a release dependency. The plugin still declares what source or built
outputs its native tool consumes. A lock entry marked outside remains
external. A zero version alone cannot turn an external fetch into a source
dependency. In particular, the Maven plugin currently discovers project
edges inside a reactor. Cross-repository Maven reactors need an additional
source handoff before Maven resolves external dependencies.

## Maven boundary experiment

The plugin currently pins mojo-io v0.7.0. The companion checkout at 5343d3e
already supports mapping before model construction. Its VersionMappingIT
split-build case exercises the boundary between process-classes and package.
Mapping only at package time leaves a snapshot value in a filtered resource.
Passing the same mapping to both invocations preserves the literal protocol
version while Maven filters the project version. This demonstrates replay
within one mapping. It does not establish reuse across different mappings.

The standalone revision grid case warms the production build, releases,
and builds again. It checks the filtered resource, a literal protocol
version, Maven metadata inside the JAR, the release POM and the source POM.
The pinned extension supports a standalone project with `${revision}` set to `0.0.0`.
A literal version requires mapping and was tested with the locally built mapping extension after
moving temporary POM cleanup past the export of the release files. Switching
the production pin needs a published archive and its digest.

A project binding flatten runs its release package from source so Maven
keeps its chosen POM. The plugin delegates POM selection to Maven.

The grid case for a held library checks the versions of the consumer and
its dependency independently. The published pin uses matching POM versions.
The same case with versionless POMs passed using the locally built mapping
extension. The library was held at 1.0.0 and the consumer moved to 1.0.1.
Maven declares the whole repository as input. A change to another module
can therefore cause a library to move when the release planner compares
its inputs with the last release.

Before switching the pin, publish and verify a mojo-io archive containing
the mapped POM cleanup fix, update the archive digest and origin fixture,
and run the two-module grid case with 0.0.0 inputs.
