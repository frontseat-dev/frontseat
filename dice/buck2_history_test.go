package dice

import (
	"errors"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"weak"
)

// A negative selector supplies a constant. A nonnegative selector
// redirects to another key. Both paths can produce the same value.
type redirect int

func (k redirect) Compute(c *Computations[*inputs]) (int, error) {
	next, err := Compute(c, layer{int(k), 0})
	if err != nil || next < 0 {
		return -next, err
	}
	return Compute(c, redirect(next))
}
func (redirect) Equal(a, b int) bool { return a == b }

// Buck2 dice_core/src/tests/cycles.rs. A failed read must leave no
// usable result, including on retry through a different request API.
func rejectCycle(t *testing.T, tx *Transaction[*inputs], k redirect) {
	t.Helper()
	if _, err := Compute(tx, k); !errors.Is(err, ErrCycle) {
		t.Fatalf("serial key %d: %v", k, err)
	}
	if _, err := ComputeContext(t.Context(), tx, k); !errors.Is(err, ErrCycle) {
		t.Fatalf("concurrent key %d: %v", k, err)
	}
	if _, err := ComputeMany(tx, []redirect{k, k}, 2); !errors.Is(err, ErrCycle) {
		t.Fatalf("parallel key %d: %v", k, err)
	}
}

func TestBuck2CyclesNeedAnIndependentValue(t *testing.T) {
	for _, first := range []int{0, 1} {
		e := NewEngine[*inputs]()
		cycle := inject(t, e, first, 0)
		for i := 0; i <= first; i++ {
			k := redirect(i)
			rejectCycle(t, cycle, k)
			if cycle.graph.node(query[*inputs, int, redirect]{k}) != nil {
				t.Fatalf("published cycle member %d", i)
			}
		}
		fixed := inject(t, e, -7)
		expectValue(t, fixed, redirect(1), 7)
		rejectCycle(t, cycle, 0)
	}
}

// Appendix C of Buck2's incrementality model. Both keys previously
// returned one. Their old results cannot justify one another.
func TestBuck2EqualResultsCannotJustifyACycle(t *testing.T) {
	const a, b = redirect(0), redirect(1)
	e := NewEngine[*inputs]()
	first := inject(t, e, -1, 0)
	expectValue(t, first, b, 1)
	independent := inject(t, e, -1, -1)
	expectValue(t, independent, b, 1)
	reversed := inject(t, e, 1, -1)
	expectValue(t, reversed, a, 1)
	cycle := inject(t, e, 1, 0)
	for _, key := range []redirect{a, b} {
		expectDirty(t, cycle, key, true)
		rejectCycle(t, cycle, key)
		expectDirty(t, cycle, key, true)
	}
	fixed := inject(t, e, 1, -9)
	expectValue(t, fixed, a, 9)
	expectValue(t, reversed, a, 1)
	expectValue(t, first, b, 1)
}

// A live transaction keeps its value and reverse edges across newer
// commits and pruning. Dropped edges must disappear from the new graph.
func TestBuck2RetentionSeparatesLiveRevisions(t *testing.T) {
	e := NewEngine[*inputs]()
	root, mid, leaf := layer{0, 2}, layer{0, 1}, layer{}
	old := inject(t, e, 1)
	expectValue(t, old, root, 1)
	newer := inject(t, e, 2)
	expectValue(t, newer, root, 2)
	if err := Retain(t.Context(), e, mid); err != nil {
		t.Fatal(err)
	}
	pruned := inject(t, e)
	child, parent := query[*inputs, int, layer]{mid}, query[*inputs, int, layer]{root}
	if pruned.graph.node(parent) != nil || len(pruned.graph.node(child).users) != 0 {
		t.Fatal("retired consumer retained by its dependency")
	}
	for _, tx := range []*Transaction[*inputs]{old, newer} {
		if _, ok := tx.graph.node(child).users[parent]; !ok {
			t.Fatal("pruning removed a live reader's edge")
		}
	}
	expectValue(t, old, root, 1)
	expectValue(t, newer, root, 2)
	if old.input.builds != 2 || newer.input.builds != 2 {
		t.Fatal("recomputed a pinned result")
	}
	expectValue(t, pruned, root, 2)
	if pruned.input.builds != 1 {
		t.Fatal("expected only the retired root to recompute")
	}
	CloseRetaining(pruned, leaf)
	next := inject(t, e)
	expectValue(t, next, root, 2)
	if next.input.builds != 2 {
		t.Fatal("retaining only the input should discard both computed keys")
	}
}

