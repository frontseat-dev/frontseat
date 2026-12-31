# Working in this repository

Read the applicable build, specs or plugins AGENTS.md before editing.
The optional local grid lives in `grid/buildbarn`. Only the embedded
worker's service process uses the container API. Ordinary commands need
no container engine. Keep the CLI independent of managed workspace
selection and platform credentials.
`TestBuildCLIHasNoPlatformCommands` and `TestClientProductionDependencyClosure`
check this boundary.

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

Use `mise run build` for the CLI and plugins, `mise run check` for static
checks and tests, and `mise run test` for the test suites. Use `mise start`
and `mise stop` for the optional Compose grid. See CONTRIBUTING.md for the
REAPI integration checks. Report any checks that could not run.

- **Infer inputs from native tooling by default** (*target*). Ask the
  pinned tool for its resolved configuration, dependencies, inputs and
  outputs. Use the same discovery logic locally and on the grid. Only
  parse project files when a tool cannot supply a necessary fact or
  needs that fact to start. Document the gap and test the smallest
  possible reader against the tool. Report tool failures directly.
  Reserve manual declarations for inputs that cannot be inferred, such
  as a fixture selected at runtime. See the
  [plugin author guidance](sdk/plugin/README.md#infer-inputs-with-the-native-tool).
- **A test is given its package's own directory, and what its project
  depends on**: its program, every file of its package's directory and
  its `testdata`, as the go command runs a test there, and what the
  build hands it (other modules, its module's fetched dependencies). What
  it reads beyond that and the plugin cannot yet infer, its Component's catalog file names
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
  `TestAnActionOfARepositoryIsOneActionWhereverTheRepositoryIs`,
  `TestWhatAnActionIsHandedOfAnotherRepositoryIsOneActionWhereverEitherIs`,
  `TestTwoPlacesOfTheWorkspaceAtOnePlaceOfTheRootAreRefused`,
  `TestARepositoryWithinAnothersIsRefused`,
  `TestACheckAndItsFixAskMiseForTheirEnvironmentOnce`,
  `TestAFixOfARepositoryInAWorkspaceIsGivenWhatItsCheckIs` and
  `TestAPublishOfARepositoryInAWorkspaceIsGivenWhatItsActionsAre`.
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
  `FRONTSEAT_ENDPOINTS`, the services a test is given;
  `FRONTSEAT_TEST_SRCDIR`, where a test's repository is, from where it
  runs (the gate gives its root whole), so that no test looks up for it
  (`TestATestIsToldWhereItsRepositoryIs`, `TestNoTestLooksUpForWhatItReads`,
  `TestWhatATestIsToldOfItsRepositoryIsSaidByOneName`). A build daemon
  is told by a file of settings, which the flag that starts it names
  (`frontseat daemon --settings`, `docs/build-settings.md`): the one
  thing a program is told that is no flag, since whoever starts the
  daemon and the daemon read it alike, and a daemon told other settings
  is another.
- The CLI keeps daemon settings and state under `$XDG_CONFIG_HOME/frontseat`
  or `~/.config/frontseat`. Never trust settings writable by others.
- **An observed action is kept by what it touched.** Every action that
  reaches no network runs where what it touches of its input root is
  recorded (`observe=v2`): every file it read by content and mode, each
  proven metadata-only file lookup by kind, size and executable bit, every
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
  `TestAMissAsksTheGridForNoResultWhoseListedRecordDoesNotHold`,
  `TestTheRecordsAnIndexNamesAreReadInBatches` and the integration spec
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
  build. Targeted builds may limit grid evaluations to selected projects
  and their providers. A plan that discovers unresolved dependencies
  expands the scope before execution. A partial plan is only reused for
  the same targets. Whole-workspace requests and graph queries evaluate
  every project. Each project is planned from what its tool said, a file it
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
  project of the same repository requires a recorded read of the provider
  manifest. Observation-capable workers must report the evaluation read.
  On plain workers the plugin host must record a successful read of that
  exact file by the consuming Plan. A glob or a missing file never counts.
  Held by `TestPlainWorkersRequireThePlanToReadTheExactProviderManifest`. `--only evaluate` is refused as a name no action has.
  Held by: the specs of `build/engine/evaluate/evaluations_test.go`
  and `build/engine/pluginhost/evaluation_test.go`,
  `TestAnEvaluationIsGivenTheRepositoryAsEveryActionSeesIt`,
  `TestWhatEvaluationsLeaveAProjectBeyondWhatItsPlanIsGivenFailsByName`,
  `TestAnEvaluationsFileLargerThanAPlanIsGivenIsNotBrought`,
  `TestAPlanMayDeclareFurtherEvaluationsForFourRounds`,
  `TestABuildEvaluatesEveryProjectWithAnEvaluation`,
  `TestTargetedEvaluationIsScopedToTheRequestedProjects`,
  `TestAnEvaluationThatFailsFailsOnlyABuildThatReachesIt`,
  `TestAnEvaluationThatFailedFailsOnlyWhatReachesItsProject`,
  `TestAReleaseThatReachesAProjectThatCouldNotBePlannedIsRefusedByName`,
  `TestABuildThatReachesNoProjectThatCouldNotBePlannedPassesAndOneThatRequiresItFailsNamingWhy`,
  `TestAProgramThatReachesNoProjectThatCouldNotBePlannedRunsAndOneThatRequiresItIsRefused`,
  `TestABuildOfOnlyAnEvaluationIsRefusedAsNoActions`,
  `TestARunAndAReleaseWorkOnWhatAPlanDeclares` and the integration specs
  `TestAnEvaluationRunsOnAWorkerAtTheGridsRoot` and
  `TestAPlansRequirementOfASiblingIsHeldToWhatTheWorkerSawRead`. Not
  held: that an evaluation walks everything that decides its project's
  closure is the plugin's word.
## Entities

- The catalog uses Domain, System, Component, API, Resource and Location
  (no Template, User or Group). One Domain, `frontseat`, is the product
  and its release unit, saying `grouping: synced`: every component of
  its Systems releases at one version and one tag,
  `frontseat@<version>` (`tag: "{unit}@{version}"`). Its Systems are its functions (`build`,
  `plugins`, `grid`, `clients`), written in the
  root `catalog-info.yaml`. A System and the Domain are entities, never
  directories: what is part of one says so (`spec.system`, `spec.domain`),
  in this repository or another. `specs` is part of no System; `api`,
  the public contracts, is part of `clients`.
- Every entity is in the Backstage namespace `frontseat`
  (`metadata.namespace`), and a reference in a catalog file is written
  bare, read in that namespace. An entity is one by its ref, the triple of
  its kind, namespace and name, which is unique in the repository: a
  Component and a System may share a name (`component:build`,
  `system:build`). A plugin is named `<x>-plugin`, an API `<x>-api`, an
  SDK `go-sdk` or `plugin-sdk`; its directory is the last element of its
  natural name (`plugins/go` is `go-plugin`, `sdk/go` `go-sdk`,
  `api/build-proto` `build-api`). Held by:
  `TestEveryEntityOfThisRepositoryHasARefOfItsOwn`.
- A Component owns the projects beneath its directory; nothing else owns
  projects. One directory per Component; a Component inside another's
  directory is only where it says `subcomponentOf`. A directory at the
  `docs/` holds the TechDocs site and is no Component.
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
  (`build/engine/evaluate/services.go`).
- Every catalog file is listed by the root `Location`, which Frontseat never
  follows: it finds catalog files by name. Every entity a catalog file names
  exists. Held by: `TestThisRepositorysRootLocationListsEveryCatalogFile`
  and `TestEveryEntityThisRepositorysCatalogNamesIsInIt`.
- A program built from source is a dependency no go.mod says: a file
  that has go build, run or install one says what of whose
  (`fromSource`, `specs/architecture/builds_test.go`), and test support
  never does it.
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
  `frontseat release` exits 1; made again at the same commit it sends what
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
  (`build/execution/publish`, beside a fix in
  `build/execution/here`) and never on the grid, with the tools the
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
  checkout it was given (`lifecycle.Alone`,
  `TestADirectoryWithNoManifestIsACheckoutAndOneWithItAWorkspace`), as
  this repository's own job does, which runs `frontseat build`, `test`
  and `release` and starts no daemon by hand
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
  `frontseat build --config production --only package`. Two artifacts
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
  internal key stays the same. Any other tag of a moving unit changes the key.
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
  `TestANeededUnitStandingAtItsReleaseHoldsAndAReleaseMadeAgainKeepsItsKey`,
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

The SDK is public. Keep all other implementation packages internal to
the repository. Keep go.work, moduleOrder and the catalog in sync.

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
- Only public SDK packages may be imported by other repositories.
- Generate the SDK, build, plugin and runner bindings with `mise run protos`.
  Commit generated bindings with their contracts.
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
- Test support for one package lives beside it, as in `reapitest`.
  Shared helpers live under `internal/testing/`. The daemon fixture is
  `specs/buildtest`. Production code imports no test helpers.
- A package is imported by its own name. An alias is written only where
  Go forces one, the name taken by another import of this repository or
  of the standard library, or by a declaration of the file's package
  (`runexec` where the package declares
  `run`); where a file's own package has the name, which Go allows but
  reads as itself (`rungit` in a package `git`); and then only under the
  one name the architecture test gives that package. The API's generated
  packages are imported as their service and major version (`buildv1`,
  `pluginv1`). Held by: `TestARepositoryPackageIsImportedByItsOwnName`,
  which leaves out only the generated `*.pb.go` and `*.connect.go`.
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
  `Exec`, `Pause`, `Resume`, `Set`). Only
  `frontseat.workspace.v1alpha1.WorkspaceService.AddWorkspaceSources`
  uses `Add`. Its resource is the workspace, as checked by
  `TestOnlyWorkspaceServiceCanAddWorkspaceSources`. Every call has its
  own request and response. A response wraps its resource in a field
  named for it.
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
  name the caller chooses is already idempotent.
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
  a call it says it refuses as ("as for ListEntities"). Not held: a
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
  build engine alone.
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
- **A grid that asks who a build daemon is, is told by a token the daemon
  reads from a file** (owner, 2026-11-16): its settings name the file
  (`grid.token`), with a PEM file of the grid's authorities
  (`grid.authorities`), for the grid and its asset service alike
  (`build/execution/access`, `docs/build-settings.md`). A token is told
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
  (,
  ).
  Not held: what a dial learns of its TLS is one record for all its
  connections, so one answered hides another's refusal; a refusal is not
  waited for though it may be a server's for a while (a front showing a
  certificate of its own making until its real one is loaded, or
  answering handshake_failure until it is ready), and the daemon is then
  refused at its start; a server that asks for a certificate of the
  daemon's and closes without an alert is waited on as not up; and Go's
  GODEBUG settings shape the dial's TLS, though not its authorities
  (`build/execution/access`).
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

