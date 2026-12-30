# Buck2 DICE core behavior

The [pinned Buck2 revision](buck2.rev) has a separate
[`dice_core` library](https://github.com/facebook/buck2/tree/903bfd7a617becda675b3d71a0b23ae4e3668df1/dice/dice_core/src).
Its internal tests construct claims about which dependency revisions justify a
result. Frontseat computes results through typed keys and checks which consumers
become dirty. The [Go tests](../buck2_core_test.go) fork the resident graph
directly so that the parent and child can each commit independent edits.

These are selected behavior comparisons. The [public API inventory](unit-tests.md)
counts a different crate. Repeated names below refer to the same Go test.

## Branch cases

| Rust case in `dice_core/src/tests` | Go test | What the Go assertion establishes |
|---|---|---|
| `commit::asserting_the_inherited_revision_on_a_child_mints_no_version` | `TestBuck2CoreInheritedAssertions` | Reasserting the inherited input leaves the revision and consumer unchanged. A subsequent edit dirties that consumer. |
| `commit::reasserting_the_parents_revision_after_an_own_change_is_a_change` | `TestBuck2CoreInheritedAssertions` | Restoring the parent value advances the child revision again. The intermediate reader still sees its own value. |
| `commit::a_childs_edges_survive_the_parent_draining_its_own` | `TestBuck2CoreChildKeepsDroppedParentEdge` | The parent switches providers. Editing the old provider leaves the parent clean and invalidates the child. Go removes the edge during recomputation. |
| `cascade::a_different_certificate_for_the_same_revision_rehomes_the_child` | `TestBuck2CoreChildKeepsDroppedParentEdge` | Both providers initially produce 7. Equal results must preserve the child's original dependency. Rust additionally checks claim placement. |
| `commit::dirtying_an_inherited_computed_key_closes_it_at_the_child_only` | `TestBuck2CoreChildDirtyCutsOffAtEqualResult` | Forcing the middle key dirties it and its consumer only in the edited child. The parent and earlier child remain clean. |
| `epsilon::an_equal_recompute_after_a_dirty_lets_dependents_revalidate` | `TestBuck2CoreChildDirtyCutsOffAtEqualResult` | The middle key runs once. Its equal result lets the top become clean without running. A later changed input still reaches the top. |

## Existing checks and gaps

- [Earlier branch and cycle tests](../buck2_history_test.go) check inherited
  values, pruning of live revisions and cycles that require an independent
  value. They do not construct arbitrary certificates or inspect which
  claims pin each revision.
- Buck2 can resolve a claim over explicit version intervals, inspect its
  invalidation token and install it across multiple branches. Go's dirty flags,
  counters and historical reads do not verify those internal operations.
  The Rust `resolution`, `write` and `cascade` suites include these cases.
- The Rust tests in `fuzz.rs` generate certificate histories. The Go fuzz
  targets exercise key computations. Neither run establishes equivalent
  coverage of generated inputs across engines.

## Reproduction

From the Frontseat root with Buck2's pinned nightly available through rustup,
run the suites separately. At this pin the Rust library runs 74 tests,
including 72 under `tests::` and two in `fuzz.rs`.

```sh
test "$(git -C ../buck2 rev-parse HEAD)" = "$(cat dice/compare/buck2.rev)"
go test -race -count=1 ./dice
(cd ../buck2 && cargo test --locked -p dice_core --lib)
```
