# Buck2 DICE core behavior

Each row names a passing Go assertion for a test in Buck2's
[`dice_core` library](https://github.com/facebook/buck2/tree/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src)
at [the pinned revision](buck2.rev). Several rows can refer to one Go test.
The [public API inventory](unit-tests.md) covers a separate crate.

Buck2 calls a record of the inputs and output revisions of a computation a
certificate. A claim says which interval of a branch that certificate covers.
A candidate can help a worker recompute an answer but needs validation before
use. The epsilon token identifies the revision of an untracked input.

## What a mapping means

- The tests in [commit](../core_commit_test.go), [fork](../core_fork_test.go),
  [resolution](../core_resolve_test.go) and [write](../core_write_test.go)
  exercise Go's low-level state directly. They check properties such as
  interval boundaries, reverse edges and which branch owns a claim.
  The [checked fixture](../core_invariants_test.go) also scans the state
  after every successful commit, fork, write and take, following Buck2's
  [invariant checks](https://github.com/facebook/buck2/blob/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src/invariants.rs).
  It checks parent links, histories, slot membership, claim windows, the
  closed index, attachment support and reverse-edge sets. The Go core
  has no separate key counter to compare with enumeration.
- The [generated cases](../core_oracle_test.go) check the Go state against
  independent calculations and use the same invariant checks. Each engine
  runs its own generated histories.
  The comparison checks that both suites pass. It does not compare the
  intermediate states of those histories across languages.
- The remaining rows exercise typed keys, active transactions and retained
  snapshots. Some cover only the externally visible part of the Rust case.
  For example, preserving an older reader's value does not establish where
  its certificate lives. These rows describe the actual assertion.
- [Resident graph tests](../resident_test.go) check that the core decides
  validity and reattaches certificates for unchanged reads. Overlapping
  snapshots keep separate heads and [share results on demand](../history.go).
  The low-level tests also exercise historical branches and cascades.

## Mapped behavior

| Rust case | Go test | What the Go assertion establishes |
|---|---|---|
| `fuzz::an_honest_environment_gets_sound_and_complete_answers` | `TestBuck2CoreHonestEnvironment` | Generated DAG queries must agree with a forward evaluation. Head writes must attach, and unrelated changes must leave valid keys alone. |
| `fuzz::arbitrary_certificates_are_never_unsoundly_valid` | `TestBuck2CoreArbitraryCertificates` | The oracle derives justified revisions from inputs and all writes. Every valid result must belong to that set, even for contradictory or cyclic premises. |
| `tests::cascade::a_closed_install_at_the_parent_fills_in_a_child_forked_inside_its_window` | `TestBuck2CoreLateResultReachesSuccessors` | A late answer reaches compatible intermediate snapshots, which gain edges, while a newer snapshot with a different input computes its own answer. |
| `tests::cascade::a_different_certificate_for_the_same_revision_rehomes_the_child` | `TestBuck2CoreSameRevisionRehomesChild` | The parent writes the same revision with another dependency. The child owns an open claim with the original certificate and only its original reverse edge. |
| `tests::cascade::a_dirty_at_the_parent_does_not_leak_into_a_child_forked_before_it` | `TestBuck2CoreParentDirtyIsLocal` | A child forked before the edit remains clean. |
| `tests::cascade::a_parent_dirtying_then_changing_the_dep_leaves_the_childs_view_intact` | `TestBuck2CoreParentReplacementPreservesChildReads` | A parent invalidation followed by a dependency edit preserves the prior child view. |
| `tests::cascade::an_equal_certificate_from_another_allocation_is_the_same_certificate` | `TestBuck2CoreEqualTraceAcrossAllocations` | Two allocations with identical traces compare equal. After restoring the parent input, the child keeps an equivalent local claim. |
| `tests::cascade::child_unknown_before_and_after_is_untouched` | `TestBuck2CoreLateParentLeavesChildAlone` | A late parent result leaves a missing child computation absent. |
| `tests::cascade::child_with_own_claim_is_skipped` | `TestBuck2CoreLateParentLeavesChildAlone` | An independent child result survives a late parent computation. |
| `tests::cascade::fill_in_attaches_child_and_grandchild_by_inheritance` | `TestBuck2CoreLateResultReachesSuccessors` | Two successive snapshots import one late computation on demand. Both gain reverse edges. Rust checks eager branch attachment. |
| `tests::cascade::partial_cover_at_the_child_shadows_then_installs_on_the_childs_turn` | `TestBuck2CorePartialChildCover` | Installation reaches the parent before the child. The child claim covers its first version only and leaves no active reverse edge. |
| `tests::cascade::reissuing_a_certificate_with_a_later_window_rehomes_the_child` | `TestBuck2CoreReissuedClaimRehomesChild` | Reissuing a certificate after restoring an input replaces the parent interval. The child owns an open claim pointing to the original certificate. |
| `tests::cascade::replacing_a_claim_the_child_inherits_rehomes_it` | `TestBuck2CoreReplacementRehomesChild` | The parent receives a new revision. The child pins its original certificate across an unrelated edit and invalidates it when its own dependency changes. |
| `tests::commit::a_change_closes_its_transitive_dependents_only` | `TestBuck2ChangeClosesOnlyTransitiveConsumers` | Only the chain reading the changed input becomes dirty. |
| `tests::commit::a_childs_edges_survive_the_parent_draining_its_own` | `TestBuck2CoreChildKeepsDroppedParentEdge` | The parent switches providers. Editing the old provider leaves the parent clean and invalidates the child. Go removes the edge during recomputation. |
| `tests::commit::a_commit_with_no_effective_change_returns_the_head` | `TestBuck2UnchangedAssertionsPreserveRevision` | An equal batch preserves the graph revision. |
| `tests::commit::a_dirty_always_mints_a_version` | `TestBuck2CoreRepeatedDirtyAdvancesSource` | Each force advances the tracked source version. |
| `tests::commit::a_dirty_closes_the_key_and_its_dependents` | `TestBuck2CoreParentDirtyIsLocal` | A forced key and its consumer become dirty together. |
| `tests::commit::a_key_appearing_twice_in_one_commit_panics` | `TestBuck2DuplicateChangeRejectsBatch` | The public updaters reject duplicate changes before reaching the core. Go also rejects a subsequent commit of that batch. |
| `tests::commit::a_key_certified_before_take_still_cannot_be_asserted` | `TestBuck2CoreCertifiedBeforeTakeCannotBeAsserted` | After clearing claims, an unrelated assertion succeeds while an assertion for a previously certified key panics. |
| `tests::commit::asserting_a_certified_key_panics` | `TestBuck2CoreAssertingCertifiedKeyPanics` | A computed key cannot become an asserted input. An unrelated key accepts an assertion. |
| `tests::commit::asserting_the_current_revision_mints_no_version` | `TestBuck2UnchangedAssertionsPreserveRevision` | Equal inputs retain the revision. Editing and restoring each advance it. |
| `tests::commit::asserting_the_inherited_revision_on_a_child_mints_no_version` | `TestBuck2CoreInheritedAssertions` | Reasserting the inherited input leaves the revision and consumer unchanged. A subsequent edit dirties that consumer. |
| `tests::commit::batched_changes_close_overlapping_dependents_only` | `TestBuck2CoreCommitDrainsOnlyClosedEdges` | Both batch orders on local and inherited keys advance once. Only the affected keys close and lose reverse edges. The parent and independent key stay valid. |
| `tests::commit::certifying_an_asserted_key_panics` | `TestBuck2CoreCertifyingAssertedKeyPanics` | Writing a certificate for an asserted input panics. Another key accepts a certificate. |
| `tests::commit::closing_an_inherited_claim_copies_it_to_the_committing_branch` | `TestBuck2CoreChildKeepsInheritedCandidate` | The dirty child retains its prior candidate independently of the parent. |
| `tests::commit::dirtying_an_asserted_key_panics` | `TestBuck2InjectedKeyRejectsInvalidation` | Both updaters reject forced invalidation of an injected key. Go rejects the entire pending batch and preserves the previous input across Clear. |
| `tests::commit::dirtying_an_inherited_computed_key_closes_it_at_the_child_only` | `TestBuck2CoreChildDirtyCutsOffAtEqualResult` | Forcing the middle key dirties it and its consumer only in the edited child. The parent and earlier child remain clean. |
| `tests::commit::reasserting_the_parents_revision_after_an_own_change_is_a_change` | `TestBuck2CoreInheritedAssertions` | Restoring the parent value advances the child revision again. The intermediate reader still sees its own value. |
| `tests::commit::seqs_are_per_branch` | `TestBuck2CoreSeqsArePerBranch` | The child starts at sequence one and advances independently. Its commit leaves the parent at sequence three. |
| `tests::cycles::a_certificate_island_is_never_valid` | `TestBuck2EqualResultsCannotJustifyACycle` | Equal results with reversing dependencies cannot validate a cycle. Both reads fail until an independent value breaks the cycle. |
| `tests::cycles::a_self_premised_certificate_installs_nowhere` | `TestBuck2CyclesNeedAnIndependentValue` | A self-dependent computation fails and publishes no result through any request path. |
| `tests::cycles::mutually_premised_certificates_install_nowhere_until_one_is_grounded` | `TestBuck2CyclesNeedAnIndependentValue` | Mutual recursion publishes neither key until one receives an independent input. |
| `tests::epsilon::a_certificate_under_a_later_epsilon_does_not_cover_earlier_versions` | `TestBuck2CoreForcedReadCannotCoverEarlierSnapshot` | A later forced read cannot answer an earlier snapshot. |
| `tests::epsilon::a_dirty_ends_the_cover_of_earlier_certificates` | `TestBuck2CoreDirtyEndsEarlierReuse` | A forced result must recompute once even after another unrelated edit. |
| `tests::epsilon::a_rehomed_claim_carries_no_dirty_history` | `TestBuck2CoreParentDirtyStaysOffChild` | The parent invalidation never reaches the child. Go retains a snapshot instead of relocating claims. |
| `tests::epsilon::an_equal_recompute_after_a_dirty_lets_dependents_revalidate` | `TestBuck2CoreChildDirtyCutsOffAtEqualResult` | The middle key runs once. Its equal result lets the top become clean without running. A later changed input still reaches the top. |
| `tests::epsilon::dirties_are_not_forgotten_by_later_writes` | `TestBuck2CoreHundredDirtiesKeepSnapshotsIsolated` | Historical reads see their own forced results after later writes. |
| `tests::epsilon::dirties_on_two_branches_are_distinct_untracked_revisions` | `TestBuck2CoreIndependentBranchDirties` | Revalidating the parent leaves the child dirty. Go does not compare token identities. |
| `tests::epsilon::lookups_report_the_dirty_in_force` | `TestBuck2CoreLookupReportsDirtyVersion` | Diagnostics distinguish the last forced version from an earlier injected version. |
| `tests::epsilon::unchanged_premises_do_not_extend_a_window_across_a_dirty` | `TestBuck2CoreForcedReadCannotCoverEarlierSnapshot` | Both read orders preserve invalidation despite equal inputs. Distinct input pointers prevent cross-version lookup. |
| `tests::fork::a_closed_claim_covering_the_fork_seq_is_inherited_with_edges` | `TestBuck2CoreForkRetainsExactEdges` | A fork at a retained older version inherits both edges after a parent edit. A child edit invalidates the chain. |
| `tests::fork::a_closed_claim_not_covering_the_fork_seq_is_not_a_candidate` | `TestBuck2CoreForkFiltersByWindow` | Forks before and inside a closed interval see different validity even though the key recomputed to the same value. |
| `tests::fork::a_closed_claim_whose_premise_holds_another_revision_is_not_inherited` | `TestBuck2CoreForkChecksPremiseRevision` | A different revision of a valid premise leaves the child with only a candidate and no edge. |
| `tests::fork::a_fork_from_an_older_seq_sees_that_seq` | `TestBuck2CoreOlderForkExcludesFutureEdges` | A later parent computation leaves neither its key nor an edge in the earlier fork. |
| `tests::fork::a_fork_inherits_attached_keys_with_their_edges` | `TestBuck2CoreForkRetainsExactEdges` | The fork inherits the chain with both exact reverse edges and no recomputation. |
| `tests::fork::a_grandchild_below_a_shadow_follows_the_child` | `TestBuck2CoreGrandchildFollowsShadow` | A grandchild initially sees neither key through the shadow. Restoring both claims at the child restores the grandchild value and reverse edge. |
| `tests::fork::an_unsupported_closed_claim_is_shadowed_at_the_child` | `TestBuck2CoreForkShadowsUnsupportedClaim` | At the fork point the closed claim lacks its premise. The child retains a candidate without an edge until both claims are restored. |
| `tests::fork::forking_from_a_version_beyond_the_head_panics` | `TestBuck2CoreForkRejectsFutureVersion` | A future version panics without creating a branch. Forking at the head succeeds. |
| `tests::fork::supported_closed_chains_are_inherited_together` | `TestBuck2CoreForkInheritsOverlappingChain` | A historical fork keeps a direct and transitive dependency on the same input. Changing it dirties the whole chain. |
| `tests::resolution::asserted_key_falls_through_to_the_parent_before_its_first_own_assertion` | `TestBuck2CoreMissingPremiseAndFirstAssertion` | Earlier child reads see the inherited input. Its replacement stays local and the initial snapshot remains missing. |
| `tests::resolution::branch_without_a_claim_resolves_as_its_parent_did_at_the_fork_point` | `TestBuck2CoreUnrelatedChildEditKeepsForkValue` | A parent edit and an unrelated child edit preserve the inherited value without recomputation. |
| `tests::resolution::candidate_falls_back_to_a_claim_on_another_branch` | `TestBuck2CoreCandidateOnAnotherBranch` | Only the child can use the result. The parent can see its certificate as a candidate until the key is invalidated. |
| `tests::resolution::own_claim_answers_over_its_window_only` | `TestBuck2CoreChildKeepsInheritedCandidate` | The previous value remains valid in its original snapshot and becomes a dirty candidate after the edit. |
| `tests::resolution::own_claim_on_a_child_blocks_inheritance` | `TestBuck2CoreForkRetainsExactEdges` | A child edit makes both consumers dirty while the original child and parent retain their values. |
| `tests::resolution::unknown_key_is_unknown_with_the_initial_epsilon` | `TestBuck2CoreMissingPremiseAndFirstAssertion` | A new tracked graph has neither a candidate nor a recorded dirty source for an unknown key. |
| `tests::retention::a_child_that_still_resolves_a_replaced_claim_keeps_its_revision_referenced` | `TestBuck2CoreReplacedRevisionLifetime` | A live Go snapshot retains the old result and observation across a replacement. Rust uses a child branch to retain the old claim. |
| `tests::retention::a_revision_is_referenced_while_some_claim_names_it` | `TestBuck2CoreReplacedRevisionLifetime` | After the last old reader closes, the replaced node and its observed input are collectible. The current reader keeps its result. |
| `tests::retention::pinned_certificates_are_reported_per_claim` | `TestBuck2CorePinnedCertificatesPerClaim` | The parent and child hold two references to the same certificate after the child closes its inherited claim. |
| `tests::retention::take_forgets_claims_and_edges_but_keeps_histories` | `TestBuck2CoreTakeForgetsClaimsButKeepsHistories` | Taking the state clears claims, pins and reverse edges but preserves assertions and invalidation history. A subsequent write covers only the matching history. |
| `tests::write::a_certificate_without_premises_covers_the_whole_branch` | `TestBuck2CoreNoPremisesCoverWholeBranch` | Three compatible versions share a computation with no reads, whichever version computes first. |
| `tests::write::a_certificate_written_after_take_covers_earlier_versions` | `TestBuck2CoreWriteCoversEarlierVersions` | A head result covers earlier readers with the same asserted input. They attach local reverse edges. An input that changed produces distinct answers. Go advances a separate input to create each version. |
| `tests::write::a_revalidated_certificate_reattaches` | `TestBuck2CoreRestoredInputLeavesGap` | Restoring an input after an unobserved edit validates the previous result without a new computation and retains its reverse edge. |
| `tests::write::a_write_at_the_head_displaces_a_closed_claim_over_an_older_version` | `TestBuck2CoreHeadWriteDisplacesOlderClaim` | The old version sees the head certificate only as a candidate. Reissuing the old certificate cannot displace it. |
| `tests::write::a_write_covering_a_child_attaches_it_by_inheritance` | `TestBuck2CoreLateResultReachesSuccessors` | Editing a successor invalidates its inherited value. Other snapshots keep their earlier answers. |
| `tests::write::a_write_over_a_closed_premise_does_not_reattach_the_chain` | `TestBuck2CoreWriteOverClosedPremise` | A stale premise cannot reattach a dependent or restore its reverse edge. Another leaf invalidation leaves the chain unknown. |
| `tests::write::a_write_over_an_unknown_premise_installs_nowhere` | `TestBuck2CoreMissingPremiseAndFirstAssertion` | A missing selector fails the dependent computation and leaves no node. Valid assertions allow it to compute. |
| `tests::write::a_write_racing_a_commit_is_retained_for_the_versions_it_covers` | `TestLateReaderCannotPublishOverANewerInput` | A blocked reader finishes after a newer commit and each reader keeps its own answer. |
| `tests::write::a_write_whose_cover_reaches_the_head_attaches` | `TestBuck2CoreLateWriteKeepsEdgesLocal` | A successful computation records its reverse edge in its own snapshot. Go does not expose an open interval. |
| `tests::write::a_write_whose_cover_stops_short_of_the_head_installs_a_closed_window` | `TestBuck2CoreLateWriteKeepsEdgesLocal` | An older write retains its reverse edge only in the older snapshot. |
| `tests::write::an_attached_key_is_not_replaced_by_a_write` | `TestBuck2CoreWriteKeepsAttachedClaim` | A proposed alternative certificate installs nowhere while the original remains attached. |
| `tests::write::an_install_replaces_a_claim_only_if_it_reaches_further` | `TestBuck2CoreWriteRequiresFurtherReach` | A shorter closed window cannot displace the existing one. A window reaching the head replaces it. |
| `tests::write::cover_of_a_returning_injected_premise_never_spans_the_gap` | `TestBuck2CoreRestoredInputLeavesGap` | A repeated value on either side of an edit cannot answer the intervening read, even after a late computation. |
| `tests::write::cover_of_a_returning_injected_premise_picks_the_interval_at_the_head` | `TestBuck2CoreRestoredInputLeavesGap` | Computing at the restored head leaves the first and intervening snapshots without the new value. |

## Reproduction

Run from the Frontseat root with a clean Buck2 checkout, its pinned nightly
on PATH, and the [comparison prerequisites](README.md). The full comparison
checks the pin, every upstream test name and every referenced Go test. It
rejects duplicate rows, missing Go assertions and open entries.

```sh
bash dice/compare/compare.sh ../buck2
go test -race -count=1 ./dice
```

For longer searches, run the two certificate generators separately. A failure
includes the seed and operation index.

```sh
go test ./dice -run '^$' -fuzz '^FuzzCoreArbitraryCertificates$' -fuzztime=30s
go test ./dice -run '^$' -fuzz '^FuzzCoreHonestEnvironment$' -fuzztime=30s
```
