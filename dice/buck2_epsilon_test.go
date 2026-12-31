package dice

import "testing"

// Behavioral cases from Buck2 903bfd7a61, dice/dice_core/src/tests/epsilon.rs
// under the MIT license in compare/LICENSE-MIT. Go computes through live
// transactions. It cannot submit arbitrary certificates or inspect windows.
func dirtyLayer(t *testing.T, e *Engine[*inputs], k layer) *Transaction[*inputs] {
	t.Helper()
	u := e.Updater(new(inputs))
	Changed(u, k)
	return commitSnapshot(t, u)
}

// a_dirty_ends_the_cover_of_earlier_certificates
func TestBuck2CoreDirtyEndsEarlierReuse(t *testing.T) {
	e := NewEngine[*inputs]()
	key := layer{0, 1}
	initial := inject(t, e, 1)
	expectValue(t, initial, key, 1)
	edited := dirtyLayer(t, e, key)
	later := dirtyLayer(t, e, layer{9, 1})
	for _, tx := range []*Transaction[*inputs]{edited, later} {
		expectDirty(t, tx, key, true)
		n := tx.graph.node(query[*inputs, int, layer]{key})
		if tx.graph.core.candidateAt(query[*inputs, int, layer]{key}, tx.graph.core.tip()) != nil || n.value != (box[int]{1}) {
			t.Fatal("expected a retained answer that must be recomputed")
		}
	}
	expectValue(t, later, key, 1)
	expectValue(t, initial, key, 1)
	if later.input.builds != 1 || initial.input.builds != 1 {
		t.Fatal("only the post-edit read should have recomputed")
	}
}

// a_certificate_under_a_later_epsilon_does_not_cover_earlier_versions
// unchanged_premises_do_not_extend_a_window_across_a_dirty
func TestBuck2CoreForcedReadCannotCoverEarlierSnapshot(t *testing.T) {
	for _, readFirst := range []bool{false, true} {
		e := NewEngine[*inputs]()
		key := layer{0, 1}
		earlier := inject(t, e, 1)
		edited := dirtyLayer(t, e, key)
		if readFirst {
			expectValue(t, edited, key, 1)
		}
		later := dirtyLayer(t, e, layer{9, 1})
		expectValue(t, later, key, 1)
		// dirtyLayer uses a distinct input pointer for each snapshot.
		// Cross-version lookup must stay isolated in this case.
		expectValue(t, edited, key, 1)
		wantLater := 1
		if readFirst {
			wantLater = 0
		}
		if edited.input.builds != 1 || later.input.builds != wantLater {
			t.Fatalf("read first=%v: forced=%d later=%d", readFirst, edited.input.builds, later.input.builds)
		}
		expectValue(t, earlier, key, 1)
		if earlier.input.builds != 1 {
			t.Fatal("the earlier snapshot reused a later result")
		}
	}
}

// dirties_are_not_forgotten_by_later_writes. Writing the initial
// snapshot late must not make its result visible to an intervening one.
func TestBuck2CoreHundredDirtiesKeepSnapshotsIsolated(t *testing.T) {
	e := NewEngine[*inputs]()
	key := layer{0, 1}
	initial := inject(t, e, 1)
	versions := make([]*Transaction[*inputs], 100)
	for i := range versions {
		versions[i] = dirtyLayer(t, e, key)
	}
	head := versions[len(versions)-1]
	expectValue(t, head, key, 1)
	expectValue(t, initial, key, 1)
	for i, tx := range versions[:len(versions)-1] {
		expectValue(t, tx, key, 1)
		if tx.input.builds != 1 {
			t.Fatalf("forced read %d reused another snapshot", i+1)
		}
	}
	expectValue(t, head, key, 1)
	if initial.input.builds != 1 || head.input.builds != 1 {
		t.Fatal("the first and last snapshots should compute independently, once each")
	}
}

type epsilonLookup layer

func (epsilonLookup) Equal(InvalidationPaths, InvalidationPaths) bool { return false }
func (k epsilonLookup) Compute(c *Computations[*inputs]) (InvalidationPaths, error) {
	_, err := Compute(c, layer(k))
	return c.InvalidationPaths(), err
}

// lookups_report_the_dirty_in_force
func TestBuck2CoreLookupReportsDirtyVersion(t *testing.T) {
	e := NewTrackedEngine[*inputs]()
	key := layer{0, 1}
	inject(t, e, 1)
	dirtyLayer(t, e, key)
	later := dirtyLayer(t, e, layer{9, 1})
	for _, tc := range []struct {
		key     layer
		version uint64
	}{{key, 3}, {layer{0, 0}, 2}} {
		got, err := Compute(later, epsilonLookup(tc.key))
		if err != nil {
			t.Fatal(err)
		}
		checkInvalidations(t, got, invalidated(tc.version, tc.key), InvalidationPath{State: InvalidationClean})
	}
}

// A file key has no tracked dependencies. Only Changed announces its edit.
func epsilonEdit(t *testing.T, e *Engine[*inputs], changed file, content string) *Transaction[*inputs] {
	t.Helper()
	u := e.Updater(&inputs{files: map[file]string{"key": content}})
	if changed != "" {
		Changed(u, changed)
	}
	return commitSnapshot(t, u)
}

func expectEpsilonFile(t *testing.T, tx *Transaction[*inputs], want string) {
	t.Helper()
	if got, err := Compute(tx, file("key")); err != nil || got != want {
		t.Fatalf("read %q, %v, want %q", got, err, want)
	}
}

// dirties_on_two_branches_are_distinct_untracked_revisions
func TestBuck2CoreIndependentBranchDirties(t *testing.T) {
	root := NewEngine[*inputs]()
	original := epsilonEdit(t, root, "", "initial")
	expectEpsilonFile(t, original, "initial")
	child := &Engine[*inputs]{graph: original.graph.fork(nil)}
	inherited := epsilonEdit(t, child, "", "initial")
	a := epsilonEdit(t, root, "key", "root")
	b := epsilonEdit(t, child, "key", "child")
	expectEpsilonFile(t, a, "root")
	if _, ok := b.graph.published(query[*inputs, string, file]{"key"}); ok {
		t.Fatal("root recomputation resolved the child's forced read")
	}
	expectEpsilonFile(t, inherited, "initial")
	expectEpsilonFile(t, b, "child")
	expectEpsilonFile(t, a, "root")
	expectEpsilonFile(t, original, "initial")
}

// a_rehomed_claim_carries_no_dirty_history. Exercise the inherited
// answer across the parent's edit sequence. Go does no claim re-homing.
func TestBuck2CoreParentDirtyStaysOffChild(t *testing.T) {
	root := NewTrackedEngine[*inputs]()
	original := epsilonEdit(t, root, "", "initial")
	expectEpsilonFile(t, original, "initial")
	child := &Engine[*inputs]{graph: original.graph.fork(nil)}
	for range 5 {
		epsilonEdit(t, root, "other", "initial")
	}
	edited := epsilonEdit(t, root, "key", "root")
	expectEpsilonFile(t, edited, "root")
	k := query[*inputs, string, file]{"key"}
	if edited.graph.invalidations.sources[k] != 7 {
		t.Fatal("expected the parent's edit at version 7")
	}
	for range 7 {
		tx := epsilonEdit(t, child, "other", "initial")
		if _, ok := tx.graph.published(k); !ok || tx.graph.invalidations.sources[k] != 0 {
			t.Fatal("the child inherited the parent's dirty history")
		}
		expectEpsilonFile(t, tx, "initial")
	}
	expectEpsilonFile(t, edited, "root")
}
