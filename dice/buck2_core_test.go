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
