# Maven plugin

Builds and tests Maven projects as Maven builds them, planned from what
Maven says of each reactor. The Rust plugin reads nothing of Maven's
model itself: a project's parents, its profiles, its plugins, what its
dependencies resolve to and the order of its reactor are said by Maven,
on the grid, through mojo-io (a core extension, from
github.com/frontseat-dev/frontseat-maven), and each project is planned
from what it said (`Plan`). `reactor.rs` reads what the plugin must know
before Maven has run (the modules each POM lists, as written);
`plan.rs` reads what Maven said; `actions.rs` declares the actions;
`plugin.rs` implements discovery. The common real-Wasm conformance
harness uses independent fixtures under `testdata/`.

## What it builds

A directory that holds a `pom.xml` is a project of kind `maven-project`,
named by the `artifactId` its POM writes. Every action runs the JDK
(`java`) and Maven (`maven`) the repository pins in mise, which the
repository must pin.

A project is a reactor's root where no POM above it lists it as a module.
A reactor's root declares:

- `fetch/maven`, a fetch: Maven run online over the reactor's POMs and
  what Tycho reads beside each while it loads (a bundle's manifest,
  build.properties, `.classpath`, a feature, a category, a target
  definition, a product), the `.mvn` Maven takes for the reactor's (its
  root's own, else the nearest above it, as `mvn` finds its base
  directory), and the POMs its projects' parents are read from
  (`<relativePath>`) that are none of its projects', with mojo-io told to
  describe the reactor and resolve what its build reads
  (`-b mojoio-describe -Dmojoio.resolve=build validate`): every artifact
  an offline build up to `verify` reads is resolved into the local
  repository it leaves, the projects' dependencies, the plugins outside
  the reactor its projects bind up to `verify` with their dependencies,
  what a project adds to a plugin the reactor builds, the test providers
  Surefire picks when tests run, asked of Surefire itself, and the
  compiler's annotation processors. What it fetches follows from the POMs
  alone; a plugin the reactor builds is never read.
- `evaluate`, an evaluation: mojo-io's model of the reactor
  (`-b mojoio-describe -Dmojoio.describe=<files>
  -Dmojoio.resolve=dependencies validate`), offline, from what the fetch
  left: every project as Maven's effective model says it (Maven
  calculates no build plan and reads no plugin of the reactor; an
  execution the model gives no phase is placed by its plugin's descriptor
  where the plugin is from outside), with the reactor's projects it needs
  and the phase of each it needs, its executions as written, the main artifact its packaging
  leaves, as predicted from the model, and what its dependencies resolve
  to, with each artifact's repository and sha256. It covers every module
  the reactor's POMs list, each given the model in a file of its own.

A project is of the reactor whose POMs reach it: the nearest POM above
that lists it, or an aggregator beside it (`<module>../core</module>`)
that a POM above lists.

Every project declares `fetch/mojo-io@0.8.0`, a shared fetch of mojo-io's
release archive by its URL and sha256, through the grid's asset service.

Planned, a project declares, as mojo-io runs one project of a reactor
(`mvn -o -pl <it and every project it needs> -am
-Dmojoio.only=<groupId:artifactId>`, Maven putting the projects it needs
in the reactor, mojo-io running this project's mojos alone except when
assembling Tycho features, sites and OSGi test environments as described below):

- `compile`: what its lifecycle binds up to `process-classes`. The
  action keeps the project's build directory.
- `compile/package`, where another project of the reactor needs it
  packaged, as a bundle of a Tycho reactor needs the bundles it
  requires, a module needs another's test-jar, and a module uses a plugin
  its reactor builds: normally what Maven binds after the compile up to `package`,
  the goals that run tests left out (`-Dmojoio.from=generate-test-sources
  -Dmojoio.omit=<goals> package`), over what its compile left.
- `compile/verify`: what `mvn verify` runs after the compile, or after
  `compile/package` where there is one, with the goals that run tests left
  out: its tests are compiled as Maven compiles them (not under
  `maven.test.skip`), and what packages and verifies is run, an
  integration test's setup and teardown among it. It is no test, and none
  is said to have passed.
