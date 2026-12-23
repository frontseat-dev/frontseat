# Working in this repository

Frontseat is a remote-first, agent-first build tool, and this repository
builds it. These are the rules every change keeps, each with what holds
it. A rule marked *target* is where the code is going, not where it is;
the change that brings the code there also turns on what holds it.

`build/` (which covers every part a server program is made of: `core/`,
`common/`, `sandbox/`, `grid/`, `workspace/` and `cmd/` too), `stack/`,
`specs/` and `plugins/` (which covers the plugin SDK and its testkit
too) each have an `AGENTS.md` of the mistakes made
there and the check that stops each. Read the one of the part you change
before you change it; a new mistake is added there, with its check, in
the change that fixes it.

## Before you build

1. **Research it in the tools that came before.** Read how Bazel, Buck2,
   Pants, Please, Nx, moon and bob solve it, in their source (clones sit
   beside this repository; clone a missing one whole), and the ecosystem's
   own rules (rules_go, rules_rust, Buck2's prelude, Pants's backends).
   Say what each does, where, at which commit, and what frontseat takes.
2. **Look for what exists**: this repository's shared libraries (below),
   then a maintained library. New code is written only when neither serves.
3. **A use case is a spec that fails first**, then the code. A spec that
   expects a refusal has a control that shows the same thing allowed.
4. **Ask before a choice costly to undo**: a dependency, a framework, a file
   format, a contract change, a change to a rule here.
5. **Say what changes in a contract before changing it**: the API
   (`api/`), the plugin contract and ABI, the command line.

## While you work

- Do only what was asked. Nothing is committed or pushed unless the owner
  asks. Never end a turn with the tree red; if something must stay broken,
  say so first.
- A number comes from a run, with the command that produced it.
- A gate (`mise run check`, `mise run test`) is green by its exit status.
  Batch fixes before running it.
- A performance budget is the owner's to raise. Over budget, remove the
  cost or ask.
- A slice is done when someone who did not write it has attacked it and
  nothing they found is open. Security code is always reviewed so.

## Building

- **mise bootstraps, Frontseat builds itself.** mise installs the pinned
  tools and builds Frontseat into `dist/` (`mise run build`); `mise start`
  brings the local stack up from the checkout (`frontseat-stack up`): one
  container of `stack/image`, as it is for anyone who runs Frontseat
  locally.
  From there a contributor builds in a workspace with `frontseat build`.
  Held by: the self-build spec (`specs/build/self_test.go`). Frontseat
  runs this repository's own tests too, on the grid, as `frontseat test`
  does (`TestRunsThisRepositorysOwnTestsOnTheGrid`); a test that needs the
  local stack itself says so first and is skipped there, its Component's
  catalog file telling it there is none (`spec.frontseat.test.environment`),
  and `mise run test` runs it. *Target*: Frontseat builds its images and
  docs too, and runs the stack's specs beside a stack of the commit; until
  then they run through mise, and `CONTRIBUTING.md` says which.
