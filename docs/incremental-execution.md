# Incremental execution

Each retained evaluation uses one DICE engine for plugin analysis and
planning across build, query and run. Source listing validation has its own
graph. An ordinary build can validate a group of successful
actions together and report their results without putting them in the
ready queue.

## Daemon identity

Every command that connects to a build daemon reads the executable in
full. A linker ID can survive a post-link edit. Frontseat checks the
actual bytes so that an edited program cannot reuse the prior daemon or
its saved file observations solely because the linker ID stayed the same.

`programID` splits the byte stream into consecutive 1 MiB blocks and
computes their SHA-256 digests in parallel. The last block may be shorter.
It hashes the prefix `frontseat-program-sha256-1MiB`, a zero byte and the
raw block digests in file order with SHA-256. The result is local to
daemon selection and saved state. The daemon also records the ordinary
SHA-256 of the same stream for watch mode. Plugin identities, REAPI
digests and linker IDs are unchanged.

| Source reviewed | Approach |
| --- | --- |
| [Buck2 903bfd7](https://github.com/facebook/buck2/blob/903bfd7/app/buck2_client_ctx/src/version.rs) | Uses the executable build ID or UUID where available and hashes the executable when necessary. |
| [Bazel 94776af184](https://github.com/bazelbuild/bazel/blob/94776af184/src/main/cpp/blaze.cc) | Checks the installation selected for the running server. |
| [Please 1419d4aa](https://github.com/thought-machine/please/blob/1419d4aa/src/please.go) | Calls `plz.Run` in the CLI process under a shared repository lock. |

## DICE in Frontseat

Frontseat implements DICE in Go. The API follows Buck2 at
[903bfd7](https://github.com/facebook/buck2/tree/903bfd7/dice/dice/src/api),
particularly `key.rs`, `transaction.rs` and `computations.rs`. Go keys
declare their input and result types and compare values with `Equal`.
The package function `dice.Compute` requests a root from a transaction
or records a dependency from inside a key's `Compute` method.

An updater records `Changed` for inputs that need a fresh computation and
`ChangedTo` for observations already available. A commit installs the
inputs. Each subsequent root request publishes its computed values and
edges together on success. Transactions can evaluate different revisions
concurrently. Keep each input and its callbacks stable until the owner calls
`tx.Close()`. Close cancels outstanding work, waits for it to stop and
releases the transaction’s graph and input. Later reads return `ErrClosed`.
Closing a transaction does not cancel other revisions.

The engine advances an idle graph in place. When a transaction is still
open, commit or retention copies the node index under the publication
lock. This costs time and memory proportional to the number of keys.
Both versions share immutable values and dependency lists. A write copies
the affected node and its reverse edges. A computation finishing after
the split publishes only to its own version. A newer transaction may repeat
work that was still running at the split. Retention limits future snapshots.
The runner still verifies output reuse.

The graph can evaluate independent roots on bounded workers. Each worker
resolves new dependencies inline and shares work already in flight. Plugin
validation uses one ordered root so structural checks precede plugin calls.
DICE checks the declared action graph for missing producers and cycles
before scheduling. A complete plan requires unique root labels. Evaluation
can supply its own roots over a larger set of prerequisites. Only the
reachable prerequisites need to resolve for a partial selection.

Build, test, rule, generator and program selection follow DICE dependency
order. Retries can reuse immutable edges while keeping results, queues and
traces separate. The scheduler still owns execution and the action cache
checks whether retained results remain available.

## Shared plugin computations

During one batch of analysis or planning, the evaluator runs a DICE
transaction per repository view on demand. Each key identifies a loaded
plugin and its request string. Concurrent requests for the same key
share a successful reply. The evaluator also shares requests during
revalidation within the same source scope.

The host records the underlying reads on every caller. The existing
analysis and planning graphs validate those observations across revisions.
Temporary replies expire with their batch. The evaluator retires the
transaction when its estimated retained payload reaches 256 MiB.
This is an eviction threshold, not a process memory limit.

For Go, the key names the workspace sum file. The computation merges
the workspace and repository locks before module-specific filtering.
Generated files have different read permissions in analysis and planning,
so those phases keep separate transactions.

## Parallel source excerpts

For each plugin, the evaluator collects unique requests by module digest,
file path and content digest. One caller coordinates a batch of up to 16 MiB. Workers read and verify
distinct paths concurrently, capped by `GOMAXPROCS` per batch. Single files
are read directly. Once all reads finish, the caller groups verified
files in request order, targeting 1 MiB per group,
keeping each file whole. A small batch takes the direct call path.
Larger batches use the evaluator's existing worker pool, capped by
`GOMAXPROCS`. Each worker gets a fresh Wasm instance and writes to its
own range of the result. The evaluator waits for every group before
publishing the batch and selects errors in request order.

## Source validation

A plan shares the snapshot's immutable sorted names and retains metadata
for each unread file. This costs memory proportional to the unread paths
and lets a metadata change identify a path without reading its contents.
For each settled read the plan keeps the expected digest, size and
executable bit. The daemon still scans the tree. A change to a name or a
watched link invalidates the shortcut. Hidden listings, named reads and missing
paths are checked again so each new snapshot records what to watch.

An exact comparison of names and metadata lets other holdings for the
same listing revision skip that comparison within this snapshot. Each
holding still validates watched links and its own input values. Settled
reads can advance the revision after an edit. Unread edits and unsettled
reads require another comparison. A hidden listing computes its digest
once and a write replaces that listing on the next lookup.

For previously absent paths the snapshot shares one confined repository
root across probes, with concurrency bounded by GOMAXPROCS. Only a
definite missing path can skip the ordinary reader. Results enter the
snapshot in the original order and stop at the first mismatch. The
snapshot lock protects the check for intervening writes and observations.
An earlier probe cannot hide a symlink created by the build.

Only a changed listed read needs a graph node. Its value says whether
the current file matches the original input. The repository depends on
all such comparisons. A second save with the same value can stop at
the file. A changed value forces the repository to check the combined
result again. A validation failure leaves the last successful revision
intact. An unsettled reading is checked again next time. The graph
belongs to the plan and is discarded with it.

## Execution and shipping platforms

The daemon supplies the default worker as `Context.execution_platform`
in Analyze, Arrange and Plan. Its value participates in plugin request
identity. The catalog's `platforms` independently names shipping targets.
Go evaluates the worker and each distinct shipping target in a workspace.
Native tests, package checks and their dependency layers use the worker.
A conflicting platform reported by Go fails planning. Without a known
worker, Go discovery includes both supported Linux architectures.

Within one Go plugin `Plan` call, each platform's `go list` graph is
decoded once. Import discovery and dependency selection share that pass.
Package listing, vetting and linking borrow the decoded graphs until
the plugin assembles the action list. If a platform's graph is unreadable,
the plugin keeps the full set of fetches. A platform mismatch fails planning.

## Choosing evaluations

The host calls `Analyze` for each directory matching a plugin's discovery
patterns. Go selects `go.mod` and Cargo selects `Cargo.toml`, including
workspace manifests. Adding or deleting a manifest changes the root list.
Locks, tool settings and sources still invalidate the operations that read
them without turning their directories into additional projects.

Targeted builds start from the projects named by a label, path or
entity and the providers known after analysis. Discovery still covers
the workspace. A partial plan belongs to its target list. A complete
plan can be selected again for other targets. Queries, filtered builds,
coverage across projects and services use workspace planning.
After the selected plugins finish their evaluation rounds, the planner
checks the providers in the resulting graph. Go reports an external
dependency when its module listing and lock agree, including a versioned
replacement. A remaining unknown provider expands planning in place.
Catalog inputs of an unselected test can wait if no other action needs
the test. Selecting the test resolves its inputs before execution. Projects admitted then get their own four
rounds. Results already obtained remain available to the planner.

Staging and invalidation use the same source content selection. A tool
that receives only an empty placeholder depends on the path's presence.
Changing the contents leaves that input unchanged. A full file, excerpt,
workspace input or file handed from another project still counts as a
content dependency, even where another group requests a placeholder.

For each source or handed input, the reader index uses the literal file
or directory prefix relative to its declaring directory. Wildcards with
no usable prefix keep the whole directory as a candidate. The ordinary
matcher resolves exclusions and overrides. Overlapping groups defer an
excerpt check only once per action and edited file. Run
`go test ./build/engine/plan -run '^$' -bench '^BenchmarkSharedDirectoryReaders$' -benchtime=500x -count=6`
to measure the first lookup including index construction and repeated
lookups for 1,000 actions with distinct files in one directory.

For localized edits under the same checked selection, staging
can refine that decision. It retains the digest and executable bit of
each excerpt actually staged. The input index identifies which edited
paths each action reads. Staging batches distinct paths by repository
and plugin before taking the graph lock. Each action definition key
reads an immutable staged baseline and one DICE projection per edited
path, scoped to that repository and plugin. It compares only its
own excerpts with their staged values. Equality lets the runner continue its
usual prerequisite, environment and result checks. A separate full
copy supplied through the workspace or another project prevents reuse
through this comparison.

The checked selection keeps a lazy DICE engine across comparisons.
Each transaction supplies both sides of the comparison so overlapping
builds can finish in either order. Only the most recent comparison's
dependency closure is retained. Unchanged builds skip the transaction.
Actions already invalidated
by a full input contribute no excerpts to the batch. Missing or oversized
files and failed excerpt requests require ordinary staging for the
affected readers. The runner still owns retained action results.

When the snapshot can identify every changed input, the planner looks up
direct readers and follows reverse dependency edges. It selects affected
evaluations once each, in the order they originally ran. Only affected
evaluations go through staging and cache lookup. Reuse requires matching
output digests and worker evidence about paths touched. A refreshed holding merges the
previous sorted list of settled reads with the current scan. The original
holding remains valid for comparisons against its own inputs.

A change to tool pins or files named by the tool lock, an incomplete
comparison, or a change to listing membership still checks the whole
set. A file that was merely listed has no earlier digest to compare.
An action selecting the whole repository can still be affected by every
edit.

## Validating plugin calls

One engine has three roots. Analysis validates eligible `Analyze` and
`Arrange` calls. One root validates `Plan` calls for the whole workspace.
Build, query and run share those results. Each command still selects its
own actions and checks the failures it reaches. A separate root holds a
partial plan for the same targets only. If planning expands to the
whole workspace, the result goes into the shared root.
Each root holds its own observations because its baseline may
come from a different build. A plan checks for conflicting observations
when recorded. Before creating dependency edges, each root checks
localized edits against its original reads, including alternate spellings
and guarded source views. An unrelated edit leaves that root uninitialized.
A matching edit or an unknown change set initializes it. Once initialized,
DICE handles every validation, including retries after failed computations.
Replacing a plan after successful selection drops only its root.
Calls share observations within a root and repository. A call that filters generated
regions gets its own view so a read through another view cannot bypass
its restrictions.

The evaluation root directly depends on structural reads, including
repository configuration, project discovery, generator analysis and
reconciliation. It checks these dependencies before plugin calls, since a
change can invalidate the calls themselves. A shared file or glob has one
observation for both uses in the same view. The evaluator checks repository
names and order before consulting the graph. An evaluation with no plugin
queries can still reuse its structural observations.

A localized edit invalidates the named file and any alternate spellings
the plugins used. When the snapshot
cannot narrow the change safely, the graph checks every observation,
including missing files and globs.

Only a changed observation causes the graph to repeat a call. An equal
response stops propagation and replaces the dependencies with those of the
new call. A plan must still show that it read each required provider
manifest by its exact name. A changed response or missing evidence sends
the request through ordinary evaluation or planning. The evaluator publishes
new answer handles together after successful validation.

Analysis can use the snapshot captured after fresh planning. This lets it
recognize edits to files first read while staging evaluations. A localized
edit that leaves all analysis observations unchanged can keep the earlier
baseline even while the edited file settles. Publishing a replacement
evaluation immediately releases both complete and partial plans, including
when the requested target subsequently fails selection.

## Reusing dependency order

The first ordinary build records the positions of the requested roots
and their dependencies after test filtering. Each later build with the
same selection uses those positions to pick its own copies of the actions.
Changing targets or filters creates a new selection. Generator checks
still run after filtering.

Planning and tracing share a dependency walk. Evaluations may supply
their roots separately from the available prerequisites, so the walk
tracks visited labels across both sets. Tracing creates fresh spans
in dependency order without copying the whole plan.

## Scheduling ready actions

The daemon can retain the ordered prerequisites and reverse edges of
the previous build. It checks labels, positions and prerequisite order
before reusing them. Scheduling and tracing use the same graph. Results,
spans, queues and concurrency limits belong to one attempt.

Workers pick ready actions and release consumers as prerequisites finish.
When a prerequisite fails, the first failure in declared order determines
the skip message. A skipped action needs no whole-repository slot. The
queue bounds concurrent work and avoids a parked goroutine per waiting
action.

## Reusing a successful subgraph

The daemon uses `dice.Topology.Closed` to record a group in dependency order.
Generated-source claims apply to every action's input selection. Only
their producers need to check generated outputs against the checkout.
An action can join if
its prerequisites are already members, the cache holds its successful
answer and printed output, and its result needs no further checks or
side effects. A failed action that succeeds later can join on that run.
The graph keeps keys and output locations. The answer cache owns the
output buffers.

With an unchanged selection and graph, a localized edit removes readers
and their consumers from the group for that attempt. The daemon checks
one representative of each identical tool environment still needed.
It checks grid identity, cache revision and the earliest expiration
before provisioning and again when taking the answers. Replacement or
eviction anywhere in the cache conservatively invalidates the group.
The ordinary runner can still find individual hits.

The scheduler reports the validated actions in dependency order and
hands their outputs to the remaining work. The benchmark's
`replayed/op` counts these actions. The optimization still reads the
cache entries and creates an event stream and trace for each run.
It does not make the cost of a repeated build constant.

## Reusing a consumer after its prerequisites finish

A change initially excludes downstream consumers from batch replay.
When the final prerequisite passes, its worker can check a consumer before
queueing it. When every producer replayed its previous outputs in the
same topology and selection, the consumer can skip reconstructing its
input list. Tool and cache checks still apply. The scheduler rebuilds the
input list on a miss before ordinary execution. If any producer ran
normally, the worker checks the selected, placed outputs outside the
scheduler lock. It checks producer order, placement and output counts.
Only edges without replay evidence need individual value checks.
Each successful consumer keeps a lazy DICE graph. A key for each edge
reads the paths that consumer used, including whether each path exists,
its digest, size, directory and executable bits. A new successful
execution replaces the entire read set. Overlapping builds serialize
only the in-memory comparison for the same retained consumer.

When an edge comparison or a cache lookup rejects replay, the worker
passes the selected outputs to ordinary execution for that attempt.
Staging uses this same decision for the cached action definition.
Checks can reuse a result while still reporting diagnostics on every
run. Only a miss needs to merge directories and stage the action.
The runner discards the merged input map after the attempt. If different
selections merge to identical inputs, the normal action cache can still hit.

If only a report changes, a consumer of the library can skip directory
merging, staging and output reconstruction. Its own inputs and tools must
still match, and the answer cache must still hold the exact success.
Otherwise the runner uses the ordinary staging and cache checks.
A failed prerequisite still blocks its consumers.

This shortcut requires unchanged topology and an identical tool request
already verified in the initial batch or by a completed prerequisite.
The worker walks successful chains iteratively, reporting each result and
checking joins in dependency order. A worker checks its newly ready
consumers serially, which can matter for wide fan-out. It dispatches
ordinary work to available workers between checks.

The benchmark counts these queue skips as `edge-replayed/op`. Consumers
that need tool provisioning or generated directory listings go through
the queue and can still reuse outputs there (`outputs-reused/op`).

## Reusing action definitions

The daemon checks an immutable set of actions once. Changing targets or
filters creates a new selection with its own dependency order. Selections
from the same checked set share the label index and a lazy path index.
A fresh evaluation or a new plan from changed worker output gets new
indexes, even if it uses the same labels.

Staging keeps evidence for the last published schedule. When the schedule
changes, the runner looks up shared actions by label, checks their actual
dependency outputs and environment, and applies the usual cache checks.
Whole-group replay requires identical scheduling topology. An action missing
from the last schedule goes through staging and can still hit the cache.
If comparing the old snapshot would add hidden directory listings, named
reads or missing paths to this run's watch set, the runner stages normally.

Evaluation and execution each build a `plan.InputIndex` on the first
localized edit. The execution index maps paths to positions in the checked
set. Labels translate those positions into the current schedule, skipping
unselected actions. A lookup checks the edited path and its ancestors
in the same repository. Source groups, files handed across repositories
and explicit workspace files all use the existing `Changes.Reads` rules
to confirm candidates. Root patterns can narrow the search with
`pattern.Under` when a bytewise directory prefix is safe.

Both paths use `plan.Consumers.Affected` to follow reverse edges. Execution
filters the existing replay order and shares the direct reader set between
replay and staging. It can reuse a dependent action's definition when
its inputs from a changed producer remain equal. A change to
a producer reaches consumers through the files and directories they
actually receive after output selection and placement. A change to a
report can leave a consumer of just the library untouched.

The first staging records the tool environment that supplied the command
and the definition computed by the normal action cache. Subsequent
lookups require the same environment and dependency outputs. Tool errors
reach the normal runner. The cache checks grid continuity, expiration and
the presence of the answer on each lookup. The scheduler still emits the
action events and processes results. An executor requiring preparation
always goes through staging. Tests, releases, fixes, generator commands,
project fetches and in-place generators also keep their usual path.
Shared fetch commands can replay under the same checks as builds.
Fresh requests, asset downloads and host unpacking bypass replay.

Each worker writes its own slot. A completed attempt can publish only
after workers have joined. Cancellation and restarts abandon the attempt.
The daemon keeps the staging keys in memory without copying action outputs.

## What the engine keeps

A key names one computation. The last successful value has a revision and an
ordered list of the keys it read with their revisions. Each producer knows
its consumers. One request can ask for several targets. Shared dependencies
are computed once in that request.

The caller supplies the keys whose external inputs changed since the last
successful request. The graph marks their consumers for validation.
It validates dependencies in read order, stopping at the first change
because later reads might no longer occur. When a node computes the same
value again it retains the previous value revision and replaces its list of
reads. Consumers can then reuse their results. A change to one dependency
of a large node only requires validating that position. Multiple changes
bound a range of positions.

A failed revision publishes no new values or edges. Pending invalidations
survive for the next attempt. Requests enter one at a time. A canceled
waiter leaves the current request alone. Each computation must use its read
callback synchronously and return immutable values. Owners can call
`Retain` to remove unreachable computations or release the entire graph.
The owner supplies both retention policy and change detection.

## Remaining integration

1. Extend selective evaluation to missing paths and listing changes using the snapshot
   machinery. Keep symlink targets, executable bits, directory membership,
   absent lookups and hidden paths in scope. Use a complete comparison
   whenever change detection is uncertain.
2. Track individual action definitions across evaluation replacements.
   Hold declarations, selected inputs, ordered tool pins, environment and
   execution platform to their actual values. Include the plugin identity.
3. Measure the cost of visiting unchanged descendants, including broad
   fan-out, output selection and reporting. Queue bypass still visits
   every affected consumer.
4. Preserve the scheduler's parallelism. Keep execution outside each
   transaction. Validate any completed work against the revision
   that requested it before publishing. A cache hit must still supply the
   expected events, diagnostics and test results.
5. Enforce grid identity, expiration, eviction, host preparation, forced
   execution and side effects at the execution boundary. A graph value
   cannot establish that a remote blob is available. Keep the same REAPI
   client for all grids. Measure the existing daemon benchmarks before
   replacing each overlapping cache.

## Source comparisons

The bootstrap CLI omits debug data because each daemon lookup verifies
the entire executable. This choice belongs to the bootstrap build.
The Go plugin leaves other projects' debug settings alone.

| Source revision | Build configuration | Handling of debug data |
| --- | --- | --- |
| bob b7a57f2 | .goreleaser.yml | Passes `-s -w` when linking published Go binaries. |
| Bazel 94776af184 and rules_go f9689452 | CppOptions.java and go/private/actions/link.bzl | Select stripping by build mode. |
| Buck2 903bfd7 | prelude/go/link.bzl | Sets a preference for unstripped link inputs. |
| Pants 511d4a7de5 | src/rust/Cargo.toml | Retains line tables in release builds. |
| Please 1419d4aa | src/plzinit/plugins.go | Maps Go linker flags into plugin configuration. |
| Nx 995f5ba0f9 | packages/nx/Cargo.toml | Preserves full debug information for release-wasi. |
| moon 97113e0783 | .cargo/config.toml | Strips debug information in the development profile. |

### Go build IDs

Direct Go package compiles use `go tool compile -o package.x -linkobj package.a`.
The compiler writes its export data and linker object in one invocation.
An action ID in the export file would invalidate every importer on every
edit. These compiles omit the ID and let Go decide which changes affect
the export data, including changes to inlineable functions. DICE tracks
the two output paths separately.

Direct Go links pass `-buildid {frontseat.action_id}`.
The host hashes the REAPI action with the placeholder intact, then puts
that digest in the command before computing the final cache key. This
uses the existing Merkle root. Changing even an unread declared input
can change the ID. Use precise declared inputs for these actions.
The ID describes the logical action before local executor adjustments.
Daemon identity still checks the executable bytes.

| Source revision | Implementation | Approach |
| --- | --- | --- |
| Buck2 903bfd7a61 | `prelude/go/package_builder.bzl` | Split compiler and linker outputs with `-linkobj` and omit compiler build IDs. |
| rules_go f9689452ce | `go/tools/builders/compilepkg.go` | Emit the interface and link object from one compile. |
| rules_rust d46392a2c9 | `rust/private/rustc.bzl` | Use metadata for compilation when object code is unnecessary. |
| Buck2 903bfd7 | `prelude/go/link.bzl`, `prelude/go/tools/buildid.go` | Reserve and rewrite a GNU build ID on Linux. |
| Bazel 94776af184 with rules_go f9689452 | `go/tools/builders/buildid.go` | Rewrite Go and platform IDs from linked content. |
| Pants 511d4a7de5 | `src/python/pants/backend/go/util_rules/link.py` | Derive the link ID from inputs and configuration. |
| Please 1419d4aa with please-go-rules 058f3a0 | `tools/please_go/install/toolchain/toolchain.go` | Pass linker flags directly to Go. |

Frontseat uses the Pants input-based approach with direct Go flags.
Go can derive platform IDs at link time. This avoids a second pass over
the binary and keeps signing in the linker. Actions running `go build`
directly still use Go's own IDs.

### Filesystem changes

Frontseat still scans the checkout before validating a retained build.
The keeper records the immediate child names and types of every
directory the main walk enters. A subsequent build reads these directories
concurrently, checking each opened directory's identity before enumeration.
An exact match and unchanged ignore rules let it reuse the sorted paths
and coverage. It still collects fresh metadata for each included file.
Directory timestamps play no part in the decision. A mismatch or a failed
lookup requires a fresh walk. Listings following symlinks keep using the
ordinary walk. This evidence lives only in the daemon.

Receiving a notification proves that an event arrived. To skip a scan,
the daemon would also need to establish that every relevant change
through the start of the build had arrived, including changes made
outside a container on a shared mount.

| Source revision | Code reviewed | Approach |
| --- | --- | --- |
| Bazel 94776af184 | BazelDiffAwarenessModule.java | Registers local filesystem change detection through the Java watch service. |
| Buck2 903bfd7 | app/buck2_file_watcher/src/notify.rs | Treats queue overflow as a fresh instance even when the event names no paths. |
| Pants 511d4a7de5 | src/rust/watch/src/lib.rs | Canonicalizes the root and distinguishes content edits from directory changes. |
| Please 1419d4aa | src/watch/watch.go | Uses fsnotify for the selected targets and their dependencies. |
| Nx 995f5ba0f9 | packages/nx/src/daemon/server/file-watching/file-watcher-sockets.ts | Notifies registered clients when the workspace watcher fails. |
| moon 97113e0783 | crates/daemon-server/src/daemon_watcher.rs | Debounces workspace events before broadcasting them. |
| bob b7a57f2 | bobtask/target/buildinfo.go | Walks input directories and hashes files. |

### Incremental evaluation

#### First edit after recording plugin calls

Bazel at `94776af184` stops invalidation for a missing node in
`InvalidatingNodeVisitor.java`. Please at `1419d4aa` selects sources to
watch in `src/watch/watch.go`. Frontseat checks the edited paths against
the reads of each uninitialized root. It retains the full validation
path when the source cannot prove that the listing is unchanged.

To compare recording and validating 1,000 plugin calls on an unread file,
a file read by one call, or one shared by all calls, run
`go test ./build/engine/evaluate -run '^$' -bench '^BenchmarkFirstPluginEdit$' -benchtime=80x -count=6`.
The benchmark includes recording the original reads and validating the
first edit. It excludes scanning the checkout and executing plugins.

#### DICE implementation audit

The Go module implements a subset of Buck2's model. The reference below
is Buck2 at `903bfd7`, with filenames in its DICE crate unless
otherwise indicated. These are source comparisons. Frontseat's tests
exercise its own contracts.

| Property | Buck2 | Frontseat |
| --- | --- | --- |
| Keys and early cutoff | key.rs, epoch/worker.rs define computation, equality and validity | `dice/key.go`, `graph.go` record dynamic reads and preserve the changed revision for equal values. Failed computations stay uncached. No per-key validity policy. |
| Independent outputs | projection.rs exposes a projection interface | `build/execution/schedule/outputs.go` uses path keys within a retained consumer. Different consumers can repeat work on the same output. |
| Transactions | transaction.rs, versions.rs track multiple active versions | `dice/transaction.go` keeps live snapshots isolated. `TestCommitWhileOlderRootRuns` covers late publication. `BenchmarkSnapshotCommit` compares serial and overlapping commits. |
| Shared tasks | epoch/tests/general.rs tests parallel requests and cancellation with multiple interested callers | `ComputeContext` shares a root in one transaction. Canceling the last reader signals the worker and returns immediately. A retry waits for the worker to stop. Closing the owning transaction drains outstanding work. `ComputeMany` evaluates an ordered batch with bounded parallelism and shared dependencies. Separate evaluations within one transaction still serialize. |
| Filesystem inputs | app/buck2_common/src/file_ops/dice.rs compares successful directory listings. The notify watcher treats lost events as a fresh instance. | `build/engine/source/layout.go` verifies names and types each time. The existing file metadata and settling rules still govern content reuse. |

Run `go test -race -shuffle=on -count=30 ./dice/...` for the graph tests.
`TestPartialBuildsMatchFreshEvaluation` compares incremental answers to a
fresh calculation after changing dependencies. Run `go test -run '^$'
-bench ThousandModules -benchmem ./dice/...` for synthetic graph costs.
These measurements exclude filesystem checks, plugin evaluation, remote
execution and CLI startup. No relative speed claim against Buck2 follows
from this benchmark. For the graph shapes from Buck2’s `shapes_bench`,
run `go test -run '^$' -bench '^BenchmarkShapes$' -benchmem ./dice/...`.
Compare the separate commit and compute metrics. Go reports averages for
one and four workers. Buck2 reports update medians. Both join independent
children on wide layers.

Within a typed key, `ComputeJoin` records independent dependencies in
request order. A `ComputeMany` batch splits its worker limit among roots
and nested joins. Each join runs one branch inline. With a single worker
the reads run sequentially. Use ordinary `Compute` when a value decides
which key to read next. Revalidation follows the original sequence. It checks independent members
of a join together within the worker budget. A changed earlier read stops
validation before the next group. The build's plugin replay mutates
shared state and remains sequential.

| Source revision | Code reviewed | Lesson |
| --- | --- | --- |
| Buck2 903bfd7 | worker.rs in Buck2’s DICE epoch module | Validate recorded dependencies and use value equality to limit recomputation. |
| Bazel 94776af184 | src/main/java/com/google/devtools/build/skyframe/DirtyBuildingState.java | A node marked dirty can become clean after checking dependency versions. |
| Pants 511d4a7de5 | src/rust/graph/src/entry.rs | Record the observed generation on each consuming edge. |
| Please 1419d4aa | src/build/incrementality.go | Account for configuration, rule definition, files and dependencies. |
| Nx 995f5ba0f9 | packages/nx/src/tasks-runner/task-orchestrator.ts | Batch cache queries for tasks that still need them. |
| moon 97113e0783 | crates/task-runner/src/task_runner.rs | Restore outputs using a task hash. |
| bob b7a57f2 | bobtask/target/buildinfo.go | Include file contents and image identities. |
| Blaze 3ed4580 | crates/blaze-cli/src/build/walk_cache.rs | Distinguish verified dependency artifacts from values affected by workspace edits. |
| frontseat-archive 5742fcb0 | print.go and reuses.go in the archive’s run package and reuse_test.go | Share input fingerprints and reuse staging decisions while keeping cache availability separate. |
| Bazel 94776af184 | src/main/java/com/google/devtools/build/skyframe/AbstractParallelEvaluator.java | Queue a node only when ready and only once. |
| Nx 995f5ba0f9 | packages/nx/src/tasks-runner/tasks-schedule.ts | Use reverse dependencies when releasing consumers. |
| moon 97113e0783 | crates/action-pipeline/src/job_dispatcher.rs | Avoid repeatedly traversing blocked prerequisites. |
| Please 1419d4aa | src/core/state.go | Bound active workers while tasks wait in queues. |

## Platform and selection references

| Source revision | Source path | Application to Frontseat |
| --- | --- | --- |
| Bazel 94776af184 | src/main/java/com/google/devtools/build/lib/skyframe/ConfiguredTargetFunction.java | Configured dependencies and toolchains inform analysis. Include the worker in plugin request identity. |
| Buck2 903bfd7 | prelude/go/tools/gobuckify/lib/golist.go | Collect packages per platform. Keep each platform's graph separate while sharing it among consumers. |
| rules_go f9689452 | go/tools/builders/read.go | Read imports first and scan further for embed declarations. Preserve the import reader when optimizing directive detection. |
| Pants 511d4a7de5 | src/python/pants/backend/go/go_sources/analyze_package/read.go | Go source analysis handles embedded files separately. Retain full files when required by Go. |
| Buck2 903bfd7 | prelude/go/go_binary.bzl | Go binary rules use toolchain configuration. Keep the worker distinct from deployment targets. |
| rules_go f9689452 | go/private/rules/transition.bzl | Target transitions select an OS and architecture. Preserve explicit cross-compilation. |
| rules_rust d46392a | rust/private/rust.bzl | Rust resolves toolchains and separates dependency kinds. Keep tool execution distinct from output selection. |
| Pants 511d4a7de5 | src/python/pants/backend/go/goals/package_binary.py | Package requests lead to compiled packages. Preserve required package dependencies. |
| Please 1419d4aa | src/core/graph.go | The graph discovers targets top down and records reverse edges. Retain dependencies as discovery proceeds. |
| Nx 995f5ba0f9 | packages/nx/src/tasks-runner/create-task-graph.ts | Task selection accounts for configuration and prerequisites. Deduplicate identical platform requests. |
| moon 97113e0783 | crates/task-graph/src/task_graph.rs | Tasks and dependency types sit above a project graph. Keep project discovery separate from action selection. |
| bob b7a57f2 | bob/builder.go | The builder takes a task and aggregate configuration. Resolve the worker once for a build session. |

## Discovery references

| Source revision | Source path | Application to Frontseat |
| --- | --- | --- |
| Bazel 94776af184 | src/main/java/com/google/devtools/build/lib/skyframe/PackageLookupFunction.java | BUILD files mark packages. Select roots by an explicit marker. |
| Buck2 903bfd7 | prelude/go/tools/gobuckify/lib/golist.go | Collect packages from Go's platform listings. Keep package discovery inside the module. |
| Pants 511d4a7de5 | src/python/pants/backend/go/target_types.py | Place the module target beside go.mod. Use that file to find modules. |
| Please 1419d4aa | src/core/config.go | Build filenames are configurable. Let each plugin define its own markers. |
| Nx 995f5ba0f9 | packages/nx/src/plugins/project-json/build-nodes/project-json.ts | Match project.json at the root and below. Cover both locations. |
| moon 97113e0783 | crates/workspace/src/workspace_cache.rs | Toolchain manifests contribute to graph identity. Keep manifest discovery tracked. |
| bob b7a57f2 | bobtask/verify.go | Resolve verification within a bob.yaml context. Keep source inputs attached to their owning project. |
| rules_go f9689452 | go/tools/go_bin_runner/main.go | Query the module's requirements separately. Keep dependencies distinct from project discovery. |
| rules_rust d46392a | crate_universe/src/splicing/splicer.rs | Locate workspace manifests by Cargo.toml. Include virtual workspace roots. |

### Shared Go sources

ABI 53 lets a consumer request source excerpts with provider-relative
`DependencyInput.excerpted` patterns. Only the Go dependency listing opts
in. Go files that need full content keep it under the existing excerpt
rules. A copied directory includes its excerpts in its own Merkle tree.
Both the daemon's definition and the grid key include those bytes and modes.

| Source revision | Source path | Application to Frontseat |
| --- | --- | --- |
| Bazel 94776af184 with rules_go f9689452ce | `go/private/actions/compilepkg.bzl` | Compilation takes source and embed inputs. Preserve those bytes for compilation. |
| Buck2 903bfd7a61 | `prelude/go/go_list.bzl`, `prelude/go/package_builder.bzl` | Package construction consumes a separate listing. Give listing and compilation independent input selections. |
| Pants 511d4a7de5 | `src/python/pants/backend/go/util_rules/build_pkg.py` | Use the transitive closure from native Go listing. Keep imports visible through every handoff. |
| Please 1419d4aa2f with please-go-rules 058f3a094d | `tools/please_go/install/toolchain/toolchain.go` | Go compilation consumes import configuration and sources. Keep source changes in compile keys. |
| Nx 995f5ba0f9 | `packages/nx/src/tasks-runner/task-orchestrator.ts` | Cache lookups operate on tasks. Compare listing and compile keys separately. |
| moon 97113e0783 | `crates/task-runner/src/task_runner.rs` | Output restoration uses the task hash. Check the key even on a warm grid. |
| bob b7a57f2f9b | `bobtask/target/buildinfo.go` | Input files contribute to target identity. Hash what each action receives. |

### Tool installation directories

Frontseat requests REAPI `TREE_AND_DIRECTORY` for mise installations.
This changes the install command digest once. Ordinary builds keep their
existing command format. In the executing instance a valid worker root
can be handed to another action directly. A tree-only answer or a hit
from another instance goes through the usual tree import. After storage
loss the client imports trees for one cache lifetime so a missing child
can be restored even when the result still names the old root.

Concurrent actions that return the same tree share one import per grid
client. A waiter can cancel independently. If the import fails, another
caller can retry with its own credentials. Eviction wakes all waiters and
prevents an earlier import from replacing a newer result.

| Source revision | Source path | Application to Frontseat |
| --- | --- | --- |
| Buck2 903bfd7a61 | `app/buck2_execute_impl/src/executors/caching.rs` | Supplies both tree and root digests. Use the root for staging and retain the tree for repair. |
| Buildbarn bb-remote-execution b79ca71 | `pkg/builder/output_hierarchy.go` | Stores each directory when requested. Ask for both representations on installs. |
| Buildbarn bb-storage ae61334 | `pkg/blobstore/completenesschecking/completeness_checking_blob_access.go` | Checks child directories when the root is present. Keep recovery for eviction after a hit. |
| Bazel 94776af184 | `RemoteExecutionService.java` | Downloads nonempty output trees. Preserve tree import for workers returning that representation alone. |
| Pants 511d4a7de5 | `src/rust/process_execution/remote/src/remote_cache.rs` | Writes trees into content storage. Keep the tree as the portable representation. |
| Please 1419d4aa2f | `src/remote/utils.go` | Reads output trees to construct subsequent input directories. Frontseat can skip that work for worker-stored roots. |

## Reproduce

### Incremental builds on Buildbarn

Run from the repository root in the Linux dev container with the grid up.

```sh
artifacts=$(go run ./specs/cmd/prepare-modules) &&
FRONTSEAT_TEST_SRCDIR="$PWD" FRONTSEAT_TEST_ARTIFACTS="$artifacts" \
FRONTSEAT_TEST_GRID=frontend:8980 go test ./build/daemon/service \
  -run '^TestIncrementalBenchmarkCounts' -bench '^BenchmarkIncrementalGrid$' \
  -benchtime=3x -count=1 -timeout 15m
```

Two Go programs import the same local library. The benchmark changes a
README, one program's body or imports, its required library version in
go.mod, or the library body or imports. A library body edit changes its
compile key while preserving both consumers' dependency listings. An import
edit in the library changes both listings. An import edit in one program
changes only that program's listing. Each sample starts with a fresh daemon and
one baseline build. A separate warmup primes edited outputs on the grid.
Unchanged repeats the baseline. Restart measures the first request after
reopening the daemon with saved file metadata and build history. It opens
a new grid client before timing so no directory cache survives the restart.

Time covers build creation through completion in the daemon. Setup, edits,
daemon startup, CLI and HTTP overhead are excluded. `changed-actions/op`
counts added, removed and changed action digests by label, even on cache
hits. `executed/op` counts executions reported by the finished build.
`hashes/op` counts snapshot hashes needed to establish file content.
Reading known content again can leave this count at zero.
`plugin-calls/op` counts plugin spans, including excerpt requests.

### Focused checks

```sh
go test -run 'TestListedInputLocalizes|TestContentEditsSkipOnly' ./build/engine/{source,plan}
go test -race -count=3 -run 'TestEdgeReplay|TestOnlyReaders|TestOutputEdges|TestChangedProducer|TestNewSuccess|TestGroupRequiresCurrent|TestChangingTargets|TestOnlyTheUnverified' ./build/execution/{run,schedule,cache}
go test -race -count=3 ./dice
go test -race -count=3 -run 'TestMissing|TestAHidden|TestWhatARunReadByName|TestListedInput' ./build/engine/source
go test -run '^TestMissing' -bench '^BenchmarkMissingInputs$' -benchtime=500ms -benchmem -count=3 ./build/engine/source
go test -run TestEvaluationChangesFollowProducerInputs ./build/engine/evaluate
go test -race -count=3 -run 'TestEditedEvaluation|TestLookingOnlyWhere|TestEvaluationChanges|TestInputIndex|TestChangedProducer|TestNewSuccess|TestRetainedSchedule' ./build/engine/{evaluate,plan,pattern} ./build/execution/{run,schedule}
go test -run '^$' -bench '^BenchmarkActionReaders$' -benchmem -benchtime=200ms -count=3 ./build/engine/plan
go test -race -count=3 -run 'TestStructuralReads|TestStructuralGlobs|TestAnalysisGraph|TestAnalysisLocalizes|TestNewEvaluationDiscards|TestRetainedQuery|TestRetainedHints' ./build/engine/evaluate
go test -race -run 'TestRetainedPlanGraphRechecks|TestPlanGraph|TestRetainedPlanRequiresProviderEvidence|TestWorkerEvidenceParticipates' -count=3 ./build/engine/evaluate
go test -p 1 -run '^$' -bench '^BenchmarkRetainedPluginPlans$' -benchmem -benchtime=500ms -count=3 ./build/engine/evaluate
go test -run TestAnEditStagesOnlyTheEvaluationsOfItsModule ./build/daemon/service
go test -race -count=3 -run 'TestSelectionReaders|TestCrossSelectionLookups|TestChangingTargets|TestRetainedBuildFilterKeys|TestSwitchingBuildTargets' ./build/engine/{plan,evaluate,source} ./build/execution/run ./build/daemon/service
go test -p 1 -run '^$' -bench '^BenchmarkAThousandModulesSwitchTargets$' -benchmem -benchtime=1s -count=3 ./build/daemon/service
go test -run 'TestRetainedBuildOrder|TestEvaluationRootsCan|TestTraceKeepsFanIn' ./build/engine/plan ./build/execution/schedule
go test -race -run 'TestRetainedSchedule|TestSkippedWorkNeeds|TestWholeRepositoryActions|TestCancellation|TestConcurrentCommands' ./build/execution/schedule
go test -race -run 'TestGroupRequiresCurrent|TestChangedProducerExcludes|TestNewSuccessJoins|TestOnlyTheUnverified|TestUnchangedSubgraphBypasses' ./build/execution/{cache,run,schedule} ./build/daemon/service
go test -p 1 -run '^$' -bench 'BenchmarkAThousandModules(Unchanged|OneFileChanged)$' -benchmem -benchtime=1s -count=5 ./build/daemon/service
go test -run '^$' -bench BenchmarkHoldingListedFiles -benchmem -benchtime=300ms ./build/engine/source
go test -run '^$' -bench BenchmarkThousandModules -benchmem -benchtime=500ms -count=3 ./dice
```

`BenchmarkAThousandModulesSwitchTargets` alternates one and two modules
in the same workspace. Each timed iteration includes both builds. Custom
metrics such as `staged/op` are averages per build. The grid is simulated.

`BenchmarkActionReaders` compares a warm index lookup with scanning all
declarations for one edit in a set of separate module directories. It
excludes index construction, dependency traversal, staging and execution.

`BenchmarkRetainedPluginPlans` changes one in-memory file per iteration and
returns an equal synthetic plan. It measures validation after graph creation.
It excludes scanning the filesystem, running WebAssembly and executing actions.

The graph benchmark asks for one aggregate over 1,000 synthetic modules. Each module
has one input, a compiler and a consumer. It excludes filesystem discovery,
real compilers, RPCs, scheduling and event reporting. Check the daemon's
`BenchmarkAThousandModulesUnchanged` and `BenchmarkAThousandModulesOneFileChanged`
separately when integrating the graph.
