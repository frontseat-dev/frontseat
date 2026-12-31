package dice

import "testing"

// Buck2 dice_core, commit.rs. A fork compares assertions with its own
// current inputs even when the new value equals the parent's value.
func TestBuck2CoreInheritedAssertions(t *testing.T) {
	parent := inject(t, NewEngine[*inputs](), 1)
	consumer := layer{0, 1}
	expectValue(t, parent, consumer, 1)
	rev := parent.graph.revision
	child := &Engine[*inputs]{graph: parent.graph.fork(nil)}
	same := inject(t, child, 1)
	expectDirty(t, same, consumer, false)
	edited := inject(t, child, 2)
	expectDirty(t, edited, consumer, true)
	restored := inject(t, child, 1)
	if same.graph.revision != rev || edited.graph.revision != rev+1 || restored.graph.revision != rev+2 {
		t.Fatalf("from revision %d, child revisions %d, %d, %d", rev, same.graph.revision, edited.graph.revision, restored.graph.revision)
	}
	expectValue(t, restored, consumer, 1)
	expectValue(t, edited, consumer, 2)
	expectValue(t, same, consumer, 1)
	expectValue(t, parent, consumer, 1)
	if restored.input.builds != 0 || edited.input.builds != 1 || same.input.builds != 0 || parent.input.builds != 1 {
		t.Fatal("only the initial and edited consumers should compute")
	}
}

// commit.rs, a_childs_edges_survive_the_parent_draining_its_own.
// Switching providers removes the parent's edge even with equal results.
func TestBuck2CoreChildKeepsDroppedParentEdge(t *testing.T) {
	parent := NewEngine[*inputs]()
	first := inject(t, parent, 1, 7, 7)
	key := selectedLeaf{}
	expectValue(t, first, key, 7)
	child := &Engine[*inputs]{graph: first.graph.fork(nil)}
	inherited := inject(t, child)
	switched := inject(t, parent, 2)
	expectValue(t, switched, key, 7)
	editedParent := inject(t, parent, 2, 9)
	expectDirty(t, editedParent, key, false)
	expectValue(t, editedParent, key, 7)
	newProvider := inject(t, child, 1, 7, 9)
	expectDirty(t, newProvider, key, false)
	expectValue(t, newProvider, key, 7)
	editedChild := inject(t, child, 1, 8)
	expectDirty(t, editedChild, key, true)
	expectValue(t, editedChild, key, 8)
	expectDirty(t, inherited, key, false)
	expectValue(t, inherited, key, 7)
	expectValue(t, switched, key, 7)
}

// commit.rs and epsilon.rs. Only the child dirties the middle key.
// Its unchanged result should let the top revalidate without running.
func TestBuck2CoreChildDirtyCutsOffAtEqualResult(t *testing.T) {
	parent := inject(t, NewEngine[*inputs](), 1)
	mid, top := layer{0, 1}, layer{0, 2}
	expectValue(t, parent, top, 1)
	child := &Engine[*inputs]{graph: parent.graph.fork(nil)}
	before := inject(t, child)
	edit := child.Updater(new(inputs))
	Changed(edit, mid)
	after := commitSnapshot(t, edit)
	for _, k := range []layer{mid, top} {
		expectDirty(t, after, k, true)
		expectDirty(t, before, k, false)
		expectDirty(t, parent, k, false)
	}
	expectValue(t, after, mid, 1)
	if after.input.builds != 1 {
		t.Fatal("the forced middle key must compute")
	}
	expectValue(t, after, top, 1)
	expectDirty(t, after, top, false)
	if after.input.builds != 1 {
		t.Fatal("equal middle result reran the top")
	}
	edited := inject(t, child, 2)
	expectDirty(t, edited, top, true)
	expectValue(t, edited, top, 2)
	expectValue(t, parent, top, 1)
	expectValue(t, before, top, 1)
}

