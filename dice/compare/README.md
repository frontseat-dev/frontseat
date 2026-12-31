# Comparing Frontseat DICE with Buck2

Run from the Frontseat repository root. Both commands run the full Go DICE
package and replay histories, execution counts and cancellation in Go.
The second also runs the pinned Rust `dice_tests`, `dice_core` and `dice` suites
and replays the shared scenarios on Rust.

```sh
bash dice/compare/compare.sh
bash dice/compare/compare.sh ../buck2
```

Both commands validate the [public](unit-tests.md), [core](core-tests.md)
and [runtime](runtime-tests.md) inventories. Each rejects malformed rows, duplicate
Rust cases, skipped subtests and mapped Go tests that did not run and pass.
The full comparison also fails when a Rust test is added, renamed, removed
or skipped. Every portable runtime case needs a passing Go test. Only a
Rust-specific case can omit one. Partial mappings fail the comparison.
Review each test against the upstream assertions when changing the pin. The core tests check the state in
isolation and leave production integration to separate tests.

The shared traces compare both engines directly. The unit test inventories
map separate implementations of the same assertions. A green comparison
cannot establish equivalence beyond those scenarios.

For paging, an injected input stays resident. An ordinary key with a codec
can be paged even when supplied through `ChangedTo`. Keep the page store
available for those overrides. An unreadable override fails the request
because computing the key could return a different value. Rehydrated keys
stay resident until retired. A codec returning `errors.ErrUnsupported` from
`EncodeValue` also keeps that key resident. Other errors abort eviction of
the entire batch. Restored allocation totals include only samples
from codecs that implement `MeasuredValueCodec`.

Use the repository's Go toolchain. For the second command, have `jq`, Git
and a clean Buck2 checkout at [buck2.rev](buck2.rev). Put rustup's
Cargo and rustc first on PATH so they honor Buck2's `rust-toolchain` file.
Cargo builds in the Buck2 checkout by default. To reuse an existing cache,
set `CARGO_TARGET_DIR` to an absolute path. The script reads Cargo's selected
artifacts and links the Rust drivers against those exact builds.
No Rust dependency enters Frontseat's build.

## What the replay checks

- The Rust history driver and Go's `TestBuck2DuplicateChangeRejectsBatch`
  check duplicate updates in both orders, including repeated equal values.
  Buck2's [updater](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/updater.rs)
  inserts the replacement before reporting the duplicate. Its test drops
  that updater. Go also refuses to commit the batch if the caller ignores
  the error from `Changed` or `ChangedTo`. Each new transaction can
  update the same key again.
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
  right. On step 20 the providers have the same value. Switching providers
  must rerun selection alone. Step 21 edits the dropped provider and runs
  nothing. Step 22 edits the new provider and runs all three keys.
  The counters are local to each replay. Both drivers use opaque
  values and native projections. At this pin Rust calls the projection twice
  on steps 7, 12, 14, 15 and 22, and Go calls it once. The result, selection
  count and consumer count agree. [Buck2 documents the duplicate evaluation](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src/epoch/evaluator.rs#L256-L275).
  Go reuses the projected key during recomputation. Each runtime has an exact
  projection count assertion.
- [Overlap](testdata/overlap/main_test.go) blocks a computation while two
  transactions at the same revision request it. Closing the first leaves
  the second reader with one execution and a reusable result. Cancelling
  both readers must stop the worker. A retry in the still-open transaction
  must run once more, then serve a cached read. Go waits for blocked
  goroutines with `synctest`. Rust polls the readers to `Pending` and uses
  explicit notifications. The timeout only guards against a hung process.
  Three more cases use different revisions. The older or newer transaction
  computes a key, closes, and only then does the other transaction ask for
  it. Both engines must compute once across an unrelated edit, in either
  direction, and twice across an explicit invalidation of the key.
  The `restore` and `unread` cases keep three snapshots open across
  A → B → A. The oldest computes a result after the latest opens, then
  closes. The latest must reuse that result and the middle must compute
  its own, even when no one read A before the first edit.
  In `adjacent`, the middle snapshot shares A with the oldest and the
  newest holds B. The middle must still reuse the oldest result after
  the oldest closes. The `successive` replay adds another snapshot of A
  and closes the middle one after reading the result. Both remaining
  snapshots must still get their respective values with two computations
  in total. In `inherited`, a fork reads the result after its parent has
  closed. Once that fork closes too, a surviving older snapshot must
  still reuse the result. Both engines must compute just once.

Each engine must match the independent expectation. The Rust code adapts
Buck2's `dice_tests/src/multiversion.rs` under [MIT](LICENSE-MIT). The
cancellation checks exercise the public API behavior behind
Buck2's `dropping_all_waiters_cancels_task` test in the epoch task suite.

Passing these scenarios establishes the specific outputs and counts above.
Other scheduling orders, memory use and throughput remain outside this check.
The [unit test inventory](unit-tests.md) tracks upstream cases separately.

## Updating the reference

Review the upstream API and the matching Go code together. Start with
the cases in the [public](unit-tests.md), [core](core-tests.md) and
[runtime](runtime-tests.md) inventories before changing the engine.

| Buck2 API | Frontseat | What to compare |
|---|---|---|
| `Key`, `DiceComputations::compute` | [Key and Compute](../key.go) | Dependency recording, equality and validity |
| `DiceTransactionUpdater::changed`, `changed_to`, `commit` | [TransactionUpdater](../transaction.go) | Invalidating a key, supplying a value and reading older snapshots |
| `ProjectionKey`, `compute_opaque` | [Projection and ComputeOpaque](../opaque.go) | Which consumers run after a change to one field and whether an unused base records an edge |
| `spawned` | [Spawned](../spawned.go) | Eager child execution, cancellation and dependency ownership |
| `is_idle`, `wait_for_idle` | [IsIdle and WaitForIdle](../idle.go) | Pending cancellation at the time of the wait |
| `page_out` | [PageOut and PagingStatus](../paging.go) | Revision reuse, storage traffic and concurrent updates |
| `to_introspectable` | [Introspect](../introspection.go) | A caller-owned view of keys and dependency indices |
| `unstable_take` | [Clear](../clear.go) | Old transactions, preserved inputs and detached work |
| Invalidation tracking | [InvalidationPaths](../invalidation.go) | Source priorities, versions and path order |
| Paging | [PageOut](../paging.go) | Recovery and notification on a failed decode |

Choose a reviewed Buck2 commit and put its full SHA in `buck2.rev`.
Use the new revision in the reference checkout and update the links in all three
inventories. Review changes to the tests, APIs and toolchain, including
assertions whose test names stayed the same. For each new or changed case,
port the relevant assertions to Go and document any differences. Keep a
shared trace when both engines can exercise the same operations. Run both
commands and investigate each difference before accepting the new pin.
