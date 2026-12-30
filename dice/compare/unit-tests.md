# DICE unit test comparison

This source audit covers the [`dice_tests` crate](https://github.com/facebook/buck2/tree/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_tests/src)
at [the pinned Buck2 commit](buck2.rev) and [Frontseat's Go DICE tests](../../dice).
It counts Rust test functions once each. It excludes Buck2's internal
`dice_core` and epoch tests, fuzz targets, benchmarks and comparison drivers.

Each of the 18 upstream tests has a Go behavioral counterpart.
A match checks the same behavior and decisive outcomes. Partial coverage
exercises a related mechanism but leaves an assertion or operation untested.
Missing means no Go test exercises the relevant contract. The table covers
these particular assertions only. The [shared traces](README.md) also
measure a difference in the number of native projection calls.

## Individual cases

Names are relative to `dice_tests/src/lib.rs`. The Go column names
the relevant test, including repeated references to the same test.

| Rust test | Coverage | Go test | Evidence or gap |
|---|---|---|---|
| `compute_borrows::test_compute_results_outlive_ctx_borrows` | Match | `TestBuck2ComputeResultsOutliveContextBorrows` | Both retain references from a join and a nested join across a sequential read, then dereference them to sum 1612. Go checks pointer lifetime at runtime. Rust additionally checks borrows at compile time. |
| `general::test_dice_recompute_doesnt_reuse_wrong_deps` | Match | `TestBuck2EqualAnswersFromDifferentProviders` | Three versions select different providers. Reading versions 1, 3, 2 must return 100, 100, 300. |
| `general::test_dice_clear_doesnt_break_ongoing_computation` | Match | `TestBuck2ClearRejectsRequestsOnOldTransaction` | After clearing, another Fibonacci request on the old transaction fails. A new Go transaction computes 89. |
| `general::test_dice_clear_doesnt_cause_inject_compute` | Match | `TestBuck2ClearDoesNotComputeInjectedLeaf` | A deferred request cannot invoke an injected key after clearing. A Go closure models the unpolled Rust future. |
| `general::dropped_dep_does_not_leave_stale_rdep_edge` | Match | `TestBuck2DroppedDependencyLeavesNoReverseEdge` | After dropping the right input, editing it leaves the consumer clean before lookup. Go also reselects the input and checks its new value. |
| `invalidation_tracking::test_compute_tracks_invalidations` | Match | `TestBuck2ComputeTracksInvalidations` | Both check the normal and high priority paths, exact source keys, ordering and versions. |
| `invalidation_tracking::test_compute_tracks_invalidations_over_versions` | Match | `TestBuck2ComputeTracksInvalidationsOverVersions` | Both change an injection and invalidate an intermediate key, checking the two paths at each version. |
| `legacy::demo::demo` | Match | `TestBuck2ExplicitFileChangeAndInjectedEncoding` | An unannounced file edit keeps the cached value. Explicit invalidation reveals the edit. Changing only the injected encoding changes the rendered text. |
| `legacy::projection::smoke` | Match | `TestBuck2PropertyProjection` | Both project a field from an opaque configuration and check completion order for identical and unrelated edits. |
| `linear_recompute::test_linear_recompute_tracks_deps` | Match | `TestBuck2LinearReadRetainsEveryDependency` | Reading 100 intermediate keys yields 4950. Changing leaf 50 to zero yields 4900. Go also checks the intermediate execution count. |
| `multiversion::test_a_multiversion_bug` | Match | `TestBuck2OutOfOrderVersions` | Commit 1, 2, 1 before any reads. Read intermediate keys in versions 1, 3, 2 and roots in versions 2, 1, 3. |
| `multiversion::injected_key_returning_to_earlier_value_revalidates_dependents` | Match | `TestBuck2RestorationSkipsAnUnobservedEdit` | After the consumer skips version 2, restoring 1 avoids computation and supplying 3 requires it. Go counts calls directly. |
| `opaque::key_does_not_read_opaque` | Match | `TestBuck2UnusedOpaqueValue` | Computing an unused opaque base records no dependency. Changing it runs neither key. Consuming the full value is the positive control. |
| `paging::failed_hydrate_of_paged_out_value_recomputes` | Match | `TestBuck2FailedHydrateRecomputes` | After failed deserialization a read returns 700 within a timeout. Go uses a test file store, Rust uses SQLite. |
| `paging::failed_hydrate_reports_a_hydration_failed_event` | Match | `TestBuck2HydrationFailedEvent` | Both require exactly one hydration failure report identifying the key. |
| `projection::concurrent::concurrent_identical_requests_are_reused` | Match | `TestBuck2ProjectionReuseAfterReacquiringBase` | Both request one projection twice, reacquire the opaque base and project again, checking that the projection ran once. |
| `projection::smoke::smoke` | Match | `TestBuck2PropertyProjection` | An equal base skips projection. An unrelated field edit recomputes the projection and preserves the consumer. Both check completion order. |
| `projection::smoke::projection_sync_and_then_recompute_incremental_reuses_key` | Match | `TestBuck2ProjectionBeforeConsumerAfterInjection` | An injected edit changes an unselected field. Reading the projection before the consumer preserves the cached consumer. |

## Rechecking the inventory

From the Frontseat repository root with the sibling Buck2 checkout at the
pin, list the Rust declarations and Go test functions with these commands.

```sh
test "$(git -C ../buck2 rev-parse HEAD)" = "$(cat dice/compare/buck2.rev)"
rg -n -A1 '^#\[(tokio::)?test\]' ../buck2/dice/dice_tests/src
rg -n '^func Test' dice -g '*_test.go'
```

The table describes assertion coverage. A passing comparison driver alone
does not establish that either full unit suite passed.