// The low-level graph can fork a live older snapshot. Exercise the
// primitive directly without changing the engine's publication order.
func TestBuck2ForkInheritsOnlyItsOwnHistory(t *testing.T) {
	e := NewEngine[*inputs]()
	old := inject(t, e, 1)
	mid, root := layer{0, 1}, layer{0, 2}
	expectValue(t, old, mid, 1)
	latest := inject(t, e, 2)
	expectValue(t, latest, root, 2)
	branch := &Engine[*inputs]{graph: old.graph.fork(nil)}
	inherited := inject(t, branch)
	expectValue(t, inherited, root, 1)
	if inherited.input.builds != 1 {
		t.Fatalf("expected inherited middle and a new root, computed %d keys", inherited.input.builds)
	}
	edited := inject(t, branch, 3)
	expectDirty(t, edited, mid, true)
	expectDirty(t, edited, root, true)
	expectValue(t, edited, root, 3)
	expectDirty(t, old, mid, false)
	for _, reader := range []*Transaction[*inputs]{latest, inherited} {
		expectDirty(t, reader, mid, false)
		expectDirty(t, reader, root, false)
	}
	expectValue(t, latest, root, 2)
	expectValue(t, old, mid, 1)
	expectValue(t, inherited, root, 1)
}

type waitingReader struct{}

func (waitingReader) Equal(a, b int) bool { return a == b }
func (waitingReader) Compute(c *Computations[*blockingInput]) (int, error) {
	input, err := Compute(c, blockingKey(0))
	if err != nil {
		return 0, err
	}
	_, err = Compute(c, blockingKey(1))
	return input, err
}

func TestLateReaderCannotPublishOverANewerInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := NewEngine[*blockingInput]()
		in := &blockingInput{started: make(chan int, 2), release: make(chan struct{})}
		update := func(value int) *Transaction[*blockingInput] {
			t.Helper()
			u := e.Updater(in)
			ChangedTo(u, blockingKey(0), value)
			if value != 1 {
				ChangedTo(u, blockingKey(1), 1)
			}
			tx, err := u.Commit(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(tx.Close)
			return tx
		}
		old := update(1)
		read := func(tx *Transaction[*blockingInput], want int) {
			v, err := ComputeContext(t.Context(), tx, waitingReader{})
			if err != nil || v != want {
				t.Errorf("reader got %d, %v, want %d", v, err, want)
			}
		}
		done := make(chan struct{})
		go func() { defer close(done); read(old, 1) }()
		if k := <-in.started; k != 1 {
			t.Fatalf("blocked at input %d", k)
		}
		newer := update(2)
		read(newer, 2)
		close(in.release)
		<-done
		expectDirty(t, newer, waitingReader{}, false)
		expectDirty(t, old, waitingReader{}, false)
		read(newer, 2)
		read(old, 1)
		read(update(3), 3)
	})
}

// commit.rs, batched_changes_close_overlapping_dependents_only.
// Keys 2, 3 and 5 all read 0. Only 2 and 3 feed 4 alongside input 1.
type batchKey int

func (batchKey) Equal(a, b int) bool { return a == b }
func (k batchKey) Compute(c *Computations[*inputs]) (int, error) {
	c.Input.builds++
	switch k {
	case 2, 3, 5:
		return Compute(c, batchKey(0))
	case 4:
		total := 0
		for _, dep := range []batchKey{1, 2, 3} {
			v, err := Compute(c, dep)
			if err != nil {
				return 0, err
			}
			total += v
		}
		return total, nil
	default:
		panic("missing batch input")
	}
}

