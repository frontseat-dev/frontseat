# Comparing Frontseat DICE with Buck2

Run from the Frontseat repository root. The first command runs Frontseat's
`TestBuck2*` tests and replays histories, execution counts and cancellation
in Go.
The second runs the full Go package, the pinned Rust `dice_tests` and
`dice_core` suites, and the same inputs against the Rust engine. The
[core inventory](core-tests.md) tracks the subset of internal Rust
behaviors covered by a corresponding Go assertion.

```sh
bash dice/compare/compare.sh
bash dice/compare/compare.sh ../buck2
```

Use a clean Buck2 checkout at [buck2.rev](buck2.rev). Have `jq`, Git and
the repository's Go toolchain on PATH. For the second command, put rustup's
Cargo and rustc first on PATH so they honor Buck2's `rust-toolchain` file.
Cargo builds in the Buck2 checkout by default. To reuse an existing cache,
set `CARGO_TARGET_DIR` to an absolute path. The script reads Cargo's selected
artifacts and links the Rust drivers against those exact builds.
No Rust dependency enters Frontseat's build.

## What the replay checks

- [History](testdata/history/main.go) uses a fixed seed for a chain and a
  graph whose selector switches between providers. It keeps all transactions
  alive. After each commit it makes four reads at randomly chosen historical
  transaction indexes. It then reads both depths of every transaction in
  reverse order. Expected answers come from direct indexing into the inputs.
  A failure reports the engine, read number, transaction index and depth.
- [Counts](testdata/counts/main.go) specifies the result and number of calls
  to each computed key for every step. It includes equal assertions, provider
  switches, equal intermediate results, edits to a discarded dependency and
  restoration after a skipped read. A mismatch fails even if the result is
  right. The counters are local to each replay. Both drivers use opaque
  values and native projections. At this pin Rust calls the projection twice
  on steps 7, 12, 14 and 15, and Go calls it once. The result and consumer
  count agree. Each runtime has an exact projection count assertion.
- [Overlap](testdata/overlap/main_test.go) blocks a computation while two
  transactions at the same revision request it. Closing the first leaves
  the second reader with one execution and a reusable result. Cancelling
  both readers must stop the worker. A retry in the still-open transaction
  must run once more, then serve a cached read. Go waits for blocked
  goroutines with `synctest`. Rust polls the readers to `Pending` and uses
  explicit notifications. The timeout only guards against a hung process.

Each engine must match the independent expectation. The Rust code adapts
Buck2's `dice_tests/src/multiversion.rs` under [MIT](LICENSE-MIT). The
cancellation checks exercise the public API behavior behind
Buck2's `dropping_all_waiters_cancels_task` test in the epoch task suite.

Passing these scenarios establishes the specific outputs and counts above.
Other scheduling orders, memory use and throughput remain outside this check.
The [unit test inventory](unit-tests.md) tracks upstream cases separately.

## Updating the reference

Review the upstream API and the matching Go code together. Start with
the cases in [the inventory](unit-tests.md) before changing the engine.

| Buck2 API | Frontseat | What to compare |
|---|---|---|
| `Key`, `DiceComputations::compute` | [Key and Compute](../key.go) | Dependency recording, equality and validity |
| `DiceTransactionUpdater::changed`, `changed_to`, `commit` | [TransactionUpdater](../transaction.go) | Invalidating a key, supplying a value and reading older snapshots |
| `ProjectionKey`, `compute_opaque` | [Projection and ComputeOpaque](../opaque.go) | Which consumers run after a change to one field and whether an unused base records an edge |
| `unstable_take` | [Clear](../clear.go) | Old transactions, preserved inputs and detached work |
| Invalidation tracking | [InvalidationPaths](../invalidation.go) | Source priorities, versions and path order |
| Paging | [PageOut](../paging.go) | Recovery and notification on a failed decode |

Choose a reviewed Buck2 commit and put its full SHA in `buck2.rev`.
Use the new revision in the reference checkout and review changes to the
upstream tests, APIs and toolchain. Run both commands, investigate each
difference and update the inventory with the same change. Preserve existing
expectations unless the intended behavior changes.

The full comparison checks the revision linked in the inventory, the
upstream test names and the passing Go counterparts. Review the assertions
even when names stay the same. For a changed case, port the same operations
and assertions to Go. Record any gap in the inventory. Keep a shared trace
when both engines can exercise the same operations.