- `test`, where a Surefire `test`, a failsafe `integration-test` or a
  Tycho test is bound: what `mvn verify` runs after the compile, its tests
  among it, in one Maven (`-Dmojoio.from=generate-test-sources verify`),
  over what its compile left. Whether a test is skipped (`skipTests`) is
  Maven's to know as it runs. The extension's
  `-Dmojoio.testReport=<file>` option counts executed cases in the
  runner's native XML. A complete report with zero cases is idle, as a
  skipped test's is. A reactor in which every test is idle ends
  `NO_TESTS_FOUND`. Incomplete evidence or a failed Maven invocation fails
  the action. A bundle Tycho tests has this alone after its compile, from
  `validate`, so that its tests see the compiler's bundle model.

What is bound to a phase that only a plugin's descriptor says (an
execution the model gives no phase) is taken to be in every stage.

Every action of a project is handed every project of the reactor it
needs, however far, at the stage the model says it needs each: the
Maven coordinate (`maven:groupId:artifactId`) supplies compiled output
when available, and `maven-task:groupId:artifactId:package` or
`maven-task:groupId:artifactId:verify` what its package or verification
left. A reactor parent that generates files supplies them to its
children. A plugin the reactor builds and uses supplies its package to
every action whose Maven loads it, which mojo-io replays before Maven
plans the project that uses it.