func TestBuck2MixedInvalidationsPreserveIndependentReader(t *testing.T) {
	for _, keepOpen := range []bool{false, true} {
		for _, reverse := range []bool{false, true} {
			e := NewEngine[*inputs]()
			init := e.Updater(new(inputs))
			ChangedTo(init, batchKey(0), 1)
			ChangedTo(init, batchKey(1), 1)
			before := commitSnapshot(t, init)
			expectValue(t, before, batchKey(4), 3)
			expectValue(t, before, batchKey(5), 1)
			rev := before.graph.revision
			if !keepOpen {
				before.Close()
			}
			u := e.Updater(new(inputs))
			order := []batchKey{0, 2, 1, 3, 4}
			if reverse {
				slices.Reverse(order)
			}
			for _, k := range order {
				if k < 2 {
					ChangedTo(u, k, int(k)+1)
				} else {
					Changed(u, k)
				}
			}
			after := commitSnapshot(t, u)
			if after.graph.revision != rev+1 {
				t.Fatal("mixed edit must publish once")
			}
			for k := batchKey(0); k < 6; k++ {
				expectDirty(t, after, k, k >= 2 && k <= 4)
				if keepOpen {
					expectDirty(t, before, k, false)
				}
			}
			expectValue(t, after, batchKey(4), 4)
			expectValue(t, after, batchKey(5), 1)
			if after.input.builds != 3 {
				t.Fatalf("order %v, pinned %t: recomputed %d keys", order, keepOpen, after.input.builds)
			}
		}
	}
}

// Buck2's epsilon tests distinguish a change to an unrelated key from
// explicitly dirtying a computation whose tracked premises still hold.
func TestLateResultRequiresUnchangedPremises(t *testing.T) {
	for _, tc := range []struct {
		name        string
		edit        layer
		force       bool
		want, calls int
	}{
		{"unrelated", layer{1, 0}, false, 1, 1},
		{"provider", layer{}, false, 2, 2},
		{"forced", layer{0, 1}, true, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine[*inputs]()
			in := new(inputs)
			key := layer{0, 1}
			u := e.Updater(in)
			ChangedTo(u, layer{}, 1)
			old := commitSnapshot(t, u)
			u = e.Updater(in)
			if other := (layer{1, 0}); tc.edit != other {
				ChangedTo(u, other, 2)
			}
			if tc.force {
				Changed(u, tc.edit)
			} else {
				ChangedTo(u, tc.edit, 2)
			}
			next := commitSnapshot(t, u)
			expectValue(t, old, key, 1)
			got, err := ComputeContext(t.Context(), next, key)
			if err != nil || got != tc.want || in.builds != tc.calls {
				t.Fatalf("late result %d, %v, computations %d, want %d in %d", got, err, in.builds, tc.want, tc.calls)
			}
			u = e.Updater(in)
			ChangedTo(u, layer{}, 3)
			edited := commitSnapshot(t, u)
			expectValue(t, edited, key, 3)
			expectValue(t, next, key, tc.want)
			expectValue(t, old, key, 1)
		})
	}
}

type temporaryLayer struct{ layer }

func (temporaryLayer) Valid(int) bool { return false }

func TestLateResultCannotCarryTemporaryValuesAcrossEdit(t *testing.T) {
	e := NewEngine[*inputs]()
	in := new(inputs)
	u := e.Updater(in)
	ChangedTo(u, layer{}, 5)
	old := commitSnapshot(t, u)
	u = e.Updater(in)
	ChangedTo(u, layer{1, 0}, 6)
	next := commitSnapshot(t, u)
	key := layer{0, 1}
	for _, tx := range []*Transaction[*inputs]{old, next} {
		expectValue(t, tx, temporaryLayer{key}, 5)
		expectValue(t, tx, key, 5)
	}
	if in.builds != 3 {
		t.Fatalf("want two temporary computations and one durable computation, got %d", in.builds)
	}
}

func TestLateResultChecksEveryRead(t *testing.T) {
	e := NewEngine[*inputs]()
	in := new(inputs)
	u := e.Updater(in)
	ChangedTo(u, layer{}, 1)
	ChangedTo(u, layer{1, 0}, 10)
	old := commitSnapshot(t, u)
	u = e.Updater(in)
	ChangedTo(u, layer{1, 0}, 20)
	next := commitSnapshot(t, u)
	expectValue(t, old, selectedLeaf{}, 10)
	expectValue(t, next, selectedLeaf{}, 20)
}

