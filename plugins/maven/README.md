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
  resolve (`-Dmojoio.resolve=true`): every artifact the build reads is
  resolved into the local repository it leaves, the projects'
  dependencies, each mojo's plugin with its dependencies, the test
  providers Surefire picks when tests run, asked of Surefire itself, and
  the compiler's annotation processors. What it fetches follows from the POMs alone.
- `evaluate`, an evaluation: mojo-io's description of the reactor
  (`-Dmojoio.graph.output`), offline, from what the fetch left: every
  project with its executions, its tasks by stage
  (`-Dmojoio.graph.granularity=stage`), whether a test is skipped and
  all it resolves, with each artifact's repository and sha256. It covers
  every module the reactor's POMs list, each given the description in a
  file of its own.

A project is of the reactor whose POMs reach it: the nearest POM above
that lists it, or an aggregator beside it (`<module>../core</module>`)
that a POM above lists.

Every project declares `fetch/mojo-io@0.6.0`, a shared fetch of mojo-io's
release archive by its URL and sha256, through the grid's asset service.

Planned, a project declares:

- `compile`: the tasks before its tests, as mojo-io runs a task: `mvn -o
  -pl <groupId:artifactId> -am -Dmojoio.only=<groupId:artifactId>` and
  the mojos, as the description says each is run. Maven puts the
  projects it needs in the reactor, and mojo-io runs this project's
  mojos alone. Each upstream supplies the output of the stage Maven
  requires. A reactor parent that generates files supplies them to
  its children. The action keeps the project's build directory.
- `compile/package`, where a task of another project of the reactor
  needs what its package task leaves, as a bundle of a Tycho reactor
  needs the bundles it requires, and a module needs another's test-jar:
  its test task but what runs tests, then its package task, over what its
  compile left, which leaves the build directory it then hands.
- `test`: its test task and the tasks `mvn verify` runs after it, its
  package and its verify (an integration test, a check bound to verify),
  in one Maven, the same way, over what its compile left, where a
  Surefire `test` or failsafe `integration-test` runs that Maven is not
  configured to skip (`skipTests`, `maven.test.skip`; where a mojo
  nobody declares runs before it and may set the property when the
  build runs, it is declared, and Maven decides). The extension's
  `-Dmojoio.testReport=<file>` option counts executed cases in the runner's
  native XML. A complete report with zero cases is idle. A reactor in
  which every test is idle ends `NO_TESTS_FOUND`. Incomplete evidence or
  a failed Maven invocation fails the action. A project with a package
  task also retains its build directory.
- `compile/verify`, in its place, where no runner runs: its tests are
  compiled as Maven compiles them (not under `maven.test.skip`), and
  what packages and verifies is run. It is no test, and none is said to
  have passed.

The Maven coordinate (`maven:groupId:artifactId`) supplies compiled
output when available. A reactor task that needs a packaged or verified
artifact selects that stage through `maven-task:groupId:artifactId:package`
or `maven-task:groupId:artifactId:verify`. A compile-only consumer can
therefore reuse its build when another consumer needs verification.
A project whose packaging leaves a file supplies that main artifact by its
path, `file:<project>/<path>`, where mojo-io's graph says it
(`mainArtifact`: the output of the execution Maven binds to `package` for
the packaging, as that execution is configured, its `outputDirectory`
included). The first action whose Maven runs that execution leaves it, a
required output: `compile/package`, the build's package, which runs no
test, else `compile/verify` or, for a Tycho project, `test`. Another
plugin's project that reads it (an image of the jar) is given that file
alone, and building an image of it runs none of the module's tests.
Where the checkout holds a copy of the file, nothing provides it, and the project is planned all the same. The reactor root
supplies its fetched repository through `maven-reactor:<its POM>`. Frontseat records external dependencies at the
versions Maven resolved and records where the reactor requirements came from.

## Releases

In the production profile, which a release builds, a project whose
packaging leaves a file (its main artifact, above) also declares:

