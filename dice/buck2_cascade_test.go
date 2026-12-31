package dice

import "testing"

// commit.rs, a_dirty_always_mints_a_version. Go exposes the version of
// the invalidation source. This does not compare Buck2's epsilon tokens.
func TestBuck2CoreRepeatedDirtyAdvancesSource(t *testing.T) {
	e := NewTrackedEngine[*inputs]()
	key := file("a")
	initial := inject(t, e)
	dirty := func() *Transaction[*inputs] {
		u := e.Updater(new(inputs))
		Changed(u, key)
		return commitSnapshot(t, u)
	}
	first, second := dirty(), dirty()
	for i, tx := range []*Transaction[*inputs]{initial, first, second} {
		tracked := tx.graph.invalidations
		if got, want := tracked.version, uint64(i+1); got != want {
			t.Fatalf("snapshot %d: version %d, want %d", i, got, want)
		}
		source, found := tracked.sources[query[*inputs, string, file]{key}]
		if found != (i != 0) || found && source != tracked.version {
			t.Fatalf("snapshot %d: dirty source %d, present %v", i, source, found)
		}
	}
}

// commit.rs, a_dirty_closes_the_key_and_its_dependents, and cascade.rs,
// a_dirty_at_the_parent_does_not_leak_into_a_child_forked_before_it.
func TestBuck2CoreParentDirtyIsLocal(t *testing.T) {
	e := NewTrackedEngine[*inputs]()
	files := func(value string) *inputs {
		return &inputs{files: map[file]string{"selector": "a", "a": value}}
	}
	before := commitSnapshot(t, e.Updater(files("1")))
	expectValue(t, before, length{}, 1)
	child := &Engine[*inputs]{graph: before.graph.fork(nil)}
	// No backing files in this transaction. Both reads must be inherited.
	inherited := inject(t, child)
	u := e.Updater(files("22"))
	Changed(u, file("a"))
	after := commitSnapshot(t, u)
	leaf := query[*inputs, string, file]{"a"}
	if after.graph.core.candidateAt(leaf, after.graph.core.tip()) != nil || after.graph.current(leaf, after.graph.node(leaf)) || after.graph.invalidations.sources[leaf] != 2 {
		t.Fatal("parent did not force the leaf at version 2")
	}
	expectDirty(t, after, length{}, true)
	expectValue(t, after, length{}, 2)
	for _, tx := range []*Transaction[*inputs]{before, inherited} {
		if !tx.graph.current(leaf, tx.graph.node(leaf)) || tx.graph.invalidations.sources[leaf] != 0 {
			t.Fatal("an earlier branch received the parent's invalidation")
		}
		expectDirty(t, tx, length{}, false)
		if text, err := Compute(tx, file("a")); text != "1" || err != nil {
			t.Fatal(text, err)
		}
		expectValue(t, tx, length{}, 1)
	}
	expectValue(t, after, length{}, 2)
}

// commit.rs, closing_an_inherited_claim_copies_it_to_the_committing_branch.
// The dirty child keeps its old candidate. Go keeps reverse edges until a
// new computation replaces them, so check the candidate and isolation here.
func TestBuck2CoreChildKeepsInheritedCandidate(t *testing.T) {
	parent := NewEngine[*inputs]()
	first := inject(t, parent, 1)
	k := layer{0, 1}
	expectValue(t, first, k, 1)
	child := &Engine[*inputs]{graph: first.graph.fork(nil)}
	before := inject(t, child)
	after := inject(t, child, 2)
	expectDirty(t, after, k, true)
	key := query[*inputs, int, layer]{k}
	parentNode, candidate := first.graph.node(key), after.graph.node(key)
	if candidate == parentNode || candidate.changed != parentNode.changed || candidate.value != parentNode.value {
		t.Fatal("child did not copy the inherited candidate")
	}
	u := parent.Updater(new(inputs))
	Changed(u, layer{5, 1})
	unrelated := commitSnapshot(t, u)
	expectValue(t, after, k, 2)
	for _, tx := range []*Transaction[*inputs]{first, before, unrelated} {
		expectDirty(t, tx, k, false)
		expectValue(t, tx, k, 1)
	}
	if _, ok := unrelated.graph.node(query[*inputs, int, layer]{layer{0, 0}}).users[key]; !ok {
		t.Fatal("the parent lost the inherited reverse edge")
	}
}

// cascade.rs, a_parent_dirtying_then_changing_the_dep_leaves_the_childs_view_intact
// and replacing_a_claim_the_child_inherits_rehomes_it.
func TestBuck2CoreParentReplacementPreservesChildReads(t *testing.T) {
	parent := NewEngine[*inputs]()
	first := inject(t, parent, 1)
	leaf, dependent := layer{0, 0}, layer{0, 1}
	expectValue(t, first, dependent, 1)
	child := &Engine[*inputs]{graph: first.graph.fork(nil)}
	before := inject(t, child)
	u := parent.Updater(new(inputs))
	Changed(u, dependent)
	forced := commitSnapshot(t, u)
	expectDirty(t, forced, dependent, true)
	replaced := inject(t, parent, 2)
	expectValue(t, replaced, dependent, 2)
	u = child.Updater(new(inputs))
	Changed(u, layer{9, 1})
	unrelated := commitSnapshot(t, u)
	for _, tx := range []*Transaction[*inputs]{before, unrelated} {
		expectDirty(t, tx, dependent, false)
		expectValue(t, tx, leaf, 1)
		expectValue(t, tx, dependent, 1)
		if tx.input.builds != 0 {
			t.Fatal("parent's replacement caused a computation on the child")
		}
	}
	edited := inject(t, child, 3)
	expectDirty(t, edited, dependent, true)
	expectValue(t, edited, dependent, 3)
	expectValue(t, before, dependent, 1)
	expectValue(t, replaced, dependent, 2)
}

// cascade.rs, child_unknown_before_and_after_is_untouched and
// child_with_own_claim_is_skipped. A late parent computation for a new input
// must neither materialize a missing child key nor replace a child's own key.
func TestBuck2CoreLateParentLeavesChildAlone(t *testing.T) {
	parent := NewEngine[*inputs]()
	old := inject(t, parent, 1)
	current := inject(t, parent, 2)
	child := &Engine[*inputs]{graph: old.graph.fork(nil)}
	unknown := inject(t, child)
	own := inject(t, child, 5)
	k := layer{0, 1}
	key := query[*inputs, int, layer]{k}
	expectValue(t, own, k, 5)
	original := own.graph.node(key)
	expectValue(t, current, k, 2)
	if unknown.graph.node(key) != nil || old.graph.node(key) != nil {
		t.Fatal("a newer answer filled in an earlier snapshot")
	}
	if own.graph.node(key) != original {
		t.Fatal("parent replaced child's own result")
	}
	expectDirty(t, own, k, false)
	expectValue(t, own, k, 5)
	if own.input.builds != 1 {
		t.Fatal("the child reran its own computation")
	}
	expectValue(t, unknown, k, 1)
}