// fork.rs, a_fork_inherits_attached_keys_with_their_edges and
// a_closed_claim_covering_the_fork_seq_is_inherited_with_edges.
// Fork the same live version on both sides of a parent edit.
func TestBuck2CoreForkRetainsExactEdges(t *testing.T) {
	e := NewEngine[*inputs]()
	base := inject(t, e, 1)
	leaf, mid, top := layer{0, 0}, layer{0, 1}, layer{0, 2}
	expectValue(t, base, top, 1)
	for _, later := range []bool{false, true} {
		if later {
			next := inject(t, e, 2)
			expectDirty(t, next, mid, true)
			expectDirty(t, next, top, true)
		}
		branch := &Engine[*inputs]{graph: base.graph.fork(nil)}
		child := inject(t, branch)
		for _, k := range []layer{leaf, mid, top} {
			expectDirty(t, child, k, false)
			expectValue(t, child, k, 1)
		}
		if child.input.builds != 0 {
			t.Fatal("recomputed inherited chain")
		}
		for _, k := range []layer{leaf, mid} {
			users := child.graph.node(query[*inputs, int, layer]{k}).users
			if _, ok := users[query[*inputs, int, layer]{layer{0, k.depth + 1}}]; !ok || len(users) != 1 {
				t.Fatalf("unexpected users of %v: %v", k, users)
			}
		}
		edited := inject(t, branch, 3)
		for _, k := range []layer{mid, top} {
			expectDirty(t, edited, k, true)
			expectDirty(t, child, k, false)
			expectDirty(t, base, k, false)
		}
		expectValue(t, edited, top, 3)
		expectValue(t, child, leaf, 1)
		expectValue(t, base, leaf, 1)
	}
}

// fork.rs, a_fork_from_an_older_seq_sees_that_seq. Computing a dependent
// only after the parent moves on must leave the old fork without that edge.
func TestBuck2CoreOlderForkExcludesFutureEdges(t *testing.T) {
	e := NewEngine[*inputs]()
	base := inject(t, e, 1)
	head := inject(t, e, 2)
	leaf, mid := layer{0, 0}, layer{0, 1}
	expectValue(t, head, mid, 2)
	child := inject(t, &Engine[*inputs]{graph: base.graph.fork(nil)})
	expectValue(t, child, leaf, 1)
	if child.graph.node(query[*inputs, int, layer]{mid}) != nil || len(child.graph.node(query[*inputs, int, layer]{leaf}).users) != 0 {
		t.Fatal("inherited future dependent")
	}
	expectValue(t, child, mid, 1)
	if child.input.builds != 1 {
		t.Fatal("missing dependent was not computed exactly once")
	}
	expectValue(t, head, mid, 2)
}

// resolution.rs, branch_without_a_claim_resolves_as_its_parent_did_at_the_fork_point.
func TestBuck2CoreUnrelatedChildEditKeepsForkValue(t *testing.T) {
	e := NewEngine[*inputs]()
	base := inject(t, e, 1)
	mid := layer{0, 1}
	expectValue(t, base, mid, 1)
	branch := &Engine[*inputs]{graph: base.graph.fork(nil)}
	child := inject(t, branch)
	expectValue(t, child, mid, 1)
	head := inject(t, e, 2)
	expectDirty(t, head, mid, true)
	expectValue(t, child, mid, 1)
	expectValue(t, child, layer{0, 0}, 1)
	u := branch.Updater(new(inputs))
	Changed(u, layer{9, 1})
	next := commitSnapshot(t, u)
	expectDirty(t, next, mid, false)
	expectValue(t, next, mid, 1)
	if child.input.builds+next.input.builds != 0 {
		t.Fatal("unrelated edit recomputed inherited result")
	}
}