- The use case has a spec, seen failing before the code, with its control.
- What a change costs is measured; code on a path every build takes has a
  budget of time and allocations, held by `mise run check`: its
  allocations wherever its test runs, its time only by the gate's
  budget command, which runs nothing beside it
  (`internal/testing/testbudget`).
- This file, the `AGENTS.md` of the part changed, `README.md` and
  `CONTRIBUTING.md` say what is now true.
- Someone who did not write it has reviewed it, and nothing they found is
  open. The answer says what was not done.

## Shared libraries

| Where | What it holds |
|---|---|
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
| `build/execution/here` | A command made ready to run where the build daemon is, with the grid's tools: a fix, and what publishes |
| `core/plain` | Text and names that every reader reads alike: the one reader of a name from outside, a host (`Hostname`), its origin (`OriginOf`, `Ruled`), a path, a program, a parameter, a secret |
| `common/record/records` | A directory of records, each written whole and read strictly: the control plane's workspaces and credentials, the sandbox service's sandboxes, a workspace's manifest (`Write`) |
| `core/refusal` | A refusal by name: its code, `ErrorInfo` reason and the domain of each service |
| `core/poll` | Asking again at an interval until what is asked is done (`Until`), or so many times (`Tries`): the server's, the stack's and their test support's one loop of it |
| `core/keyed` | A lock for each key, kept while anyone holds it or waits for it and let go of after (`Locks`): the control plane's making of a workspace by its name, and the build daemon's bringing of a tool's tree |
| `core/lockfile` | A directory taken for one process by the lock of a file in it (`Try`), waited a moment for where it is held for an instant by what is no owner of it (`Take`): a build daemon's state directory and the directory of its builds |
| `core/page` | A List cut into pages, by `page_size` and `page_token`, and every page of another's List gathered (`All`) |
| `common/vcs`, `.../vcs/chosen` | What a workspace asks of a version control system, and the one that is used |
| `common/record`, `common/record/manifest` | A workspace's repositories and entities as they are recorded, and the manifest in its directory (`.frontseat/workspace.yaml`) that what fills it writes and a build reads |
| `build/grid` | Local storage provider for the daemon’s REAPI and ByteStream services |
| `build/daemon/directory` | A directory as a build reads it: what its manifest records, and its repositories' history |
| `internal/testing/*` | Test facilities: pins, Wasm modules, fixtures (`testfiles`, `testforge`, `commits`), budgets |
| `internal/testing/testwire` | A test's one way to a generated client over the wire, for what the SDK does not serve |
| `specs/architecture` | The architecture test: the repository's rules, its catalog, its imports and what is public |

A helper that is in two places is a defect: move it here and delete the
copy.
