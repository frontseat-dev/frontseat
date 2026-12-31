# Build execution in Phase 1

With no [build settings](build-settings.md) file, the CLI runs ordinary
actions locally using the installed plugins and a private disk cache.
Local execution assumes a trusted checkout. Configuring a remote grid
selects REAPI execution and enables local caching of requested remote
outputs. Enterprise features below remain design work.

## Package boundaries

```text
cli/                      command parsing and output
build/
  daemon/                 service, directory, lifecycle, settings
  engine/                 catalog, evaluation, graph, plans, plugins, releases
  execution/              actions and executor interfaces
    cache/                shared in-memory action answers
    stage/  schedule/     input assembly and dependency ordering
    reapi/                request preparation, transport and results
    run/  tools/          execution and tool acquisition
    fix/  program/  publish/
  grid/
    embedded/  storage/   local runner and persistent Buildbarn storage
    internal/             embedded process lifetime and storage protocol
internal/testing/         private helpers shared across Go packages
grid/buildbarn/           optional Compose deployment
```

The daemon chooses where actions run. The engine can evaluate a project
without linking an executor. Both execution modes use the same action
definition and result cache. The cache and the REAPI client each depend
on the execution interfaces and can change independently.

The cache looks up an action before preparing its input tree, then by
the executor's prepared key. Both lookups include the requested evidence
through `answerOptions`. A request for changed files, observed reads or
a different stdout limit can require a new result even if the underlying
command is identical. Policy decisions are applied to the evidence after
lookup, so promoting a rule can reuse an existing result.

Frontseat prepares the same REAPI command and inputs for embedded and
remote execution. The optional Compose grid runs upstream `bb_runner`.
The toolchain image contains no Frontseat program. Standard workers need
a POSIX shell, env, mkdir, rm and the tools required by the action. The
daemon stages a setup script for working paths, environment and test
reports. The script participates in the input digest. The daemon checks
the action cache by exact key without requiring worker file-access reports.

