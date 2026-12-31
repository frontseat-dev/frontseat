# DICE runtime test coverage

These cases come from the [Buck2 dice library](https://github.com/facebook/buck2/tree/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice/src).
Run `bash dice/compare/compare.sh ../buck2` from the repository root.

Match means the Go test exercises the corresponding outcome. Every portable
case needs a passing Go counterpart. A missing or partial mapping fails the
comparison. Rust-only identifies an implementation detail tied to Rust types
or storage. The comparison
checks the inventory and runs the mapped tests. It cannot prove that
two implementations have identical behavior.

| Rust test | Coverage | Go test | Evidence or gap |
|---|---|---|---|
| `api::cycles::tests::parse` | Match | `TestBuck2DetectCycles` | Enabled and disabled accept either ASCII case. Invalid text is retained in the error. |
| `api::demand::tests::test_request` | Rust-only | — | Rust demand dispatch uses type-erased references and lifetimes. |
| `core::graph::tests::a_dep_less_recompute_under_the_same_epsilon_adopts_the_stored_revision` | Match | `TestBuck2RepeatedCertificate` | An empty trace keeps the stored instance and revision until an explicit force. |
| `core::graph::tests::a_dirtied_key_offers_a_stale_candidate` | Match | `TestBuck2ResidentRevisions` | A forced key retains the old candidate under a different epsilon and reattaches its revision after equal recomputation. |
| `core::graph::tests::asserted_values_of_computed_keys_page_out` | Match | `TestBuck2AssertedComputedPages` | An override pages out and rehydrates once, retaining its value through clear. |
| `core::graph::tests::dependency_validated_keeps_its_revision_when_superseded` | Match | `TestBuck2SupersededValidationKeepsRevision` | An older validation finishes after a newer publication. It preserves its instance and revision without installing a claim in the newer history. |
| `core::graph::tests::dependency_validated_paged_out_value_stays_paged_out` | Match | `TestBuck2ValidatePagedCertificate` | Reissuing a validated trace leaves its value paged and restores it only on demand. |
| `core::graph::tests::identical_certificate_over_paged_out_value_makes_it_resident` | Match | `TestBuck2RepeatedPagedCertificate` | An identical trace installs the incoming result as resident at the old revision without storage reads. |
| `core::graph::tests::identical_certificate_reuses_stored_value_without_equality` | Match | `TestBuck2RepeatedCertificate` | Repeated publication retains the first instance and revision without equality. A different join structure cannot match. |
| `core::graph::tests::injected_values_refind_their_revisions` | Match | `TestBuck2InjectedRevisionsAcrossContexts` | The sequence 42, 43, 42, 42 restores the first live revision across distinct contexts. Equal reinjection keeps the version. |
| `core::graph::tests::page_out_index_tracks_the_values` | Match | `TestBuck2PageOutIndexTracksValues` | Candidate and page sets track selective eviction, hydration, stale completion, codec refusal and clear. The injected input survives. |
| `core::graph::tests::recompute_over_paged_out_value_mints_fresh_revision` | Match | `TestBuck2RepeatedPagedCertificate` | A new premise and the same output over a page produce a fresh revision without comparison. |
| `core::graph::tests::recompute_to_distinct_value_mints_fresh_revision` | Match | `TestBuck2ResidentRevisions` | A different result advances the revision independently of the old reader. |
| `core::graph::tests::recompute_to_equal_value_reuses_revision` | Match | `TestEpochWorkerReuse` | An equal recomputation retains both instance and revision. |
| `core::graph::tests::take_keeps_revision_counters` | Match | `TestBuck2VersionLifetime` | Clear preserves a strictly increasing revision counter. |
| `core::internals::tests::non_pageable_nodes_are_not_page_out_candidates` | Match | `TestBuck2EpochPageNoCodec` | Values without codecs stay resident. |
| `core::internals::tests::state_ctx_at_version` | Match | `TestBuck2VersionLifetime` | Concurrent readers share a view and a reopened version uses another epoch. |
| `core::internals::tests::state_tracks_pending_cancellation` | Match | `TestEpochCacheDrain` | Two finished requests and two prior cancellations leave three workers draining. Releasing two and closing a second view leaves exactly two workers, then zero. |
| `core::internals::tests::update_state_gets_next_version` | Match | `TestBuck2VersionLifetime` | The initial version advances only on commit. |
| `core::internals::tests::writes_from_before_a_take_are_cancelled` | Match | `TestClearRejectsOldWorkAcrossSnapshots` | Work from an old view cannot publish into the cleared engine. |
| `core::versions::tests::discarding_cancels_earlier_versions` | Match | `TestClearRejectsOldWorkAcrossSnapshots` | Clearing rejects old requests while a fresh view is usable. |
| `core::versions::tests::simple_version_increases` | Match | `TestBuck2VersionLifetime` | The last reader releases the shared epoch. |
| `core::versions::tests::version_epoch_relevant` | Match | `TestEpochPairsAcrossReopenedVersions` | The matching handle succeeds. Foreign, crossed and closed handles fail, including a stale handle for the same reopened version. |
| `deps::encoding::test::decoder_returns_errors_on_wrong_type` | Rust-only | — | Go stores typed edges and spans in memory without this packed decoder. |
| `deps::encoding::test::encoding_and_decoding_works` | Rust-only | — | Go stores typed edges and spans in memory without this binary encoding. |
| `deps::tests::recording_deps_tracker_tracks_deps_invalid` | Match | `TestBuck2RecordedDependencies` | Both keys 2 and 3 remain recorded during the transaction. A temporary key 3 expires along with its parent while key 2 survives. |
| `deps::tests::recording_deps_tracker_tracks_deps` | Match | `TestBuck2RecordedDependencies` | A valid pair records exactly keys 2 and 3 and preserves both dependencies and the result after close. |
| `deps::tests::recording_deps_tracker_tracks_invalidations` | Match | `TestBuck2DependencyInvalidations` | Source 101 at version 8 stays the newest normal source when the join adds high source 102 from version 6. |
| `deps::tests::test_series_parallel_record_and_iter` | Match | `TestBuck2SeriesParallelRecording` | The recorded reads and join spans reproduce both parallel groups, the nested pair, and every serial leaf in order with one or five workers. |
| `epoch::cache::tests::test_drain_task` | Match | `TestEpochCacheDrain` | Closing the transaction drains three active workers, keeps two completed values, excludes two prior cancellations and rejects new work. |
| `epoch::task::projections::tests::insert_computed_delivers_value_to_winner_and_waiters` | Match | `TestEpochWorkerProjectionWaiters` | ComputeFinished precedes publication. The projection stays unavailable until completion, then the first reader, four joining readers and a direct lookup receive one computed value. |
| `epoch::task::tests::dropping_all_waiters_cancels_task` | Match | `TestCancelLastSharedRequestAndRetry` | Cancelling both readers leaves no published result and a retry starts a new worker. |
| `epoch::task::tests::dropping_termination_observer_does_not_cancel_task` | Match | `TestEpochWorkerCompletion` | Cancelling a passive wait on the termination channel keeps both readers and their worker active. A third reader joins and receives the same answer. |
| `epoch::task::tests::multiple_promises_all_completes` | Match | `TestEpochWorkerProjectionWaiters` | Five concurrent waiters on the same task all receive its value after release. |
| `epoch::task::tests::never_ready_results_in_terminated` | Match | `TestEpochWorkerExitWithoutResult` | A worker exits without a value. The waiter observes termination, the request is removed and a retry computes successfully. |
| `epoch::task::tests::not_ready_until_dropped` | Match | `TestEpochWorkerCompletion` | Deferred cleanup keeps the computed value unavailable. After delivery the task and cached result remain live while a weak reference confirms the worker was released. |
| `epoch::task::tests::simple_task` | Match | `TestEpochWorkerCompletion` | Two pending readers receive the same value after one worker finishes and the request leaves the active set. |
| `epoch::task::tests::task_that_already_cancelled_returns_cancelled` | Match | `TestCancelLastSharedRequestAndRetry` | The next request after cancellation restarts the computation and gets the fresh result. |
| `epoch::tests::activation_tracker::test_events_modern` | Match | `TestBuck2EpochStageCutoff` | Both stages report their dependencies and stored data. On the second revision only the outer stage reports reuse and omits data. |
| `epoch::tests::ctx_spawned::spawned_basic` | Match | `TestBuck2EpochJoinedInputs` | The awaited child returns the injected value 42. |
| `epoch::tests::ctx_spawned::spawned_multiple` | Match | `TestBuck2EpochJoinedInputs` | Two successive child tasks read 10 and 20 and the parent returns 30. |
| `epoch::tests::ctx_spawned::spawned_runs_without_await` | Match | `TestBuck2EpochJoinedInputs` | The child sends its result on a channel before the caller invokes await. |
| `epoch::tests::ctx_spawned::spawned_tracks_deps` | Match | `TestBuck2EpochJoinedInputs` | An empty commit reuses 100. Changing the injection to 200 runs the parent exactly once more. |
| `epoch::tests::demo::demo` | Match | `TestBuck2ExplicitFileChangeAndInjectedEncoding` | A file edit stays hidden until explicitly dirtied. Changing the injected encoding then translates the smile. |
| `epoch::tests::events::test_events_modern` | Match | `TestBuck2EpochStageCutoff` | The ordered events include nested execution on the first revision and dependency checks with only the inner stage recomputed on the second. |
| `epoch::tests::general::dice_computations_are_parallel` | Match | `TestBuck2EpochRequestBarrier` | Ten distinct requests on separate transaction views all start before release and return their expected values. |
| `epoch::tests::general::different_data_per_compute_ctx` | Match | `TestBuck2EpochTransactionData` | Distinct requests on two open transactions see their respective input values 0 and 1. |
| `epoch::tests::general::dropping_request_future_cancels_execution` | Match | `TestBuck2EpochReopensAfterCancellation` | Canceling the sole blocked reader stops the worker before release and leaves no published answer. |
| `epoch::tests::general::dropping_request_future_doesnt_cancel_if_multiple_requests_active` | Match | `TestCancelOneSharedRequest` | One reader cancels while the other receives the same worker's successful result. |
| `epoch::tests::general::invalid_update` | Match | `TestBuck2InvalidChangeCannotBecomePersistent` | Supplying a transient value fails during staging and a valid replacement succeeds. |
| `epoch::tests::general::set_injected_multiple_times_per_commit` | Match | `TestBuck2DuplicateChangeRejectsBatch` | Distinct inputs publish together and two updates of one key report a duplicate. |
| `epoch::tests::general::set_injected_with_no_change_no_new_ctx` | Match | `TestBuck2EpochInjectedVersion` | Supplying the same zero twice leaves the tracked version at 2 after both commits. |
| `epoch::tests::general::test_dice_usable_after_cancellations` | Match | `TestBuck2EpochReopensAfterCancellation` | Closing the only view drains canceled work and a new transaction runs the same key successfully. |
| `epoch::tests::general::test_is_idle_respects_active_transactions` | Match | `TestBuck2IdleRespectsActiveTransactions` | Both idle APIs report idle while an active request is blocked and again once it finishes. |
| `epoch::tests::general::user_cycle_detector_is_present_modern` | Match | `TestBuck2EpochFibEdges` | Every computation retrieves a guard of the expected type for its own key. |
| `epoch::tests::general::user_cycle_detector_receives_events` | Match | `TestBuck2EpochFibEdges` | Fib(20) returns 6765 with one start and finish per key and the expected child edges reported between them. |
| `epoch::tests::keys::concurrent_identical_requests_are_deduped` | Match | `TestBuck2EpochRequestBarrier` | Three concurrent identical requests share one blocked worker and all succeed. |
| `epoch::tests::keys::different_requests_are_spawned_in_parallel` | Match | `TestBuck2EpochRequestBarrier` | Ten distinct keys on a single transaction reach the barrier before release. |
| `epoch::tests::page_out::always_unequal_recompute_skips_old_value_page_in` | Match | `TestBuck2EpochPageAlwaysUnequal` | Both edits recompute the key. The always-unequal marker avoids reading the old page. |
| `epoch::tests::page_out::check_deps_paged_out_hydrates_to_compare_equal_recompute` | Match | `TestBuck2EpochPageEqualRecompute` | The paged modulo key recomputes on the same dependency, reads one old page for comparison and preserves the observer’s single computation. |
| `epoch::tests::page_out::check_deps_paged_out_hydrates_when_deps_are_unchanged` | Match | `TestBuck2EpochPageUnchangedDependency` | Changing 1 to 3 preserves the modulo dependency. The parent computes once and hydrates once. |
| `epoch::tests::page_out::check_deps_paged_out_skips_page_in_when_deps_change` | Match | `TestBuck2EpochPageSelectorChanged` | Switching between two equal leaves recomputes without a page read. A subsequent edit to the newly selected leaf reaches the parent. |
| `epoch::tests::page_out::pagable_status_by_type_is_deterministically_ordered` | Match | `TestBuck2EpochPageTypeOrder` | Equal totals sort by key type name. Adding another value puts the largest type first. |
| `epoch::tests::page_out::pagable_status_reports_resident_then_paged_out` | Match | `TestBuck2EpochPageResidentCounts` | The totals and per-type counts show three residents initially and two pages plus one resident afterwards. |
| `epoch::tests::page_out::page_out_does_not_evict_a_recomputed_value` | Match | `TestBuck2EpochPageRacingRecompute` | Recomputing during stalled serialization publishes zero. Finishing the old write evicts nothing and the next transaction reads zero from memory. |
| `epoch::tests::page_out::page_out_racing_check_deps_keeps_reused_value_hydrated` | Match | `TestBuck2EpochPageRacingReuse` | A stored result pages out during blocked validation. Both batch and individual readers finish from the captured instance without a storage read. Changed dependencies force recomputation. |
| `epoch::tests::page_out::page_out_skips_no_value_serialize_keys` | Match | `TestBuck2EpochPageNoCodec` | A key without a codec returns 35 before and after paging, with one computation and no pages written or read. |
| `epoch::tests::page_out::page_out_without_storage_is_noop` | Match | `TestBuck2EpochPageWithoutStorage` | A nil store succeeds, pages nothing and leaves the computed result resident. |
| `epoch::tests::page_out::paged_out_value_is_hydrated_on_next_lookup` | Match | `TestBuck2EpochPageHydrate` | The first lookup after paging returns 700 with one storage read and one computation overall. |
| `epoch::tests::page_out::rehydrated_value_stays_in_memory` | Match | `TestBuck2EpochPageStaysResident` | The first lookup and five more transactions after paging use one disk read and no recomputation. |
| `epoch::tests::page_out::validation_only_dependency_currently_pages_in_before_value_demand` | Match | `TestBuck2EpochPageValidationBeforeDemand` | Observer validation reads one page before a direct request, which causes no further read. Both keys compute once. |
| `epoch::tests::spawner::uses_custom_spawner` | Match | `TestBuck2EpochCustomSpawner` | One asynchronous request queues exactly one job with the custom spawner and completes when that job runs. |
| `epoch::tests::transients::demo_with_transient` | Match | `TestBuck2TransientPropagatesThroughValidConsumers` | A valid consumer retains the transient failure until close and returns 512 on the next transaction. |
| `epoch::tests::transients::invalid_results_are_not_cached` | Match | `TestBuck2TransientSharesOnlyWhileVersionIsLive` | A temporary leaf runs once across overlapping readers and runs again after the last one closes. |
| `epoch::tests::user_data::different_data_per_compute_ctx` | Match | `TestBuck2EpochTransactionData` | Two live views with different per-request data return 0 and 1 for distinct keys. |
| `epoch::worker::tests::mismatch_epoch_results_in_cancelled_result` | Match | `TestClearRejectsOldWorkAcrossSnapshots` | Clearing the epoch rejects both in-flight results and protects the new assertion. |
| `epoch::worker::tests::reuse_write_refreshes_stored_dep_revisions` | Match | `TestEpochWorkerReuse` | An equal consumer recomputation after a changed middle records the new dependency revision and skips later equal rechecks. |
| `epoch::worker::tests::spawn_with_no_previously_cancelled_task` | Match | `TestEpochWorkerCompletion` | The first request runs its worker exactly once and delivers the value. |
| `epoch::worker::tests::spawn_with_previously_cancelled_task_nested_cancelled` | Match | `TestBuck2CancelledRetryWaitsForCleanup` | Cancelling a retry during cleanup keeps the third request blocked until the original worker releases its resources. |
| `epoch::worker::tests::spawn_with_previously_cancelled_task_that_cancelled` | Match | `TestBuck2CancelledRetryWaitsForCleanup` | A new request runs again once the cancelled worker finishes cleanup. |
| `epoch::worker::tests::spawn_with_previously_cancelled_task_that_finished` | Match | `TestEpochWorkerCompletion` | Cancelling a completed worker and its readers preserves the value. Go reuses the publication without another spawn, computation or write. |
| `epoch::worker::tests::test_cancellation_async_correct_does_not_cache` | Match | `TestEpochWorkerCancelledResult` | Cancellation wakes a worker blocked on Done, discards its returned value and caches the retry. |
| `epoch::worker::tests::test_cancellation_non_cancelled_context_caches_good_value` | Match | `TestEpochWorkerCancelledResult` | A worker ignoring context cancellation runs to release, its value is discarded and the next successful result is cached. |
| `epoch::worker::tests::test_cancellation_non_cancelled_observer_caches_good_value` | Match | `TestEpochWorkerCancelledResult` | A worker holding an unpolled Done channel runs to release, its value is discarded and the next successful result is cached. |
| `epoch::worker::tests::test_cancellation_sync_correct_context_does_not_cache` | Match | `TestEpochWorkerCancelledResult` | A synchronous Err check sees cancellation and the worker’s value is discarded before retry. |
| `epoch::worker::tests::test_cancellation_sync_correct_observer_does_not_cache` | Match | `TestEpochWorkerCancelledResult` | Polling a captured Done channel sees cancellation and the worker’s value is discarded before retry. |
| `epoch::worker::tests::test_check_dependencies_can_eagerly_check_all_parallel_deps` | Match | `TestBuck2EagerParallelBranches` | Key 9 changes and the root reports its decision while 3 and 13 are blocked. Draining the other branches checks exactly 15 leaves and skips 10 to 12, 18 and 19. |
| `epoch::worker::tests::test_check_dependencies_stops_at_changed` | Match | `TestEpochWorkerSeriesStopsAtChange` | Changing both providers runs only the first when its new value removes the second read. |
| `epoch::worker::tests::test_detecting_changed_dependencies` | Match | `TestEpochWorkerReuse` | A changed middle value reruns the consumer and a later equal middle leaves its run count unchanged. |
| `epoch::worker::tests::test_values_gets_resurrect_if_deps_dont_change_regardless_of_equality` | Match | `TestEpochWorkerReuse` | Repeated equal dependency results preserve the original pointer even when the consumer always reports unequal values. |
| `epoch::worker::tests::when_equal_return_same_instance` | Match | `TestEpochWorkerReuse` | Two equal computations return the same pointer and retain the original revision. |
| `introspection::graph::tests::test_short_type_name` | Match | `TestBuck2IntrospectionShortTypeName` | Simple names shorten, including function-local types. Generic names retain type information. |
| `introspection::tests::test_serialization_dense` | Match | `TestBuck2IntrospectionSerializationDense` | A dense graph round-trips through the Go encoder. The byte formats differ. |
| `introspection::tests::test_serialization` | Match | `TestBuck2IntrospectionSerialization` | Five typed keys have exactly the four directed edges in the upstream chain. |
| `key::tests::downcast_key_does_not_increase_refs` | Rust-only | — | Go does not use Arc downcasts. |
| `key_index::tests::test_max_index_in_shard` | Rust-only | — | The Go key index does not pack sharded IDs. |
| `key_index::tests::test` | Rust-only | — | Go uses a comparable-key index without a Rust shard identifier. |
| `opaque::tests::opaque_records_deps_when_used` | Match | `TestBuck2UnusedOpaqueValue` | Only consuming or projecting a value records a dependency. |
| `storage::tests::metered_storage_counts_datakey_io` | Match | `TestPagingStatusDuringParallelLoad` | Encoded payload reads and writes contribute their byte lengths without digest overhead. |
| `storage::tests::metered_storage_counts_nested_arc_sub_values` | Rust-only | — | The Go codec has no nested Arc object encoding. |
| `storage::tests::page_in_metrics_breakdown` | Match | `TestBuck2PageInMetricsBreakdown` | Separate key types retain successful load counts, fetch and decode times, encoded bytes and net restored bytes. |
| `storage::tests::page_in_metrics_restored_bytes_can_net_negative` | Match | `TestBuck2PageInMetricsRestoredBytesCanNetNegative` | Signed samples of 1000 and −1500 sum to −500. Codecs opt into allocation measurement. |
| `updater::tests::changes_are_recorded` | Match | `TestBuck2RecordedChanges` | The updater holds two ordinary invalidations and two supplied values, and rejects a duplicate. |
| `updater::tests::transaction_versions` | Match | `TestBuck2VersionLifetime` | Staging two dirties leaves version one unchanged until commit advances it to two. |
| `value::tests::test_invalidation_paths` | Match | `TestBuck2InvalidationSequence` | Versions two, three and four select normal, then high, then newer normal while retaining the high source. |
