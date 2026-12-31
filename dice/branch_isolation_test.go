package dice

import (
	"runtime"
	"strings"
	"sync"
	"testing"
	"weak"
)

// Supplying the same answer cuts the middle key's dependency on the leaf.
// Forcing it again must restore the edge only in that snapshot's descendants.
func TestOverlappingBranchesRebindEqualMiddleValue(t *testing.T) {
	e := NewEngine[*inputs]()
	in := new(inputs)
	leaf, middle, root := layer{0, 0}, layer{0, 1}, layer{0, 2}
	supply := func(key layer, value int) *Transaction[*inputs] {
		t.Helper()
		u := e.Updater(in)
		if err := ChangedTo(u, key, value); err != nil {
			t.Fatal(err)
		}
		return commitSnapshot(t, u)
	}
	initial := supply(leaf, 1)
	expectValue(t, initial, root, 1)
	pinned := supply(middle, 1)
	ignored := supply(leaf, 2)
	expectValue(t, ignored, root, 1)
	if in.builds != 2 {
		t.Fatalf("equal replacement recomputed a consumer (%d calls)", in.builds)
	}
	u := e.Updater(in)
	if err := Changed(u, middle); err != nil {
		t.Fatal(err)
	}
	restored := commitSnapshot(t, u)
	expectValue(t, restored, root, 2)
	following := supply(leaf, 3)
	expectValue(t, following, root, 3)
	rebound := supply(middle, 3)
	head := supply(leaf, 4)
	expectValue(t, head, root, 3)
	expectValue(t, rebound, root, 3)
	expectValue(t, following, root, 3)
	expectValue(t, restored, root, 2)
	expectValue(t, ignored, root, 1)
	expectValue(t, pinned, root, 1)
	expectValue(t, initial, root, 1)
	if in.builds != 6 {
		t.Fatalf("got %d computations, want two each for leaf values 1, 2 and 3", in.builds)
	}
}

// A branch must hide inherited keys that expire. A transient first computed
// on this branch has nothing to hide and should leave no reference behind.
func TestBranchReleasesLocalTransientKey(t *testing.T) {
	checkTransientLifetime(t, false)
}

func TestBranchReleasesInheritedTransientKey(t *testing.T) {
	checkTransientLifetime(t, true)
}

func checkTransientLifetime(t *testing.T, inherited bool) {
	t.Helper()
	e := NewEngine[*inputs]()
	old := inject(t, e, 1)
	head := old
	if !inherited {
		head = inject(t, e, 2)
		old.Close()
	}
	type localKey struct {
		temporaryObject
		_ [32]byte // avoid co-allocation by the tiny allocator
	}
	key := new(localKey)
	ref := weak.Make(key)
	if value, err := Compute(head, key); err != nil || !value.temporary {
		t.Fatal(value, err)
	}
	key = nil
	runtime.GC()
	if ref.Value() == nil {
		t.Fatal("live transaction lost its key")
	}
	if inherited {
		head = inject(t, e, 2)
		old.Close()
	}
	head.Close()
	runtime.GC()
	runtime.GC()
	if ref.Value() != nil {
		t.Fatal("expired transient key still retained")
	}
	runtime.KeepAlive(e)
}

// All versions have the same input pointer, allowing late publications in
// either direction. An explicit force restores the original file. Delay
// the first reads until after the whole chain has forked.
func TestConcurrentLateReadsAcrossSuppliedAndForcedBranches(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"selector": "x", "x": "a"}}
	var versions [96]*Transaction[*inputs]
	for i := range versions {
		u := e.Updater(in)
		var err error
		switch i % 3 {
		case 0:
			err = ChangedTo(u, file("x"), strings.Repeat("x", i+2))
		case 1:
			err = Changed(u, file("x"))
		case 2:
			err = ChangedTo(u, file("other"), strings.Repeat("y", i))
		}
		if err != nil {
			t.Fatal(err)
		}
		versions[i] = commitSnapshot(t, u)
	}
	start := make(chan struct{})
	var readers sync.WaitGroup
	for i, tx := range versions {
		readers.Go(func() {
			<-start
			want := 1
			if i%3 == 0 {
				want = i + 2
			}
			for range 2 {
				if got, err := Compute(tx, length{}); err != nil || got != want {
					t.Errorf("branch %d returned %d, %v, want %d", i, got, err, want)
				}
			}
		})
	}
	close(start)
	readers.Wait()
}