func TestLateResultReusesComputedChain(t *testing.T) {
	for _, tc := range []struct {
		name        string
		preread     bool
		change      bool
		want, calls int
	}{
		{"late chain", false, false, 1, 3},
		{"inherited middle", true, false, 1, 3},
		{"changed leaf", false, true, 2, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine[*inputs]()
			in := new(inputs)
			update := func(input, value int) *Transaction[*inputs] {
				u := e.Updater(in)
				ChangedTo(u, layer{input, 0}, value)
				return commitSnapshot(t, u)
			}
			old := update(0, 1)
			if tc.preread {
				expectValue(t, old, layer{0, 2}, 1)
			}
			input := 1
			if tc.change {
				input = 0
			}
			next := update(input, 2)
			root := layer{0, 3}
			expectValue(t, old, root, 1)
			got, err := ComputeContext(t.Context(), next, root)
			if err != nil || got != tc.want || in.builds != tc.calls {
				t.Fatalf("got %d, %v in %d calls, want %d in %d", got, err, in.builds, tc.want, tc.calls)
			}
			edited := update(0, 3)
			expectValue(t, edited, root, 3)
			expectValue(t, next, root, tc.want)
			expectValue(t, old, root, 1)
		})
	}
}

type switchProvider struct{}

func (switchProvider) Equal(a, b int) bool { return a == b }
func (switchProvider) Compute(c *Computations[*inputs]) (int, error) {
	selector, err := Compute(c, layer{1, 0})
	if err != nil {
		return 0, err
	}
	if selector == 1 {
		return Compute(c, temporaryLayer{layer{0, 1}})
	}
	return Compute(c, layer{})
}

type boxedProvider struct{}

func (boxedProvider) Equal(a, b *output) bool { return a.number == b.number }
func (boxedProvider) Compute(c *Computations[*inputs]) (*output, error) {
	v, err := Compute(c, switchProvider{})
	return &output{v}, err
}

func TestLateResultRejectsTemporaryAncestryAfterEqualRecompute(t *testing.T) {
	e, in := NewEngine[*inputs](), new(inputs)
	update := func(selector int) *Transaction[*inputs] {
		u := e.Updater(in)
		ChangedTo(u, layer{}, 1)
		ChangedTo(u, layer{1, 0}, selector)
		return commitSnapshot(t, u)
	}
	expectValue(t, update(0), switchProvider{}, 1)
	temporary := update(1)
	u := e.Updater(in)
	ChangedTo(u, layer{2, 0}, 5)
	middle := commitSnapshot(t, u)
	restored := update(0)
	middle.Close()
	read := func(tx *Transaction[*inputs]) *output {
		got, err := Compute(tx, boxedProvider{})
		if err != nil || got.number != 1 {
			t.Fatal(got, err)
		}
		return got
	}
	old := read(temporary)
	if read(restored) == old {
		t.Fatal("temporary ancestry escaped through equal middle value")
	}
	if read(temporary) != old {
		t.Fatal("temporary version lost its own instance")
	}
}

// Each key selects a lower numbered provider or a negative literal.
// Read overlapping versions in either order and compare
// concurrent roots with a fresh forward pass over the supplied values.
func FuzzLateComputedReads(f *testing.F) {
	f.Add([]byte{0, 5, 3, 0, 1, 9, 2, 1, 0, 7})
	f.Add([]byte{16, 0, 20, 3, 24, 1, 7, 4})
	f.Add([]byte{3, 1, 5, 3, 4, 1, 5, 4, 1, 0})
	f.Add([]byte{8, 0, 11, 2, 13, 7, 8, 3, 10, 1, 7, 6})
	f.Fuzz(func(t *testing.T, program []byte) {
		e, in := NewEngine[*inputs](), new(inputs)
		var providers [8]int
		u := e.Updater(in)
		for i := range providers {
			providers[i] = i - 1
			ChangedTo(u, layer{i, 0}, i-1)
		}
		old := commitSnapshot(t, u)
		roots := []redirect{7, 6, 5, 4}
		check := func(tx *Transaction[*inputs], providers [8]int) {
			t.Helper()
			var want [len(providers)]int
			for i, v := range providers {
				if v < 0 {
					want[i] = -v
				} else {
					want[i] = want[v]
				}
			}
			got, err := ComputeMany(tx, roots, 3)
			if err != nil {
				t.Fatal(err)
			}
			for i, k := range roots {
				if got[i] != want[k] {
					t.Fatalf("key %d got %d want %d with %v", k, got[i], want[k], providers)
				}
			}
		}
		for step := 0; len(program) >= 2 && step < 32; step++ {
			closeOld := program[0]&8 == 0
			newestFirst := program[0]&16 != 0
			i := int(program[0]) % len(providers)
			v := int(program[1])%(i+4) - 4
			program = program[2:]
			u = e.Updater(in)
			ChangedTo(u, layer{i, 0}, v)
			next := commitSnapshot(t, u)
			before := providers
			providers[i] = v
			if newestFirst {
				check(next, providers)
			}
			check(old, before)
			if !newestFirst && step%2 == 0 {
				check(next, providers)
			}
			if closeOld {
				old.Close()
			}
			old = next
		}
		check(old, providers)
	})
}

