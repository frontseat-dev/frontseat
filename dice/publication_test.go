package dice

import "testing"

// As in Buck2's write and cascade tests, coverage is determined by the
// premises at each destination version, even when the producer is gone.
func TestClosedPublisherLeavesOnlySupportedResults(t *testing.T) {
	for _, origin := range []int{0, 1, 2} {
		txs := liveVersions(t, 3)
		stable, edited := layer{0, 2}, layer{1, 2}
		e, in := txs[0].engine, txs[0].input
		expectValue(t, txs[origin], stable, -1)
		expectValue(t, txs[origin], edited, origin)
		txs[origin].Close()
		for i, tx := range txs {
			if i == origin {
				continue
			}
			before := in.builds
			expectValue(t, tx, stable, -1)
			if in.builds != before {
				t.Fatalf("version %d recomputed after %d closed", i, origin)
			}
			expectValue(t, tx, edited, i)
		}
		if origin != 2 {
			u := e.Updater(in)
			ChangedTo(u, layer{}, 99)
			expectValue(t, commitSnapshot(t, u), stable, 99)
			expectValue(t, txs[2], stable, -1)
		}
	}
}

func TestClosedPublisherHonorsForceBeforeFirstRead(t *testing.T) {
	txs := liveVersions(t, 2)
	old := txs[0]
	key := layer{0, 2}
	u := old.engine.Updater(old.input)
	Changed(u, key)
	head := commitSnapshot(t, u)
	txs[1].Close()
	expectValue(t, old, key, -1)
	old.Close()
	expectValue(t, head, key, -1)
	if head.input.builds != 3 {
		t.Fatalf("want only the forced key rebuilt, got %d total calls", head.input.builds)
	}
}

func publicationCount[K comparable, V any](p *publication[K, V]) int {
	count := len(p.keys)
	for _, entry := range p.placements {
		if entry != nil {
			count++
		}
	}
	return count
}

// Closing versions in order must not copy a growing set of publications
// into every intermediate graph. Keep a compatible source at the far end.
func TestClosingHistoryDoesNotRelayEveryKeyThroughEveryReader(t *testing.T) {
	txs := liveVersions(t, 32)
	for i, tx := range txs {
		expectValue(t, tx, constant(i), i)
	}
	head := txs[len(txs)-1]
	for _, tx := range txs[:len(txs)-1] {
		if got := publicationCount(tx.graph.late); got != 1 {
			t.Fatalf("intermediate reader holds %d publications, want only its own", got)
		}
		tx.Close()
	}
	before := head.input.builds
	for i := range txs {
		expectValue(t, head, constant(i), i)
	}
	if head.input.builds != before {
		t.Fatal("head recomputed a supported publication")
	}
}

func TestAlternatingClosesPlaceEachUndemandedResultOnce(t *testing.T) {
	txs := liveVersions(t, 32)
	for i, tx := range txs {
		expectValue(t, tx, constant(i), i)
	}
	for len(txs) > 0 {
		for _, end := range []int{0, len(txs) - 1} {
			if got := publicationCount(txs[end].graph.late); got > 2 {
				t.Fatalf("reader holds %d publications after repeated automatic placement", got)
			}
			txs[end].Close()
		}
		txs = txs[1 : len(txs)-1]
	}
}

func TestClosingPublisherPreservesAdjacentReadersAcrossAnEdit(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		e, in := NewEngine[*inputs](), new(inputs)
		versions := []int{7, 7, 8}
		source, other := 0, 2
		if reverse {
			versions = []int{8, 7, 7}
			source, other = other, source
		}
		var txs []*Transaction[*inputs]
		for i, value := range versions {
			u := e.Updater(in)
			if err := ChangedTo(u, layer{}, value); err != nil {
				t.Fatal(err)
			}
			if err := ChangedTo(u, layer{1, 0}, i); err != nil {
				t.Fatal(err)
			}
			txs = append(txs, commitSnapshot(t, u))
		}
		key := layer{0, 2}
		expectValue(t, txs[source], key, 7)
		txs[source].Close()
		expectValue(t, txs[1], key, 7)
		expectValue(t, txs[other], key, 8)
		if in.builds != 4 {
			t.Errorf("reverse=%v: got %d calls, want two levels for each distinct input", reverse, in.builds)
		}
	}
}

