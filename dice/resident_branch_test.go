package dice

import "testing"

func TestResidentForkSharesUnchangedClaims(t *testing.T) {
	e := NewEngine[*inputs]()
	old := inject(t, e, 1, 2)
	a, b := layer{0, 1}, layer{1, 1}
	expectValue(t, old, a, 1)
	expectValue(t, old, b, 2)
	parent := old.graph.core.branches[0]
	next := inject(t, e, 3, 2)
	branches := next.graph.core.branches
	if len(branches) != 2 || branches[0] != parent {
		t.Fatal("edit copied the shared validity index")
	}
	if len(branches[1].claims) != 1 || branches[1].claims[query[*inputs, int, layer]{a}] == nil {
		t.Fatal("only the changed input's consumer needs a local claim")
	}
	expectValue(t, next, b, 2)
	expectValue(t, next, a, 3)
	expectValue(t, old, a, 1)
	if next.input.builds != 1 {
		t.Fatal("unrelated key recomputed")
	}
}

// Leave an invalidated consumer unread across compaction. A return to
// the original value must still cut off its parent at the same revision.
func TestResidentCompactionPreservesClosedAndForcedClaims(t *testing.T) {
	e := NewEngine[*inputs]()
	old := inject(t, e, 1, 0)
	middle, root := layer{0, 1}, layer{0, 2}
	expectValue(t, old, root, 1)
	tx := dirtyLayer(t, e, middle)
	for i := 1; i <= 2*maxResidentDepth+1; i++ {
		next := inject(t, e, 1, i)
		tx.Close()
		tx = next
		if tx.graph.core.tip().branch > maxResidentDepth {
			t.Fatal("snapshot lineage grew beyond the compaction bound")
		}
	}
	expectValue(t, tx, root, 1)
	if tx.input.builds != 1 {
		t.Fatalf("want only the forced middle key, got %d computations", tx.input.builds)
	}
	expectValue(t, old, root, 1)
	tx.Close()
}

// Unlike BenchmarkOverlappingValueEdit, change one of a thousand
// independent inputs. Include periodic compaction in the measurement.
func BenchmarkOverlappingSparseEdit(b *testing.B) {
	s := shape{width: 1000, depth: 1, fanIn: 1, inputs: 1000}
	e, tx := s.prime(b, 1)
	var value uint64
	for b.Loop() {
		value++
		u := e.Updater(s)
		if err := ChangedTo(u, shapeKey{-1, 0}, value); err != nil {
			b.Fatal(err)
		}
		next, err := u.Commit(b.Context())
		if err != nil {
			b.Fatal(err)
		}
		tx.Close()
		tx = next
		if got, err := Compute(tx, shapeKey{1, 0}); err != nil || got != value {
			b.Fatalf("got %d, %v, want %d", got, err, value)
		}
	}
	tx.Close()
}

func TestCompactionSharesUnchangedResidentRecords(t *testing.T) {
	e := NewEngine[*inputs]()
	old := inject(t, e, 1, 0)
	stable, edited := layer{0, 1}, layer{1, 1}
	expectValue(t, old, stable, 1)
	expectValue(t, old, edited, 0)
	key := query[*inputs, int, layer]{stable}
	input := query[*inputs, int, layer]{layer{}}
	root := old.graph.core.branches[0]
	claim, assertion := root.claims[key], &root.assertions[input][0]
	tx := old
	for i := 1; i <= maxResidentDepth+1; i++ {
		tx = inject(t, e, 1, i)
		expectValue(t, tx, edited, i)
	}
	core := tx.graph.core
	if core.tip().branch != 0 {
		t.Fatal("expected a compacted root")
	}
	base := core.branches[0]
	if base.claims[key] != claim || &base.assertions[input][0] != assertion {
		t.Fatal("compaction recreated an unchanged claim or assertion")
	}
	expectValue(t, tx, stable, 1)
	tx.Close()
	latest := inject(t, e, 8, 9)
	expectValue(t, latest, stable, 8)
	expectValue(t, old, layer{}, 1)
	expectValue(t, old, stable, 1)
	expectValue(t, old, edited, 0)
}

func TestResidentClosureUsesOnlyTheValueReverseIndex(t *testing.T) {
	e := NewEngine[*inputs]()
	before := inject(t, e, 1)
	expectValue(t, before, layer{0, 2}, 1)
	after := inject(t, e, 2)
	s := after.graph.core
	b := s.branches[s.tip().branch]
	if len(b.claims) != 2 || len(b.closed) != 0 || len(s.computed) != 0 || len(s.asserted) != 0 {
		t.Fatal("resident closure should retain the two closed claims without historical lookup indexes")
	}
	expectValue(t, after, layer{0, 2}, 2)
}