- **A test is given its package's own directory, and what its project
  depends on**: its program, every file of its package's directory and
  its `testdata`, as the go command runs a test there, and what the
  build hands it (other modules, its module's fetched dependencies). What
  it reads beyond that, its Component's catalog file names
  (`spec.frontseat.test.inputs`, a path from the repository's root
  written `/…`, or what another action left, `//path:what`, its path
  from the repository's root too, as it is in an action's `inputs` and
  a service's `program`, wherever a workspace holds the repository): a read of anything else fails, for want of the file, and
  is never found by walking up. A `testdata` directory holds fixtures,
  to every plugin: what is in one is no project.
  Held by: `TestRunsThisRepositorysOwnTestsOnTheGrid`,
  `TestACatalogInputFromTheRootIsReadFromTheRepositorysRoot`,
  `TestACatalogLabelFromTheRootNamesAProjectOfItsOwnRepository` and the Go
  plugin's `served_plugin_composes_manifest_inputs_and_profile_actions`.
- **An action is one action wherever its repository is.** Its own
  repository is at the top of its root, as in a checkout built on its
  own, whatever a workspace names it and whichever directory holds it.
  What an action of another repository left, which it reads whole or
  which builds a service of its test, is beneath
  `.frontseat/external/<name>`, by the workspace's name for that
  repository, never its directory; the files of another repository's
  project it is handed, an artifact provided to it and a generated
  source bound into it are in its own project, where its tool looks for
  them; its home is `.frontseat/home`. Two places of the workspace that
  would be one place of its root are refused, naming both, and so is a
  workspace in which one repository's directory is within another's. A
  fix and a publish, which run where the daemon is, ask mise for their
  environment as an action of their repository does on the grid. So a
  job's checkout of a commit a workspace built is answered from what the
  grid kept. Held by:
  `TestACheckoutOfACommitAWorkspaceBuiltIsBuiltByTheCommandLineWithNothingExecuted`,
  `TestAnActionOfARepositoryIsOneActionWhereverTheRepositoryIs`,
  `TestWhatAnActionIsHandedOfAnotherRepositoryIsOneActionWhereverEitherIs`,
  `TestTwoPlacesOfTheWorkspaceAtOnePlaceOfTheRootAreRefused`,
  `TestARepositoryWithinAnothersIsRefused`,
  `TestACheckAndItsFixAskMiseForTheirEnvironmentOnce`,
  `TestAFixOfARepositoryInAWorkspaceIsGivenWhatItsCheckIs` and
  `TestAPublishOfARepositoryInAWorkspaceIsGivenWhatItsActionsAre`.
- **A spec is chosen by what it is given.** `mise run test` runs a build
  spec (`specs/build`) only where its key has no recorded pass (`gate
  chosen`, `specs/cmd/gate/chosen.go`). The key is of content: the test
  program, which the gate builds once and runs itself, as built, reading
  what it says as `go tool test2json` does; every wasm module the tests
  are given, in the directory a link given as theirs leads to; the
  stack, by its container, when that was made and last started, and its
  image, so that a stack made anew or started again runs every spec, and
  whose runner and confiner the gate holds to this checkout's by their
  content (`box.Runs`); what go test is told; every
  value of the environment the specs are given, which is only what the
  gate allows of its own (`allowed`: what finds and runs their tools,
  whose they are, where they keep things, the container runtime and its
  TLS, whose certificates are keyed by what they hold, a proxy, git's and
  the gate's own variables); each program the specs run by its name
  (`ranByName`: git, go, docker, mise, bash, perl), by what it holds
  where that PATH finds it; what
  every spec reads of the repository beside its program (`mise.toml`,
  `mise.lock`, the Go SDK's `go.mod` and `go.sum`, the plugins' fixtures
  and the package's own files but its Go source); and, for a spec that
  reaches `ownCheckout`, every file a clone of the repository holds, as
  it copies them. A link among what the specs read beside the whole
  tree (beneath the modules' directory, in the fixtures, among the
  runtime's certificates, or partway along the path to any of them but
  the modules' directory itself) chooses no spec: every one runs and none is
  recorded, and the gate says so, since a root reads a link one way and
  a plain read another; neither the modules the gate prepares nor the
  repository hold one. A pass alone is recorded, never a failure, and only
  where the spec passed every time it was run (`-count`, `-cpu`; a gate
  told to run each no times is refused) and the
  program ended as its specs said: its summary the last it said and
  agreeing with its own exit, so one spec that fails as a spec fails
  leaves the others recorded, and a panic, a timeout, a cleanup that
  fails after them or a signal leaves none; nothing is where the stack,
  or anything else the key holds, changed while the specs ran, and where the records are
  not the user's alone every spec runs and none is recorded. No spec is
  skipped: one not chosen is not run, and the gate says how many it ran
  of how many, and how many passed before with the same key. `mise run
  test:all` runs every one. Of specs/build only `ownCheckout` and
  `fixtureWorkspace` read the repository's root, and of the test support
  its program links only `testpins.Go`, `testpins.Own` and testforge's
  `generatedModule`. Held by:
  `TestASpecThatPassedIsNotRunAgainWithTheSameKeyAndIsWhereItsKeyChanged`,
  `TestASpecThatFailedIsNeverRecorded`,
  `TestNothingIsRecordedWhereTheStackChangedWhileTheSpecsRan`,
  `TestRecordsOthersMayReadAreNeitherReadNorWritten`,
  `TestASpecIsRecordedOnlyWhereEveryRepetitionPassed`,
  `TestNothingIsRecordedWhereTheProgramFailedThoughNoSpecDid`,
  `TestASpecIsGivenOnlyWhatItsKeyHoldsOfTheEnvironment`,
  `TestNothingIsRecordedWhereTheProgramEndedOtherwiseThanItsSpecsSaid`,
  `TestTheStackIsKnownByItsContainerAndWhenItWasMadeAndStarted`,
  `TestAToolTheSpecsRunIsKeyedByWhatItHolds`,
  `TestTheContainerRuntimesTLSIsGivenAndKeyed`,
  `TestAProgramEndedByASignalIsSaidToHaveBeen`,
  `TestWhatTheSpecsReadThroughALinkRunsEverySpecAndRecordsNone`,
  `TestModulesGivenThroughALinkAreKeyedByWhatTheyHold`,
  `TestALinkPartwayAlongWhatTheSpecsReadRunsEverySpecAndRecordsNone`,
  `TestNothingIsRecordedWhereWhatTheSpecsReadChangedWhileTheyRan`,
  `TestASpecRunNoTimesIsNeverRecorded`,
  `TestWhatGoTestIsToldIsSplitBetweenTheBuildAndTheProgram`,
  `TestWhatATestReachesIsReadThroughWhatItCalls`,
  `TestOnlyWhatTheGateKeysReadsTheRepositoryBesideASpec` and its control
  `TestAReaderOfTheRootTheGateDoesNotKeyIsFound`. Not held: what a spec
  fetches from outside (a registry, a forge) and what the grid's cache
  holds are in no key; a file read by a path that is not the root's
  (relative to the package, or upward from it) is seen only beneath the
  package's directory; the test program holds the path of the checkout
  it was built in, so two checkouts share no pass; a spec's subtests are
  chosen with it, never apart; a program a tool runs in its turn (git's
  helpers, what mise installs beyond PATH) and the stack's workers'
  configuration are keyed only as far as the stack's container is; and
  no record is ever removed.
- **The box is built one way** (`stack/box`): by `mise run build`, by the
  stack and by the gate, and tagged by what it holds. The stack and the
  tests each run the box built from their checkout, by that tag, never
  `frontseat-box-image:local`, which any checkout moves (the tests are told
  the gate's box, `FRONTSEAT_TEST_BOX`). Held for the stack by
  `TestAStackRunsTheImageAndBoxOfItsCheckout`.
- **What to build is pointed at**: an entity, a path, or an action as it is
  printed, by `frontseat build`, `frontseat test` and `frontseat
  generate` alike; `generate` keeps what generates source, and a path
  points it at the producer of what is generated beneath it too
  (`docs/command-line.md`). Every generator configuration a plugin's
  patterns select takes part, run as its tool runs it in the directory
  that holds it, and `.frontseatignore` alone leaves one out. A generator
  its plugin refuses, or the host refuses for what it claims (files no one
  says, a committed manifest, another Component's directory without its
  consent, two regions that meet), fails every build, test, generate and
  release that selects anything of its repository before anything runs,
  naming its template, its line where its plugin says one, and why;
  another repository of the workspace builds, and `.frontseatignore`
  naming the template builds its own. An action that generates source in
  place (`Action.changes`) is run by `build` wherever a project of the
  build's final selection, after `--only`, the test filter and the
  generate filter, reads it: its own project, or one an action of which
  selects a file the checkout holds of what it changes, of its own or of
  what it is handed (`ReadBy`, read of the checkout during evaluation);
  and by `generate`; `test`, and a build told `--only`, run none, and a
  release holds it before it tags. Its result is what it changed, which
  the checkout is held to and only `--fix` writes; one that cannot run is
  said not run, and why, never out of step; two that could change one path
  are refused only where a run that writes runs both (held by
  `TestABuildHoldsAnInPlaceGeneratorsCopyAndWritesNothing`,
  `TestABuildOfAProjectHoldsTheInPlaceOutputOfWhatItReads`,
  `TestABuildHoldsOnlyTheGeneratorsOfWhatItIsPointedAt`,
  `TestABuildHoldsAnInPlaceGeneratorWhoseFileItReadsByAPatternOfDirectories`,
  `TestABuildThatLeavesOutTheFileAnInPlaceGeneratorWritesDoesNotRunIt`,
  `TestABuildHoldsAnInPlaceGeneratorThatAnotherItHoldsReads`,
  `TestAGeneratorThatCannotRunFailsTheBuildAsNotRun`,
  `TestAReleaseOfStaleGeneratedSourceFailsBeforeItTags`,
  `TestTwoInPlaceGeneratorsOfOneDirectoryAreRefusedOnlyWhereARunWrites`,
  `TestATemplateTakesPartWithNoCatalogLine`,
  `TestATemplateIsRunInTheDirectoryThatHoldsIt`,
  `TestARefusedGeneratorFailsEveryBuildOfItsRepository` and the specs of
  `specs/build/generate_inplace_test.go` and
  `specs/build/generate_buf_test.go`; not held: the worker records the
  name a generator looked up before it wrote it, so a result kept is not
  used once a file it wrote blindly is edited, and the generator runs
  again, which leaves the same; a template run from another directory than
  its own, or told an input on the command line, is held as it runs in its
  own; a file an in-place generator no longer writes and does not delete
  is not found, and one it would write that the checkout does not hold has
  no reader but its own project; a claim over a manifest of a project that
  only a plugin analysed after the generator finds still fails the
  evaluation, as that plugin's read of it is refused).
  `build` runs no test, as `bazel build` runs none: it leaves out the actions
  their plugins say run tests (the contract's action kind `Test`, never
  an action's name) and builds what each needs, so a test program that
  does not link still fails it; a release builds so too (held by
  `TestABuildRunsNoTestAndBuildsWhatTheTestsNeedAndATestRunsThem` and
  `TestABuildRunsNoTestAndBuildsWhatEachNeeds`, and for Maven, whose
  tests a build of the project compiles, running what `mvn verify` runs
  after the compile with the goals that run tests left out, unless Maven
  is told to skip compiling them, by
  `TestAMavenProjectsTestsAreCompiledByABuildAndRunByATest`; not held: a
  test an action the build keeps reads the result of is needed, and
  runs, as a Tycho bundle's whose verification another project of its
  reactor reads; a build of a Maven project runs what Maven binds up to
  verify but the goals that run tests, an integration test's setup and
  teardown among it, and a goal Maven would skip with its tests
  (`skipTests`) runs; a build pointed at a Maven test, or `--only
  test`, builds what that test reads, its compile, and not the compile
  of its tests; and where a plugin's tool compiles and runs tests in
  one action, as `cargo test` and Tycho's tests of a bundle, which run
  in the Maven that packages it, a build compiles none of them (clippy
  still checks Cargo's test targets), nor packages that bundle. Cargo's
  tests are compiled by `test`, since plain cargo cannot run over a
  target directory another action left, its files kept read-only;
  cargo-nextest's archive, opted into, is the known way forward; and a
  Maven project's test runs what `mvn verify` runs after the compile in
  one Maven, as it did, so it compiles the tests again). `test` is a
  build that keeps those actions, and what they need, and ends
  `NO_TESTS_FOUND`, exit 4, where there are none, or where each it ran
  ran none, as its runner's report said, read by its plugin
  (`Test.report`, read by `Report`). `--only NAME` keeps the
  actions of a name, or of a kind: an action is named a kind or a kind,
  a slash and a piece of it (`generate/sdk`), and `--only generate` keeps
  every one of that kind, whichever plugin declared it. `frontseat run PROGRAM` runs a program (a run, of
  `RunService`); a build is of `BuildService`. `frontseat query` reads
  what the workspace is made of and why one entity depends on another,
  with the version each lock resolves a requirement to; there is no
  query language. `build --watch` and `test --watch` build again each
  time something a build reads changed, until interrupted
  (`docs/command-line.md`): each round is an ordinary build, of the
  daemon there is then, and the command line looks at no file. After a
  round it asks the daemon that built it to wait until anything that
  build listed or read looks otherwise than the build held it to
  (`BuildService.WaitSourceChanged`), which the daemon answers from
  the run's own record (`Snapshot.Looks`): every file of its listing,
  the links the listing followed, every file it asked for by name that
  no listing takes, there or not, read or not (a plugin's
  `.cargo/config.toml`), and one it could not look at, or that was no
  file, as that, so that whatever it becomes is answered; each
  repository's ignore file, listed or not; with the workspace's
  manifest, what the build's verdicts read of each repository's index,
  the entries of the generated regions it judged (`checkout`, so that
  `git add` and `git rm` start a round, and the index written again
  with the same entries, as `git status` may, starts none, while a
  change of a sparse checkout's rules starts one:
  `TestGitRewritingTheIndexWithTheSameEntriesAnswersNoWait`), and what
  the daemon is made of, each looked at as it was
  opened to be read, by the engine's one look, and read through it
  (`source.Looks.Read`), and nothing waited for; what the daemon is
  made of said by one reading, its directory of plugins held by its
  listing, every `<name>.wasm` in it (`source.Looks.Lists`); a file
  whose content the run read before it had settled, and one beside
  that had not settled when it was looked at, held to the very bytes
  its reader used, is read again once it has, as
  a run opens it, and one said to have changed at a time still to
  come, which never settles, whenever the rest has, holding nothing
  else up, a link and the file it leads to each by its own look. A
  file beside a build is held by one rule: it is answered exactly when
  what it holds now differs from bytes that were used (`Looks.unlike`).
  `Read` keeps the SHA-256 of exactly the bytes its reader consumed,
  whatever happened to the file meanwhile, and refuses, by the file's
  name, a reader that returns before the end; each file keeps the set
  of hashes every reading used, by every look it was read through, in
  any order (`usedOf`). A wait reads it again where it looks otherwise,
  had not settled when read, was read holding otherwise (two hashes,
  always answered) or is ahead of the clock, looking before and after
  (a reading during which it changed is used by no one and done again
  later); holding the one hash, it is taken as it looks now, by the
  look every wait is given a copy of too and every record that used
  that hash alone, under its lock, each read again by one wait alone
  (`Looks.keep`); one ahead stays doubted. One beside that could not
  be opened is held to how it looks; one whose reader failed used no
  bytes that are known, and is answered once read again, which a round
  after, reading it settled, ends.
  A directory is not looked at: its files are listed. A run that
  could not list a repository is held to what could be listed when it
  failed (`source.Unread`). The daemon looks again by that
  look and answers once what looks otherwise has settled
  (`source.Looks.Await`); operating-system notifications are no part of
  it. A round under way is not cancelled; one that failed waits for
  the next change; one refused by a daemon that was ending is asked
  again of the next; a wait the daemon cannot answer is a round, and
  two running end the command. Held by: `TestAFileRewrittenAtItsSizeWithItsTimesSetBackLooksOtherwise`,
  `TestWhatARunListsLooksOtherwiseWhenItChangesAndNothingElseDoes`,
  `TestALookHasSettledOnceEveryFileInItHas`,
  `TestWhatARunReadByNameBeneathADotDirectoryIsWaitedOn`,
  `TestAFileARunCouldNotReadByNameIsWaitedOn`,
  `TestAWaitIsAnsweredByWhatARunListsAndNotByItsDirectories`,
  `TestARunThatCouldNotListOneRepositoryWaitsUntilSomethingChanges`,
  `TestABuildThatCouldNotListARepositoryIsWaitedOnPatiently`,
  `TestAPartOfTheDaemonWrittenAsItStartedIsReadAgainAndNotAnsweredByEveryWait`,
  `TestAFileBesideIsLookedAtOnceAndReadAgainWhereItHadNotSettled`,
  `TestAFileThatCannotSettleIsReadAgainAndKeepsNothingElseFromBeingAnswered`,
  `TestWhatARunCouldNotLookAtOrWasNoFileIsAnsweredOnceItChanges`,
  `TestAnIgnoreFileThatIgnoresItselfIsWaitedOn`,
  `TestAFileARunMadeBeneathADotDirectoryIsWaitedOnAsItWroteIt`,
  `TestAWaitAnswersOnlyOnceTheBuildHasEnded`,
  `TestAWaitForWhatABuildReadToChangeGivesWayToAStopAndABuildInHandDoesNot`,
  `TestAFileReadBeforeItSettledIsReadAgainOnceItHas`,
  `TestAWaitAnswersOnceWhatIsWrittenHasSettled`,
  `TestAWaitNamesAFileTheBuildReadByNameBeneathADotDirectory`,
  `TestAWaitNamesWhatTheBuildListedAndWhatItIsMadeOf`,
  `TestAWaitOfABuildWhoseReadIsNotKeptIsRefusedByName`,
  `TestACallThatYieldsGivesWayToAStop`,
  `TestARoundADaemonRefusedAsItWasEndingIsAskedOfTheNext`,
  `TestEachPartOfADaemonIsHeldAsTheDaemonReadIt`,
  `TestTheDirectoryOfPluginsIsHeldAsTheDaemonListedIt`,
  `TestAPluginThatAppearsAsTheDaemonReadsItsSettingsIsHeldAsItWasRead`,
  `TestADaemonToldItsSettingsFromWhereItWasStartedHoldsThemWhereverItRuns`,
  `TestALinkLedElsewhereIsAnsweredOnceItHasSettled`,
  `TestAWatchBuildsAgainWhenAFileChangesAndNotOtherwise`,
  `TestAWatchBuildsAgainWhenOnlyAFileReadByNameBeneathADotDirectoryChanges`,
  `TestAChangeDuringARoundIsBuiltByOneRoundAfterIt`,
  `TestARoundThatFailedWaitsForTheNextChange`,
  `TestAWatchGoesOnWithTheDaemonThereIsForEachRound`,
  `TestAWaitTheDaemonCouldNotAnswerIsBuiltAgainOfTheDaemonThereIsThen`,
  `TestALinkAheadOfTheClockHoldsUpNothingElse`,
  `TestAFileBesideIsHeldToTheBytesItsReaderUsed`,
  `TestAFileBesideThatCouldNotBeReadIsAnsweredOnlyOnceItChanges`,
  `TestAPartOfADaemonWrittenAgainWithWhatItHeldIsAnsweredByNoWait`,
  `TestAPartReadBeforeItSettledIsReadAgainByTheFirstWaitAlone`,
  `TestAFileBesideWrittenAsItWasReadIsAnswered`,
  `TestWaitsAtOnceTellTheLooksTheyShareUnderTheirLocks`,
  `TestTwoLooksThatReadOneFileOtherwiseHoldNoHashOfItTogether`,
  `TestAWaitTellsWhatItLearnsOnlyToTheLooksThatReadTheSame`,
  `TestAPartWrittenAgainWithWhatItHeldAheadOfTheClockStaysDoubted`,
  `TestAPartOfADaemonWrittenAgainWithWhatItHeldMakesTheSameDaemonAndIsNotAnswered`,
  `TestAPartOfTheDaemonWrittenAgainWithWhatItHeldIsAnsweredByNoWait`,
  `TestAFileBesideWrittenAgainWithWhatItHeldAsItWasReadIsAnsweredByNoWait`,
  `TestTwoLooksThatReadOneFileOtherwiseAreAnsweredInEitherOrder`,
  `TestOneLookThatReadOneFileOtherwiseIsAnswered`,
  `TestAReaderOfAFileBesideThatStopsBeforeItsEndIsRefused`,
  `TestAFileBesideWhoseReaderFailedIsAnsweredOnceAndNotAgain`,
  `TestAFileBesideThatChangedAsAWaitReadItAgainIsReadAgainLater`,
  `TestAnIgnoreFileMadeWhereThereWasNoneIsWaitedOn`,
  `TestAnIgnoreFileReadAsTheRunBeganBeforeItSettledIsReadAgain`,
  `TestARepositoryThatCannotBeOpenedIsAnsweredByWhatTheRunAskedForByName`
  and the specs `TestAWatchedTestRunsAgainWhatAWriteReachesAndNothingElse`
  and `TestAWatchedTestRunsAgainWhenOnlyCargosConfigurationChanges`.
  Not held: a file system that does not date a file's changes itself;
  that the daemon's program runs the code of the file it read to say
  what program it is: the system loaded it when the daemon started,
  before the look. A cost: a file a build read whose disk says it
  changed at a time still to come is read again whole about twice a
  second while a wait lasts.
- Build and test progress uses the build's own events. The terminal
  display and plain CI log keep failures visible, `--verbose` keeps
  every action and `--output json` keeps stdout for events alone
  (`TestBuildAndTestReportProgressWithoutBuryingFailures`,
  `TestProgressShowsTheLongestActionAndForgetsItOnRestart`,
  `TestProgressSeparatesDependencyWaitFromDispatchAndWorkerTime`,
  `TestAReadyActionRequiresSuccessfulDependencies`,
  `TestGridWaitIsShownOnlyWhereReported`,
  `TestGridQueueTimeRequiresOrderedTimestamps`,
  `TestGridQueueTimeBelongsOnlyToThisExecution`,
  `TestJSONPreservesLabelsWithoutTerminalControls` and
  `TestBudgetOfProgressOnACacheHit`).
- **Tools come from mise and are pinned nowhere else.** Never name a tool
  and a version to `mise exec`; after any mise command, `git status --short
  mise.lock`.
- **A program is configured by its flags.** No production program reads a
  `FRONTSEAT_*` variable to decide what it does, and no test switch is
  read by production code: a test passes flags or uses test support. A
  variable is kept only where a process boundary forces it:
  `FRONTSEAT_CRED_*`, a credential's stand-in inside a sandbox;
  `FRONTSEAT_ENDPOINTS`, the services a test is given;
  `FRONTSEAT_TEST_SRCDIR`, where a test's repository is, from where it
  runs (the gate gives its root whole), so that no test looks up for it
  (`TestATestIsToldWhereItsRepositoryIs`, `TestNoTestLooksUpForWhatItReads`,
  `TestWhatATestIsToldOfItsRepositoryIsSaidByOneName`). The control plane tells a box's supervisor by the
  arguments it starts it with (`SandboxSpec.arguments`). A build daemon
  is told by a file of settings, which the flag that starts it names
  (`frontseat daemon --settings`, `docs/build-settings.md`): the one
  thing a program is told that is no flag, since whoever starts the
  daemon and the daemon read it alike, and a daemon told other settings
  is another.
- **The command line asks one server, chosen one way.** Every command
  that asks a server (`version` and `completion` ask none) asks the
  control plane `$XDG_CONFIG_HOME/frontseat/local/server` names,
  else the local stack's; the token beside it is presented to that
  origin alone, never to an address a server answers with, and no
  redirect is followed with it. A control plane on another machine is
  asked over https alone, and the SDK sends a token in clear to none
  (`bearer.Private`). No command takes a server by a flag.
  Inside a workspace's sandbox, which the command line knows by the
  sandbox's lock its supervisor holds (`Lock` in `core/ports`: one that
  names a workspace and is held now, not a file an earlier program left
  there), a command
  asks no control plane, and every `workspace` command is refused by
  name. A command that builds there asks the build daemon of the
  workspace's directory, which it starts of itself as it does outside
  (below): told by the settings the sandbox's supervisor wrote of the
  grid the control plane named (`Settings`), and keeping its state
  beneath a directory of the sandbox's own (`Builds`). Only the
  workspace's directory is built there, the nearest above that holds its
  manifest: a repository in it is no checkout to build alone, and a
  workspace told nothing to hold yet, or a sandbox told no grid, says
  so of itself. The sandbox reaches the grid by that one program
  (`controlplane.Builder`): the build daemon and what it starts, and
  neither the supervisor nor a shell it serves.
  A command that builds, tests, runs, queries or releases works on what
  is where it is run, and takes no workspace by a flag: a workspace is
  built from inside it, in a shell there (`frontseat workspace ssh`).
  Outside a sandbox, where a workspace is selected, the one last opened
  of the control plane asked, such a command is refused by name and
  runs nothing: it names the workspace and says to run the command in
  it, by the command's own name and nothing it was given, and what
  forgets the selection, and no control plane, daemon or SSH client is
  asked. The selection is this machine's (`context.json`), read in its
  format alone and believed no further than a workspace's name and a
  server's address: one last opened of another control plane, which is
  another origin (`machine.SamePlane`: the scheme and host in any case,
  a scheme's own port written or not, and nothing resolved), is none
  selected here to a command that builds, and a `workspace` command told
  no name is told whose it is. `workspace close` forgets it and asks no
  one, removing a file it cannot read; `workspace delete` forgets it
  where the workspace it ended, or was told there is none of, is the
  one selected of the control plane asked. Whether one is selected is
  read without the token, and with none selected nothing of a control
  plane's files is read.
  `workspace forward [NAME] PORT` reaches a port of a workspace's
  sandbox from this machine: it listens on this machine's loopback and
  nowhere else, at the same port unless `--listen` says another, and
  carries each connection there through that control plane
  (`Workspace.Forward`), until it is interrupted, when it has ended
  everything it started.
  With no workspace selected, it works on the directory it is run in,
  and asks no control plane either: it asks the build daemon of that
  directory, the nearest above it that is a
  workspace or a repository, which the command line starts of itself
  (`frontseat daemon`, this program again) where this machine was told
  its grid (`build.yaml`, `docs/build-settings.md`). The directory is
  the user's own, by its owner as git holds a repository to its user: a
  marker in another's is passed over. The settings are theirs alone to
  write, as where the control plane is: a file or a directory others
  may write is refused. That daemon serves
  on the loopback, to the token it says in its state directory, which
  is its user's alone. It is known for a daemon by three things, and by
  nothing it left behind: its state directory's lock is held, which a
  daemon lets go of last, after everything of it has ended, and by
  ending however it ends; what it says there is an address of the
  loopback and a token a daemon mints (`life.Told`); and it gives its
  own answer to its own call (`life.HelloPath`). What a daemon that died
  left is removed, and whatever has its port is asked nothing. It is
  taken where it is the daemon the command
  would start: made of this program, the settings as they are, every
  plugin they load and the authorities they name, each by its content,
  read whole by every command and by the daemon when it starts
  (`life.Read`), for this directory, with what a publish may be given as
  it is here. Any other is asked to stop and
  another started, unless it has something in hand: that one stays, and
  the command ends saying so (`machine.ErrBusy`). One with nothing to do
  ends itself. A `workspace`
  command starts none. So the command line links the build daemon and
  what it is built on, and nothing of a box, a control plane, a sandbox
  or the runner (`clientBuilds`, `TestClientProductionDependencyClosure`).
  Only a command made one that works where it is run
  (`worksWhereItIsRun`) is given that daemon. A server that did not
  answer, or refused who asked, is said as the one the command asked:
  the control plane, by its files as they are named on this machine, or
  the build daemon, with where what it printed is kept.
  `frontseat --help` says so. Held by:
  `TestEveryCommandAsksTheOneControlPlaneTheRuleNames`,
  `TestAWorkspaceThatIsOpenIsBuiltFromInsideIt`,
  `TestNoCommandThatBuildsTakesAWorkspace`,
  `TestWithNoWorkspaceSelectedABuildAsksTheDaemonOfItsDirectory`,
  `TestAWorkspaceIsSelectedWhereItsControlPlaneIsTheOriginAsked`,
  `TestABuildOfThisMachinesDirectoryReadsNothingOfTheControlPlanes`,
  `TestOnlyACommandThatWorksWhereItIsRunIsGivenTheDirectorysDaemon`,
  `TestClosingAWorkspaceForgetsItHereAndAsksNoOne`,
  `TestAContextThatCannotBeReadIsRemovedByClosing`,
  `TestDeletingASelectedWorkspaceThatIsGoneForgetsItHere`,
  `TestDeletingAWorkspaceForgetsOnlyTheOneSelectedOfItsControlPlane`,
  `TestAServerThatFailedIsSaidAsTheOneThatWasAsked`,
  `TestTheBuildDaemonOfADirectoryIsStartedOnceAndFoundAgain`,
  `TestABuildDaemonOfAnotherVersionOrOtherSettingsIsReplaced`,
  `TestABuildDaemonWhosePluginsWereWrittenAgainIsReplaced`,
  `TestWhatADaemonIsMadeOfIsSaidByContent`,
  `TestWhatADeadDaemonLeftIsNotTakenForADaemon`,
  `TestOnlyADaemonsOwnAnswerIsTakenForServing`,
  `TestADaemonHoldsItsDirectoryUntilEverythingOfItHasEnded`,
  `TestABusyBuildDaemonIsNotStoppedForACommandThatWouldStartAnother`,
  `TestAMarkerInAnotherUsersDirectoryIsPassedOver`,
  `TestSettingsOthersCouldWriteStartNoBuildDaemon`,
  `TestABuildDaemonSaysWhereItServesAndIsAskedWithItsToken`, the spec
  `TestWithNoWorkspaceTheCommandLineBuildsItsDirectoryThroughADaemonItStarts`,
  `TestInsideAWorkspaceItsSourceIsFixed`,
  `TestInsideAWorkspaceABuildAsksTheBuildDaemonOfItsDirectory`,
  `TestInsideASandboxABuildDaemonIsToldAndKeptWhereTheSandboxSays`,
  `TestInsideASandboxOnlyTheWorkspacesDirectoryIsBuilt`, the sandbox
  specs `TestASandboxHoldsOneSupervisorWhichStandsInItsWorkspaceAndKnowsItsName`
  and `TestWhatBuildsReachesTheGridAndAnotherProgramAShellStartsDoesNot`,
  `TestTheTokenIsPresentedToTheControlPlaneAlone`,
  `TestAPortOfThisMachineIsCarriedToAPortOfAWorkspacesSandbox`,
  `TestAPortIsCarriedFromTheLoopbackAlone`,
  `TestOnlyAnAddressOfTheLoopbackIsListenedOn`,
  `TestNoCommandAsksAControlPlaneOnAnotherMachineInClear`,
  `TestOnlyALockThatNamesAWorkspaceAndIsHeldIsInside` and the SDK's
  `TestATokenIsPresentedToItsOriginAlone` and
  `TestATokenIsNotPresentedInClearToAnotherMachine`. Not held: the way
  to the grid is for a program, and that program is the command line
  whole. It runs a program of the workspace's (`frontseat run`) and is
  the build daemon of whatever settings it is given (`frontseat daemon
  --settings`), so whatever runs in a box reaches the grid by one
  command of it. The rule keeps a shell's other programs from the grid
  by accident, and is no boundary against what runs in the box: a box
  is one trust domain, and no credential of the grid or of a forge is
  in it. The lock says a supervisor runs to whoever cannot write its
  directory: whoever can may hold a lock there, and be taken for one.
  And what `workspace forward` listens on is this machine's loopback,
  which every program of this machine reaches, whoever runs it: a port
  carried there is as open as that.
- **A workspace has one writer.** The control plane alone serves
  `frontseat.workspace.v1alpha1` and keeps what a workspace is asked for;
  it tells the workspace's box's supervisor (`frontseat-box`, the
  sandbox's one program that works for it, which holds the sandbox's
  lock, and of which a sandbox holds one) what to hold through the
  supervisor's source API (`frontseat.source.v1alpha1`), at a generation
  it keeps, and reads back what the supervisor holds, acting on a
  refusal's reason, never its words. The supervisor keeps no spec: one
  started again, or told otherwise from inside its sandbox, is told the
  control plane's again.
  Inside a sandbox the source is fixed; it is filled from outside. The
  source port is no boundary inside the box: what holds the workspace is
  that nothing is read back as what was asked for.
  A workspace is built from inside it. The control plane neither serves
  nor forwards the build API: a call of it, beneath a workspace's name or
  anywhere, is no path the control plane has, a workspace's status says
  no address to build at, and the Go SDK refuses whatever builds, runs,
  releases or reads the graph of a workspace a control plane keeps,
  before anything is asked (`ErrBuiltInside`); the build API is asked of
  a build daemon, by a client made for it (`Client.Here`). A test that
  reads a build from outside reaches the box's build daemon as an owner
  can, over a port carried there (`sandbox/testsupport/testbuild`),
  which takes it only where it is the box's one daemon, of the
  workspace's directory, and answers to its token, and lets go of what
  carried the test there when the test ends.
  From outside, the control plane carries a workspace's owner, and no
  one else, to its shell (`/workspaces/{name}/shell`) and to a port of
  its sandbox (`/workspaces/{name}/ports/{port}`), as bytes of which it
  reads nothing, by one handler; the port of the source API it carries
  no one to, the owner neither, and refuses by name with whatever is
  written for a port and is none, written one way (`plain.Port`):
  `UNIMPLEMENTED`, `PORT_NOT_SERVED`, with nothing of the sandbox asked.
  A workspace in no sandbox yet is refused `FAILED_PRECONDITION`,
  `WORKSPACE_NOT_READY`, and a port that is not reached
  `FAILED_PRECONDITION`, `PORT_UNREACHED`: most often nothing listens
  there, which asking again does not mend. What the sandbox service
  said of it is logged and told to no caller. A workspace is carried 64
  connections at once, each a stream of whatever provides its sandbox,
  and one more is refused `RESOURCE_EXHAUSTED`, `TUNNELS_EXHAUSTED`,
  until one has ended. A connection that is carried has ended both
  ways, and nothing of it runs, when its handler returns
  (`sandbox.Carry`): when either end does, or the control plane is
  closed, which waits for each.
  Held by: `TestASupervisorStartedAgainOrToldFromInsideIsToldWhatTheControlPlaneKeeps`,
  `TestASandboxHoldsOneSupervisor`,
  `TestNoCallOfTheBuildAPIIsServedOrForwardedByTheControlPlane`, the
  SDK's `TestAWorkspaceAControlPlaneKeepsIsBuiltFromInsideIt`,
  `TestASupervisorThatIsBringingIsKnownByItsReasonAndNotByItsWords`,
  `TestWhatASupervisorRefusesToHoldIsRefusedByAReason`,
  `TestAPortOfAWorkspacesSandboxIsCarriedToItsOwnerAlone`,
  `TestAPortThatIsNotReachedIsRefusedByNameAndNothingOfWhatWasSaidOfItIsToldTheCaller`,
  `TestAWorkspaceInNoSandboxYetIsRefusedItsPortsByName`,
  `TestAWorkspaceIsCarriedSoManyConnectionsAtOnceAndNoMore`,
  `TestAControlPlaneThatIsClosedHasEndedWhatItCarried`, the sandbox
  service's `TestATunnelHasEndedBothWaysWhenItsHandlerReturns` and
  `TestAPortThatIsNotReachedIsRefusedByNameAndNothingOfTheDriversWordsIsSaid`,
  the test support's `TestTheBuildDaemonOfABoxIsAskedWithItsTokenBeforeATestIsGivenIt`,
  `TestABoxThatDoesNotHoldItsOneBuildDaemonIsSaidWithWhatWasFound`,
  `TestLettingGoOfABuildDaemonEndsWhatWasCarriedToIt` and
  `TestWhatATestReadsOfABuildDaemonIsWhatOneSaysOfItself`, the SDK's
  `TestAPortOfAWorkspaceIsAskedOfItsControlPlaneByItsNumber` and
  `TestATunnelRefusedByNameIsReadByItsReason`, and the sandbox
  specs `TestInsideAWorkspaceItsSourceIsFixedAndItIsFilledFromOutside`,
  `TestTheSupervisorsSourceAPIIsTheControlPlanesAlone`,
  `TestAWorkspacesBuildIsReadFromOutsideByItsOwnerThroughAPortCarriedThere` and
  `TestAPortOfAWorkspacesSandboxIsReachedAsBytesByItsOwner`. Not held:
  the supervisor serves its source API and its shell on every address
  of the box (`stack/box.Dockerfile`), and the source API asks no one
  who they are. Whatever reaches the sandbox's address, its further
  containers among them, which share its network, can tell the
  supervisor what to hold, until the control plane tells it again.
  Bound to the loopback, as the supervisor binds them where it is told
  nothing, they would be reached through OpenShell if it reaches a port
  there, as the spec of the port route says it does, and not through a
  plain container's published port, as the test driver reaches one
  (`sandbox/testsupport/testcontainer`), under which no box is run
  here; that was not tried. The port route carries the owner to any port of
  the box's loopback but the source API's, one the sandbox never said
  it opens too: `TestNothingListensOnABoxsLoopbackThatTheSpecsDoNotExpect`
  says which are there, and whether the route must refuse one is not
  decided. A connection whose caller does not answer its closing is
  waited for as long as the WebSocket's closing is given, five seconds.
- **One state root per program.** What a program keeps is beneath one
  directory: `frontseat-server --state`, `frontseat-runner --state`, and
  the command line's `$XDG_CONFIG_HOME/frontseat` (else `~/.config/frontseat`) on
  every system, where a build daemon it started keeps its own beneath
  `build/`, in a directory named for the directory it builds, and every
  daemon of its user keeps the plugins it compiled in a directory
  `compiled` beside `build/`, that only its user may write
  (`pluginhost.Compiled`): a plugin is compiled once on a machine, and
  what cannot be read or written there is compiled in memory again,
  never a failure, after which that daemon compiles in memory for the
  rest of its life. Not held: that a file another user owns is removed
  (no test is another user), that two daemons starting at once keep
  what each other keeps, and that a directory refused is said in the
  daemon's log. The gate keeps the passes of the build specs it records
  (`gate chosen`) beneath the user's cache, `frontseat/specs` in
  `os.UserCacheDir()` (`$XDG_CACHE_HOME`, else `~/.cache`, on Linux;
  `~/Library/Caches` on macOS), the user's alone, one file for each key
  of a pass, shared by every checkout. A
  workspace's sandbox has no such root: what is kept there is beneath
  `/var/lib/frontseat`, each at one path whatever any program is told
  (`core/ports`): the sandbox's one lock (`Lock`), which its supervisor
  holds, the build settings the supervisor writes (`Settings`), and,
  beneath `Builds`, the state of each build daemon the command line
  starts there, named for the directory it builds as it is outside, and,
  beside `Builds`, the plugins they compiled (`compiled`).
  Not held: all of it is the sandbox's user's to write. The settings
  the supervisor writes when it starts hold against an accident, and
  not against a process in the box, which may write others or start a
  daemon told otherwise: a box is one trust domain, and credentials
  stay outside it (Security).
- **A port is said once**, in `core/ports`: a box's supervisor's
  defaults, the control plane and the test support read it there; a
  build daemon serves on a port of the loopback it chooses, and says
  which in its state directory;
  the stack's image's files (`stack/image`) and `stack/box.Dockerfile`,
  which cannot, are held to it by `stack/local/ports_test.go`.
- **The local stack is one container** of `stack/image`, for anyone who
  runs Frontseat locally and for contributors alike: the grid, the
  OpenShell gateway and the control plane, each a process s6-overlay
  supervises, and every sandbox in rootless Podman inside it, and the
  portal (`portal/`), which its image builds from the checkout as
  Backstage builds a backend's image and serves as a user of its own,
  where `core/ports` says (`Portal`), its state on the stack's volume. It is
  started with what nesting needs and nothing of this machine mounted
  (`stack/container.go`); `frontseat-stack init` delegates its
  cgroups, lays out its one volume, and tells the gateway where a
  sandbox's names of this machine (`host.openshell.internal`,
  `host.docker.internal`) lead: to this machine, as the container runtime
  names it, where the person's own services are and the grid's ports are
  published. A sandbox resolves a name by OpenShell's DNS alone: Podman
  writes nothing of its own into a sandbox's hosts file. Held by:
  `TestTheStackBootsAsOneContainer`,
  `TestTheContainerIsGivenWhatNestingNeedsAndNothingOfThisMachine`,
  `TestInitSaysWhereASandboxsNamesOfThisMachineLead`,
  `TestTheStackMakesAWorkspaceWithNothingStartedByHand`,
  `TestTheStackServesThePortal` and
  `TestTheStacksImageIsGivenThePortalAsItsRepositoryHoldsIt`. Not held: on a
  Linux machine's own Docker, the grid is published on the loopback, which
  the address the runtime gives that machine does not reach.
  The portal asks no one who they are: it signs in whoever reaches it
  as a guest (`dangerouslyAllowOutsideDevelopment`), for a token one
  request mints. So what a guest may do is read: the portal's permission
  policy allows a permission that says it reads and refuses every other
  (`portal/packages/backend/src/readOnlyPolicy.ts`), which refuses
  creating, refreshing and deleting entities and locations, analysing a
  location (which fetches what it names) and a plugin's proxy; the
  catalog is read-only besides (`catalog.readonly`), TechDocs builds
  nothing for whoever asks (`builder: external`), and the backend serves
  no scaffolder, proxy or MCP actions (`TestTheStackServesThePortal`).
  What a plugin does without asking the permission framework is not
  refused by it: a guest still writes their own settings, and whatever
  a plugin added later serves without a permission. Whatever reaches
  7007 is such a guest: any program of this machine, since it is
  published on the loopback, and whatever runs in the container's own
  network, since it listens on every address of the container. Whether a
  sandbox's processes reach it through OpenShell's proxy, and whether a
  web page reaches it by naming the loopback anew (DNS rebinding), were
  not tried. Its build reaches the network for Yarn's packages, as the
  image's other downloads do, held by Yarn's lock and not by a checksum
  the image names.
- **OpenShell is the only sandbox**, here and in enterprise Kubernetes:
  every workspace, every runner sandbox of the grid and every CI runner is
  an OpenShell sandbox, so that the runtime beneath any of them is changed
  by changing the gateway's driver. OpenShell refuses a sandbox made
  inside one: what confines an action within it makes no namespace.
  *Target*: the workspaces, the runner pool and the services a test is
  given are OpenShell sandboxes now; the CI runners are not yet. Nor,
  for now, are the workers this repository's own CI runs its actions on
  (`.github/workflows/frontseat.yml`, on tenant zero): there a plain
  action is confined by the grid's own runner, in namespaces of its
  own, and by Landlock within, and not by an OpenShell sandbox:
  `build-runner` starts the confiner around every command on
  frontseat's listener, as the stack's runner does. Its tests with
  services run in OpenShell sandboxes, through its Kubernetes driver
  (`frontseat-runner --compute kubernetes`). The owner's exception,
  until the grid there gives each action a sandbox.
- **An action is confined twice**: by the runner sandbox it runs in, one
  of a pool `frontseat-runner pool` keeps, one OpenShell sandbox for each
  slot of the worker, running one action at a time, holding that slot's
  build directory and nothing of another's, made anew whenever the worker
  mounts its slot anew or its runner ends; and, within it, by Landlock,
  which `frontseat-confine` asks for before it runs the command, so that
  an action writes its own root, the output files beside it, the
  devices that keep nothing and a temporary directory of its own (its
  `TMPDIR`, in the slot's `/tmp`, a directory of the stack's disk the pool
  binds there, since the worker's mount keeps no file's mode; the runner
  clears every action's before and after each run; an action that
  runs at the grid's root, every one that reaches no network, has
  instead the worker's one, `/tmp/frontseat-confine-root`
  (`confine.RootTemporary`), emptied before and after each action and
  refused where it cannot be, so that a value naming it is the same on
  every slot), or, where its runner was started told that `/tmp` is its
  alone (`frontseat-runner serve --private-temporaries`, as the pool
  starts a slot's and a test with services its own), all of `/tmp`,
  which the runner tells the confiner before the request's environment
  (`confine.PrivateTmp`), never a request, and empties whole before and
  after each run, a link removed and never followed; and nothing else of
  the slot, and is not run where the kernel has no Landlock. It reads the rest of the system,
  the slot too. What runs in each runner sandbox is Frontseat's runner
  (`frontseat-runner serve`), in bb_runner's place, over Buildbarn's
  runner protocol: it starts the confiner it was built with, held open
  from its start (`--confiner`, else `/bb/frontseat-confine`, a file no
  one but its owner, who is not the runner's user, may write, nor any
  directory above it), around every command a client of the grid sends,
  which names none: no command is run otherwise. The confiner is
  started with no environment of its own, told the action's own input
  root, reached through no link, where the command runs, and what the
  request gives, as data; what the daemon tells it is in the action's
  root (`confine.ActionFile`), read strictly, the daemon's alone to
  write, and an action whose root says nothing, another client's, is
  confined all the same; and,
  a subreaper, it kills everything an action started, after it and
  before the next, until nothing of it is alive, whatever became of the
  action's confiner, and ends itself, its sandbox with it, where that
  takes more than thirty seconds. The
  runner's socket is root's, and linked where the worker dials it in a
  directory of root's no sandbox holds (the pool, root, hands it over),
  so nothing in a sandbox reaches the runner nor replaces it; on Linux
  7.1 and later Landlock refuses it too. A test with services runs
  beside its own runner, in a sandbox of its own whose user holds the
  runner's socket: there Landlock alone refuses it, on 7.1 and later. The pool continues a runner an
  action stopped. An action that fetches is sent to the slots whose
  policy lets them reach the hosts named (`network=egress`); every other
  reaches nothing. `frontseat-confine`, built of `common/confine`
  alone, so that what it does is what the measured record says
  (`common/runner/given`), sets the action up, confines it and runs it.
  What a runner gives an action is in its key by one platform property,
  `given`, the digest of that record with the version of Landlock the
  runner's kernel confines by, which the runner advertises (`frontseat-runner
  given`) and a daemon says of every action: the settings' `platform`
  says it of a grid, else the record the daemon was built with, and a
  grid with no worker of it is refused by the property's name. Held by:
  `TestTheConfinerIsConfineAlone`,
  `TestAnActionWritesItsOwnRootAndNothingAboveIt`,
  `TestAnActionWritesAllOfItsTemporariesWhereTheyAreItsSlotsAlone`,
  `TestARunnerWhoseTemporariesAreItsOwnTellsTheConfinerAndEmptiesThemWhole`,
  `TestNothingAnActionStartedOutlivesIt`,
  `TestAnActionReachesNoSocketAboveItsRoot`,
  `TestAnActionIsNotRunUnconfined`,
  `TestTheRunnersOwnConfinerIsStartedAroundEveryCommand`,
  `TestACommandThatNamesAConfinerIsConfinedAsAnyOther`,
  `TestTheConfinerIsStartedWithNothingOfTheRequestsEnvironment`,
  `TestAConfinerItsRunnerDidNotHoldIsNotRun`,
  `TestAnActionFileThatCannotBeReadAsOneIsNotRun`,
  `TestAPluginsInputAtTheActionFileIsRefused`,
  `TestNoActionsKeyNamesItsConfiner`, `TestAnActionsKeyHoldsWhatItIsGiven`,
  `TestAGridWithNoWorkerOfWhatTheActionIsGivenIsRefusedByName`,
  `TestWhatAnActionIsGivenIsWhatTheRecordSays`,
  `TestAGateMakesNothingForAStackWhoseRunnerIsNotThisCheckouts`,
  `TestNothingAnActionStartedOutlivesItsRun`,
  `TestAProcessFoundAliveKeepsTheRunnerEndingThoughItDiesAsItIsKilled`,
  `TestWhereAnActionRunsIsWhatTheRunnerChecked`,
  `TestARunnersSocketIsHandedOverOnceOutsideTheSlot`,
  `TestARunnersSocketIsHandedOverAsWhatWasChecked`,
  `TestAnActionThatReachesTheNetworkIsSentWhereItMay`,
  `TestTheInstallOfAToolIsSentWhereTheNetworkIsReached`, the spec
  `TestAnActionCannotReachItsRunnerNorWriteItsSlot` and the pool's tests
  (`grid/runner/pool_test.go`). Not held: Landlock's scoping of
  signals and abstract sockets holds in a plain container and was
  measured not to inside an OpenShell sandbox, so an action can signal
  its slot's runner (one stopped is continued, one killed is made anew,
  each within a round of the pool, though one that stops it again and
  again stalls its slot), and actions that run one after another in a
  slot share its loopback. A grid's runner adds the confiner, so an
  operator who advertises `given` where no runner adds it runs actions
  unconfined: frontseat cannot see a worker's runner. A change to the
  confiner that the record's probe does not see changes no key, and is
  answered from what the grid kept. The record's sections of a fetch
  and of a slot are measured only against a stack of the checkout, and
  until they are the record is not whole
  (`TestTheRecordOfWhatAnActionIsGivenIsWhole` fails there). A daemon
  told no `given` says the record as it was measured, of one version
  of Landlock: a grid whose kernel confines by another is refused by
  name until its settings say the grid's. What another grid's worker adds to an
  action's environment after its digest (a mirror, as tenant zero's
  does) is measured of the local stack's alone, and a grid that changes
  it keeps its `given` unless its operator changes that too. The confiner stays dumpable, since OpenShell reads
  a connection's ancestors through /proc and refuses what it cannot
  read: what an action could do to its confiner's other threads through
  /proc is held by the kernel's ptrace rules alone.
- **An action runs at one root on every slot.** Every action that
  reaches no network runs at `/slot/build/action/root` (`exec.HeldRoot`)
  on every slot of every worker, recorded: it is sent on the grid's
  platform with `observe=v1`, which only the runners that run there and
  record serve, so its key says it, and the confiner refuses to run it
  anywhere else (`confine.Action.Root`). So a tool that writes where it
  ran into what it makes writes the same bytes wherever it ran. Every
  plugin is told the root from Analyze on (`Context.root`). A fetch and
  a program reach the network and run where no root is fixed,
  unrecorded; a test given services runs in a build directory of its
  own, held to no root, and is refused by name where it names it. The
  worker is Buildbarn's, built with Frontseat's patches
  (`stack/image/buildbarn`), which give a slot's build directory one
  action directory of a fixed name and one runner of one action at a
  time: each slot is one worker to the scheduler. Held by:
  `TestAnActionRunsOnlyAtTheRootItsKeySays`,
  `TestEveryActionThatReachesNoNetworkRunsAtTheRootRecorded`,
  `TestATestGivenServicesIsHeldToNoRoot`,
  `TestTheInstallOfAToolIsSentWhereTheNetworkIsReached`,
  `TestEveryPluginIsToldTheRootFromAnalyzeOn`,
  `TestTheDaemonTellsEveryPluginTheRootItsGridRunsAt`,
  `TestTheRunnerRunsNothingWhereItCannotEmptyTheTemporaryDirectory`,
  `TestTheStacksWorkerRunsWhatReachesNoNetworkAtTheRootRecorded` and the
  stack spec of compiles on several slots leaving the same bytes. Not
  held: a root another grid runs at serves nothing kept at this one, and
  main's and the branches' workers must share it; a program, a fix and
  what publishes that name the root are not refused; a slot that
  records has READDIRPLUS off, which cost a cargo build about a fifth of
  its time (1.87 to 2.22 s), while recording itself was within noise
  for go, cargo and npm.
- **An observed action is kept by what it touched.** Every action that
  reaches no network runs where what it touches of its input root is
  recorded (`observe=v1`): every file it read by content and mode, every
  name it looked for and did not find, every directory it listed by its
  members and their kinds, every link. Each such action but a test
  given services is observed, and looked up by it: by its exact key,
  then among the actions of its weak key the daemon ran or found
  itself, a dozen of each, the most recent first, whatever the grid's
  index lists since, then among the first dozen actions the workers kept under its weak key
  (its command, platform, instance and the recorder's version) in each
  instance it reads, and used where what the worker recorded holds of
  what would be staged now, a link by its target as the worker writes
  one, and the grid holds every file it names under the build's own
  instance. A record that did not look up the directory the command
  runs in, or the program it runs where the command names it by a path
  beneath the root, saw less than the action did and is not believed. A
  record is read once for the daemon's life. A result whose record the
  index names beside it is asked for only where that record holds, the
  records an index names read in batches within what the grid says a
  batch carries. A fresh action is looked up
  neither way. Only a worker writes the Action Cache, the record beside
  the result it keeps; the asset service keeps its answers in a cache of
  its own. A record that cannot be read is no hit, and the action runs
  again. A grid with no worker that records is refused by name. A fetch,
  a shared fetch, a program, what publishes and a test given services
  are never observed. Held
  by: `TestAnObservedActionIsKeptByWhatItTouched`,
  `TestAKeptObservationIsChosenAmongTheFirstDozen`,
  `TestAnObservedActionADaemonFoundIsFoundAgainByItWhateverTheIndexListsSince`,
  `TestTheWeakKeyIsBuildbarnsAsItsDocumentSays`,
  `TestAFreshObservedActionIsLookedForInNeitherWay`,
  `TestAnObservationOfNoProgramOrDirectoryIsNotBelieved`,
  `TestALinkIsHeldToItsTargetAsTheWorkerRecordsIt`,
  `TestALinksTargetIsSaidAsTheWorkerRecordsIt`,
  `TestARecordIsReadOnceForTheDaemonsLife`,
  `TestAnObservedActionIsRefusedWhereNoWorkerSeesWhatItTouches`,
  `TestAnObservedActionsAnswerSaysWhatItTouched`,
  `TestOnlyAnActionThatReadsFilesOnAWorkerIsGivenTheWholeRepository`,
  `TestOnlyAWorkerWritesTheActionCache`,
  `TestAMissAsksTheGridForNoResultWhoseListedRecordDoesNotHold`,
  `TestTheRecordsAnIndexNamesAreReadInBatches` and the stack spec
  `TestAnObservedCompileIsKeptByWhatItTouched`. Not held: what an action
  reads outside its root is kept by its command and platform alone; the
  trust that only a worker writes the Action Cache is the grid's
  configuration; Buildbarn's weak key leaves out `Action.salt`, which
  is Buildbarn's to mend upstream: the daemon sends no salt, and
  another client of the grid that salts its actions is found by the
  same weak key; two workers that index one weak key at once may lose
  one's entry, since the Action Cache has no compare-and-swap: that
  action is run once more by a daemon that neither ran nor found it,
  and indexed again, never answered wrongly; the index and a result
  are written apart, so a result kept anew at an action's key, by two
  workers running it at once and reading otherwise, may be named in
  the index by the other's record, and is then run again where only
  its own holds; what a daemon knows of
  what it ran or found is let go of with its memory of records.
- **A project only its tool can say is planned from what its tool
  said.** An evaluation (the action kind `Evaluate`) is no step of a
  build: it runs on the grid, observed, for every project with an
  evaluation whenever a graph is needed (a build, a run, a release plan,
  a query), and its project is planned from what it said, a file it
  writes or what it prints (`Evaluate.result`), by `Plan`, which adds
  actions and keeps what Analyze said the project provides and needs or
  says the whole of it in its place (`PlannedInterface`), and finds no
  project. It is given the
  whole repository as every other action sees it (what
  `.frontseatignore` names is none of it), less the repository's
  `.frontseat`, every place an action of the repository leaves and every
  generated region, and nothing of its version control: a tool that
  reads its version from history is told it (`Action.versioned`). Plan
  is given what each evaluation said in its request, 16 MiB in all at
  most; more fails the build by name. A Plan may declare further
  evaluations for four rounds; a fifth fails the build by name. The
  evaluations covering a project are given sorted by label. A failed
  evaluation, or a producer of what is generated into its project that
  failed before it, fails a build, a run or a release by name only where
  what it selects reaches that project, through its actions or a
  requirement (for `generate`, what it selects is the producers it keeps
  and what they need, and a target that points at such a project is
  refused with why: `TestGenerateIsRefusedOnlyWhereAProducerReachesAProjectThatCouldNotBePlanned`);
  what else it selects is built as usual, and a query lists
  the project with why (`Project.failure`). A Plan's requirement of a
  project of the same repository is held to what the worker saw the
  evaluation read. `--only evaluate` is refused as a name no action has.
  Held by: the specs of `build/engine/engine/evaluate/evaluations_test.go`
  and `build/engine/pluginhost/evaluation_test.go`,
  `TestAnEvaluationIsGivenTheRepositoryAsEveryActionSeesIt`,
  `TestWhatEvaluationsLeaveAProjectBeyondWhatItsPlanIsGivenFailsByName`,
  `TestAnEvaluationsFileLargerThanAPlanIsGivenIsNotBrought`,
  `TestAPlanMayDeclareFurtherEvaluationsForFourRounds`,
  `TestABuildEvaluatesEveryProjectWithAnEvaluation`,
  `TestAnEvaluationThatFailsFailsOnlyABuildThatReachesIt`,
  `TestAnEvaluationThatFailedFailsOnlyWhatReachesItsProject`,
  `TestAReleaseThatReachesAProjectThatCouldNotBePlannedIsRefusedByName`,
  `TestABuildThatReachesNoProjectThatCouldNotBePlannedPassesAndOneThatRequiresItFailsNamingWhy`,
  `TestAProgramThatReachesNoProjectThatCouldNotBePlannedRunsAndOneThatRequiresItIsRefused`,
  `TestABuildOfOnlyAnEvaluationIsRefusedAsNoActions`,
  `TestARunAndAReleaseWorkOnWhatAPlanDeclares` and the stack specs
  `TestAnEvaluationRunsOnAWorkerAtTheGridsRoot` and
  `TestAPlansRequirementOfASiblingIsHeldToWhatTheWorkerSawRead`. Not
  held: that an evaluation walks everything that decides its project's
  closure is the plugin's word.
- **Main reuses what branches built, and runs fresh only the actions
  that carry the version or package it, of a unit the release moves.**
  A build looks an action up in the grid's instance it is told
  (`grid.instance`), then in each other instance it reads, in order
  (`grid.reads`, `docs/build-settings.md`), and runs it only where none
  kept it, and then under its own instance alone: on tenant zero main
  is `frontseat/main` and reads `frontseat/b`, the instance of branches
  and workspaces, neither a prefix of the other. What another instance
  kept is a result a worker wrote, as every result is, and is trusted
  as one of its own instance's: the owner's accepted trust. It is used
  only where the grid holds, under the build's own instance, every file
  it names; what a read instance answers other than a result is taken
  for nothing kept, since running is always right. When it dials, the
  daemon is refused by name an instance read that the grid answers
  InvalidArgument (`reapi.Unread`), which Buildbarn answers only for a
  name it rejects or an instance it serves no one; PermissionDenied,
  which Buildbarn answers too while its authorizer cannot be reached or
  a token has run out, and every other answer, is no refusal, and each
  action meets it as nothing kept. A mistyped instance is not caught
  where the grid neither demultiplexes nor authorizes by instance, as
  the local stack's, of one cache that anyone reads: it answers that it
  kept nothing, and the build runs what it would have read, for ever;
  nothing tells an instance empty from one mistyped. How an instance is
  named is one check, of the settings' file
  (`buildfile.Grid.CheckInstances`), which a box's supervisor is held to
  when it starts as its daemon is when it reads them, instances said of
  no grid among it; the supervisor writes both as it is told them
  (`--instance`, `--reads`); the local stack tells it neither, being one
  instance. A refusal of one says which entry it is, never its name. A release's build runs fresh the actions
  of a unit it moves that carry its version (`Action.versioned`) or
  package what it ships (the kind `Package`), and no other: the daemon
  looks neither in its memory of earlier answers nor in any instance's
  cache for them (`exec.Action.Fresh`). That the daemon does not look
  is what makes them fresh: it sends `skip_cache_lookup` too, which
  Buildbarn does not read, its scheduler looking in no cache, and it
  refuses a grid that answers one from its cache all the same
  (`cached_result`); Buildbarn may join one to a run of the same digest
  under the same instance that is under way, which is a run of it all
  the same. Fresh is no guarantee of where what ships was made: what a
  fresh action reads is answered as any action's is, from any instance
  read, so a package a release makes fresh may wrap a compile result a
  branch's or a workspace's build left under `frontseat/b`. Publishing
  never runs on the grid. Held by:
  `TestAResultKeptUnderAnInstanceADaemonReadsIsUsedAndNothingIsRun`,
  `TestADaemonReadsTheInstancesItsSettingsName`,
  `TestAnInstanceReadThatFailsIsAMissAndTheDaemonsOwnIsNot`,
  `TestAnInstanceTheDaemonCannotReadIsRefusedWhenItDials`,
  `TestADaemonToldToReadAnInstanceItsGridDoesNotServeIsRefusedAtOnce`,
  `TestAResultReadWhoseFilesAreNotAllHeldIsRunAgain`,
  `TestAResultReadThatNamesAFileByNoDigestIsRunAgain`,
  `TestAResultReadWhoseTreeIsLetGoOfWhileItIsReadIsRunAgain`,
  `TestAFreshActionIsRunWhateverTheGridKept`,
  `TestFreshIsNoPartOfAnActionsDigestOrKey`,
  `TestAFreshActionTheGridAnswersFromItsCacheIsRefused`,
  `TestAReleaseRunsItsVersionedAndPackagingActionsWhateverWasKept`,
  `TestTheGridsInstancesAreNamedAsAnInstanceIs`,
  `TestASupervisorIsRefusedTheInstancesItsDaemonWouldRefuse`,
  `TestASupervisorToldItsInstanceAndWhatItReadsWritesThem` and the spec
  `TestABuildThatReadsAnotherInstanceRunsNothingThatInstanceBuilt`.
  Not held: a release made from a workspace runs its fresh actions in
  that workspace's instance (`frontseat/b`), on the workers that run
  branch code; only the release CI makes from main runs them on main's
  workers. That main's misses run on main's workers alone is the grid's
  configuration (frontseat-enterprise's, on tenant zero), and nothing
  here proves it. There main's pool of workers is registered at
  `frontseat/main` alone and its grid socket held to it, the branches'
  at `frontseat/b`, and an instance's lookup reads what was kept under
  it alone, never under a parent. The CI job tells a protected ref's
  build `frontseat/main` reading `frontseat/b`, and any other's
  `frontseat/b` reading `frontseat/main`
  (`.github/workflows/frontseat-job.yml`). Not held there: what keeps
  an action of a branch off `frontseat/main` is that the grid asks who
  executes, and where it does not ask anyone in the grid's network may
  execute there and write main's action cache; a protected ref is one
  of any repository of the organisation, whose actions run on main's
  workers too; both pools' workers present one certificate of the
  grid's own, so an action that escaped its runner sandbox could
  execute under `frontseat/main`, take main's actions as a worker and
  write main's action cache; waiting on or cancelling an operation is
  held to no instance, so one that knows an operation's name reads its
  answer; and main's own results were written by main's workers alone
  only from the cutover, and only as far as nothing executed under
  `frontseat/main` before it: the shared pool of before held to no
  instance could have, and the action cache was not emptied, but the
  grid's traces of before were looked through for it. The local stack is one instance, its slots shared by every
  instance.

## Entities

- The catalog uses Domain, System, Component, API, Resource and Location
  (no Template, User or Group). One Domain, `frontseat`, is the product
  and its release unit, saying `grouping: synced`: every component of
  its Systems releases at one version and one tag,
  `frontseat@<version>` (`tag: "{unit}@{version}"`). Its Systems are its functions (`build`,
  `plugins`, `workspaces`, `grid`, `portal`, `clients`), written in the
  root `catalog-info.yaml`. A System and the Domain are entities, never
  directories: what is part of one says so (`spec.system`, `spec.domain`),
  in this repository or another. `specs` is part of no System; `api`,
  the public contracts, is part of `clients`.
- Every entity is in the Backstage namespace `frontseat`
  (`metadata.namespace`), and a reference in a catalog file is written
  bare, read in that namespace. An entity is one by its ref, the triple of
  its kind, namespace and name, which is unique in the repository: a
  Component and a System may share a name (`component:portal`,
  `system:portal`). A plugin is named `<x>-plugin`, an API `<x>-api`, an
  SDK `go-sdk` or `plugin-sdk`; its directory is the last element of its
  natural name (`plugins/go` is `go-plugin`, `sdk/go` `go-sdk`,
  `api/build-proto` `build-api`). Held by:
  `TestEveryEntityOfThisRepositoryHasARefOfItsOwn`.
- A Component owns the projects beneath its directory; nothing else owns
  projects. One directory per Component; a Component inside another's
  directory is only where it says `subcomponentOf`. A directory at the
  top is one Component (`api`, `cli`, `core`, `grid`, `sandbox`,
  `specs`, `stack`, `testsupport`) or a directory of Components:
  `plugins/`, `sdk/`, `common/`, `build/`, `workspace/`, `cmd/`,
  where every program is, each a Component of its own named as the
  program, and `portal/`, a Yarn workspace that is the Component `portal`, each
  of its packages a Component of its own (`portal-<package>`) that is
  its subcomponent; `docs/` holds the TechDocs site and is no Component.
- `dependsOn` is inferred and never written by hand, except the Resources a
  component's tests need. Each API has its own catalog file beside its
  proto module (`api/<name>-proto/catalog-info.yaml`), as each plugin has
  one beside its crate; its `definition` is the path of its proto package,
  from that file; Backstage shows it as text. Held by:
  `TestEveryAPIsDefinitionIsThere`.
- A Component's `providesApis` and `consumesApis` are written by hand.
  Once a Component that provides an API has a service
  (`spec.frontseat.service`), each Component that consumes it is given
  that provider as a service for its tests; an API with more than one
  provider that has one is refused
  (`build/engine/engine/evaluate/services.go`).
- Every catalog file is listed by the root `Location`, which Frontseat never
  follows: it finds catalog files by name. Every entity a catalog file names
  exists. Held by: `TestThisRepositorysRootLocationListsEveryCatalogFile`
  and `TestEveryEntityThisRepositorysCatalogNamesIsInIt`.
- A program built from source is a dependency no go.mod says: a file
  that has go build, run or install one says what of whose
  (`fromSource`, `specs/architecture/builds_test.go`), and test support
  never does it. The box image is built by the gate before the tests
  that need the stack, and the stack's image on that box
  (`FRONTSEAT_TEST_BOX`, `FRONTSEAT_TEST_LOCAL_IMAGE`); the stack's
  runner and confiner are held to this checkout's by content first
  (`box.Runs`).
- Components depend on each other without a cycle, tests included; nothing
  depends on `specs`. Held by: the self-build's catalog check, and
  `TestThisRepositorysComponentsDependOnEachOtherWithoutACycle`.

## Releases

- A unit gets one version and one tag, `<unit>/v<version>` by default,
  from one repository: a component alone, or a System or a Domain that
  says `grouping: synced` as one group. A System is synced unless it says
  independent; a Domain only where it says synced. Groups are the
  catalog's own containment (`spec.system`, `spec.domain`), never a list
  a person writes. Held by the release specs that run
  (`specs/build/releases_test.go`):
  `TestASystemIsPlannedAsOneUnitOfAllItsMembersOnOneVersionAndOneTag`,
  `TestADomainThatSaysNothingLeavesEachOfItsSystemsAGroupOfItsOwn`,
  `TestADomainThatSaysSyncedIsOneGroupAcrossItsSystems` and
  `TestAComponentOrASystemOfASyncedDomainIsReleasedWithItsDomainUnlessItSaysIndependent`.
- A branch that releases nothing stable releases a prerelease, where
  its branching strategy says so (Release Flow: every branch that is no
  release branch; trunk: every branch that is neither a release branch
  nor the default branch): of the version its commits give since the
  unit's highest release, wherever that one's tag is, and by a minor at
  least on Release Flow's default branch, which a clone must know (where
  it does not, the branch releases nothing and says so). The host spells it, from the unit's setting
  (`spec.frontseat.release.prerelease`, `{branch}-{timestamp}` by
  default), the branch, and when the commit planned at was made: the
  commit's time, never the clock's, so a plan is of the repository
  alone. It is never a unit's last release, and has a tag only where
  the unit says so (`prerelease-tag`). How an entity is released is
  said the same whichever strategy it names: what only one strategy
  means is that strategy's plugin's option, never a release setting.
  Held by: `TestABranchThatReleasesNothingStableReleasesAPrerelease`,
  `TestAPrereleaseIsBuiltAtItsVersionAndNotTagged`,
  `TestAStrategysAnswerIsHeldToTheContract`,
  `TestUnderTrunkAnotherBranchReleasesAPrereleaseAboveEverything` and the
  release plugin's
  `under_release_flow_a_branch_that_is_no_release_branch_releases_a_prerelease`
  and `under_trunk_the_default_branch_releases_and_every_other_rule_is_release_flows`.
  Not held: two commits of a branch made in one second have one
  version, and a commit's time is what whoever made it says; a release
  made again of a commit that carries a prerelease's tag and a
  release's is another plan, and is not completed; a prerelease that is
  tagged is tagged again, and not found released, where it is released
  again; nothing publishes a prerelease, under its channel or any, so
  one that is not tagged is built and kept nowhere.
- **A release comes after the highest release, anywhere in the
  repository, of what it is held to**: of its line, where its branch
  holds it to one; of the unit, where it does not. Its commits are those
  the branch has that that release lacks, so a branch behind it, or
  beside it with nothing of the unit's, holds and never goes back. A
  unit says which branches release in `branching`: Release Flow
  (`release:release-flow`, the default) releases from `release/<line>`
  alone, and trunk (`release:trunk`) from the default branch too, held
  to no line; under both a branch is answered by the first rule that
  fits, a line known by the branch's name before anything else, so a
  default branch named `release/<line>` is that line. A line and the
  default branch may release one line in turn, each after the other's
  last release. The release to come after tagged at two commits it
  cannot tell, two in the branch's history or two outside it, is
  refused naming both. Where the release it comes after is another
  branch's, a commit the branch released itself, under its own last
  release of what it is held to, is none of its commits again. Held by:
  `TestUnderTrunkTheDefaultBranchComesAfterTheHighestReleaseWhereverItsTagIs`,
  `TestABranchApartFromTheHighestReleaseComesAfterItOrHolds`,
  `TestALineComesAfterItsHighestReleaseAnywhere`,
  `TestTheReleaseAUnitComesAfterIsTaggedAtOneCommitItCanTell`,
  `TestAfterItsTagAUnitIsReleasedAndThenComesAfterIt`,
  `TestALineAndTheDefaultBranchReleaseInTurnInEitherOrder`,
  `TestANewLineComesAfterAReleaseBelowItThatItCanTell`,
  `TestUnderTrunkTheDefaultBranchReleasesEachSchemeAsItMoves`, the
  release plugin's
  `a_release_branch_is_a_line_whatever_is_known_of_the_default_branch`,
  and the specs
  `TestUnderTrunkTheDefaultBranchReleasesBuiltAtItsVersionTaggedAndPushed`,
  `TestUnderTrunkTheDefaultBranchComesAfterAReleaseTaggedOnAReleaseBranch`,
  `TestUnderTrunkAMaintenanceLineAndTheDefaultBranchReleaseOneLineInTurn`
  and `TestALineWhoseOnlyReleaseIsTaggedOffItsBranchContinuesAboveIt`.
  Not held: under trunk a maintenance branch named otherwise than
  `release/<line>` releases prereleases; a line's versions interleave
  between it and the default branch until the default branch leaves the
  line, and a branch's notes after the other's release say the commits
  of the other's it has that neither release has, a merge of the other
  among them.
- A release pushes each tag it writes to where its repository was
  brought from, the tag alone, never over one the remote has at another
  commit, and never one of a commit no branch of the remote has, by
  the workspace's own git and what its sandbox was told. A push goes to
  the remote git was given and sends and runs nothing the repository's
  own settings add (`common/git`). A release that could not send a tag
  keeps its tags and ends unpushed, saying which and why, and
  `frontseat ship` exits 1; made again at the same commit it sends what
  was not. Held by:
  `TestAReleasePushesItsTagsAndSaysWhichItCouldNot`,
  `TestATagIsPushedAloneAndNeverOverAnother` and
  `TestAPushGoesToTheRemoteGivenAndSaysNothingTheRepositoryAdds`. Not
  held: the build daemon is not told whether it may push, and tries, so
  a workspace opened without `--push` ends unpushed by its gateway's
  refusal, which no test makes; of several tags, those sent before one is
  refused stay sent, and those after it are not tried; a remote given
  as a directory runs its own hooks as the daemon; why a push failed
  is what git said, the remote's own words among it.
- A release publishes with actions, and with each tool's own way of
  publishing: an action says it publishes (the contract's
  action kind `Publish`; `kind: publish` on an entity's own action) and runs
  a forge's command line or a registry's client. Nothing of Frontseat's
  speaks to a forge or a registry. No build runs it. A release runs it
  once every tag is pushed, where the build daemon is
  (`build/engine/exec/publish`, beside a fix in
  `build/engine/exec/here`) and never on the grid, with the tools the
  repository pins, for each unit it tagged then: the unit that owns the
  action, or, where no entity owns it, each unit of its repository. It
  is given the unit's artifacts, brought from the grid, each at
  `<namespace>/<name>/<its name>` of its Component, with
  `checksums.txt` over those paths beside them (over their base names
  where it names `{frontseat.artifacts}`, so that it checks the files as
  a forge's release holds them), runs in the directory
  of its own Component's (of them all where no entity owns it), and is
  told the release where its command
  names it (`{frontseat.artifacts}`, `{frontseat.notes}`,
  `{frontseat.remote}`, `{frontseat.prerelease}`, and the version's).
  Its environment holds, of where the daemon runs, the variables it
  names that the daemon was told it may be given (its settings'
  `publish.environment`), and no other: that is how a tool is handed
  its token, in a job. It is ended, with whatever it started, after
  thirty minutes. What is said of it is the end of what it printed,
  with each of those values left out. An artifact it could not be given,
  by its name, fails the release before anything is tagged, and so do
  two files of one base name where it names `{frontseat.artifacts}`,
  which a forge's release holds by their base names. One that
  fails fails the release, on the unit; the tags stay pushed. Held by:
  `TestAReleasePublishesWhatItShippedWhereTheDaemonIs`,
  `TestAPublishThatFailsFailsTheReleaseAndItsTagsStay`,
  `TestTwoFilesOfOneBaseNameAreRefusedWhereAPublishIsGivenThemAll`,
  `TestAPublishIsGivenEachFileOfADirectoryAPackageLeftAtItsPath`,
  `TestAPublishGivenItsArtifactsAsArgumentsIsGivenTheirSumsByTheirBaseNames`,
  `TestAPublishNoEntityOwnsPublishesEachUnitOfItsRepository`,
  `TestAnArtifactAPublishCannotBeGivenFailsTheReleaseBeforeItTags`,
  `TestAnArtifactIsNamedAsAPublishCanBeGivenIt`,
  `TestWhatAPublishPrintedIsSaidWithoutWhatItWasGiven` and
  `TestAnActionThatPublishesIsGivenTheReleaseAndItsArtifacts`. A
  repository that lists the GitHub plugin (`plugins/github`) is
  published by `gh release create`, a GitHub release for each unit, the
  tag verified and never made, and one that pins no `gh` is refused
  before anything is built; this repository lists it. What
  publishes is known by its kind, and by no name: an action is named a
  kind, or a kind, a slash and the piece of it it is, and a plugin names
  what publishes `publish`, a slash and what it publishes to, which the
  host does not hold it to. Held by:
  `TestTheGitHubPluginsPublishIsRunByARelease`,
  `TestAnActionIsNamedAKindOrAKindAndAPiece` and the plugin's own
  tests. Not held: no publish was run with a real tool or
  against a forge; no artifact was brought from a real grid; a release
  whose publish failed is not finished by making it again, its unit
  being found released then with nothing built: its tag and what was
  published are taken back first; a unit found released already, and a
  prerelease that is not tagged, are never published; a publish runs
  with the workers' tools, so only where the daemon's platform is
  theirs; it runs as the daemon, confined by where the daemon runs
  alone: the variables it is given are what its environment holds and
  no boundary, since it can read the daemon's own (through /proc), the
  grid's token and the daemon's state, so a checkout that says what
  publishes says what runs there as the daemon, in a release someone
  asked for; a daemon given a token this way holds a credential, which
  is for a job that already holds it and never for a workspace's
  sandbox, where credentials stay outside; the time limit, that
  nothing a publish started outlives it, and that a daemon whose
  settings name a variable gives it to a publish have no test; a token
  a tool prints changed, as encoded, is not left out; no
  spec publishes against the local stack.
- A job releases from its own checkout. A build daemon the command
  line starts in a directory with no workspace's manifest takes it for a
  checkout it was given (`life.Alone`,
  `TestADirectoryWithNoManifestIsACheckoutAndOneWithItAWorkspace`), as
  this repository's own job does, which runs `frontseat build`, `test`
  and `ship` and starts no daemon by hand
  (`.github/workflows/frontseat-job.yml`). A checkout is
  one repository, of no name, in the daemon's directory, which it builds
  and releases from as it is and brings nothing into. It plans from the checkout's history, tags there, and
  pushes each tag to where the checkout says it was brought from: its
  `origin`, read of its own file and held as an address a caller names
  is, so one with a password is refused and never repeated, one over
  ssh is pushed to over https, and whoever it names before the host is
  left out. What else the checkout says of itself is input from outside,
  held as a repository the daemon brought is: another address to push
  to and a hook are not followed. A checkout that could not be pushed
  from is not planned from, so that nothing is built and tagged that
  cannot be sent: one that keeps a credential of its own for an address,
  as a job's checkout does unless it is made with `persist-credentials:
  false`, which the refusal says; one of no origin; one of part of its
  history, which says to bring all of it; and a directory within a
  repository. How the push is let in the daemon is told as a sandbox's
  is, by the settings its environment counts for git, and what a publish
  may be given is the daemon's own environment, kept from where it was
  started: a command where those variables are otherwise starts a daemon
  of its own (`TestABuildDaemonStartedWithOtherPublishVariablesIsReplaced`),
  so the job gives its token to the step that releases alone. Held by:
  `TestADaemonGivenACheckoutReleasesFromIt`,
  `TestWhatAGivenCheckoutSaysOfItselfIsNotFollowed` (git asked plainly
  follows each, beside it),
  `TestACheckoutThatCouldNotBePushedFromIsNotPlannedFrom`,
  `TestACheckoutOfPartOfItsHistoryIsNotReleasedFrom`,
  `TestWhereARepositorySaysItWasBroughtFrom` and
  `TestADirectoryWithinARepositoryIsNotOne`. Not held: where the tag goes is
  what the checkout says, so whoever makes the checkout says where, and
  to what the credential is presented is whatever the job's environment
  told git, which nothing here scopes; an origin that is a directory is
  pushed to as it is written, and its own hooks run as the daemon. A
  checkout made as `actions/checkout` makes one records no default
  branch of its remote, so a branch that is no release branch releases
  nothing there until the job records it
  (`git symbolic-ref refs/remotes/origin/HEAD`); one that stands on no
  branch, as a pull request's does, is refused; one of all its history
  and none of its remote's tags plans a first release, and learns of it
  at the push. No daemon was started with the flag by a test, none ran
  in a job, and no push from a given checkout was made over http with a
  credential the environment told. What a release says of a checkout
  names it by its empty name.
- A release ships what its packages leave. An action says it makes
  what its project ships (the contract's action kind `Package`; `package:
  true` on a Component's own action), and each file it leaves is an
  artifact of the release that builds it, of the Component that owns
  its project, by the name its tool gave it, and each file within a
  directory it leaves by its path from that directory, with the digest
  the grid holds it by (`ReleasedUnit.artifacts`). How a tool packages is its plugin's to
  know: the Go plugin makes each of a module's programs for each
  platform, `<program>-<os>-<arch>`, and a crate that is a wasm module
  ships that module. What an entity ships for is said once, by the
  Component, its System or its Domain (`spec.frontseat.platforms`, each `<os>/<arch>`; a list of none ships for none), and
  told to every plugin that builds beneath it. Go builds the declared target
  platforms in development and production. What a release builds is what a
  production build builds, so a package that costs what a development
  build should not pay is declared for production alone; the packages
  a plugin names `package` or `package/…` are tried together by
  `frontseat build --profile production --only package`. Two artifacts
  of one name of one Component, and a directory that holds a link or no
  file, fail a release before it tags; two Components' of one name are
  kept apart. Held by:
  `TestAReleaseListsWhatItsPackagesLeft`,
  `TestAReleaseBuildsAProgramForEachPlatformItsEntityShipsFor`,
  `TestTwoArtifactsOfOneNameFailTheReleaseBeforeItTagsOnlyWhereOneEntityLeftBoth`,
  `TestAPackageThatLeavesADirectoryShipsEachFileWithinIt`,
  `TestPlatformsAndPluginOptionsFollowMembershipWhereverTheComponentIs` and the
  Go plugin's
  `served_plugin_packages_each_program_for_each_platform_it_ships_for`.
  Not held: each package compiles its module anew, and
  what that costs a release of this repository is not measured; no Go
  package was run on a grid; what a package left is listed for the
  entity that owns its action, and dropped where that entity is no
  member of a unit that moves; nothing brings an artifact's bytes to
  whoever asks, nor publishes one; a unit found released already lists
  none.
- A release from a workspace publishes nothing: one whose plan
  something would publish is refused before anything is built or
  tagged, `UNIMPLEMENTED` with `PUBLISH_NOT_SERVED`, naming what
  publishes. What publishes runs where the build daemon is, and a workspace's
  sandbox is let through to no forge or registry, so it would tag, push
  and then fail, leaving a release that making it again does not
  finish. A release publishes from a checkout the daemon was given, as a
  job's is; a release from a workspace of what nothing publishes is
  made. Held by:
  `TestAReleaseFromAWorkspaceThatWouldPublishIsRefusedBeforeItBuilds`.
  Not held: serving it waits on a design, since `gh release create
  --verify-tag` asks GitHub's GraphQL, which no rule holds to one
  repository. **The program a rule names is no boundary**: the gateway
  lets a request through for a program or any that started it, so
  whatever git starts (an alias, a hook) asks what git may, with its
  credential; what holds a sandbox is the requests and the credential.
  A rule lets a request through and does not require the credential on
  it.
- **A release ships what was built against releases alone.** A plan
  holds every unit a unit that moves needs, through what the production
  actions of its members' projects need, transitively (an action needed
  or a project handed, and never the catalog's `dependsOn`; a production
  action is built, no test and no check, and not one only tests and
  checks need). Such a unit moves too, to a fixed point, every member of
  a synced group counting, where it has no release, requires a unit that
  moves, or is not as released: where its closure (each production
  action of its own and of everything it requires, as declared, and
  every file each is given, by git's identity of it) in the workspace
  its last release recorded is not its closure now. It moves at the
  bump its commits give, else at its scheme's least, but from the
  default branch, held to no line (trunk's), after a release its
  history does not hold (a maintenance line's) by a minor at least, as
  its scheme takes one (the next minor, the next number, or under
  calendar the year's next train), so that the default branch never
  takes a line's versions nor comes below the unit's highest release
  anywhere (its own commits
  alone, where it is as released, move a unit the request did not name
  no more than a held one), and says why
  (`KIND_NEEDED`, `needed_by`; `KIND_NOT_AS_RELEASED`, `requirement`).
  Otherwise it holds, and what the release builds of it is told its last
  release (its version with the flavour it had then, its tag, the commit
  tagged, its unit), so no unit is told `0.0.0-dev` in a release. One
  that must move and cannot (its branch releases nothing, it stands on
  no branch, its version would leave its line) refuses the plan by name,
  with what needs it. Every tag a release writes is annotated, its
  message the record of the workspace it was planned in (`frontseat
  release record 1`, a `this` line and a `repository` line for each
  other repository, `release.RecordOf`), by the tagger `frontseat` with
  no address at the tagged commit's time, so a tag is one object
  whoever writes it; a tag of its name that is not that object is never
  written over, nor given a message. A record is read strictly
  (`release.ReadRecord`); a tag with none, a person's message, another
  form or another commit than its tag's makes its unit move once where
  it is needed, and is not evaluated. The recorded workspace, each
  repository at its commit, fetched alone from where it was brought
  from where it lacks it, is brought beneath the daemon's builds and
  evaluated on the grid for that planning alone; one that names a
  repository the workspace does not hold, a commit its remote has none
  of, or that does not evaluate makes the unit move, and the grid, a
  remote or a cancellation failing fails the plan. A release made again
  is planned as if the tags a release at these commits wrote were not
  there (P0), and is that plan where each is the tag it writes, so its
  etag holds; any other tag of a unit it moves there is another plan.
  Held by: `TestAUnitThatMovesReleasesWhatItNeedsThatWasNeverReleased`,
  `TestWhatAUnitThatMovesNeedsHoldsAsItWasReleasedAndMovesWhereItIsNot`,
  `TestAUnitWhoseTagRecordsNoWorkspaceMovesOnceWhereWhatMovesNeedsIt`,
  `TestEveryTagAReleaseWritesRecordsTheWorkspaceItWasPlannedIn`,
  `TestAReleaseMadeAgainOfWhatNeedsAnotherIsTheReleaseItWas`,
  `TestWhatNeedsAnotherRepositoryIsHeldAsItsRecordSaysAndMovesWhereThatMovedOn`,
  `TestAUnitWhoseRecordNamesARepositoryTheWorkspaceDoesNotHoldMovesOnce`,
  `TestARecordedCommitTheWorkspaceLacksIsFetchedAloneFromWhereItWasBrought`,
  the daemon's
  `TestAReleaseFromACheckoutIsJudgedInAWorkspaceOfItsRepositoryAsItWas`
  and `TestTheGitHubPluginsPublishAsksForTheAnnotatedTagAReleasePushes`, the
  engine's `TestAUnitThatMovesReleasesWhatItNeedsThatIsNotAsReleased`,
  `TestAUnitReleasedWithWhatItNeedsBeforeThatWasReleasedSinceMoves`,
  `TestASyncedGroupNeededThroughOneMemberMovesWholeAndWhatItsOtherMembersNeed`,
  `TestANeededUnitThatCannotMoveRefusesThePlanByName`,
  `TestTwoHeldUnitsOfOneRepositoryAreEachToldTheirOwnRelease`,
  `TestAReleaseMadeAgainIsThePlanItWasWhateverOfItIsTagged`,
  `TestANeededUnitStandingAtItsReleaseHoldsAndAReleaseMadeAgainKeepsItsEtag`,
  `TestAJudgeThatFailsFailsThePlanAndReleasesNothing`,
  `TestANeededUnitWhoseCommitsChangedNothingItIsBuiltFromHolds`,
  `TestARequirementIsNamedByItsUnit`,
  `TestANeededUnitForcedFromTheDefaultBranchLeavesAMaintenanceLinesVersions`,
  `TestAUnitReleasedWhereItIsPlannedThatRequiresAUnitThatMovesRefusesThePlan`,
  the daemon's `TestASharedActionIsRequiredOfNoOne`,
  `TestWhatDiffersIsSaidByItsCause`,
  `TestARecordIsWrittenExactlyAndReadOnlyAsWritten`, the daemon's
  `TestWhatAReleaseIsBuiltFromIsWhatItShipsNeedsAndNotWhatOnlyItsTestsDo`,
  and git's
  `TestATagIsTheSameObjectWhoeverWritesIt`,
  `TestARepositorysFilesAtACommitAreWrittenAsGitHoldsThem` and
  `TestACommitARepositoryLacksIsFetchedAloneFromItsRemote`. Not held: a
  file a production action is given is an input though only a test
  reads it there (the Go plugin's `go.list-dependencies` is given
  `*_test.go`, so a test of a needed Go unit moves it); a committed file
  `.frontseatignore` names is counted where a pattern selects it; a
  needed unit tagged at the commit planned cannot move there, so one that
  requires a unit that moves, or that its tag's record shows not as
  released, refuses the plan by name, and one whose tag there records
  nothing is taken as that release; a needed
  unit whose repository stands on no branch refuses the plan, even where
  it is as released; a repository is brought whole at its recorded
  commit though the workspace holds part of it; a recorded workspace is
  told the entities the workspace knows now, so a member missing from
  it is said to differ rather than to be missing; a recorded
  repository's files are held in memory as they are brought; a held
  Maven unit is built
  from source and not read from a repository; no spec runs a
  requirement that a repository of the workspace answered at a release
  and none answers now, or the other way (a former provider, a provider
  gained), since a Go requirement no repository answers is fetched from
  outside, which the specs do not reach: a record naming a repository
  the workspace lacks moves its unit whatever it required of it, and a
  checkout's record judged in a workspace of its repository holds where
  it required nothing of another;
  no gh is run: that `gh release create --verify-tag` takes the
  annotated tag a release pushes is GitHub's, and what is held is that
  the plugin asks for the tag by its name at the remote, which answers
  with the annotated tag; a recorded workspace that does not evaluate,
  and a grid that fails while one is evaluated, are held by the
  engine's stand-in judge alone, no daemon test making either; a
  requirement gained since a release, of a place there on one side
  alone, is said as the unit's own change; whether a remote has a
  commit is read from git's own words, so a server that refuses a commit
  it does not advertise though it has it is taken to have none, and the
  unit moves; and what a planning brings and
  evaluates is kept for it alone, which cost the specs' workspace of two
  repositories about 0.4 s a planning (0.59 to 0.69 s against 0.20 s
  for one that judged nothing) and a larger one more, not measured.
- Versions never go backwards: a unit with no release of its own
  continues above the highest version its members, their Systems or
  their Domain were released at, moved by its scheme by the bump its
  strategy gives.
- **A unit's versions are written one way, and its history is read as
  it was written.** A unit says its `scheme` (`semver`, `major-minor`,
  `number`, `calendar`), its `marker` (`.Final`) and its `tag`: its
  writing, and how it tags from now on; `history` lists the writings it
  tagged in before, each read and never written. A tag is a release of
  the unit only where one of its writings reads it whole: spelled as
  that writing's tag, numbers at its scheme's width, then its marker,
  or a dash and a prerelease, and build metadata, each part by semantic
  versioning's rules; nothing is inferred from a commit or another tag,
  and a tag spelled as the unit's that no writing reads is passed over
  and counted in a first release's reason. Two writings of one value
  are one version. A release found is said by the text and the tag
  that are there, never spelled again. A versioning strategy answers
  how far (`Bump`), never to what: the host moves the version, by the
  scheme, from the last release's value (which it tells the strategy as
  three numbers), and a unit never released is released at its scheme's
  first version (under `calendar`, `<year>.0.0` of the commit planned
  at). A Release Flow line is as many numbers as the scheme takes. A
  `flavour` (`-jre`) is each entity's own, inherited from its System or
  Domain, and said by a member of a synced group too: what its actions
  are told is its unit's version with its flavour last, at most 128
  bytes of digits, letters, dots and dashes beginning with a digit, and
  it is no part of its unit's version or tag. Refused by name: a
  writing said twice in `history`; a scheme, marker or history said by
  a member of a synced group; `initial` under `calendar`; a line not of
  the scheme's shape (a wrong answer of the strategy); an increment that
  does not fit; a release to come after that is tagged at two commits
  of the branch's history, or at two commits neither of which is in it
  (of one value at two commits, the branch's own is the one it comes
  after); a history whose
  tag spells another unit's tags; a version an action would be told
  that is not of that form. A repository that says none of these keys
  is read as before, but that a first release says how many tags it
  passed over, that a release comes after the highest release of what it
  is held to wherever its tag is (above), and that what was taken from
  tags at two commits it cannot tell, or a prerelease form spelled past
  128 bytes, is now refused. Held by: the engine's
  `TestAMajorMinorUnitMovesItsSecondNumberAndItsLinesKeepAThird`,
  `TestANumberUnitMovesByOneForAnyBumpAndItsLineIsOneVersion`,
  `TestACalendarUnitMovesByItsCommitsYearAndOtherwiseByAPatch`,
  `TestAUnitThatChangesSchemeContinuesAboveItsHistory`,
  `TestAPrereleaseIsAboveTheUnitsReleasesByItsSchemesLeastIncrement`,
  `TestAStrategyIsToldTheLastReleasesValueAndTheScheme`,
  `TestABumpOfNoneHoldsTheUnit`, `TestAnIncrementThatDoesNotFitIsRefused`,
  `TestAReleaseCarriesItsUnitsMarkerAndAPrereleaseNone`,
  `TestTheMembersOfAUnitAreToldItsVersionWithTheirOwnFlavours`,
  `TestAVersionNoToolTakesIsRefusedBeforeAnythingIsBuilt`,
  `TestAMarkerAndAShorterWritingNameNoOtherVersion`,
  `TestAUnitFoundReleasedIsSaidByTheTextAndTagThatAreThere`,
  `TestFloatingTagsArePassedOverUnderSemverAndAreReleasesUnderNumber`,
  `TestShortHistoryCountsOnlyWhereDeclared`,
  `TestASchemeChangeReclassifiesNothing`, `TestOneVersionAtTwoCommits`,
  `TestTagsMadeBeforeFrontseatAreRead`,
  `TestAMarkerAddedChangedAndRemovedKeepsItsReleases`,
  `TestAWritingSaidTwiceInHistoryIsRefused`,
  `TestAUnitMadeOfMembersReleasedBeforeContinuesAboveTheirHistory`,
  `TestAMemberOfASyncedGroupSaysItsFlavourAndNothingOfItsUnitsWriting`,
  `TestOfOneValueAtTwoCommitsAPrereleaseComesAfterTheBranchsOwn`,
  `TestAReleaseOffALineIsAboveEveryReleaseOfItsUnit`,
  `TestAHistoryThatSpellsAnotherUnitsTagsIsRefused`,
  `TestAnInitialVersionIsOfItsSchemesWidth` and
  `TestOneVersionAtTwoCommitsRefusesOnlyWhatComesAfterIt`, the daemon's
  `TestWhatAReleaseOfEachSchemeBuildsIsToldItsMembersVersion`,
  `TestTheGraphSaysHowAnEntitysVersionsAreWritten`,
  `TestAnEntitysOwnPublishIsToldItsFlavouredVersion`,
  the spec `TestTheProgramAReleaseLinksSaysItsMembersVersionOfEachScheme`
  and the release plugin's
  `under_release_flow_a_line_is_as_many_numbers_as_the_units_scheme_takes`.
  Not held: a tag a declared writing reads that is no release (a
  floating alias of a width the unit declared) is taken for one, and
  the remedy is a `tag` of the new writing's own; a commit's time is
  what whoever made it says; a plan's bump is the strategy's, though a
  scheme moves further (a calendar year's turn is said as the bump that
  caused it); a member's version at a release already
  made (the flavour its catalog said at that tag's commit) is read by
  nothing yet, since nothing needs it. Not served: four numbers, a named
  train, a calendar period other than a year, a maintenance line of
  `number`, a stable release from the default branch, and a Go module
  released for the go command to fetch: what Go ships in a release is
  programs.
- A package or a publish whose format holds a version is versioned,
  hands its tool the version as an argument, and has a spec that reads
  it back; no plugin says which schemes it takes. Held for Go programs
  by `TestTheProgramAReleaseLinksSaysItsMembersVersionOfEachScheme`.
  Not held: Helm's chart, an image's reference (gib, Crossplane) and a
  GitHub release's tag are read back by no spec of a version other
  than semver's, and what each tool does with one is its own.
- A System inside a synced Domain says `grouping: independent` or
  nothing; `synced` there is refused by name, and so is any other release
  setting, which is the Domain's to say.
- Refused by name, not served: a Domain within a Domain
  (`spec.subdomainOf`), anywhere in what a unit is part of; releasing a
  unit's dependents; a manual version.
- The workspace holds every System and Domain a released entity is part
  of; where it does not, planning is refused by name, since the group
  decides what the entity releases as.
- **What a release builds is given its version, the same way whatever
  builds it.** An action says it is versioned (the contract's
  `Action.versioned`; `versioned: true` on a Component's own action), and
  the host fills `{frontseat.version}` (the version of the entity that
  owns the action's project: its unit's, with its flavour last),
  `{frontseat.tag}`, `{frontseat.commit}` and `{frontseat.unit}` where
  its command names them, in its arguments and the values of its
  environment. How a tool
  carries a version is its plugin's to know: the Go plugin links it into
  a module's programs, into the variables its `version` option names.
  Only the production build a release makes fills in what was planned
  for the action's unit, or, for a unit it holds as what moves needs it,
  that unit's last release; every other build fills in `0.0.0-dev` and
  nothing for the rest, the same each time, so a versioned action is
  built once between releases. No time, user or machine is ever a value.
  The source is never rewritten for a version: a release commits
  nothing. A name of these in an action that is not versioned, or one
  the host does not fill, is refused. Frontseat says its own with
  `frontseat version`. Held by:
  `TestWhatAReleaseBuildsIsGivenItsVersion`,
  `TestAVersionedActionIsGivenTheVersionWhereItNamesIt`,
  `TestOnlyAVersionedActionNamesTheVersion` and the Go plugin's
  `served_plugin_links_the_version_where_the_option_names_its_variables`.
  Not held: a version goes to the
  entity that owns the action's project, so a Go program of a Component
  nested in another's module says the module's owner's; a tool that
  reads its version from a file is given none, and writes it from its
  command; what is filled in is data, and a command that puts it inside
  text a shell reads runs whatever a tag's form lets a tag hold; nothing
  yet delivers what a release builds, so no released `frontseat` exists
  to say a version.

## Modules and visibility

- The repository is many Go modules, built from the bottom up, so that
  a change rebuilds what is above it and nothing beside it (a Go module
  is what Frontseat's Go plugin builds as one): `sdk/go` (the Go SDK);
  `testsupport` (what a test of any part is helped by); `core` (what
  every server program is built on); `common/<name>`, what some parts
  use and others do not, each a module of its own (`confine`, `git`,
  `vcs`, `record`, `told`, `runner`); `stack` (the local stack and the
  box); `sandbox`; `build/engine`; `build/daemon` (the build daemon the
  command line starts for a directory, which knows nothing of a box);
  `grid` (the runner); `workspace/box`
  (what fills a workspace, and a box's supervisor, `frontseat-box`: the
  one program of a sandbox that works for the control plane, holding
  its lock, filling its workspace and serving its shell, and knowing no
  build: it is the box's program (`stack/box.Dockerfile`), and a build
  in a box is the command line's, through the build daemon it starts;
  no program is both); `workspace/server` (the
  control plane); a module for each program, `cmd/<binary>`, a thin
  `main` over the part it runs; `cli` (the command line) and `specs`.
  Each requires only modules beneath it in that order, which is written
  once (`moduleOrder`, in `specs/architecture/rules_test.go`); go.work
  uses and replaces each, and no go.mod replaces anything. Go holds none
  of the order: under go.work a package imports any module of the
  workspace, required or not. So every import of a package of another
  module, a test's too, is held to it by the architecture test: the
  module is beneath the importing one in `moduleOrder`, and the
  importing module's go.mod requires it itself
  (`TestAPackageImportsOnlyWhatItsModuleRequiresBeneathIt`); the rules
  of each package are beside that, and finer (`policies`). A module
  added goes where what it requires is beneath it. Held by:
  `TestAModuleRequiresOnlyWhatIsBeneathIt`,
  `TestEveryGoModuleIsInTheWorkspaceAndValidation`,
  `TestLocalModuleRequirementsAreAcyclic`, and the catalog's check for a
  cycle.
- Every module requires each module it requires at the version the
  workspace selects (`go mod graph`), even where its own graph alone
  would select a lower one, so that what it selects built alone is what
  its go.mod says: Frontseat builds a module from what its own go.sum
  locks, offline, where `go.work` would quietly take the newer version.
  Its go.sum locks the go.mod and the archive of each, direct or
  `// indirect` (since Go 1.17 both are modules whose packages its build
  imports), alike wherever two go.sums lock one; no module excludes or
  retracts, which would make the workspace's graph and its own disagree.
  specs/go.sum locks the go.mod of every module `go mod graph` reads
  over the whole workspace, since the self-build runs this check as a
  test of `specs`, given what its go.sum locks and nothing fetched: the
  test asks the go command, over a module cache of the go.mod files
  specs/go.sum locks alone and with nothing fetched, and never foretells
  what it reads. How to raise one is in `CONTRIBUTING.md`. Held by:
  `TestEveryModuleRequiresWhatTheWorkspaceSelects`,
  `TestEachGoSumLocksWhatItsGoModRequires`,
  `TestSpecsGoSumLocksTheGoModOfEveryModuleInTheGraph` and
  `TestNoModuleExcludesOrRetracts`.
- `api/` holds the contracts and nothing else: the protos, Buf's workspace
  and templates, the API entities' catalog files, and prose. No code, no
  generated code, no Go module, no Cargo package. Held by:
  `TestTheContractsDirectoryHoldsNoCode`.
- Public, for developers, is in an SDK: the Go SDK (`sdk/go`, package
  `frontseat`: one `Client` from which workspaces, builds, tests, runs,
  releases, the graph and credentials are reached; beneath it the API's
  generated Go, `sdk/go/api`, entity references, `sdk/go/entity`, and a
  value of the API's enums said by its name or in words, `sdk/go/enum`) and
  the Rust plugin SDK (`sdk/plugin`) and its testkit
  (`sdk/plugin-test`). The sandbox API has no client in
  the SDK: it is served to no one outside, and its Go is generated for
  the server alone (`sandbox/api`). An SDK depends on nothing of
  this repository but itself; what a program adds to how a client
  reaches a server (its telemetry) it passes as an option. Held by:
  `TestTheGoSDKRequiresNothingOfThisRepository`, and for the plugin SDK
  `TestRustCratesUseTheSDKAndNeverAnotherPlugin`. The plugin SDK and its
  testkit (`sdk/plugin-test`, the crate `frontseat-plugin-test`) are
  publishable, released at the SDK's version, the testkit depending on
  the SDK by path and that version; every other crate says `publish =
  false`, and every `Cargo.toml` is a member of the workspace or a
  fixture beneath `testdata`
  (`TestOnlyThePluginSDKAndItsTestkitArePublishable`). The testkit is a
  dependency of tests alone
  (`TestRustCratesUseTheSDKAndNeverAnotherPlugin`, its controls in
  `TestTheTestkitIsADependencyOfTestsAlone`).
- Everything else is this repository's own. Its packages have paths
  that can be imported, since Go's `internal` directories reach across
  no module and the repository is many: what holds who imports one,
  within the repository, is the architecture test (the order of the
  modules, what the importing module's go.mod requires and the rules of
  each package), and nothing outside the repository is to rely on it.
  What
  frontseat-enterprise may import is on one list with why (`public`, in
  `specs/architecture/visibility_test.go`): the sandbox service, its
  generated API, its driver port and the OpenShell driver (`sandbox`,
  `sandbox/api/...`, `sandbox/driver`, `sandbox/driver/openshell`),
  which it embeds and composes around and never copies; and what those
  show in what they export is of an SDK or on that list too
  (`TestPublicFeatureSignaturesHideImplementationTypes`). A binary's
  `main` is `cmd/<binary>`; test support is `testsupport/<name>` at
  the top, or beside the module it starts (`stack/testsupport`,
  `sandbox/testsupport`, `workspace/server/controlplanetest`,
  `workspace/server/toldtest`, `specs/buildtest`), which the import
  rules hold to tests, each place said once (`forTests`, in
  `specs/architecture/rules_test.go`). A
  directory is one package, and a fixture beneath `testdata` is a
  program or internal. Held by:
  `TestEveryPublicPackageIsInAnSDKOrOnTheList`.
- Generated code is in the Component that ships it, never beside the
  contract, and committed: the Go SDK's (`sdk/go/api`), the server's of
  the plugin contract (`build/engine/pluginapi`), of what a runner is
  told (`common/runner/runnerapi`), of a box's supervisor's source API
  (`common/told/sourceapi`) and of the sandbox API, public for
  frontseat-enterprise (`sandbox/api`), each from a Buf template of its own
  (`api/buf.gen.*.yaml`), and the plugin SDK's Rust
  (`sdk/plugin/src/gen`, from `sdk/plugin/generate`). `mise run protos`
  writes it; `mise run check` fails where it is not what its generator
  writes now (`gate generated`, `frontseat-plugin-generate --check`).
  The self-build generates the Go through the Buf plugin and holds the
  committed copies to it; a Component written into says so in its
  catalog file (`spec.frontseat.generated`).
- A port is an interface package, and what implements it is named by
  one package alone (`common/vcs` and its `common/vcs/git`, which
  `common/vcs/chosen` alone names, for the program that composes one;
  the sandbox `driver` and the OpenShell driver; the command line's
  `cli/internal/vcs` and its `cli/internal/vcs/git`). Go's `internal`
  holds only the command line's: `common/vcs/git` can be imported by
  path, and what refuses it to any other package is the import rules
  (`policies`, which allow it to `common/vcs/chosen` and to the tests of
  what fills a workspace) and
  `TestOnlyOnePackageNamesAVersionControlSystem`. The OpenShell driver
  is public, for frontseat-enterprise; the driver held in memory is test support, in
  `drivertest`, and so is the driver of the container runtime
  (`testcontainer`), which a server's tests use where they need a
  runtime and no program makes a sandbox with. Only one package on each
  side names a version control system
  (`TestOnlyOnePackageNamesAVersionControlSystem`), and no program makes
  sandboxes with the container runtime
  (`TestNoProgramMakesSandboxesWithTheContainerRuntime`).
- A plugin uses the SDK and nothing else of the repository, except a crate
  nested in its own directory. What two plugins need goes into the SDK.
- Held by: the architecture test (`specs/architecture`):
  every import against a per-package allow-list, each new permission with
  an allowed and a refused case
  (`TestFeaturePoliciesHaveAllowedAndForbiddenControls`).

## Naming

- A package or crate is named for what it is: none is named `util`,
  `common` or `helpers`. The directory `common/` at the top is no
  package: it holds the shared modules that some parts use and others
  do not, each named for what it is (`common/git`, `common/record`). A
  test file is named for its subject, never for the
  occasion it was written on (a review, a proof of concept, a proof),
  and so is a test: `TestATestFileIsNamedForItsSubject`,
  `TestATestIsNamedForItsSubject` (a Go test's name, word by word).
- Test support for one package is `<package>test` beside it
  (`sourcetest`, `reapitest`, `plantest`, `toolstest`), as Go's
  `httptest`; test support shared across packages, and what starts a
  daemon, a control plane or a sandbox driver for a test, is
  `testsupport/<name>` at the top or beside the module it serves
  (`stack/testsupport/testgrid`, `sandbox/testsupport/drivertest`), or
  a package beside what it starts (`specs/buildtest`,
  `workspace/server/controlplanetest`, `workspace/server/toldtest`),
  named what its callers call it (`testgrid`, `testbox`, `testpins`).
  Test support is never imported by production code.
- A package is imported by its own name. An alias is written only where
  Go forces one, the name taken by another import of this repository or
  of the standard library, or by a declaration of the file's package
  (`execport` beside `os/exec`, `runexec` where the package declares
  `run`); where a file's own package has the name, which Go allows but
  reads as itself (`rungit` in a package `git`); and then only under the
  one name the architecture test gives that package. The API's generated
  packages are imported as their service and major version (`buildv1`,
  `pluginv1`). Held by: `TestARepositoryPackageIsImportedByItsOwnName`,
  which leaves out only the generated `*.pb.go` and `*.connect.go`.
- A binary is `cmd/<binary>` of its module (`cmd/frontseat-box`,
  `specs/cmd/gate`); a `main` anywhere else is refused by
  `TestEveryPublicPackageIsInAnSDKOrOnTheList`. *Target*: each is a thin
  `main` over a package of its module's, as `cli/cmd/frontseat` is over
  `cli/internal/cmd` and `cmd/frontseat-box` over
  `workspace/box/supervisor`; `specs/cmd/gate`, `specs/cmd/prepare-modules`
  and `cmd/frontseat-server` are not yet, and nothing checks it.
- Every path of this repository a file names is there
  (`TestEveryPathAFileNamesIsThere`); nothing is reserved, as a package
  that declares nothing or a directory of a README alone
  (`TestNothingIsReserved`); `mise.toml` writes out no list of modules,
  packages or plugins (`TestMiseWritesOutNoModuleOrPlugin`); and what
  must be said twice, because a tool reads it where it is, agrees
  (`TestWhatIsSaidTwiceAgrees`).

## Nothing written twice

- One implementation of each thing, tests included. Before writing a
  helper, look for it; when a second caller needs it, move the first to
  where both can use it.
- Held by: jscpd at 50 tokens over Go and Rust, tests included, no source
  exceptions and no `jscpd:ignore` markers, in `mise run check`. Two
  implementations written apart are found by review.

## APIs

- A contract holds only what is served and proven: nothing unserved, no
  `reserved`, no field kept for later. No backwards compatibility until
  Frontseat is public: a change replaces what was there. Not held: a
  command line and a control plane say nothing to each other of the
  contract each was built for. Where a change replaced what was there,
  as when the fields of `WorkspaceStatus` were numbered anew, a command
  line built before reads a newer server's answer wrongly and in
  silence, and is not refused by name.
- Calls are named `Describe` (never `Get`), `List`, `Create`, `Update`,
  `Delete`, `Wait`, `Stream…`, `Cancel`, and a few named verbs (`Plan`,
  `Exec`, `Pause`, `Resume`, `Set`). Every call has its own request and
  response; a response wraps its resource in a field named for it.
- An id the server mints is `<resource>_id`; a name the caller chooses is
  `name`. Identifying fields are `REQUIRED`; fields the server sets are
  `OUTPUT_ONLY`.
- A `List` pages: it takes `page_size` and `page_token` and answers its
  list and `next_page_token`, empty on the last page
  (`core/page`), whose `All` is a server's one reader of every
  page of another's List; the Go SDK hands every list as an iterator
  that asks for a page at a time (`Collect` gathers one). A
  `Create` that a retry would make twice takes a `request_id`, and the
  same id sent again returns what the first call made; one keyed by a
  name the caller chooses, or by a plan's `etag`, is that already.
- Long-running work: Create returns at once, with every id a caller follows
  it by (a run's and a release's `build_id`), Describe reads, one unary
  Wait returns when it has ended, and `Stream<X>Events` and
  `Stream<X>Logs` follow it. Work that ends but stays readable is
  cancelled; a resource that is gone is deleted.
- A resource that can fail says why in one string field; its state enum is
  nested in it. Times are `Timestamp` named `*_time`; lengths of time are
  `Duration`.
- Errors carry a canonical code and `ErrorInfo{reason, domain}`, a domain
  per service; something refused by name has a reason that says so
  (`core/refusal`), and every reason a server gives is named
  in the contract of the call that gives it, which a client reads it by
  (`frontseat.Reason`), never by the message. Held by:
  `TestEveryReasonAServerGivesIsNamedInItsContract`, which holds a
  reason to the contract of its domain, and
  `TestEveryReasonACallGivesIsNamedInThatCallsContract`, which holds it
  to what the contract says of the call, where the source says which
  call gives it; their controls `TestAReasonNoContractNamesIsFound` and
  `TestAReasonItsCallsContractDoesNotNameIsFound`. A call's contract
  is its comment, its service's, its file's header, and the Errors of
  a call it says it refuses as ("as for PlanRelease"). Not held: a
  reason given through a value or a method several types have, or by
  what a handler calls in another package (`build/engine/wire`,
  `engine/evaluate`, `backstage`), each held to its domain and to no
  call; and one lost where a service says on what another refused.
- A call or a field may be served by an enterprise server alone, or only
  where the operator has configured what serves it; its comment in the
  contract says so. A server that does not serve it refuses it by name,
  `UNIMPLEMENTED` with `ErrorInfo{reason: <WHAT>_NOT_SERVED}` in the
  service's domain, and never ignores it: no other code and no other
  suffix, a capability a driver lacks (`CAPABILITY_NOT_SERVED`) and what
  an operator did not configure (`IMAGE_NOT_SERVED`, `FETCH_NOT_SERVED`)
  alike. A spec proves the refusal, with a control showing it served
  where it can be. Held by: those specs.
- A contract names no other contract's types: what two need is
  `frontseat.type.v1alpha1`'s (an entity's reference, a version's bump).
  What is served by nothing, as what a runner is told
  (`frontseat.runner.v1alpha1`), is no API and is generated for the
  server alone; so is what one part of the server serves another alone,
  a box's supervisor's source API (`frontseat.source.v1alpha1`), on a port of
  its own (`Source` in `core/ports`) that no route of the control plane's
  leads to, the one that carries a caller to a port of a sandbox
  neither.
- A change to the plugin contract raises `ABI` in the SDK and the host's
  range in the same change; the conformance fixtures name the number.
- Held by: the API's rules over the contracts as Buf builds them
  (`specs/architecture/api_test.go`): allowed verbs, a request and a
  response of its own, only `Stream` calls stream, a response wraps its
  resource, identifying fields are required, a List pages, no `reserved`,
  every message reached by a call, one failure shape, times and lengths
  of time, a contract imports only shared types, a Create can be sent
  again, every field of a message no request carries is `OUTPUT_ONLY`
  (read in answers only, so a resource's spec the caller chose is
  marked so too), and a handler in the server for every call; each with
  a fixture it refuses and one it allows. Not held: a field the server
  sets in a message a request does carry, which a reviewer reads; a
  call's own response, whose resource says who sets it; and the shared
  types (`frontseat.type.v1alpha1`), which a plugin writes as well as a
  server.

## Security

- **A checkout is input from outside.** Git is run over one told to run
  nothing it names and given nothing of git's from the environment, except
  what the control plane tells a sandbox; where a remote is reached, git
  fetches from and pushes to the address it was given alone, and a
  repository's own settings that would reach another address, or reach it
  otherwise than the sandbox says, are refused by name (`common/git`).
  Each claim is proven by a fixture that plants the thing beside git asked
  plainly, which follows it; the package doc lists what is not held.
- Whatever a caller, a store or a file names is checked before it reaches
  a file, a process or a runtime; what reaches a command line is read by
  its own parser first and passed after `--`.
- A refusal never repeats what it refused: a value may hold a token.
- Credentials stay outside sandboxes, except a test's disposable
  credentials for its own services. Not held: a credential kept for a
  host over https goes with a request a sandbox sends to that host and
  port in the clear too, since OpenShell's gateway has no rule that asks
  for TLS (`TestTheGatewayStillSendsACredentialInTheClearWhereASandboxAsks`).
- **A grid that asks who a build daemon is, is told by a token the daemon
  reads from a file** (owner, 2026-11-16): its settings name the file
  (`grid.token`), with a PEM file of the grid's authorities
  (`grid.authorities`), for the grid and its asset service alike
  (`build/engine/exec/access`, `docs/build-settings.md`). A token is told
  only to a grid known by authorities the daemon was named: the system's
  (`grid.tls`) are chosen by the environment, and a variable would
  choose who is told
  the token. The token is a JSON Web Token that admits its bearer to the
  grid and nothing else, lives for minutes, and is replaced, the file
  whole and by a rename, by whoever was given it: the daemon knows
  nothing of where it comes from. It is sent to the grid and to the
  asset service `grid.assets` names; never in the clear, never an argument
  or an environment variable, and no refusal repeats it. Whatever the
  daemon's sandbox runs as the daemon's user can read the file: a fix, a
  launched program, a shell. So the token is one that may ask the grid
  for what a build asks and may write no result others rely on; that is
  the grid's authorizers' to hold, and frontseat cannot check it. A grid
  that does not admit the daemon, one that cannot be asked over TLS as
  it was told, and a token that could not be read are each said as what
  they are and not waited for as a grid not up yet; a grid that stops
  admitting the daemon while it builds says so of the action asked for,
  and nothing of that action is kept. That a grid could not be asked over
  TLS is known by what TLS said to the daemon (a certificate not
  verified, an answer in the clear or not in HTTP/2, an alert of
  refusing, during the handshake or after it), never by a grid's words;
  and
  neither the grid nor its asset service is reached through a proxy the
  environment names. Held by: `TestATokenIsNotSentInTheClear`,
  `TestSettingsThatAreWrongAreRefusedWhenTheyAreRead` (settings that
  would send a token in the clear, or to a grid known by the system's
  authorities, or name a file that cannot be read, are refused when the
  daemon starts),
  `TestAGridThatCannotBeAskedOverTLSIsNotOneThatIsNotUpYet`,
  `TestAGridThatRefusesTheDaemonsSideOfTLSIsNotWaitedFor`,
  `TestAGridThatCannotBeAskedAsToldIsNotWaitedFor`,
  `TestAGridsOwnWordsAreNotTakenForTheDaemonsTransport`,
  `TestATokenThatCouldNotBeReadIsNotTheGridsRefusal`,
  `TestAnAssetServiceThatCannotBeAskedOverTLSIsSaidSo`,
  `TestAnEnvironmentsProxyIsNotTakenToTheGrid`, and actions run through
  stock Buildbarn asking as such a grid does
  (`TestAnActionRunsOnAGridThatAsksWhoTheDaemonIs`,
  `TestAnActionAskedForWithATokenThatRanOutIsNotAdmittedAndRunsOnceItIsRenewed`).
  Not held: what a dial learns of its TLS is one record for all its
  connections, so one answered hides another's refusal; a refusal is not
  waited for though it may be a server's for a while (a front showing a
  certificate of its own making until its real one is loaded, or
  answering handshake_failure until it is ready), and the daemon is then
  refused at its start; a server that asks for a certificate of the
  daemon's and closes without an alert is waited on as not up; and Go's
  GODEBUG settings shape the dial's TLS, though not its authorities
  (`build/engine/exec/access`).
  Not served: a token told to a workspace's sandbox, which is still told
  of an unauthenticated grid alone; a certificate of the daemon's own; a
  server name other than the address's; a token the daemon renews itself;
  an asset service asked otherwise than its grid is; a token for a grid
  known only by the system's authorities; a bearer token that is no JSON
  Web Token, or a key sent in a header of a service's own.
- What deletes says, in its own code, why the thing is its own to delete.
- Whatever a goroutine uses is closed only after it has stopped; tests run
  with `-race`.

## Done means

- `mise run check` passes, and `mise run test` with the local stack up,
  which runs every build spec whose key has no recorded pass and says
  how many it did not run; `mise run test:all` runs every one of them.
  Say so where one could not be run, and why.
- The use case has a spec, seen failing before the code, with its control.
- What a change costs is measured; code on a path every build takes has a
  budget of time and allocations, held by `mise run check`: its
  allocations wherever its test runs, its time only by the gate's
  budget command, which runs nothing beside it
  (`testsupport/testbudget`).
- This file, the `AGENTS.md` of the part changed, `README.md` and
  `CONTRIBUTING.md` say what is now true.
- Someone who did not write it has reviewed it, and nothing they found is
  open. The answer says what was not done.

## Commands

```
mise install              # the pinned tools
mise run build            # Frontseat into dist/, and the box image, tagged frontseat-box-image:local too
mise run build:programs   # Frontseat's programs and plugins into dist/, and no image: what a job builds
mise run ready            # whether the local stack can be started from this checkout
mise start                # build, then bring the local stack up from this checkout, on its own box (never `mise up`)
mise stop                 # bring the local stack down, whichever checkout started it
mise run check            # what must always pass; needs no stack
mise run test             # every package whose tests can ask for the local stack, against it, but the build specs that passed with the same key; check runs the rest
mise run test:all         # the same, every build spec among them
mise run go:test -- ARGS  # go test with ARGS, over the wasm modules of this checkout, against the local stack
mise run protos           # lint the contracts and regenerate their Go and Rust
mise run bench            # measure what is budgeted
mise run perf             # hold Frontseat to Bazel on the local grid
mise run compare          # time one workspace with Frontseat and the other build tools
mise run docs             # build the TechDocs site into site/
mise run docs:serve       # serve the TechDocs site on http://localhost:8000
```

## Shared libraries

| Where | What it holds |
|---|---|
| `sdk/go` | The Go SDK's one client (`frontseat.New`), of a control plane or of a build daemon (`Here`), the one reading of a refusal (`Error`, its `Reason…` constants held to what the servers give by `TestEveryReasonAClientIsGivenIsOneTheGoSDKNames`), every list and log as an iterator (`Collect` gathers one), the one reader of a refusal's reason (`Reason`) and of a workspace's name (`IsWorkspaceName`) |
| `sdk/go/api` | The API's generated Go and Connect clients and handlers |
| `sdk/go/entity` | Entity references: the one parser and formatter, for a file (`Ref.String`), as a pattern (`Pattern.String`), on a line (`Short`) and among a workspace's entities as briefly as each is found again (`Among`) |
| `sdk/go/enum` | A value of the API's enums by its own name (`Name`: `BUILD_FAILURE`) or in words (`Word`: `own change`): the SDK's, the command line's and the server's |
| `sdk/go/bearer` | A token presented to its origin alone, following no redirect, and never in clear to another machine (`Private`, `ErrInClear`), and what an origin is (`Of`): the SDK's and the server's |
| `sdk/plugin` | The plugin SDK: contract types and their constructors, repository access and paths, strict readers, a refusal (`Error`) and its decoder, findings read from what a check printed; `examples/make.rs`, the plugin an author starts from |
| `common/git` | Git, run hardened over a checkout, and remotes read |
| `core/telemetry` | OpenTelemetry providers, propagation, logs, measurements |
| `build/engine/model`, `.../wire` | Build labels, coordinates; their protobuf conversion; the one diagnostic (`model.Mistake`: repository, file, line, rule, reason, message, help) and the one way it is sent (`wire.Failure`) |
| `build/engine/pluginhost` | Wasm calls, read tracking, plugin-answer validation |
| `core/httpserver` | A server command's HTTP listener and request lifetime |
| `core/image` | An image's reference, read by Docker's own parser, and what the container runtime says an image is started with (`Started`) |
| `common/runner/testservice` | What a service for tests is held to, for the build daemon and the runner |
| `common/confine` | How a worker starts and confines an action (`frontseat-confine`) |
| `build/engine/exec/here` | A command made ready to run where the build daemon is, with the grid's tools: a fix, and what publishes |
| `core/plain` | Text and names that every reader reads alike: the one reader of a name from outside, a host (`Hostname`), its origin (`OriginOf`, `Ruled`), a path, a program, a parameter, a secret |
| `common/record/records` | A directory of records, each written whole and read strictly: the control plane's workspaces and credentials, the sandbox service's sandboxes, a workspace's manifest (`Write`) |
| `core/secretfile` | A secret read from a file and a directory that are the server's alone |
| `workspace/server/backstage` | The Backstage catalog the control plane resolves entities through |
| `core/refusal` | A refusal by name: its code, `ErrorInfo` reason and the domain of each service |
| `core/poll` | Asking again at an interval until what is asked is done (`Until`), or so many times (`Tries`): the server's, the stack's and their test support's one loop of it |
| `core/keyed` | A lock for each key, kept while anyone holds it or waits for it and let go of after (`Locks`): the control plane's making of a workspace by its name, and the build daemon's bringing of a tool's tree |
| `core/lockfile` | A directory taken for one process by the lock of a file in it (`Try`), waited a moment for where it is held for an instant by what is no owner of it (`Take`): a build daemon's state directory and the directory of its builds |
| `core/page` | A List cut into pages, by `page_size` and `page_token`, and every page of another's List gathered (`All`) |
| `common/vcs`, `.../vcs/chosen` | What a workspace asks of a version control system, and the one that is used |
| `common/record`, `common/record/manifest` | A workspace's repositories and entities as they are recorded, and the manifest in its directory (`.frontseat/workspace.yaml`) that what fills it writes and a build reads |
| `build/daemon/directory` | A directory as a build reads it: what its manifest records, and its repositories' history |
| `common/told` | What a box's supervisor is told of what a workspace is asked for |
| `stack/local` | What the local stack is, read from its files: the workers' image and platform, what a sandbox is told; the checkout a program is started at (`Checkout`); the directory the command line keeps what it keeps in, and the owner's token and server files beneath it (`Config`, `TokenFile`, `ServerFile`); the container runtime's architecture (`Architecture`, `GOARCH`) and the stack's Podman (`Podman`), each asked one way |
| `core/ports` | Every port a box and the local stack are reached on, and where a box's sandbox keeps its lock, its build settings and its build daemons' state |
| `testsupport/*` | Test facilities: pins, Wasm modules, fixtures (`testfiles`, `testforge`, `commits`), budgets |
| `stack/testsupport/*` | The local stack's test facilities: the box, the gateway, the grid and the owner's token a test is given |
| `specs/buildtest`, `workspace/server/controlplanetest` | A build started for a test with what fills its directory beside it, and a control plane as `frontseat-server` starts one |
| `sandbox/testsupport/drivertest` | What any sandbox driver is tested with: the conformance, a running sandbox of the test's own, the driver that holds sandboxes in memory, and a connection to a port that keeps how it was used (`Watched`) |
| `sandbox/testsupport/testcontainer` | A sandbox driver over the container runtime, for a server's tests that need a runtime; no program makes a sandbox with it |
| `sandbox/testsupport/testsandbox` | The sandbox API's client and a tunnel to a sandbox's port, for tests: the SDK has none |
| `sandbox/testsupport/testbuild` | The build daemon of a workspace's sandbox, reached by a test from outside as the workspace's owner can: started by a command in the box, found by what it says of itself there, asked over a port carried into the sandbox; taken only where it is the box's one daemon, of the workspace's directory, and answers to its token, and let go of when the test ends |
| `testsupport/testwire` | A test's one way to a generated client over the wire, for what the SDK does not serve |
| `specs/cmd/gate`, `specs/cmd/prepare-modules` | The gate programs, and what builds the plugins for the tests and for `dist/` |
| `specs/architecture` | The architecture test: the repository's rules, its catalog, its imports and what is public |

A helper that is in two places is a defect: move it here and delete the
copy.