// write.rs, cover_of_a_returning_injected_premise_*. A result at the
// restored head cannot validate the intervening transaction, even if
// the original computation finishes after both commits.
func TestBuck2CoreRestoredInputLeavesGap(t *testing.T) {
	for _, order := range []string{"before", "late", "head"} {
		t.Run(order, func(t *testing.T) {
			e := NewEngine[*inputs]()
			k := layer{0, 1}
			key := query[*inputs, int, layer]{k}
			first := inject(t, e, 1)
			if order == "before" {
				expectValue(t, first, k, 1)
			}
			gap := inject(t, e, 2)
			head := inject(t, e, 1)
			if order == "late" {
				expectValue(t, first, k, 1)
			}
			expectValue(t, head, k, 1)
			if order == "before" {
				expectDirty(t, head, k, false)
				if _, ok := head.graph.node(query[*inputs, int, layer]{layer{}}).users[key]; !ok {
					t.Fatal("restoration lost the consumer edge")
				}
			}
			if order == "head" && first.graph.node(key) != nil {
				t.Fatal("head populated the original transaction")
			}
			if n := gap.graph.node(key); gap.graph.current(key, n) {
				t.Fatal("restored result crossed the gap")
			}
			expectValue(t, gap, k, 2)
			expectValue(t, first, k, 1)
			expectValue(t, head, k, 1)
			expectValue(t, gap, k, 2)
			wantHead := 1
			if order == "before" {
				wantHead = 0
			}
			if gap.input.builds != 1 || first.input.builds != 1 || head.input.builds != wantHead {
				t.Fatalf("computations first/gap/head = %d/%d/%d, want 1/1/%d", first.input.builds, gap.input.builds, head.input.builds, wantHead)
			}
		})
	}
}

// write.rs, a_write_whose_cover_stops_short_of_the_head_installs_a_closed_window.
func TestBuck2CoreLateWriteKeepsEdgesLocal(t *testing.T) {
	e := NewEngine[*inputs]()
	first := inject(t, e, 1)
	next := inject(t, e, 2)
	leaf, mid := layer{0, 0}, layer{0, 1}
	source := query[*inputs, int, layer]{leaf}
	consumer := query[*inputs, int, layer]{mid}
	expectValue(t, first, mid, 1)
	if _, ok := first.graph.node(source).users[consumer]; !ok {
		t.Fatal("missing old edge")
	}
	if next.graph.node(consumer) != nil || len(next.graph.node(source).users) != 0 {
		t.Fatal("late publication changed the new graph")
	}
	expectValue(t, next, mid, 2)
	if _, ok := next.graph.node(source).users[consumer]; !ok {
		t.Fatal("the current computation did not publish its reverse edge")
	}
	expectValue(t, first, mid, 1)
	if first.input.builds != 1 || next.input.builds != 1 {
		t.Fatal("expected one computation per version")
	}
}

// cascade.rs and write.rs. A late computation can reach two successors
// with unchanged premises. Both must record their own invalidation edges.
func TestBuck2CoreLateResultReachesSuccessors(t *testing.T) {
	e := NewEngine[*inputs]()
	in := new(inputs)
	update := func(leaf, other int) *Transaction[*inputs] {
		u := e.Updater(in)
		ChangedTo(u, layer{}, leaf)
		ChangedTo(u, layer{1, 0}, other)
		return commitSnapshot(t, u)
	}
	parent := update(1, 0)
	child := update(1, 1)
	grandchild := update(1, 2)
	changed := update(2, 2)
	key := layer{0, 1}
	expectValue(t, parent, key, 1)
	if changed.graph.node(query[*inputs, int, layer]{key}) != nil {
		t.Fatal("late computation reached a newer version with different inputs")
	}
	for _, tx := range []*Transaction[*inputs]{grandchild, child} {
		expectValue(t, tx, key, 1)
		users := tx.graph.node(query[*inputs, int, layer]{layer{}}).users
		if _, ok := users[query[*inputs, int, layer]{key}]; !ok || len(users) != 1 {
			t.Fatal("import lost the dependency edge")
		}
	}
	if in.builds != 1 {
		t.Fatalf("computed the same key %d times", in.builds)
	}
	expectValue(t, changed, key, 2)
	branch := &Engine[*inputs]{graph: grandchild.graph.fork(nil)}
	u := branch.Updater(in)
	ChangedTo(u, layer{}, 3)
	edited := commitSnapshot(t, u)
	expectDirty(t, edited, key, true)
	expectValue(t, edited, key, 3)
	for _, tx := range []*Transaction[*inputs]{parent, child, grandchild} {
		expectDirty(t, tx, key, false)
		expectValue(t, tx, key, 1)
	}
	if in.builds != 3 {
		t.Fatalf("computed %d times, want three distinct inputs", in.builds)
	}
}