func TestLateResultAcrossLiveVersions(t *testing.T) {
	for _, tc := range []struct {
		name        string
		want, calls int
	}{
		{"open", 1, 2},
		{"middle closed", 1, 2},
		{"origin closed", 1, 2},
		{"edited", 8, 4},
		{"forced", 1, 3}, // Only the root was forced.
		{"pruned", 1, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, in := NewEngine[*inputs](), new(inputs)
			root := layer{0, 2}
			start := e.Updater(in)
			ChangedTo(start, layer{}, 1)
			old := commitSnapshot(t, start)
			u := e.Updater(in)
			ChangedTo(u, layer{1, 0}, 4)
			switch tc.name {
			case "edited":
				ChangedTo(u, layer{}, 8)
			case "forced":
				Changed(u, root)
			case "pruned":
				if err := Retain(t.Context(), e, layer{}); err != nil {
					t.Fatal(err)
				}
			}
			middle := commitSnapshot(t, u)
			u = e.Updater(in)
			ChangedTo(u, layer{2, 0}, 5)
			latest := commitSnapshot(t, u)
			if tc.name == "middle closed" {
				middle.Close()
			}
			expectValue(t, old, root, 1)
			if tc.name == "origin closed" {
				old.Close()
			}
			expectValue(t, latest, root, tc.want)
			if in.builds != tc.calls {
				t.Fatalf("computed %d keys, want %d", in.builds, tc.calls)
			}
			u = e.Updater(in)
			ChangedTo(u, layer{}, 9)
			expectValue(t, commitSnapshot(t, u), root, 9)
			expectValue(t, latest, root, tc.want)
		})
	}
}

func liveVersions(t testing.TB, count int) []*Transaction[*inputs] {
	t.Helper()
	e, in := NewEngine[*inputs](), new(inputs)
	txs := make([]*Transaction[*inputs], count)
	for i := range txs {
		u := e.Updater(in)
		ChangedTo(u, layer{0, 0}, -1)
		ChangedTo(u, layer{1, 0}, i)
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tx.Close)
		txs[i] = tx
	}
	return txs
}

func TestLateResultWhileMiddleVersionsClose(t *testing.T) {
	txs := liveVersions(t, 64)
	for _, tx := range txs[1 : len(txs)-1] {
		expectValue(t, tx, redirect(0), 1)
	}
	var wg sync.WaitGroup
	for i := 1; i < len(txs)-1; i++ {
		wg.Go(txs[i].Close)
	}
	for _, tx := range []*Transaction[*inputs]{txs[0], txs[len(txs)-1]} {
		wg.Go(func() {
			if v, err := ComputeContext(t.Context(), tx, redirect(0)); err != nil || v != 1 {
				t.Errorf("got %v, %v", v, err)
			}
		})
	}
	wg.Wait()
	expectValue(t, txs[0], layer{0, 1}, -1)
	expectValue(t, txs[len(txs)-1], layer{0, 1}, -1)
	if txs[0].input.builds != 1 {
		t.Fatal("oldest live predecessor unreachable")
	}
}

// An unsuccessful lookup leaves the key absent for the next request.
func BenchmarkLiveVersionMiss(b *testing.B) {
	for _, n := range []int{1, 8, 64, 512} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			tx := liveVersions(b, n)[n-1]
			for b.Loop() {
				if _, err := Compute(tx, file("missing")); err == nil {
					b.Fatal("unexpected hit")
				}
			}
		})
	}
}