A project whose packaging leaves a file supplies that main artifact by its
path, `file:<project>/<path>`, where mojo-io's model predicts it
(`artifact`: the packaging's extension, and the `outputDirectory`,
`finalName` and `classifier` its package execution is configured with,
else the build's), an optional output of the first action whose Maven
packages: `compile/package`, else `compile/verify` or, for a Tycho
project, `test`. Where Maven makes it elsewhere, only what reads it by
that path fails, for want of it.
Another plugin's project that reads it (an image of the jar) is given
that file alone, and building an image of it runs none of the module's
tests. Where the checkout holds a copy of the file, nothing provides it,
and the project is planned all the same. The reactor root supplies its
fetched repository through `maven-reactor:<its POM>`. Frontseat records
external dependencies at the versions Maven resolved and records where
the reactor requirements came from.

## Releases

In the production profile, which a release builds, a project whose
packaging leaves a file (its main artifact, above) also declares:

- `package`, a package, versioned: normally what Maven binds after the compile up
  to `package`, the goals that run tests left out, over what its compile
  left, as `compile/package` runs it, at the release's version. A project
  whose POM says another version is refused by name before Maven runs
  (`REFUSED release-version`), and so is one whose POM is not of Maven's
  model 4.0.0 (`REFUSED release-pom-model`). It leaves what the release ships of the project, by names that are
  the same at every version, in `.frontseat-maven/release/`: its main
  artifact, `<artifactId>.<extension>`, and its POM, `<artifactId>.pom`,
  as its file says it but with a CI-friendly version said as Maven built
  it (`mojoio.release.artifact`, `mojoio.release.pom`). Every build but a
  release's is given `0.0.0-dev`, for which nothing is refused.
- `publish/maven`, where its model says where a deploy publishes (its
  distributionManagement's repository)
  of its releases: Maven's deploy plugin
  (`maven-deploy-plugin:3.1.4:deploy-file`), run by a release where the
  daemon is, once its tags are pushed, on the main artifact and the POM
  the release shipped, at the release's version, to that repository, as
  `mvn deploy` publishes them. It is given Maven's settings, whose one
  server, the repository's, reads its user and password from the
  variables the options `publish-username` and `publish-password` name
  (`${env.…}`), which the daemon must be told it may give a publish; no
  credential is written anywhere; the repository is known there by an id
  of the publish's own, `frontseat-deploy`, whatever its
  distributionManagement calls it. Where the variable `publish-mirror`
  names is set, what Maven asks of Central (the deploy plugin, what it
  depends on and their parents' POMs) is asked of the mirror of Maven
  Central it holds, which may be served over http, and not of Central.
  Not held: over http that mirror, and whoever is between it and the
  publish, could hand the publish a deploy plugin of its own, which runs
  where the repository's token is (Maven checks a checksum the same
  mirror serves, and only warns); and the mirror's address, being given
  as a variable is, is left out of what a failed publish says. A prerelease is published nowhere: the
  deploy skips it (`-Dmaven.deploy.file.skip={frontseat.prerelease}`).

When the effective model binds `org.codehaus.mojo:flatten-maven-plugin:flatten`,
package, verify and test each run it again (`-Dmojoio.rerun`) over what
the compile left. The POM it writes beside pom.xml, `.flattened-pom.xml`,
is handed on with the build directory to what needs the project; one of
another name (`flattenedPomFilename`) outside the build directory is not,
and what needs that project fails naming it. A step that runs a goal again
works on a copy of the build directory, since what an earlier step left is
read-only.
With `updatePomFile=true`, the shipped POM comes from the flattened model.
With `false`, Maven keeps the original project POM. The extension serializes
the selected model, so XML formatting can change.

A project whose effective version is `0.0.0` is compiled at that version
by every build, a release's too, which finds the compile where a build
left it. The release's `package` supplies the version and runs again the
goals bound before it that write one: the resources plugin's `resources`,
the plugin plugin's `descriptor`, Spring Boot's `build-info` and the git
commit id plugin's `revision`. What another goal writes of the version
before `package` says `0.0.0`: bind that goal to `prepare-package` or
later, or give the project a fixed version. An ordinary production build
keeps the checkout version.

With `<version>${revision}</version>` and a neutral revision, the release
supplies `-Drevision`. Explicit revisions stay fixed.
Maven applies this property everywhere the project uses it. Keep unrelated
values in separate properties. For literal `0.0.0` the plugin
requests `-Dmojoio.versions=.=<version>`. The extension maps the project version before Maven reads its model.

In a reactor, a versionless module requests its own version and the versions
of upstream versionless modules through their graph coordinates, for example
`{frontseat.version:maven:org.example:lib}`. Each step that packages what
the release package holds receives the mapping before Maven reads the
reactor, and so does the compile of a module that uses a versionless
plugin of its reactor, which is loaded at its own release's version. A
held library takes
its previous version. An upstream versionless project outside the plan fails the
release. Ordinary production builds keep the checkout versions.

A release of what is not served here is refused as the `package` runs,
before Maven does and before anything is tagged
(`REFUSED release-not-served`): a project that inherits from a
POM project of its reactor, whose POM nothing publishes beside it; and a
project whose repository a publish does not reach: one not over https,
or with a user or a password in its address, or that is no URI; a project of no main artifact
mojo-io can say (one of a classifier) whose POM says it is deployed,
whose `package` leaves its POM alone; and a POM project whose POM says it
is deployed, whose `package` runs its validate phase and leaves its POM
alone. The address is said nowhere.

## Tycho

When the Tycho packaging plugin binds `build-qualifier` or
`build-qualifier-aggregator`, each package, verify and test action runs
from source. Tycho sets the expanded version on the Maven project during
`validate`, so packaging needs to run in that same Maven session.

During `compile/package` and `compile/verify`, features and update sites
also package the upstream bundles and features they need in that session.
This repeats some compilation, but preserves
the live p2 metadata Tycho uses to resolve the artifacts it assembles.

Tycho runs a bundle’s OSGi tests in one native Maven lifecycle so its
compiler and test runner share the in-memory bundle model. It also builds
required reactor bundles in that session when they have no test runner.
Bundles with their own tests still supply their outputs separately, so
their tests cannot count toward another project's report. The grid
update-site spec opens the cached p2 indexes, bundle JAR and feature JAR,
then builds the same reactor again from cache.

A Tycho reactor is a Maven reactor whose projects are bundles, features
and p2 repositories, and is built as any other, with what follows:

- Every Maven is told `-Declipse.p2.mirrors=false`, so p2 downloads from
  the repository a POM names and no mirror it picks, and
  `-DforceContextQualifier=qualifier`, so a bundle's qualifier is one
  word, never the time it was built, and what a build makes is the same
  each time.
- Tycho resolves the target platform from p2 while it loads the projects:
  the fetch does that online, and Tycho's cache of what it read is in the
  local repository it leaves (`.cache/tycho`), which every offline Maven
  reads as its own.
- A bundle or a feature provides its p2 unit (`p2:osgi.bundle/<name>`,
  `p2:org.eclipse.update.feature/<id>`, by its artifactId, as Tycho holds
  them to be), and a project requires each of the reactor's as p2 does,
  at the line of its manifest that names it.
- Maven is told every project of the reactor a project needs, which
  `-am` does not know of where Tycho adds it while it loads (mojo-io's
  `upstream`, in `-pl`).

The JVM keeps its temporary files in the action's home
(`-Djava.io.tmpdir`): a JDK takes them to /tmp, which an action may not
write, and Tycho's p2 starts an OSGi framework whose storage is made
there.

Every action but the fetch runs at the grid's one root, observed and
given the whole repository (`Input.repository`): it is kept by what Maven
read of it, a profile's activation file among it, so a change to anything
else runs nothing again. Each runs offline: the repository the fetch left
is Maven's local repository, which an offline build reads and does not
write. Maven's logger writes to standard error, which is what is said
where an action fails.

What the plugin keeps beneath a project is in `.frontseat-maven/` and
`.frontseat-maven.model.json`.

## Options

| Option | Kind | Default | Set by | What it does |
|---|---|---|---|---|
| `publish-username` | string | `MAVEN_USERNAME` | the repository or an entity | The variable of where a release runs that holds the user of the repository a project's distributionManagement deploys to (`publish/maven`). What no publish may be given is refused (`invalid-publish-variable`). |
| `publish-password` | string | `MAVEN_PASSWORD` | the repository or an entity | The variable that holds that repository's password or token, as above. |
| `publish-mirror` | string | `MAVEN_MIRROR` | the repository or an entity | The variable that holds the address of a mirror of Maven Central, through which a publish fetches Maven's deploy plugin where it is set, as above. |

```yaml
# frontseat.yaml
plugins:
  maven:
    publish-username: GITHUB_ACTOR
    publish-password: GITHUB_TOKEN
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.

## Refused by name

- `unpinned-tool`: the repository pins no `java`, or no `maven`.
- `invalid-manifest`: a POM that is not Maven's XML.
- `module-outside-the-reactor-not-served`: a POM lists a module that is
  not beneath the directory of its reactor's root POM (`../elsewhere`).
  A module an aggregator beneath the root lists beside itself is the
  root's, and served.
- `module-file-not-served`: a POM lists a module by a POM that is not
  named `pom.xml`.
- `module-without-a-pom-not-served`: a POM's `<modules>` list a
  directory that holds no pom.xml, whose POM Maven is made to make
  itself (Tycho's pomless build, Polyglot Maven).
- `module-named-through-a-property-not-served`: a POM names a module
  through a property (`${extra.module}`), refused at its line before
  anything is fetched; one a profile names is left to Maven, and refused
  by the fetch where its reactor then holds a project no `<module>`
  names as it is written.
- `output-outside-the-project-not-served`: a project's build directory
  is not beneath it.
- `junit-classpath-container-not-served`: a bundle's `.classpath` names
  Eclipse's JUnit container, whose bundles Tycho resolves from p2 only as
  it compiles the tests, so no fetch brings them. JUnit named as a test
  dependency of the POM, Tycho's Maven layout, is fetched.
- `invalid-publish-variable`: `publish-username`, `publish-password` or
  `publish-mirror` names no variable a publish may be given (upper-case
  letters, digits and underscores, and none the host sets or keeps:
  `PATH`, `HOME`, `TMPDIR`, `MISE_…`, `FRONTSEAT_…`), or two name one.
- `unreadable-evaluation`: what the evaluation left is not mojo-io's
  model, version 1, or names a project by no `groupId:artifactId`, or
  needs a project it does not describe, or says a plugin the reactor
  builds by no plain version, extension and path, which mojo-io never
  writes and which would reach Maven's command line.
- `extension-built-in-reactor-not-served`: a project's POM uses a project
  of its reactor, at its version, as a build extension
  (`<extensions>true</extensions>`, its own or as the plugin management it
  inherits says, or `<build><extensions>`), in its build or a profile
  active by default, refused at its line: Maven loads an
  extension as it reads the reactor's POMs, before any project is built,
  so the reactor cannot be described before it is built. Build it in a
  reactor of its own and use it by its version. Used as a plugin, it is
  served.
- `core-extension-built-in-reactor-not-served`: the reactor's
  `.mvn/extensions.xml` names a project of the reactor, as above.

## What fails the fetch

mojo-io refuses what no fetch can hold. Its refusal reaches no one by a
reason: the fetch fails, and what it printed, which the build's failure
says, names it (`[mojo-io] REFUSED <reason>: …`):

- `floating-version`: a version range, `LATEST` or `RELEASE`, in a
  dependency, its dependencies or a plugin's;
- `snapshot`: a SNAPSHOT from outside the reactor;
- `unversioned-plugin`: a plugin, or an annotation processor, written
  with no version, which Maven takes from a repository's metadata. One of
  Maven's default lifecycle is given its version by Maven;
- `test-provider`: a Surefire or failsafe mojo that cannot be asked which
  provider it runs the tests with.

A repository a POM names beyond Maven Central, and a p2 repository
beyond download.eclipse.org, is fetched from only where the grid's
egress slots reach it; the local stack's reach those two alone, and a
fetch from another fails with what Maven printed.

## Licence of what a repository locks

Maven and its plugins are Apache-2.0, and so is mojo-io. Temurin is
GPL-2.0 with the Classpath Exception, run as a tool and shipped by
nothing.

## Not built yet

- A profile activated by a file, or by the environment, that adds a
  plugin or a dependency: the fetch reads the POMs alone, so what such a
  profile adds is not fetched, and the evaluation fails offline naming
  it.
- What a mojo resolves when it runs, beyond the test providers and the
  annotation processors: it fails offline, naming it.
- Publishing a POM project, a reactor's parent among them, and a
  release of a project that inherits from one, which is refused
  (above). The way forward: a POM project's own versioned package,
  which leaves its POM as mojo-io writes it (`mojoio.release.pom`), and a
  publish of it as of a main artifact.
- Publishing what a project attaches besides its main artifact (its
  sources, its javadoc, a classified jar), and a repository of
  snapshots; and assembling a Tycho product.
- A Tycho reactor of pomless bundles (above, `module-without-a-pom`).
- Each reactor's fetch downloads what its build reads: two reactors that
  read one artifact fetch it twice.
- A main artifact mojo-io cannot say: one that is classified, and so
  attached; and one written outside the project. Nothing provides it.
  One whose path the model cannot predict (a name made only from a
  parameter's default property, or what differs each time the build runs,
  `${maven.build.timestamp}`), and one skipped where there is nothing to
  package (`skipIfEmpty`), is absent where it is expected; what reads it
  by that path fails.
- A plugin the reactor builds and uses as a build extension or a core
  extension (above, refused by name).
- What only a forked execution names, which the model does not: it is
  not fetched, and the offline action fails naming it.

## Prior art

Nx's `@nx/maven` runs Maven, never parses a POM: an analyzer goal of its
own walks the whole reactor (`session.allProjects`), plans a target per
phase from the effective plugin executions, makes a phase whose skip
property is set a no-op, and runs one project's goals against what its
upstream projects' runs left (`nx-maven-plugin:record`, `:apply`).
mojo-io does the same through Maven's own execution strategy
(`mojoio.only`, `mojoio.from`, `mojoio.omit`, state replay), and describes
a reactor from Maven's effective model alone, as `cargo metadata` reads
manifests and builds nothing: a builder of its own (`-b mojoio-describe`)
writes the model before Maven calculates any build plan, so no plugin is
read, and a plugin the reactor builds is described before it is built. rules_jvm_external downloads each
artifact a lock pins by its sha256 (`http_file`), Pants keeps a sha256
and a length for each; here no lock is asked for: the fetch resolves by
Maven from the POMs, and refuses whatever would float. The frontseat
archive's Maven plugin read the POMs with a model of its own, and passed
builds wrong where a profile, a remote parent or a mojo's runtime
property decided the build; here Maven decides.

A fixed-version consumer also needs mappings for its versionless dependencies.
A mapped parent leaves
nested fixed versions unchanged. Releases using versionless build plugins from
the same reactor are refused because the plugin artifact is handed to Maven
by its original coordinate and filename. Use a fixed build plugin version.