The client sends resource estimates as optional `frontseat-cpu` and
`frontseat-memory-bytes` gRPC metadata on Execute. Changing an estimate
leaves the action digest intact. Other REAPI services can ignore the
metadata. The [Compose grid](../grid/buildbarn/README.md#worker-capacity)
forwards both values to the scheduler for admission across queues.

### Test inputs and cache reuse

Keep package tests and their local fixtures beside the implementation. Use
`testdata/` for package fixtures. Declare extra files and generated outputs
under [`test.inputsByAction`](configuration.md) on the consuming package.
For example, only `go.test/settings` in the daemon reads the settings guide.
Shards share their package's declared inputs.

| Go test package | Runtime inputs beyond its package and dependencies |
|---|---|
| `specs/build` | Tool pins, Go SDK module files, plugin outputs, SDK examples and the valid apko, Cargo, Crossplane and gib fixtures |
| `specs/checkout` | Repository files and the plugins selected by the root `frontseat.yaml` |
| `specs/architecture` | Repository files for structural checks |

Keep tests that copy the checkout in `specs/checkout`. The other acceptance
tests build small workspaces from fixtures. Editing an unrelated document
then leaves their inputs unchanged.

In an isolated copy of the confinement module on Buildbarn, repeating
`fs test //common/confine:go.test/. --output json` reused all five actions.
Editing only the repository README kept all five cached. Editing the Go
source reran test compilation and execution and reused the three dependency
actions.

### Local dependencies discovered during planning

When a plugin replaces a project's requirements, Frontseat verifies each
same-repository dependency against the provider's manifest. On workers
that report file access, the evaluation must have read it. On plain
workers, the plugin must read the exact file through the host during
planning. The host records the content digest and checks it on reuse.
Listing a directory or looking up an absent file does not qualify.

### Source comparisons

| Project and revision | Source | Design applied here |
|---|---|---|
| Bazel 94776af184 | `src/main/java/com/google/devtools/build/lib/remote/BUILD` | Separate shared remote types from specialized storage code. |
| Buck2 903bfd7a61 | `app/buck2_build_api/src/actions/execute/action_executor.rs` and `prelude/go/compile.bzl` | Select an executor separately from Go package compilation. |
| Pants 511d4a7de5 | `src/python/pants/backend/go/goals/check.py` | Let checks reuse compilation work. |
| Please 1419d4aa2f | `src/cache/async_cache.go` | Wrap an executor with reuse logic in a separate package. |
| Nx 995f5ba0f9 | `packages/nx/src/native/cache/cache.rs` | Keep output handling separate from cache lookup. |
| moon 97113e0783 | `crates/action-pipeline/src/action_runner.rs` | Give execution a declared action and a run context. |
| bob b7a57f2f9b | `pkg/nix/cache.go` | Isolate persistent storage from command handling. |
| rules_go f9689452ce | `go/private/actions/archive.bzl` | Compile against package inputs and dependencies. |
| rules_rust d46392a2c9 | `rust/private/clippy.bzl` | Collect inputs for checks through the same machinery used to build. |

The same boundary applies to test data. Bazel binds runfiles in
`TestActionBuilder.java` at 94776af184. Buck2 passes resources to the
test command in `prelude/go/go_test.bzl` at 903bfd7a61. Pants merges test
inputs into a digest in `src/python/pants/backend/go/goals/test.py` at
511d4a7de5. Please separates runtime data in `src/core/build_target.go`
at 1419d4aa2f. The Go and Rust rules supply runtime files through
`go/private/rules/test.bzl` at f9689452ce and `rust/private/rust.bzl`
at d46392a2c9. Frontseat gives each test package its own runtime inputs.
Nx tracks task inputs in `packages/nx/src/hasher/hash-task.ts` at 995f5ba0f9
and moon matches them in `crates/task/src/task.rs` at 97113e0783. Like
bob's store in the table above, cache lookup relies on the caller to
choose the key. The test action selects the files before lookup.

### Selecting a retained build

Frontseat retains the digest and executable bit of a listed file read
while it was still settling. DICE checks that file's content again on
the next comparison. A matching value leaves its readers valid. A change
invalidates its readers. Other files keep their existing evidence.
Files on storage with unreliable metadata require content checks on
every new snapshot. A directory listing alone cannot authorize reuse
of those reads. This follows Buck2's separation of directory and path
dependencies in `app/buck2_common/src/file_ops/dice.rs` at `903bfd7a61`.

For ordinary builds and releases, the evaluator uses the DICE dependency
order to select actions before cloning their mutable data. Each retained
selection caches execution positions in dependency order and root labels
in request order. Test roots are replaced by their prerequisites. An
action that requires a test result still brings that test into the build.

Buck2 shares recorded analysis values through an `Arc` in
`app/buck2_build_api/src/analysis.rs` at `903bfd7a61`. Frontseat keeps
a private copy of the last ordinary build's action closure alongside
its planned events. A matching selection reuses that closure before
generator verification and version substitution. Each dispatched action
gets private mutable data. Replays read the shared plan. Each request
owns its root labels.
The planned event uses the labels directly. Tests, rules and generation
keep full root actions until their command-specific filtering is complete.

The daemon keeps the last ordinary build's planned event contents. The
evaluator gives each selection a distinct identity, including when targets,
owners or dependency order change. A weak reference lets the evaluator
retire the selection. Builds with the same selection reuse immutable plan
parts, with separate sequence numbers, times and results for each attempt.
History counts the actions present in each recorded part. Listing results
reads labels from those parts in order, even for an interrupted recording.

The daemon records every event. A stream drains available events before
waiting. Streams caught up with a running build share a notification
until the next event arrives. A build with no waiting readers creates
no notification. History allocates its encoding buffer and 64 KiB writer
on the first append and releases both on close. Reading completed records
requires neither buffer. Recovery can still append a final event to an
interrupted build. This follows Buck2's bounded
buffer reuse in `app/buck2_event_log/src/write.rs` at `903bfd7` and keeps
the periodic flush used by Bazel's `FileTransport.java` at `94776af184`.

### Evaluating declared actions

One DICE evaluation owns the action results for a scheduling attempt.
It starts with the verified successes, releases the remaining roots and
advances consumers as their prerequisites finish. DICE decides validity
once per producer. A failure blocks its consumers in declared input order.
The first failed prerequisite identifies the cause even if another failure
arrived earlier. Independent work can continue. A retry creates a new
evaluation over the immutable topology and inherits no failed results.

The scheduler assigns worker and large-action slots. Workers execute
outside the publication lock, so unrelated actions can run concurrently.
The declared graph already contains the ordered action dependencies.
Once a slot is available, DICE resolves the declared key on that worker.
It uses the ordered edges and completed values directly. Dynamic keys
can discover dependencies during computation. Declared actions already
have the complete list, so they need no second graph or request worker.
The runner receives the original task context, so cancellation reaches
the executor and its final diagnostic survives cancellation of the attempt.

When workers join, DICE freezes successful result slots with the exact
staging evidence the build used. Each subsequent evaluation can read the
same immutable snapshot and owns its new slots. Even a fully replayed
build records the values delivered. Source, environment and cache residency
must still validate before replay.

As in Buck2's `BuildKey` at `903bfd7a61` in
`app/buck2_build_api/src/actions/calculation.rs`, DICE compares successful
outputs. If an edited producer returns identical files, DICE retains the
previous output map alongside fresh input evidence. If only some files
changed, individual consumers compare their selections. Failed and
blocked actions lose their prior results.
`TestRetainedActionsCutOffEqualOutputAfterReexecution` covers recovery and
`TestDeclaredSnapshotsKeepOnlySuccessfulValuesAcrossBranches` covers
independent snapshots.

`TestActionKeySharesSuccessAndRetriesFailure` and
`TestActionKeyOnlyAcceptsSuccessfulPublishedResults` cover action keys.
See also `TestDeclaredEvaluationReleasesEachConsumerOnce`,
`TestDeclaredFailureUsesFirstFailedDependencyInReadOrder` and
`TestDeclaredValidityIsDecidedOncePerProducer`.

### Selecting actions for replay

Buck2 shares validated values through `DiceValidValue` in its DICE crate’s
`value.rs` at commit `903bfd7a61`.
Frontseat shares immutable staging evidence across verified replays.
DICE keeps the mapping from graph positions to each batch’s cache answers.
Rebuilding a smaller batch leaves earlier positions intact. The cache
still owns the results and validates their availability on every replay.
Each retained member identifies the definition, prepared answer key and
cache revision that proved their association. When a cache revision
changes or the earliest expiry is reached, the cache checks each binding
and answer against that evidence. DICE excludes invalid positions and
their consumers. After tool checks the cache pins only selected answers
in replay order. A grid reset discards all prior evidence.

Buck2 identifies a DICE transaction by a version in `versions.rs` and
`transaction.rs` at commit `903bfd7a61`. Frontseat assigns one version at
evaluation admission and carries it through planning, execution and retries.
The version orders publication within a session. It never contributes to
action keys or file equality. Reusing a selection still advances the
version of the retained plan report. A slow earlier request may emit its
own report and finish, but cannot replace a later report or staging result.
If its staging transaction starts after a newer version committed, DICE
computes from its own inputs on an isolated graph. Closing it cannot prune
the newer graph. Already running transactions keep their snapshots.
Overlapping readers share the node index until publication or invalidation
needs to write it. A changed value can still share its reverse edges.
Changing dependencies or retiring a consumer copies only the affected
reverse maps. Pruning builds its own index of reachable nodes.

Concurrent source and plugin requests use `ComputeContext`.
As in [Buck2's DICE worker](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/epoch/worker.rs),
callers share a computation by key within a live snapshot. Each shared
plugin request owns a transaction over its scope's engine. Retiring
the scope rejects new requests and lets admitted requests finish.
`TestSharedPluginScopeDrainsOnlyAdmittedWork` exercises this boundary. The last reader to leave cancels the work and
waits for it to stop. DICE checks the wait graph for cycles before a
worker waits on another key. Successful dependencies can be retained
even if their consumer fails. An atomic `ComputeMany` batch keeps
exclusive access and publishes only if every root succeeds.
`TestConcurrentRequestsMatchFreshResultsDuringFork` compares results
with a fresh evaluation while newer transactions start.

Buck2 shares a transaction across computations in its DICE crate's
transaction module at commit `903bfd7a61`. Frontseat opens one DICE
staging transaction per execution attempt that needs to compare inputs or outputs.
Staging supplies the expected values before scheduling. DICE computes
the current file identity once per repository and path, batches the files
each plugin needs and compares each selected excerpt independently.
Each attempt rechecks the requested batches, including previously failed
ones. A plugin can use its content cache to answer unchanged requests.
Only active transactions hold the snapshot and plugin callbacks.
A replayed producer needs no output comparison. When a producer runs again,
DICE checks success before comparing the complete output map. A failure
blocks consumers even if the producer returned the previous bytes. Each
worker returns a resolution bound to its evaluation and action position.
DICE publishes the value and its reuse decision together before releasing
consumers. Only the current evaluation can attest that a producer is
unchanged. The runner returns the outcome, outputs and any error.
See `TestDeclaredEqualityCannotResurrectFailedProducer` and
`TestDeclaredPublicationRequiresItsOwnResolution`.
Equal outputs keep the previous immutable map and the new execution record.
Consumers can then skip output selection while still checking their own
environment and cache entries. `TestOnlyReadersOfChangedOutputsLeaveReplay`
covers equal outputs, a partial change, eviction and a failed producer.

The following source comparisons informed that boundary.

| Checkout | Relevant implementation | Frontseat decision |
|---|---|---|
| Buck2 `903bfd7a61` | [DICE’s value.rs](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/value.rs) compares valid values. | Check validity before equality. |
| Bazel `94776af184` | Skyframe's `NodeEntry.java` tracks verified dependencies. | Keep verification on the graph. |
| Pants `511d4a7de5` | `src/rust/graph/src/entry.rs` tracks consumed generations. | Scope reuse to a particular baseline. |
| Please `1419d4aa2f` | `src/build/build_step.go` handles cache lookup and failure reporting. | Keep executor diagnostics separate from equality. |
| Nx `995f5ba0f9` | `packages/nx/src/tasks-runner/task-orchestrator.ts` tracks cache results. | Only accept verified replay answers. |
| moon `97113e0783` | `crates/action-pipeline/src/action_pipeline.rs` distinguishes aborted jobs from failures. | Keep blocked consumers distinct from failed producers. |
| bob `b7a57f2f9b` | `bob/builder.go` delegates execution and propagates errors. | Let the runner report the outcome. |

For changed or unverified output sets, each consumer supplies its selected
paths with both the expected and current values, including absence. Equal
comparisons can share an answer within the transaction.
After the workers join, DICE keeps the input dependency closure and drops
the temporary output comparisons. An attempt comparing only outputs
uses a temporary engine so closing it cannot prune the last verified
input comparisons. A superseded attempt cannot prune a newer transaction.

Analysis, planning and staging open independent DICE transactions on
one lazy engine for trusted listed reads in a daemon build. A standalone
graph query owns its scope until evaluation finishes. Each key names a
repository and path. The retained Analyze and Plan calls consult that engine
for file digests after applying their generated-source guards. Action
comparisons use the same file value for its digest, size and executable
bit. Each plugin still computes its own excerpt. Files on untrusted or
different devices are checked afresh for each comparison batch and shared
only within that batch. Each root keeps its own dependencies and baseline.
If a read contradicts a snapshot, even batches already open stop reusing
its observations. The original digest remains available for comparison.
`TestSettledValidationRequiresEvidenceOnUntrustedStorage` checks that
the mismatch costs one hash and that a later lookup rejects stale bytes.
Ordinary reads, unlisted names and checks after a write use the live
snapshot reader. A cancelled phase releases its request. Closing a reader
releases its scope and prevents new reads through that handle. Readers
already admitted in another phase can finish.
`TestPluginAndStagingReadersCloseIndependently` and
`TestValidationClosureCoversLiveReadsAndCancellation` cover these cases.
Plugin revisions and staged action projections
still have separate transactions because they advance independently.

Planning selects each round's prerequisites once with DICE. The daemon
checks worker availability and executes that selection. Retained planning
records the same selection for subsequent edits.
Evaluation roots and their prerequisites share one input index. Before
following reverse edges, DICE compares changed excerpts with the bytes
and executable mode actually staged for each evaluation. One plugin
request serves all readers of the same changed file. A whole-file edit,
an unavailable excerpt or missing evidence requires staging. For example,
a Go function-body edit can leave the module listing unchanged while the
compiler still sees the new body. Adding an import stages the listing
again. See `TestEvaluationReadersShareOneProjectionProbe` and
`TestAnEditStagesOnlyTheEvaluationsOfItsModule`.

DICE follows reverse edges from direct readers and returns affected roots in
declaration order. The grid runs those evaluations together. Each result
is a dependency of the build or query plan, even when its plugin read no
files. DICE takes the output digests and evidence of local requirements
as supplied values. Reasserting equal values keeps the plan clean.
A changed result invalidates the plan. A failed validation restores the
original observations under the request's version, so cancelling an old
request cannot overwrite newer evidence.

Grid evaluation results and staged definitions embed
[`dice.InjectedKey`](../dice/key.go). As in [Buck2's injected keys](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/api/injected.rs),
only a supplied replacement can update them. A missing input returns
`ErrMissingInjectedValue` in Go. A plugin file observation is a computed
key throughout its lifetime. Its first computation uses the plugin's
recorded read. Once cleared, it reads current source again.
`TestPluginObservationsAreComputedWhileGridOutputsAreInjected` checks
that clearing the graph preserves grid evidence and drops file observations.

When DICE rejects a plugin observation, the answer cache skips that
specific answer. A replacement still needs validation. Each retained
Plan request replaces its previous answer only after the entire plan
passes validation, so repeated edits do not accumulate old answers.
Earlier rounds can determine which evaluations run next. DICE keeps
their file observations as direct dependencies of the plan root. If
one changes, planning runs again even when the last round read no files.

An exact cache miss during edge replay belongs to that execution attempt.
Ordinary execution can still find a replacement result by definition.
When producers returned identical outputs, the scheduler deferred handing
over their files. Staging collects those files without repeating the miss.

Each reusable batch contains every prerequisite of its members. DICE
follows reverse edges from edited inputs and stops at the batch boundary.
An edit outside the batch leaves the replay order and tool checks intact.
For edits inside the batch, DICE marks affected positions in a
per-attempt bitmap and copies the stretches between them in dependency
order. If a tool check belonged to an affected action, the first remaining
action with that environment supplies the check. DICE checks each shared
requirement once in dependency order. A different environment excludes
its readers and their consumers from batch replay. Independent actions
can still replay. Tool errors stop validation and reach the ordinary
runner. The cache confirms residency and expiry again after provisioning.
If an answer expires or is replaced during that interval, DICE removes
the affected actions and their consumers from the validated order and
keeps the remaining answers aligned with their actions. This uses the
same reverse edges as an input edit and requires no further tool checks.
`TestLateInvalidationKeepsOnlyIndependentAnswers` covers this after an
earlier edit has already reduced the selection.

A check can reuse a clean report when the selection and reporter are
unchanged, the exact answer is still cached, and the plugin read no
repository files while reporting. The runner applies the current rule
policy and emits the result on every replay. Diagnostics, worker messages,
violations and failed checks require normal reporting even on cache hits.

| Implementation | Source at the reviewed commit | Lesson for Frontseat |
|---|---|---|
| Bazel | `SkyframeExecutor.java` at `94776af184` evaluates requested keys. | Start with requested roots. |
| Buck2 | `app/buck2_analysis/src/analysis/calculation.rs` at `903bfd7` computes analysis by key. | Keep the selection tied to the analysis it came from. |
| Pants | `src/rust/engine/src/scheduler.rs` at `511d4a7de5` keeps roots in declaration order. | Preserve request order separately from dependency order. |
| Please | `src/core/graph.go` at `1419d4aa` resolves targets by label. | Resolve labels when building the order. |
| Nx | `packages/nx/src/tasks-runner/create-task-graph.ts` at `995f5ba0f9` filters task dependencies. | Filter before copying action data. |
| moon | `crates/action-graph/src/action_graph.rs` at `97113e0783` maps node indexes to actions. | Keep positions in the retained graph. |
| bob | `pkg/nix/dependency.go` at `b7a57f2` keeps the first occurrence of a dependency. | Visit shared prerequisites once. |

The Go binary rule in rules_go (`go/private/rules/binary.bzl`, `f9689452`)
and Rust compilation in rules_rust (`rust/private/rustc.bzl`, `d46392a`)
use dependency sets. Buck2's `prelude/go/package_builder.bzl` consumes
standard library providers and Pants's `backend/go/util_rules/build_pkg.py`
merges input digests. Frontseat keeps language-specific inputs in the
plugins and applies selection to the resulting graph uniformly.

### Checking incremental decisions against Buck2

The reference is [Buck2 at 903bfd7](https://github.com/facebook/buck2/tree/903bfd7a617becda675b3d71a0b23ae4e3668df1).
For each change, compare the relevant upstream implementation and tests,
then exercise the same invariant in Frontseat. An independent computation
checks whether a retained result is correct. Separate tests check how much
work was avoided.

| Buck2 source | Frontseat behavior and test |
|---|---|
| [Graph tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/core/graph/tests.rs) and [worker tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/epoch/worker/tests.rs) check revision and instance reuse. | An equal result keeps its resident value and revision while replacing its dependencies. `TestCanonicalValueFollowsReplacementReads` changes providers, edits the new provider and injects an equal value. |
| [Incrementality model](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/docs/incrementality.md) describes invalidation through reverse dependencies. | `TestGroupedClosureMatchesFreshWalk` checks edits and shared requirements against a fresh forward walk. `TestAffectedRootsMatchFreshDependencyWalk` checks which evaluations to rerun. |
| [Version tracker](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/core/versions.rs) tracks live versions and rejects stale writes. | Frontseat isolates overlapping transactions by sharing immutable state until a write. `TestOverlappingDynamicReadsStayIsolated` and `TestLateVersionCannotAdvanceOrPruneCurrentGraph` cover dependency changes and late publication. |
| [Reference oracle](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src/oracle.rs) independently derives justified results from assertions and recorded premises. | `TestOverlappingSnapshotsMatchIndependentEvaluation` computes expected answers from a small model of selecting a provider. It varies request order, worker limits, failures, retries and retention. This model covers fewer cases than the upstream oracle. |
| [Action calculation](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/app/buck2_build_api/src/actions/calculation.rs) makes a build action a DICE key. Only successful results are valid, and equality compares outputs. | Frontseat resolves action keys directly in the declared DICE evaluation, which owns readiness, failure propagation and successful output snapshots. Cross-attempt reuse depends on validated groups and selected output comparisons. The cache owns answer residency and the runner handles tool and grid errors. `TestChangedEnvironmentOnlyRestagesItsReaders` and `TestReplacingOneCachedAnswerKeepsIndependentReplay` check isolation. |

[Buck2 interns injected values across revisions](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/core/graph.rs#L154-L174).
Frontseat retains an older injected value while a dependency edge or a
compatible open snapshot holds it. An index by key tracks superseded
inputs even before their first read. As in Buck2, supplying a new value
may compare it with every distinct retained value for that key. Closing
a snapshot merges adjacent edits and releases superseded observations.
The overlap replays exercise both early and late
first reads. When an input returns from B to A, a consumer that last
read A can reuse its result. A consumer that read B must revalidate
against A. `TestRestorationRespectsEachParallelReadersRevision` covers
both cases. Computed results still compare against the resident value.
An overlapping writer copies only the node buckets it touches and records
changes on its own branch. Claim objects and unchanged read lists remain
shared. As in [Buck2's premise interface](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src/env.rs),
the certificate exposes ordered dependencies independently of their
storage. Go allocates the first claim, its certificate and a single
premise together. A longer list has its own backing array. A revalidated
claim can reuse the certificate without retaining the worker or result.
Measure this separately from overlapping reads with
`go test ./dice -run '^$' -bench 'Benchmark(SnapshotCommit|OverlappingValueEdit)' -benchmem`.
These comparisons establish specific properties. They do not establish
equivalent performance across build workloads.

#### Temporary values in Go DICE

A computed key can implement `Valid(value T) bool`. The default is true.
A false result makes the value temporary. It remains a successful answer
for this live input version. An overlapping transaction can reuse an
answer already published when its snapshot was taken. Overlapping readers
also share in-flight `ComputeContext` work when they use the same pointer
to a nonzero-sized input, the same commit context and no effective edits.
Reasserting an unchanged supplied value keeps those workers. Supplying
a previously computed value detaches its old dependencies even when
the value compares equal. Each reader can leave
independently. The last waiter cancels and drains unfinished work.
Atomic batches take exclusive access to the shared graph. Separate
snapshots can still run the same calculation independently.

Under that same input pointer and context, overlapping snapshots can
reuse a result published after the fork. An index by key identifies the
nearest earlier and later live publishers of a durable result. The reader
checks the earlier one first, regardless of worker completion order. The index holds weak
graph references. Closing the last view of a snapshot removes its entries
and leaves older live sources reachable. Pruning and a different input
pointer or commit context break the chain.

Following Buck2’s [untracked input history](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src/resolve.rs),
a force ends reuse for that key even if it has yet to publish. Each
snapshot retains its own token across intermediate closes. Unrelated keys remain eligible. Between forces a durable
result can serve readers in either direction when all its reads match.

DICE checks the selected result's reads in order. A supplied
input must still name the same observation. A computed dependency
must have been imported from that exact publication or verified in the
history shared by both snapshots. Verification advances even when an
equal value keeps its old revision. This prevents a temporary provider
from carrying its consumer across an edit. The new graph records local
dependency revisions so later edits invalidate the imported result.
If neither candidate qualifies, DICE evaluates the key locally. A reader never waits for a previous
computation to finish.

The last reader closing or a change to the inputs retires temporary
values and all their consumers from the next graph. DICE follows reverse
edges from the temporary keys. Independent results stay resident, and
older readers keep their snapshots. Reasserting the same input leaves
the version live. As in [Buck2's updater](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/updater.rs),
`ChangedTo` checks validity before accepting a supplied value. A temporary
value returns `ErrInvalidChange`. A second update to the same key in one
transaction returns `ErrDuplicateChange`. In Go either error also prevents
`Commit` from publishing any changes. Plugin validation combines shared
file notifications by observation key before submitting them.

An ordinary Go error permits an immediate retry. For an individual
`ComputeContext` request, successful dependencies that have already
published survive a consumer failure. A failed atomic batch discards
the results it was about to publish. See
[the retry test](../dice/retry_test.go).

#### Buck2 regression coverage

The cases in [buck2_test.go](../dice/buck2_test.go) and
[buck2_history_test.go](../dice/buck2_history_test.go) exercise Frontseat
directly. Each table row names the upstream case or group that supplied
the scenario. The Go tests adapt those scenarios to Frontseat's API.
The reference paths below are relative to
[Buck2's DICE directory at 903bfd7a61](https://github.com/facebook/buck2/tree/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice).
A matching result alone can hide redundant work. Where the reference
checks reuse, the Go tests also inspect which keys ran, became dirty or
advanced the graph revision.

| Reference case | Go test | What the comparison covers |
|---|---|---|
| `dice_tests/src/multiversion.rs` · `test_a_multiversion_bug` | `TestBuck2OutOfOrderVersions` | Commit A, B, A before reading. Read intermediate keys in versions 1, 3, 2 and roots in versions 2, 1, 3. |
| `dice_tests/src/multiversion.rs` · `injected_key_returning_to_earlier_value_revalidates_dependents` | `TestBuck2RestorationSkipsAnUnobservedEdit` | A reader that skipped B reuses A and recomputes for C. Count actual executions. |
| `dice_tests/src/general.rs` · `test_dice_recompute_doesnt_reuse_wrong_deps` | `TestBuck2EqualAnswersFromDifferentProviders` | Two versions return 100 from different providers. The intervening version must return 300. |
| `dice_tests/src/general.rs` · `dropped_dep_does_not_leave_stale_rdep_edge` | `TestBuck2DroppedDependencyLeavesNoReverseEdge` | The consumer stays clean when a dropped input changes and reads its new value when selected again. |
| `dice_tests/src/linear_recompute.rs` · `test_linear_recompute_tracks_deps` | `TestBuck2LinearReadRetainsEveryDependency` | Editing the middle of 100 inputs changes the sum and recomputes one intermediate. The earlier snapshot keeps its answer. |
| `dice_tests/src/projection/smoke.rs` and `dice_tests/src/projection/concurrent.rs` | `TestBuck2PropertyProjection` and `TestBuck2ProjectionReuseAfterReacquiringBase` | An opaque base exposes one field through a projection. Identical, unrelated and relevant edits produce different execution traces. Repeated requests share work. |
| `dice_core/src/tests/commit.rs` · `a_change_closes_its_transitive_dependents_only` | `TestBuck2ChangeClosesOnlyTransitiveConsumers` | Inspect every key in the edited chain and an independent key before requesting the new answer. |
| `dice_core/src/tests/commit.rs` · `batched_changes_close_overlapping_dependents_only` | `TestBuck2BatchedChangesOverlap` | Checks simultaneous input edits, shared readers and an unaffected branch. |
| `dice_core/src/tests/commit.rs` · `asserting_the_current_revision_mints_no_version` and `a_commit_with_no_effective_change_returns_the_head` | `TestBuck2UnchangedAssertionsPreserveRevision` | Empty and equal assertions preserve the graph revision. Both a real edit and a later restoration advance it. |
| `dice_core/src/tests/commit.rs` · `batched_changes_close_overlapping_dependents_only` | `TestBuck2MixedInvalidationsPreserveIndependentReader` | Combine equal and changed input assertions with explicit invalidation in either order. Repeat with an older reader open and after closing it. Only the affected keys recompute. |
| `dice_core/src/tests/cycles.rs` · self and mutual dependencies | `TestBuck2CyclesNeedAnIndependentValue` | Reject cycles without installing answers. Supplying an independent value enables the next snapshot to succeed while the old one still rejects the cycle. |
| `dice_core/src/tests/cycles.rs` · `a_certificate_island_is_never_valid` | `TestBuck2EqualResultsCannotJustifyACycle` | Reverse a dependency while preserving both results, then restore the original selector. Serial, concurrent and parallel batch reads must reject the resulting cycle. Breaking the cycle restores progress. |
| `dice_core/src/tests/fork.rs` · inherited keys and historical forks | `TestBuck2ForkInheritsOnlyItsOwnHistory` | Fork the low-level graph of an older live transaction after a later build has computed another key. The child inherits only the original values and edges. A child edit leaves other readers clean. |
| `dice_core/src/tests/retention.rs` · live references to replaced revisions | `TestBuck2RetentionSeparatesLiveRevisions` | Pruning removes a retired consumer and its reverse edge from future builds. Each live reader keeps its own value and edge. Rebuilding a pruned root reuses the surviving dependency. |
| `fuzzy_dice/src/execution.rs` · `force_dirty_reevaluates_eval_var` and `permitted_recomputes_repeat_query_without_dirty` | `TestBuck2ForceDirtyReevaluatesProvider` in [reuse_test.go](../dice/reuse_test.go) | Force a provider to run despite equal output. An unrelated edit and a second read of the same root must leave it cached. |
| [Buck2 cascade tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src/tests/cascade.rs) · `fill_in_attaches_child_and_grandchild_by_inheritance` | `TestLateResultAcrossLiveVersions`, `TestLateResultWhileMiddleVersionsClose`, `TestLateResultUsesForkOrderAndDropsClosedSources` | Reuse a late result across multiple live forks. Out-of-order publication and closing intermediate readers preserve the nearest eligible source. |
| [Buck2 cascade tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src/tests/cascade.rs) · `fill_in_attaches_child_and_grandchild_by_inheritance` | `TestLateResultReusesComputedChain`, `TestLateResultRejectsTemporaryAncestryAfterEqualRecompute` | The Go tests exercise a chain of computed keys across one fork. A changed provider or a temporary ancestor prevents reuse. |
| [Buck2 invalidation tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src/tests/epsilon.rs) · `unchanged_premises_do_not_extend_a_window_across_a_dirty` | `TestLateResultRequiresUnchangedPremises`, `TestLateResultChecksEveryRead`, `TestLateResultCannotCarryTemporaryValuesAcrossEdit` | A late publication can cover an unrelated supplied edit. Changing its provider, forcing a computation or returning a temporary value prevents reuse. |
| [Buck2 commit tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src/tests/commit.rs) · `asserting_the_inherited_revision_on_a_child_mints_no_version` | `TestReassertingLiveInputKeepsWorkers`, `TestSupplyingEqualComputedValueDetachesOldDependencies` | Reasserting a supplied input preserves live workers. A changed value is isolated. A computed key becoming a supplied input loses its prior reads. |
| [Buck2 task tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/epoch/task/tests.rs) · `dropping_all_waiters_cancels_task` | `TestOverlappingTransactionsShareLiveDependency`, `TestCloseCancelsOnlyOwnSnapshot` | Closing one reader preserves another reader's dependency. A worker with no waiters is cancelled even if a second transaction remains open. |
| [Buck2 transient tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/epoch/tests/transients.rs) · `invalid_results_are_not_cached` | `TestBuck2TransientSharesOnlyWhileVersionIsLive` | Readers of a live version share a published temporary value. After all readers close, the next request runs again. |
| [Buck2 transient tests](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/epoch/tests/transients.rs) · `demo_with_transient` | `TestBuck2TransientPropagatesThroughValidConsumers` | A temporary leaf makes its direct and indirect consumers temporary. The next version recovers to 512 and preserves an independent key. |

**Frontseat-specific checks**

For the two multiversion cases, run `cargo test --locked -p dice_tests multiversion`
in the pinned Buck2 checkout and
`go test ./dice -run '^TestBuck2(OutOfOrderVersions|RestorationSkipsAnUnobservedEdit)$'`
in Frontseat. The first pair reads earlier versions out of order. The second
distinguishes restoring an unobserved edit from supplying a new value.
Matching these cases establishes those behaviors only. The Go runtime
has its own implementation and test suite.

`TestClosedRevisionsReleaseForkedGraphs` keeps the oldest and newest
transactions open and checks weak references to the intermediate graphs
after garbage collection. `TestIncrementalBuildMatchesCleanDaemonAfterEdits`
compares a retained daemon with a fresh one after each seeded edit.
It compares project dependencies, planned actions, action digests and
results using a scripted executor. It excludes timings and cache provenance.

`TestLateReaderCannotPublishOverANewerInput` holds a reader at its
second dependency while a new transaction changes the first input and
finishes. The test releases the older reader, checks both cached answers
and edits the input again to verify the newer dependency edge. Channels
control the order without relying on elapsed time.

[Frontseat's independent evaluator](../dice/oracle_test.go) computes every
expected value in a forward pass over a generated graph. Inspired by
`fuzzy_dice`, `FuzzVersionedReads` varies the edits, input update method,
snapshot and requested key. Ordinary test runs include its seeds. A fuzz
run can minimize a failure to a replayable Go input.

`FuzzProductReuse` checks execution counts as well as answers. Buck2's
`permit_recompute` bounds which keys may run. This Go test makes a
stronger prediction for a smaller problem. All products are resident at
the start of each round, with one selector edit and an optional forced
key. A demanded product runs once if forced, if its selector changed or
if its provider's value changed. The test counts actual entries into each
product computation and checks them against a fresh calculation after a
partial query, a full batch and a repeated full batch. This rule applies
only to this test graph.

```sh
go test -race ./dice -run '^(TestBuck2|TestLate|TestTransient|TestSuppliedInput|TestUnchangedAssertions|TestRequestRetry|FuzzVersionedReads|FuzzLateComputedReads|FuzzProductReuse)' -count=10
go test ./dice -run '^$' -fuzz '^FuzzVersionedReads$' -fuzztime=30s -parallel=4
go test ./dice -run '^$' -fuzz '^FuzzLateComputedReads$' -fuzztime=30s -parallel=4
go test ./dice -run '^$' -fuzz '^FuzzProductReuse$' -fuzztime=30s -parallel=4
```

The Go tests port individual behaviors. For example,
`TestBuck2ExplicitFileChangeAndInjectedEncoding` follows Buck2's file demo
through an unreported write, explicit invalidation and an encoding change.
The [unit test inventory](../dice/compare/unit-tests.md) tracks the
correspondence with the pinned Rust suite. Run
`bash dice/compare/compare.sh` to replay the shared scenarios in Go.
Pass the path to a clean Buck2 checkout at the revision in
`dice/compare/buck2.rev` to compare both engines. The DICE comparison
workflow runs on relevant pull requests and can be dispatched manually.

The [core comparison](../dice/compare/core-tests.md) maps the pinned
Rust tests to Go assertions and describes the scope of each mapping. The Go references in
`TestBuck2ComputeResultsOutliveContextBorrows` stay usable across two
joins and a sequential read. Rust's compile-time lifetime rules have no
Go equivalent. The Go runtime supports opaque reads, clearing, opt-in
invalidation paths and opt-in paging. Normal builds use opaque projections
to compare staged excerpts. They keep DICE values in memory and leave
invalidation diagnostics disabled.

The [Go port of Buck2’s DICE core](../dice/resident.go) decides whether
a resident result is valid. Its certificate records the result revision,
the input revisions it read and the token of the last forced change. An
edit closes affected claims through the reverse index that also identifies
which reads need validation. When those reads still match, the worker
reattaches the existing certificate. A batch publishes its dependencies
before its consumers. Failed batches publish no new claims.

Overlapping transactions share a frozen branch at the fork point. The
first writer on either side creates a child that records its own edits
and reads unchanged claims from its ancestors. The value index copies
only buckets touched by a writer, so a replaced value can be collected
when its last reader closes. After eight levels the next writer merges
the newest two layers. It includes older layers while their entry count
fits within the accumulated edits. If the mandatory pair alone would
repeatedly copy the larger of two uneven layers, one extra layer can
join the merge at up to twice the pair's size. Larger ancestors stay
shared. Explicit retention builds a new root.
When an expired key is still held by an ancestor, the idle head keeps
only the keys with resident values. Compaction copies the oldest indexes
in the merge and applies the edits from each child in order. The immutable
claims and input histories remain shared. This works because a resident
branch exposes only its head. The compacted sequence is at least as high
as every contributing head, so closed claims remain closed.

During invalidation the first edge to an attached consumer closes its
claim and queues it. Other changed inputs still update the range of reads
to verify, even when the consumer is already queued. A live branch needs
no separate visited set for these consumers. The historical core keeps
the set to remove reverse edges from unaffected premises.

The live publication index holds weak references to graphs. A reader can
import a result from another live version after checking its forced-change
token and every premise. When a publisher closes, it also offers results
to the farthest live version in each direction. If that version cannot
take all the results, the publisher also tries the adjacent reader on
that side. It uses the existing publication list entry to preserve order
without scanning other readers. An idle recipient may fill
an empty slot using the same checks and its resident dependencies. It
records local reverse edges so later edits invalidate the imported result.
An active recipient continues its work uninterrupted.

This covers a subset of Buck2's historical writes. The Go runtime leaves
existing slots and frozen ancestors alone. Intermediate versions import
on demand. A single request or parallel batch that reads a placed
result registers its dependencies first, then the result itself. Each
snapshot records that order once, even when it inherited the result
and the parent has already closed. A weak reference limits registration
to the original history. Closing the snapshot offers only requested
results to other readers. Unused placements stop there. A result may need to be recomputed if no
live version kept a supported copy. The low-level Go core tests also
exercise multi-branch placement and historical forks in isolation.

Run `go test ./dice -run '^$' -bench '^BenchmarkOverlapping(Sparse|Value)Edit$' -benchmem`
to measure an edit to one independent input and an edit that affects every
consumer. Both measurements include periodic compaction.

The source comparisons that informed snapshot storage are listed below.

| Source at revision | Decision for Frontseat |
|---|---|
| Buck2 `903bfd7a61`, [DICE branch, slot and resolution code](https://github.com/facebook/buck2/tree/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src) | Follow parent versions to resolve the nearest claim. Share immutable certificates. |
| Bazel `94776af184`, `InMemoryGraphImpl.java` and Please `1419d4aa`, `src/core/graph.go` | Both index nodes by identity. Keep direct keyed lookup for resident values. |
| Pants `511d4a7de5`, `src/rust/graph/src/entry.rs` | Track the generations read by each consumer when validating dependencies. |
| Nx `995f5ba0f9`, `create-task-graph.ts`, moon `97113e0783`, `crates/action-graph/src/action_graph.rs` and bob `b7a57f2`, `pkg/nix/dependency.go` | These represent task dependencies separately from execution. Keep the snapshot index independent of task types. |
| rules_go `f9689452`, `compilepkg.bzl`, rules_rust `d46392a`, `rustc.bzl`, Buck2's Go prelude and Pants's Go backend at the revisions above | The language rules choose tool inputs. Keep discovery outside the graph store. |

The two core fuzz targets check generated histories against an independent
model of which revisions can be justified.
`FuzzLateComputedReads` varies the order of reads and which predecessors remain open
and compares parallel queries with a fresh forward pass. Temporary values
are covered separately by deterministic tests.

Measure the cost of a missing file across live snapshots and the index
lookup for the newest publication of a shared key with
`go test ./dice -run '^$' -bench '^BenchmarkLiveVersion(Hit|Miss)$' -benchmem -benchtime=150ms`.
The miss exercises a complete unsuccessful request. The hit isolates
the index lookup. An older reader may have to pass newer entries for
the same key, as can a publication that finishes out of order.

### Verifying a retained directory layout

The daemon opens each directory and verifies its identity and entries
before reusing the sorted file list. It checks previously missing paths
at lookup time. Adjacent siblings share an open parent directory while
each name gets its own lookup. This catches a directory or symlink that
appeared after the scan. On macOS, each scan or batch of lookups uses
at most four workers. Go parallelism and action admission stay unchanged.

When a plugin reads a file under a hidden directory by name, DICE tracks
the result even when the file is absent. If that file appears, changes or
disappears and all observed listings still match, analysis rechecks the
readers of that path. A changed listing still requires full validation.
Staging also requires full validation for these named edits because a
placeholder can depend on whether the file exists.

The implementations below informed this boundary at the revisions in
the source comparisons above.

| Project | Source and behavior | Frontseat decision |
|---|---|---|
| Bazel | `skyframe/FilesystemValueChecker.java` takes a thread count. | Bound verification separately. |
| Buck2 | `app/buck2_common/src/pattern/package_roots.rs` requests listings through file operations. | Keep listing decisions in the source layer. |
| Pants | `src/rust/fs/src/lib.rs` exposes directory listings through `scandir`. | Keep directory verification independent of language rules. |
| Please | `src/fs/walk.go` exposes file modes to the walker. | Verify entry kinds as well as names. |
| Nx | `packages/nx/src/native/walker.rs` sets the parallel walker’s thread count. | Measure scan concurrency independently of action execution. |
| moon | `crates/task/src/task.rs` walks with glob options. | Preserve existing filtering during refresh. |
| bob | `pkg/store/filestore/filestore.go` uses Go directory enumeration. | Retain standard library traversal through verified descriptors. |

## Worker admission

The [local worker budget](build-settings.md#local-worker-resources) is
shared across checkout daemons using the same storage socket. The owner
admits actions in FIFO order after a cache miss. Each action holds a
stream until its working tree has been released. A disconnected daemon
loses its reservations. Execution stays in the checkout daemon.

The following sources informed the design at the revisions above.

| Project | Source and behavior | Frontseat decision |
|---|---|---|
| Bazel | `src/main/java/com/google/devtools/build/lib/actions/ResourceManager.java` checks multiple resources together. | Reserve CPU and memory atomically. |
| Buck2 | `app/buck2_action_impl/src/actions/impls/run.rs` assigns a weight to shared actions. | Let plugins estimate the cost of their own actions. |
| Pants | `src/rust/process_execution/src/bounded.rs` bounds process concurrency by available capacity. | Admit oversized estimates alone to ensure progress. |
| Please | `src/please.go` configures concurrent build operations. | Keep capacity in machine settings. |
| Nx | `packages/nx/src/tasks-runner/tasks-schedule.ts` checks whether running tasks allow concurrent work. | Check against active reservations before admitting more work. |
| moon | `crates/action-pipeline/src/action_pipeline.rs` shares a semaphore among jobs. | Use a shared queue for competing builds. |
| bob | `bob/bob.go` defaults parallelism from the host CPU count. | Derive defaults locally with headroom. |
| rules_go | `go/private/rules/binary.bzl` sets `GOMAXPROCS` for the Go wrapper. | Set parallelism in the command where it participates in cache identity. |
| rules_rust | `rust/private/rustc_resource_set.bzl` defines compiler CPU estimates. | Pair the Cargo estimate with its native job count. |

Buck2's `prelude/go/package_builder.bzl` and Pants's
`src/python/pants/backend/go/util_rules/build_pkg.py` invoke the Go
compiler directly. Their compiler flag `-p` names a package. Frontseat's
Go driver actions use `GOMAXPROCS` to control the driver's default
parallelism.

## Shared storage implementation

The [storage client](../build/daemon/lifecycle/storage_client.go) starts a dedicated
[owner](../build/daemon/lifecycle/storage.go) of a private cache directory on first
use. The owner runs in the same executable, serves Buildbarn's CAS, ByteStream
and action cache on a Unix socket, and shuts down after the last client has
been disconnected for the idle interval. Callers in one trust boundary can
share a directory. Each caller keeps its connection until it has finished
using the cache. Each local checkout daemon connects when it starts.

The [grid module](../build/grid/storage/storage.go) registers storage services on the
daemon’s gRPC server. It uses Buildbarn’s local disk backend and completeness
checks. The daemon owns the lock, socket, file permissions and idle shutdown.
A missing output makes the action result a miss. Buildbarn stores chunks,
chunk mappings and action results in private directories. The sparse data
and index files fit within 10 GiB. Tests write a multi-chunk file and read
it through another connection and again after restarting the owner.

Buildbarn uses [go-cdc](https://github.com/buildbarn/go-cdc) to find
reusable chunks by content. With the current 256 KiB minimum, files under
512 KiB stay whole. The remote client still transfers complete missing
blobs. Chunk reuse in storage alone does not reduce those transfers.

### Updating Buildbarn

The [Grid workflow](../.github/workflows/grid.yml) checks weekly and on
manual dispatch from the default branch. It resolves the newest published
timestamp tag for each upstream repository. The [Go libraries](../build/grid/go.mod)
and their corresponding [Compose images](../grid/buildbarn/compose.yaml)
use the same upstream base. Published images are pinned by digest.
The scheduler and recording worker are built from the fork pinned in
`go.work`. The ordinary worker and runner installer stay on its upstream
base until the fork is rebased. The asset service has its own release.

The workflow proposes changes for review. When a candidate patch exists
but verification fails, it opens a draft. Merging is manual. An unresolved
release or a requirement for a newer Go compiler stops the update. The
repository needs permission for GitHub Actions to create pull requests.

To prepare a change locally with the repository’s Go toolchain, Git and
Docker Buildx, run these commands from the root. The updater modifies the
checkout and never publishes it.

```sh
python3 -B grid/buildbarn/update.py
python3 -B -m unittest discover -s grid/buildbarn
go test -race ./build/daemon/lifecycle -run 'Test(Storage|Checkouts|Embedded|RemoteOutputs)'
FRONTSEAT_TEST_SRCDIR="$PWD" go test ./specs/architecture
```

Use the [Compose smoke tests](../grid/buildbarn/README.md#test-and-stop)
to verify execution, cache hits and asset permissions on a fresh grid.

#### Update policy references

| Source reviewed | Practice and decision |
|---|---|
| Bazel `94776af184` and Pants `511d4a7de5`, `.github/dependabot.yml` | Both group GitHub Actions updates. Group the grid releases for review. Omit Pants’s cooldown so the newest tags qualify immediately. |
| bob `b7a57f2` and Nx `995f5ba0f9`, `.github/dependabot.yml` | bob schedules monthly Go updates. Nx excludes fixtures and disables update PRs. Check weekly, keep fixtures out of scope and open review requests. |
| Buck2 `903bfd7`, `.github/actions/setup_reindeer/action.yml` and Please `1419d4aa`, `.github/workflows/dependabot-sync.yml` | Reindeer regenerates Rust targets and Puku synchronizes Go targets. Run Go’s workspace tools to update the dependent modules together. |
| moon `97113e0783`, `ecosystem/renovate.json` | Match structured pins in known files. Limit image edits to the Compose provider set. |
| rules_go `f9689452`, `MODULE.bazel` and rules_rust `d46392a`, `crate_universe/private/crates_repository.bzl` | rules_go reads the SDK version from go.mod. rules_rust supports explicit repinning. Keep one Go version under mise and refresh dependencies in a dedicated job. |

## Open-source offering

The [core offering](cli-distributions.md#what-qualifies-as-core) defines what stays in Build. Everything outside that scope moves to Enterprise.

Frontseat Build includes the CLI, build daemon and SDK, graph, plugins, rule evaluation, embedded execution, persistent local caching, remote cache support and the standard REAPI client. All of these capabilities should work without an Enterprise account. An organization can operate its own compatible remote service. That service may require its own credentials.

Frontseat Enterprise operates the managed grid and platform. Enterprise adds managed workspaces, identity, credential brokering, centralized governance and optimized worker capabilities. The open-source client should interoperate with this grid. All Enterprise implementation code, private protocols, deployment assets and associated tests belong in `frontseat-enterprise`. The [migration inventory](cli-distributions.md#current-implementation) covers mixed packages. This describes a product boundary and makes no licensing changes.

## One command, different execution environments

```console
$ fs build gateway
$ fs test gateway
$ fs status
Build root      /work/payments
Execution       Embedded
Cache           Local disk
```

The example assumes a trusted local checkout. A local build runs with the user's permissions. An action directory separates files for staging and cleanup. It provides no security boundary. Dependencies and toolchains may still require network access or credentials.

| User choice | Where actions run | Cache | What the user supplies |
|---|---|---|---|
| Default | Host processes through embedded Buildbarn components | Local disk | Checkout and local tools |
| Remote cache only | Same local execution | Local and approved remote cache | Cache endpoint and access policy |
| Standard remote | Compatible REAPI executor | Local disk plus provider CAS and action cache | Endpoint, instance, worker platform and any required credentials |
| Frontseat Enterprise | Frontseat grid | Local disk where policy permits plus managed cache | Enterprise connection and applicable policy |

Remote cache is an independent setting. A cache hit can supply executable artifacts. Only use a trusted cache, never upload source or results without authorization, and keep writes disabled unless approved. Never switch to host execution after a remote refusal, outage or missing capability. Missing, unreadable or invalid managed settings must fail closed. A repository cannot grant itself permission to run on the host or send source elsewhere.

## One local cache across execution modes

The [remote output cache](../build/execution/reapi/output_cache.go)
connects to the local store on the first requested output file or
digest-backed log. Intermediate files stay on the grid until needed.
Inline logs arrive with the action result. The grid remains responsible
for action results, fresh execution and checking which inputs to upload.

The local CAS shares verified content by digest. A private record in
the local action cache binds the digest to the grid address, instance,
TLS configuration, trust roots and credential identity that supplied it.
This record cannot answer a build action. On a disk hit the daemon reads
the final byte from the provider with current credentials, checks the
response against the local file and verifies its digest. The final byte
requires a real read even on servers that accept an empty read without
checking the file. Files of one byte or less go directly to the grid.

An absent or unusable local copy triggers a normal remote download.
A remote refusal or eviction cannot be answered from disk. A server that
rejects ranged requests can still return the whole blob. Local storage
is optional on this path. A stalled connection consumes only part of the
remaining deadline and the daemon can continue with remote storage alone.

The [Buildbarn client daemon](https://github.com/buildbarn/bb-clientd/tree/4b20a85af5675feca9e9af0bca1a7f9db150be42) demonstrates the split. Its [example configuration](https://github.com/buildbarn/bb-clientd/blob/4b20a85af5675feca9e9af0bca1a7f9db150be42/configs/bb_clientd.jsonnet) uses local storage for local action results, routes other action-cache requests to their clusters, reads through a persistent local CAS and briefly remembers remote blob presence. The [Buildbarn read cache](https://github.com/buildbarn/bb-storage/blob/ae61334ea7982155ceb317e286e2a462d875477d/pkg/blobstore/readcaching/read_caching_blob_access.go) can satisfy a local hit without rechecking the provider. Frontseat adds the authorization check before serving cached bytes. Frontseat already [remembers successful actions](../build/execution/remember.go) while the daemon lives and [tracks remote directory presence](../build/execution/reapi/stored.go).

Run the restart and eviction test from the repository root.

```sh
go test -count=1 -v ./build/daemon/lifecycle -run TestRemoteOutputsUseLocalStorageOnlyWhileReadable
```

The test measures response payloads from a test REAPI grid and uses the
actual local storage service. A file and a log transferred 37 bytes cold
and 2 bytes after restarting the clients and local storage. Removing
the local CAS restored the cold behaviour. These counts exclude metadata,
RPC framing and action lookups.

## Responsibilities

- The CLI discovers the source root and invokes the build daemon.  A local source tree needs no platform resource.
- The daemon owns the graph, plugin evaluation, scheduling and execution selection. A managed environment supplies its source root and trusted settings. Platform identity, sandbox provisioning and fleet capacity stay outside the engine.
- Reuse [the executor interfaces](../build/execution/executor.go) for action execution, materialization and consumption of previous outputs. Keep the build plan and target language consistent. Bind cache entries to actual tools, platform, inputs, trust and execution semantics. Host processes can read undeclared state, so keep their results private by default and bypass caching when the inputs cannot be established.
- The Enterprise deployment retains managed workspaces, sandboxed workers and credentials, governance and telemetry. Remote execution does not require a managed developer workspace.

## What the code already does

| Evidence | Implication |
|---|---|
| [REAPI client](../build/execution/reapi/reapi.go) calls GetCapabilities and requires execution to be enabled. | Separate cache connection checks from execution checks. Validate digest support and platform requirements. |
| [Observed inputs](../build/execution/observed.go) and [action staging](../build/execution/stage/stage.go) select workers with Frontseat-specific properties. | Plan portable actions before computing cache keys. Omit extension properties on standard servers. Do not retry a refused action with stripped properties. |
| [In-place generation](../build/execution/changes.go) requires a record of modified paths. The optional [Buildbarn grid](../grid/buildbarn/README.md) uses stock workers. | Test a portable implementation that compares staged files before and after execution, including deletions. Until equivalent behavior is proven, refuse unsupported generators before running them. |
| Tests can request isolated services. | Ordinary tests are the first portability target. Require a matching service and isolation capability for tests that declare services. |
| Buildbarn revision `582d07ff2acc` provides `NewLocalBuildExecutor`, `NewLocalRunner` and `NewNaiveBuildDirectory`. | Prototype an in-process runner bridge and disk-backed storage. The regular directory implementation copies inputs eagerly. Measure staging cost before committing to the design. |

Use standard capability discovery for standard features. A server accepting REAPI does not prove support for observed inputs, writable roots, service orchestration or managed credentials. Define an explicit trusted extension handshake or worker capability configuration before enabling these. A feature required for safety or output correctness must be verified before dispatch. When only input observation is unavailable, use complete declared inputs where sound. Preserve the existing Enterprise path until parity tests pass.

## Implementation and acceptance order

1. **Embedded feasibility first.** Use the existing Go fixture on macOS with the grid stopped and no Frontseat login. Reuse the daemon and stage a real compile, link and test through Buildbarn libraries. Check cold execution, a warm cache hit after a daemon restart, a one-file edit, failure output, cancellation and cleanup. Verify unchanged checkout files. Measure time and disk usage. No new dependency or production default until review.
2. **Portable actions.** Trace tool acquisition, environment, input materialization, output trees, working directories and platform constraints. Compare results with the existing grid. Verify that a required feature cannot be silently dropped. Keep end-user configuration syntax open until the prototype establishes which settings are needed.
3. **Standard REAPI and cache.** Exercise a cache-only endpoint and an unmodified REAPI executor with no Frontseat extensions. Repeat on an independent implementation. Test missing blobs, incompatible digests, unsupported platforms, unavailable services, authentication failures, read-only caches and cancellation. Verify that no command contacts Frontseat Platform.
4. **Enterprise parity.** Run the same fixture with observed inputs and managed execution. Verify writable generators, service tests, isolation, credential boundaries, telemetry and cache trust. Prove a failed Enterprise connection cannot cause a local execution. Resume managed platform certification in Frontseat Enterprise after the portable path is established.

Record the exact commands, revisions and results for each case. Existing Docker stack measurements in Frontseat Enterprise establish a comparison point only. They provide no evidence of embedded or third-party execution.