func TestLateResultUsesForkOrderAndDropsClosedSources(t *testing.T) {
	txs := liveVersions(t, 5)
	key := layer{0, 1}
	for i := 2; i >= 0; i-- {
		expectValue(t, txs[i], key, -1)
	}
	if calls := txs[0].input.builds; calls != 1 {
		t.Fatalf("readers with the same asserted input computed %d times", calls)
	}
	check := func(reader, source int) {
		t.Helper()
		tx := txs[reader]
		expectValue(t, tx, key, -1)
		n := tx.graph.node(query[*inputs, int, layer]{key})
		if n.from.Value() != txs[source].graph.late {
			t.Fatalf("reader %d missed nearest live source %d", reader, source)
		}
	}
	check(3, 2)
	// A busy reader cannot accept eager placement. Closing its nearest
	// publisher must leave it able to find the next live source.
	if err := txs[4].graph.enter(t.Context()); err != nil {
		t.Fatal(err)
	}
	txs[2].Close()
	txs[3].Close()
	txs[4].graph.leave()
	check(4, 1)
	txs[0].Close()
	txs[1].Close()
	h := txs[4].graph.late.index
	sources := h.byKey[query[*inputs, int, layer]{key}]
	if sources == nil || sources.Len() != 1 || sources.Front().Value != txs[4].graph.late {
		t.Fatal("only the head should still publish the key")
	}
	txs[4].Close()
	if len(h.byKey) != 0 {
		t.Fatal("closed sources retained their keys")
	}
}

// Buck2 903bfd7a61, dice_core/src/tests/retention.rs. Keep both ends
// of a history live. Neither the publication index nor a value imported
// from a closed predecessor should keep the predecessor's graph alive.
func TestClosedRevisionsReleaseForkedGraphs(t *testing.T) {
	const edits = 1024
	txs := liveVersions(t, edits+2)
	oldest, latest := txs[0], txs[edits+1]
	changed, stable := layer{1, 1}, layer{0, 1}
	expectValue(t, oldest, changed, 0)
	closed := make([]weak.Pointer[Graph[dependency[*inputs], any]], 0, edits)
	for i := 1; i <= edits; i++ {
		current := txs[i]
		// Publish after the fork so every version enters the shared index.
		expectValue(t, current, changed, i)
		if i == edits {
			expectValue(t, current, stable, -1)
			calls := latest.input.builds
			expectValue(t, latest, stable, -1)
			if latest.input.builds != calls {
				t.Fatal("latest version did not import its predecessor's result")
			}
		}
		closed = append(closed, weak.Make(current.graph))
		current.Close()
	}
	runtime.GC()
	runtime.GC()
	live := 0
	for _, graph := range closed {
		if graph.Value() != nil {
			live++
		}
	}
	t.Logf("%d of %d closed graphs still reachable", live, len(closed))
	if live != 0 {
		t.Error("closed graphs retained across edits")
	}
	expectValue(t, oldest, changed, 0)
	expectValue(t, latest, changed, edits+1)
	expectValue(t, latest, stable, -1)
}

func BenchmarkLiveVersionHit(b *testing.B) {
	for _, n := range []int{1, 8, 64, 512} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			txs := liveVersions(b, n+1)
			for _, tx := range txs[:n] {
				if _, err := Compute(tx, redirect(0)); err != nil {
					b.Fatal(err)
				}
			}
			key := query[*inputs, int, redirect]{0}
			for b.Loop() {
				if txs[n].graph.candidates(key)[0].source != txs[n-1].graph.late {
					b.Fatal("missing newest entry")
				}
			}
		})
	}
}

// retention.rs. The consumer and its exact injected observation must
// survive as long as a reader can resolve that version. Neither should
// be pinned by the replacement after that reader closes.
func TestBuck2CoreReplacedRevisionLifetime(t *testing.T) {
	e := NewEngine[*inputs]()
	key := layer{0, 1}
	id := query[*inputs, int, layer]{key}
	old := inject(t, e, 1)
	expectValue(t, old, key, 1)
	result := weak.Make(old.graph.node(id))
	observation := weak.Make(old.graph.node(id).deps[0].asserted)
	current := inject(t, e, 2)
	expectValue(t, current, key, 2)
	runtime.GC()
	if result.Value() != old.graph.node(id) || observation.Value() != old.graph.node(id).deps[0].asserted {
		t.Fatal("live version lost its result or observation")
	}
	if current.graph.node(id) == result.Value() || current.graph.node(id).deps[0].asserted == observation.Value() {
		t.Fatal("new revision still uses the previous result or observation")
	}
	expectValue(t, old, key, 1)
	old.Close()
	runtime.GC()
	runtime.GC()
	if result.Value() != nil || observation.Value() != nil {
		t.Fatal("replacement pinned a retired result or observation")
	}
	expectValue(t, current, key, 2)
	if current.input.builds != 1 {
		t.Fatal("collection discarded the current result")
	}
}