// The live reverse index also contains consumers that were closed before
// this edit. Only newly closed consumers should enter the queue.
func TestResidentClosureMarksClaimsOnDiscovery(t *testing.T) {
	s := newResidentCore[int]()
	for _, k := range []int{1, 2, 3, 4} {
		s.setClaim(k, 0, &coreClaim[int]{certFor(k, 1), coreWindow{from: 1}})
	}
	s.closeKeys(0, []int{4}, nil, func(int, func(int)) {})
	s = s.forkResident()
	b := s.tip().branch
	count := [5]int{}
	s.closeKeys(b, []int{1, 2}, nil, func(k int, enqueue func(int)) {
		count[k]++
		if k < 3 {
			enqueue(3)
			enqueue(4)
			if s.attached(3, b) != nil {
				t.Fatal("queued consumer still attached")
			}
		}
	})
	if count != [5]int{0, 1, 1, 1, 0} {
		t.Fatalf("wrong closure visits %v", count)
	}
}

// Repeated edits to one input should not copy an unrelated large root.
// Switching a key between supplied and computed must hide its old role
// even when the branch that retired the key is folded into another one.
func TestSparseCompactionSharesRootAndPreservesRetirements(t *testing.T) {
	e := NewEngine[*inputs]()
	values := make([]int, 256)
	values[0] = 7
	old := inject(t, e, values...)
	middle, root := layer{0, 1}, layer{0, 2}
	expectValue(t, old, root, 7)
	base := old.graph.core.branches[0]
	u := e.Updater(new(inputs))
	if err := ChangedTo(u, middle, 9); err != nil {
		t.Fatal(err)
	}
	supplied := commitSnapshot(t, u)
	expectValue(t, supplied, root, 9)
	next := supplied
	for i := 1; i <= 4*maxResidentDepth; i++ {
		if i == maxResidentDepth+2 {
			next = dirtyLayer(t, e, middle)
		}
		next = inject(t, e, 7, i)
		if next.graph.core.branches[0] != base {
			t.Fatalf("sparse edit %d copied the original root", i)
		}
		if next.graph.core.tip().branch > maxResidentDepth {
			t.Fatal("unbounded ancestry")
		}
		if i <= maxResidentDepth+1 {
			expectValue(t, next, root, 9)
		} else {
			expectValue(t, next, root, 7)
		}
	}
	expectValue(t, inject(t, e, 11), root, 11)
	expectValue(t, supplied, root, 9)
	expectValue(t, old, root, 7)
}

// Uneven layers can fill the ancestry limit with a large penultimate
// branch. After compaction, repeated edits to one key must not keep
// copying that large branch.
func TestSparseEditsAfterUnevenHistory(t *testing.T) {
	s := newResidentCore[int]()
	for depth := 0; depth <= maxResidentDepth; depth++ {
		if depth > 0 {
			s = s.forkResident()
		}
		b := s.branches[depth]
		size := 1 << (maxResidentDepth - depth + 5)
		if depth == maxResidentDepth {
			size = 1
		}
		for i := range size {
			b.assertions[i] = []coreEntry{{1, uint64(depth + 1)}}
		}
	}
	original := s
	var copies int
	for n := range 20 {
		s = s.forkResident()
		tip := s.tip()
		b := s.branches[tip.branch]
		if len(b.assertions) > 1 {
			copies++
		}
		b.assertions[0] = []coreEntry{{tip.seq, uint64(100 + n)}}
		if got := s.validAt(1, tip); got != maxResidentDepth {
			t.Fatalf("unchanged key lost its revision, got %d", got)
		}
	}
	if copies > 1 || original.validAt(0, original.tip()) != maxResidentDepth+1 {
		t.Fatalf("large branch copied %d times or earlier revision overwritten", copies)
	}
}

func TestUnevenCompactionDoesNotPullInAnUnrelatedLargeLayer(t *testing.T) {
	s := newResidentCore[int]()
	for range maxResidentDepth {
		s = s.forkResident()
	}
	large := s.branches[maxResidentDepth-2]
	for i := range 1024 {
		large.assertions[i] = []coreEntry{{1, 1}}
	}
	s.branches[maxResidentDepth-1].assertions[0] = []coreEntry{{1, 2}}
	s.branches[maxResidentDepth-1].assertions[1] = []coreEntry{{1, 2}}
	s.branches[maxResidentDepth].assertions[0] = []coreEntry{{1, 3}}
	next := s.forkResident()
	if next.branches[maxResidentDepth-2] != large || next.validAt(0, next.tip()) != 3 {
		t.Fatal("tiny edits copied an unrelated large layer or lost their newest binding")
	}
}