- `package`, a package, versioned: its test task but what runs tests and
  its package task, over what its compile left, as `compile/package`
  runs them, told the release's version
  (`-Dmojoio.release.version={frontseat.version}`). mojo-io refuses by
  name, before anything runs, a project whose POM says another version
  (`release-version`). It leaves what the release ships of the project, by names that are
  the same at every version, in `.frontseat-maven/release/`: its main
  artifact, `<artifactId>.<extension>`, and its POM, `<artifactId>.pom`,
  as its file says it but with a CI-friendly version said as Maven built
  it (`mojoio.release.artifact`, `mojoio.release.pom`). Every build but a
  release's is told `0.0.0-dev`, for which mojo-io refuses nothing.
- `publish/maven`, where its distributionManagement names a repository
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

A POM versioned by Maven's CI-friendly `${revision}` is told nothing of
it: it is built at the version it says, by every build, and a release at
another version is refused by mojo-io's `release-version`, as a version
written plainly is. Whoever releases it sets its `<revision>` first.

A release of what is not served here is refused by mojo-io as the
`package` runs, before anything is tagged
(`[mojo-io] REFUSED release-not-served`): a project that inherits from a
POM project of its reactor, whose POM nothing publishes beside it; and a
project whose repository a publish does not reach: one not over https,
or with a user or a password in its address, or that is no URI; a project of no main artifact
mojo-io can say (one of a classifier) whose POM says it is deployed,
whose `package` leaves its POM alone; and a POM project whose POM says it
is deployed, whose `package` runs its validate phase and leaves its POM
alone. The address is said nowhere.

## Tycho

Tycho runs a bundle’s OSGi tests in one native Maven lifecycle so its
compiler and test runner share the in-memory bundle model. The grid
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
- Maven is told the projects of the reactor a task needs that Tycho adds
  while it loads, which `-am` does not know of (mojo-io's
  `reactorReferences`, in `-pl`).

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
`.frontseat-maven.graph.json`.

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
  graph by stage, or names a project by no `groupId:artifactId`, or a
  mojo by no invocation (`groupId:artifactId:version:goal@id`), which
  mojo-io never writes and which would reach Maven's command line.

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
  release of a project that inherits from one, which mojo-io refuses
  (above). The way forward: a POM project's own versioned package,
  which leaves its POM as mojo-io writes it (`mojoio.release.pom`), and a
  publish of it as of a main artifact.
- Publishing what a project attaches besides its main artifact (its
  sources, its javadoc, a classified jar), and a repository of
  snapshots; and assembling a Tycho product.
- A Tycho reactor of pomless bundles (above, `module-without-a-pom`).
- Each reactor's fetch downloads what its build reads: two reactors that
  read one artifact fetch it twice.
- A main artifact mojo-io cannot say: one whose packaging's execution no
  plugin-io declaration describes (`war`, `bundle`, Tycho's packagings);
  whose name a property makes that nothing defines before the build
  runs, or what differs each time it runs (`${maven.build.timestamp}`);
  one that is classified, and so attached; one that may be skipped where
  there is nothing to package (`skipIfEmpty`); and one written outside
  the project. Nothing provides it.

## Prior art

Nx's `@nx/maven` runs Maven, never parses a POM: an analyzer goal of its
own walks the whole reactor (`session.allProjects`), plans a target per
phase from the effective plugin executions, makes a phase whose skip
property is set a no-op, and runs one project's goals against what its
upstream projects' runs left (`nx-maven-plugin:record`, `:apply`).
mojo-io does the same through Maven's own execution strategy
(`mojoio.only`, state replay). rules_jvm_external downloads each
artifact a lock pins by its sha256 (`http_file`), Pants keeps a sha256
and a length for each; here no lock is asked for: the fetch resolves by
Maven from the POMs, and refuses whatever would float. The frontseat
archive's Maven plugin read the POMs with a model of its own, and passed
builds wrong where a profile, a remote parent or a mojo's runtime
property decided the build; here Maven decides.