// resolution.rs and write.rs. Missing premises cannot publish a result.
// Capture the version before any assertion as well as both sides of a fork.
func TestBuck2CoreMissingPremiseAndFirstAssertion(t *testing.T) {
	e := NewTrackedEngine[*inputs]()
	initial := inject(t, e)
	key := query[*inputs, int, length]{length{}}
	if initial.graph.node(key) != nil || initial.graph.invalidations.sources[key] != 0 {
		t.Fatal("unknown key has a candidate or dirty source")
	}
	if _, err := Compute(initial, length{}); err == nil || initial.graph.node(key) != nil {
		t.Fatal("missing selector published a result")
	}
	u := e.Updater(new(inputs))
	ChangedTo(u, file("selector"), "x")
	ChangedTo(u, file("x"), "A")
	parent := commitSnapshot(t, u)
	child := &Engine[*inputs]{graph: parent.graph.fork(nil)}
	before := inject(t, child)
	u = child.Updater(new(inputs))
	ChangedTo(u, file("x"), "BB")
	after := commitSnapshot(t, u)
	for _, tc := range []struct {
		tx   *Transaction[*inputs]
		want string
	}{{after, "BB"}, {before, "A"}, {parent, "A"}} {
		got, err := Compute(tc.tx, file("x"))
		if err != nil || got != tc.want {
			t.Fatalf("input %q, %v; want %q", got, err, tc.want)
		}
		expectValue(t, tc.tx, length{}, len(tc.want))
	}
	if _, err := Compute(initial, file("x")); err == nil {
		t.Fatal("later assertion leaked into the initial transaction")
	}
}

// fork.rs, supported_closed_chains_are_inherited_together. The final
// consumer reads the leaf through two intermediates and directly.
type forkJoin struct{}

func (forkJoin) Equal(a, b int) bool { return a == b }
func (forkJoin) Compute(c *Computations[*inputs]) (int, error) {
	c.Input.builds++
	via, err := Compute(c, layer{0, 2})
	if err != nil {
		return 0, err
	}
	direct, err := Compute(c, layer{})
	return via + direct, err
}

func TestBuck2CoreForkInheritsOverlappingChain(t *testing.T) {
	e := NewEngine[*inputs]()
	initial := inject(t, e, 1)
	expectValue(t, initial, forkJoin{}, 2)
	head := inject(t, e, 2)
	expectDirty(t, head, forkJoin{}, true)
	branch := &Engine[*inputs]{graph: initial.graph.fork(nil)}
	child := inject(t, branch)
	expectValue(t, child, forkJoin{}, 2)
	if child.input.builds != 0 {
		t.Fatal("inherited readers recomputed")
	}
	next := inject(t, branch, 3)
	for depth := 1; depth <= 2; depth++ {
		expectDirty(t, child, layer{0, depth}, false)
		expectDirty(t, next, layer{0, depth}, true)
	}
	expectDirty(t, next, forkJoin{}, true)
	expectValue(t, next, forkJoin{}, 6)
	if next.input.builds != 3 {
		t.Fatalf("computed %d times, want each consumer once", next.input.builds)
	}
	expectValue(t, head, forkJoin{}, 4)
	expectValue(t, initial, forkJoin{}, 2)
}