func TestAdjacentPlacementKeepsPublisherOrder(t *testing.T) {
	txs := liveVersions(t, 9)
	key := layer{0, 1}
	for _, i := range []int{0, 4, 8} {
		expectValue(t, txs[i], key, -1)
	}
	txs[4].Close()
	sources := txs[0].graph.late.index.byKey[query[*inputs, int, layer]{key}]
	cursor := sources.Front()
	for _, i := range []int{8, 5, 3, 0} {
		if cursor == nil || cursor.Value != txs[i].graph.late {
			t.Fatalf("expected publisher %d in descending order", i)
		}
		cursor = cursor.Next()
	}
	if cursor != nil {
		t.Fatal("unexpected publisher")
	}
}

func TestSuccessiveClosesKeepOnlyRequestedChains(t *testing.T) {
	for _, batch := range []bool{false, true} {
		e, in := NewEngine[*inputs](), new(inputs)
		var txs []*Transaction[*inputs]
		for i, v := range []int{7, 7, 7, 8} {
			u := e.Updater(in)
			for k, value := range map[layer]int{{0, 0}: v, {1, 0}: v, {2, 0}: i} {
				if err := ChangedTo(u, k, value); err != nil {
					t.Fatal(err)
				}
			}
			txs = append(txs, commitSnapshot(t, u))
		}
		used, unused := layer{0, 3}, layer{1, 3}
		expectValue(t, txs[0], used, 7)
		expectValue(t, txs[0], unused, 7)
		txs[0].Close()
		if batch {
			values, err := ComputeMany(txs[1], []layer{used, used}, 2)
			if err != nil || len(values) != 2 || values[0] != 7 || values[1] != 7 {
				t.Fatalf("batch got %v, %v", values, err)
			}
		} else {
			expectValue(t, txs[1], used, 7)
		}
		txs[1].Close()
		expectValue(t, txs[2], used, 7)
		if in.builds != 6 {
			t.Errorf("batch=%v: recomputed a requested chain, got %d calls, want 6", batch, in.builds)
		}
		if txs[2].graph.node(query[*inputs, int, layer]{unused}) != nil {
			t.Fatal("relayed an unrequested chain")
		}
		expectValue(t, txs[3], used, 8)
	}
}

func TestInheritedReadKeepsPlacedChainForSurvivingReader(t *testing.T) {
	for _, afterClose := range []bool{false, true} {
		txs := liveVersions(t, 3)
		key := layer{0, 3}
		expectValue(t, txs[0], key, -1)
		txs[0].Close()
		u := txs[2].engine.Updater(txs[2].input)
		if err := ChangedTo(u, layer{1, 0}, 3); err != nil {
			t.Fatal(err)
		}
		child := commitSnapshot(t, u)
		if afterClose {
			txs[2].Close()
		}
		expectValue(t, child, key, -1)
		expectValue(t, child, key, -1)
		if len(child.graph.late.keys) != 3 {
			t.Errorf("published %d keys for a three-level chain", len(child.graph.late.keys))
		}
		if !afterClose {
			txs[2].Close()
		}
		child.Close()
		expectValue(t, txs[1], key, -1)
		if got := txs[1].input.builds; got != 3 {
			t.Fatalf("inherited request lost after close: got %d calls, want 3", got)
		}
	}
}

func TestRequestedPlacementPublishesInheritedPremiseFirst(t *testing.T) {
	txs := liveVersions(t, 3)
	survivor, parent := txs[1], txs[2]
	expectValue(t, txs[0], layer{0, 1}, -1)
	txs[0].Close()
	u := parent.engine.Updater(parent.input)
	if err := ChangedTo(u, layer{1, 0}, 3); err != nil {
		t.Fatal(err)
	}
	child := commitSnapshot(t, u)
	key := layer{0, 2}
	expectValue(t, parent, key, -1)
	if err := survivor.graph.enter(t.Context()); err != nil {
		t.Fatal(err)
	}
	parent.Close()
	survivor.graph.leave()
	expectValue(t, child, key, -1)
	child.Close()
	expectValue(t, survivor, key, -1)
	if got := survivor.input.builds; got != 2 {
		t.Fatalf("got %d calls, want one per level", got)
	}
}