// retention.rs, take_forgets_claims_and_edges_but_keeps_histories.
// Clear must preserve a forced key's source even after its node is gone.
func TestBuck2CoreClearKeepsDirtySource(t *testing.T) {
	e := NewTrackedEngine[*inputs]()
	initial := inject(t, e, 1)
	key := layer{0, 1}
	leaf := query[*inputs, int, layer]{layer{}}
	id := query[*inputs, int, layer]{key}
	expectValue(t, initial, key, 1)
	forced := dirtyLayer(t, e, key)
	source := forced.graph.invalidations.sources[id]
	if source == 0 || initial.graph.invalidations.sources[id] != 0 {
		t.Fatal("incorrect invalidation history before clear")
	}
	u := e.Updater(new(inputs))
	u.Clear()
	current := commitSnapshot(t, u)
	if current.graph.node(id) != nil || len(current.graph.node(leaf).users) != 0 || current.graph.invalidations.sources[id] != source {
		t.Fatal("clear retained a computation or discarded the invalidation source")
	}
	if _, err := Compute(initial, key); !errors.Is(err, ErrCleared) {
		t.Fatal("old snapshot still available after clear", err)
	}
	expectValue(t, current, layer{}, 1)
	expectValue(t, current, key, 1)
	if _, ok := current.graph.node(leaf).users[id]; !ok || current.input.builds != 1 {
		t.Fatal("recomputation did not restore the edge")
	}
}

// A force cuts only that key's window. A force after a reader's
// version cannot hide an earlier publication from that reader.
func TestBuck2CoreLateReadsRespectDirtyWindows(t *testing.T) {
	e, in := NewEngine[*inputs](), new(inputs)
	forced, other := layer{0, 1}, layer{1, 1}
	u := e.Updater(in)
	ChangedTo(u, layer{}, 1)
	ChangedTo(u, layer{1, 0}, 2)
	base := commitSnapshot(t, u)
	change := func(k layer) *Transaction[*inputs] {
		u := e.Updater(in)
		Changed(u, k)
		return commitSnapshot(t, u)
	}
	before := change(layer{9, 1})
	boundary := change(forced)
	after := change(layer{8, 1})
	latest := change(forced)
	for _, k := range []layer{forced, other} {
		expectValue(t, base, k, k.input+1)
	}
	expectValue(t, before, forced, 1)
	expectValue(t, latest, other, 2)
	if in.builds != 2 {
		t.Fatalf("unrelated dirties caused %d extra computations", in.builds-2)
	}
	expectValue(t, boundary, forced, 1)
	expectValue(t, after, forced, 1)
	if in.builds != 3 {
		t.Fatalf("first dirty should add one computation, got %d", in.builds)
	}
	boundary.Close()
	after.Close()
	expectValue(t, latest, forced, 1)
	if in.builds != 4 {
		t.Fatalf("second dirty should add one computation, got %d", in.builds)
	}
}

type constant int

func (k constant) Compute(c *Computations[*inputs]) (int, error) {
	c.Input.builds++
	return int(k), nil
}
func (constant) Equal(a, b int) bool { return a == b }

// Buck2 dice_core/src/tests/write.rs, a_certificate_without_premises_covers_the_whole_branch.
func TestBuck2CoreNoPremisesCoverWholeBranch(t *testing.T) {
	for _, order := range [][]int{{2, 0, 1}, {0, 1, 2}, {1, 2, 0}} {
		txs := liveVersions(t, 3)
		for _, i := range order {
			expectValue(t, txs[i], constant(7), 7)
		}
		if calls := txs[0].input.builds; calls != 1 {
			t.Fatalf("order %v computed %d times", order, calls)
		}
	}
}

func TestNoPremisesStopAtForce(t *testing.T) {
	txs := liveVersions(t, 3)
	first := txs[0]
	u := first.engine.Updater(first.input)
	Changed(u, constant(7))
	head := commitSnapshot(t, u)
	core := head.graph.core
	txs[2].Close()
	key := query[*inputs, int, constant]{constant(7)}
	if first.graph.core.epsilon(key, first.graph.core.tip()) != 0 || core.epsilon(key, core.tip()) == 0 {
		t.Fatal("middle close lost the core invalidation boundary")
	}
	expectValue(t, head, constant(7), 7)
	expectValue(t, first, constant(7), 7)
	expectValue(t, txs[1], constant(7), 7)
	if first.input.builds != 2 {
		t.Fatalf("want one computation on each side of the force, got %d", first.input.builds)
	}
	first.Close()
	txs[1].Close()
	if len(core.branches[core.tip().branch].dirties[key]) != 1 {
		t.Fatal("expected only the current invalidation token")
	}
	u = head.engine.Updater(head.input)
	Changed(u, constant(7))
	next := commitSnapshot(t, u)
	expectValue(t, next, constant(7), 7)
	if head.input.builds != 3 || next.graph.core.epsilon(key, next.graph.core.tip()) == core.epsilon(key, core.tip()) {
		t.Fatal("second force reused the retired version")
	}
}

func TestClosedHeadCannotPublishReplacementToOlderReader(t *testing.T) {
	txs := liveVersions(t, 2)
	first, head := txs[0], txs[1]
	first.input.files = map[file]string{"x": "original"}
	read := func(tx *Transaction[*inputs], want string) {
		t.Helper()
		if value, err := Compute(tx, file("x")); err != nil || value != want {
			t.Fatalf("got %q, %v, want %q", value, err, want)
		}
	}
	read(head, "original")
	graph := head.graph
	head.Close()
	u := first.engine.Updater(&inputs{files: map[file]string{"x": "replacement"}})
	Changed(u, file("x"))
	replacement := commitSnapshot(t, u)
	if replacement.graph != graph {
		t.Fatal("expected in-place advance of the closed head")
	}
	read(replacement, "replacement")
	read(first, "original")
}

// Buck2 dice_core/src/tests/write.rs, a_certificate_written_after_take_covers_earlier_versions.
// Advancing a different input leaves the first assertion in force.
func TestBuck2CoreWriteCoversEarlierVersions(t *testing.T) {
	txs := liveVersions(t, 3)
	old, head := txs[0], txs[2]
	stable, edited := layer{0, 1}, layer{1, 1}
	expectValue(t, head, stable, -1)
	expectValue(t, head, edited, 2)
	for i, tx := range txs[:2] {
		value, err := ComputeContext(t.Context(), tx, stable)
		if err != nil || value != -1 {
			t.Fatalf("version %d got %v, %v", i, value, err)
		}
		expectValue(t, tx, edited, i)
		leaf := query[*inputs, int, layer]{layer{}}
		key := query[*inputs, int, layer]{stable}
		if _, ok := tx.graph.node(leaf).users[key]; !ok {
			t.Fatalf("missing local edge at version %d", i)
		}
	}
	if old.input.builds != 4 {
		t.Fatalf("want one stable and three distinct computations, got %d", old.input.builds)
	}
}

func TestEarlierVersionRejectsForcedOrAbsentPremise(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"selector": "old", "old": "old"}}
	start := e.Updater(in)
	ChangedTo(start, layer{}, -1)
	old := commitSnapshot(t, start)
	key := layer{0, 1}
	u := old.engine.Updater(old.input)
	Changed(u, key)
	ChangedTo(u, file("selector"), "new")
	ChangedTo(u, file("new"), "new data")
	head := commitSnapshot(t, u)
	expectValue(t, head, key, -1)
	expectValue(t, head, length{}, 8)
	expectValue(t, old, key, -1)
	if old.input.builds != 2 {
		t.Fatal("newer answer crossed a force")
	}
	expectValue(t, old, length{}, 3)
}

func TestEarlierVersionValidatesComputedChain(t *testing.T) {
	for _, preread := range []bool{false, true} {
		e, in := NewEngine[*inputs](), new(inputs)
		start := e.Updater(in)
		ChangedTo(start, layer{}, 1)
		ChangedTo(start, layer{1, 0}, 2)
		old := commitSnapshot(t, start)
		if preread {
			expectValue(t, old, layer{0, 2}, 1)
		}
		u := e.Updater(in)
		ChangedTo(u, layer{1, 0}, 3)
		head := commitSnapshot(t, u)
		stable, edited := layer{0, 3}, layer{1, 3}
		expectValue(t, head, stable, 1)
		expectValue(t, head, edited, 3)
		got, err := ComputeMany(old, []layer{stable, edited}, 1)
		if err != nil || !slices.Equal(got, []int{1, 2}) {
			t.Fatalf("older answers %v, %v", got, err)
		}
		if in.builds != 9 {
			t.Fatalf("preread=%v: got %d computations, want three chains of three", preread, in.builds)
		}
	}
}
