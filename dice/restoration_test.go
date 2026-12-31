package dice

import (
	"runtime"
	"testing"
	"weak"
)

func TestRestoredInputReusesLatePublication(t *testing.T) {
	for _, closeSource := range []bool{false, true} {
		e, in := NewEngine[*inputs](), new(inputs)
		set := func(value string) *Transaction[*inputs] {
			t.Helper()
			u := e.Updater(in)
			if err := ChangedTo(u, file("x"), value); err != nil {
				t.Fatal(err)
			}
			return commitSnapshot(t, u)
		}
		read := func(tx *Transaction[*inputs], key joinedFiles, want string) {
			t.Helper()
			if got, err := Compute(tx, key); err != nil || got != want {
				t.Fatalf("got %q, %v, want %q", got, err, want)
			}
		}
		start := e.Updater(in)
		ChangedTo(start, file("y"), "!")
		commitSnapshot(t, start).Close()
		first := set("a")
		read(first, 0, "a!")
		middle := set("b")
		latest := set("a")
		read(first, 1, "a!")
		if closeSource {
			first.Close()
		}
		read(latest, 1, "a!")
		if in.builds != 2 {
			t.Fatalf("closed=%v, got %d computations, want 2", closeSource, in.builds)
		}
		read(middle, 1, "b!")
		read(set("c"), 1, "c!")
		if in.builds != 4 {
			t.Fatalf("expected both different inputs to recompute, got %d calls", in.builds)
		}
	}
}

func TestUnreadInputLivesOnlyWhileAnOlderReaderHoldsIt(t *testing.T) {
	e, in := NewEngine[*inputs](), new(inputs)
	set := func(k layer, v int) *Transaction[*inputs] {
		t.Helper()
		u := e.Updater(in)
		if err := ChangedTo(u, k, v); err != nil {
			t.Fatal(err)
		}
		return commitSnapshot(t, u)
	}
	id := query[*inputs, int, layer]{layer{}}
	first := set(layer{}, 1)
	shared := set(layer{1, 0}, 2)
	middle := set(layer{}, 3)
	shared.Close()
	original := weak.Make(first.graph.node(id).asserted)
	latest := set(layer{}, 1)
	if latest.graph.node(id).asserted != original.Value() {
		t.Fatal("earlier owner still live but unread input lost its identity")
	}
	first.Close()
	head := set(layer{}, 4)
	latest.Close()
	runtime.GC()
	runtime.GC()
	if original.Value() != nil {
		t.Fatal("unread assertion pinned after the last reader closed")
	}
	expectValue(t, middle, layer{0, 1}, 3)
	expectValue(t, head, layer{0, 1}, 4)
}

func TestRepeatedLiveInputsShareHistory(t *testing.T) {
	e := NewEngine[*inputs]()
	var snapshots []*Transaction[*inputs]
	var in *inputs
	for i := 0; i < 32; i++ {
		// Each pair shares a computation context, while all versions
		// share the two distinct assertions.
		if i%2 == 0 {
			in = new(inputs)
		}
		u := e.Updater(in)
		if err := ChangedTo(u, layer{}, i%2); err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, commitSnapshot(t, u))
	}
	id := query[*inputs, int, layer]{layer{}}
	history := e.active.observations.index
	if n := len(history.inputs[id]); n != 2 {
		t.Fatalf("retained %d observations for two alternating values", n)
	}
	for _, tx := range snapshots[:31] {
		tx.Close()
	}
	if len(history.inputs) != 0 || history.live.Len() != 1 {
		t.Fatal("input history survived its owners")
	}
	snapshots[31].Close()
	if history.live.Len() != 0 {
		t.Fatal("closed snapshot retained in the input history")
	}
}

func TestClosingSnapshotsDoesNotTransferNewInputsToEarlierReaders(t *testing.T) {
	e, in := NewEngine[*inputs](), new(inputs)
	first := commitSnapshot(t, e.Updater(in))
	u := e.Updater(in)
	if err := ChangedTo(u, layer{}, 1); err != nil {
		t.Fatal(err)
	}
	second := commitSnapshot(t, u)
	u = e.Updater(in)
	for i := 0; i < 8; i++ {
		if err := ChangedTo(u, layer{i, 0}, 2); err != nil {
			t.Fatal(err)
		}
	}
	third := commitSnapshot(t, u)
	u = e.Updater(in)
	if err := ChangedTo(u, layer{}, 3); err != nil {
		t.Fatal(err)
	}
	head := commitSnapshot(t, u)
	third.Close()
	second.Close()
	if len(head.observations.index.inputs) != 0 {
		t.Fatal("transferred an observation to a snapshot predating the input")
	}
	first.Close()
	expectValue(t, head, layer{0, 1}, 3)
}

func TestClosingHeadReleasesDetachedInputHistory(t *testing.T) {
	txs := liveVersions(t, 4)
	p := txs[0].observations
	txs[3].Close()
	if len(p.index.inputs) != 0 {
		t.Fatal("closed head kept input history")
	}
	for _, tx := range txs[:3] {
		if len(tx.observations.inputs) != 0 {
			t.Fatal("closed head kept input changes")
		}
	}
	expectValue(t, txs[0], layer{1, 1}, 0)
}

func TestReassertionRetainsOneObservationPerRevision(t *testing.T) {
	e, in := NewEngine[*inputs](), new(inputs)
	for range 4 {
		u := e.Updater(in)
		if err := ChangedTo(u, file("x"), "a"); err != nil {
			t.Fatal(err)
		}
		commitSnapshot(t, u)
		u = e.Updater(in)
		if err := Changed(u, file("x")); err != nil {
			t.Fatal(err)
		}
		commitSnapshot(t, u)
	}
	id := query[*inputs, string, file]{file("x")}
	if n := len(e.active.observations.index.inputs[id]); n != 1 {
		t.Fatalf("got %d observations for one revision", n)
	}
}

// Buck2 903bfd7a61, core/graph/tests.rs::injected_values_refind_their_revisions.
// Deliberately read no consumer before restoring the original assertion.
func TestBuck2InjectedRevisionsAcrossContexts(t *testing.T) {
	for _, mode := range []string{"input", "context"} {
		t.Run(mode, func(t *testing.T) {
			e := NewTrackedEngine[*inputs]()
			key := injectedNumber{}
			id := query[*inputs, int, injectedNumber]{key}
			in := new(inputs)
			var versions Versions
			supply := func(value int, want uint64) *Transaction[*inputs] {
				t.Helper()
				ctx := t.Context()
				if mode == "context" {
					ctx = versions.Next().Bind(ctx)
				} else {
					in = new(inputs)
				}
				u := e.Updater(in)
				if err := ChangedTo(u, key, value); err != nil {
					t.Fatal(err)
				}
				tx, err := u.Commit(ctx)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(tx.Close)
				if got := tx.graph.invalidations.version; got != want {
					t.Fatalf("injected %d at version %d, want %d", value, got, want)
				}
				return tx
			}
			first := supply(42, 2)
			r2 := first.graph.node(id).changed
			second := supply(43, 3)
			r3 := second.graph.node(id).changed
			if r2 == r3 {
				t.Fatal("distinct values have the same revision")
			}
			restored := supply(42, 4)
			equal := supply(42, 4)
			for _, view := range []*Transaction[*inputs]{first, second, restored, equal} {
				want, value := r2, 42
				if view == second {
					want, value = r3, 43
				}
				expectValue(t, view, key, value)
				if got := view.graph.node(id).changed; got != want {
					t.Errorf("version %d revision %d, want %d", view.graph.invalidations.version, got, want)
				}
			}
			// A late computation cannot cross the same boundary, even
			// though the injected value now shares a revision.
			expectValue(t, first, constant(7), 7)
			first.Close()
			before := equal.input.builds
			expectValue(t, equal, constant(7), 7)
			if equal.input.builds != before+1 {
				t.Error("reused a late result from another context")
			}
		})
	}
}

type temporaryAssertion int

func (temporaryAssertion) Equal(a, b int) bool                         { return a == b }
func (temporaryAssertion) Valid(v int) bool                            { return v >= 0 }
func (temporaryAssertion) Compute(*Computations[*inputs]) (int, error) { return -1, nil }

func TestInputHistoryDropsIntroductionsAfterExpiry(t *testing.T) {
	e := NewEngine[*inputs]()
	held := commitSnapshot(t, e.Updater(new(inputs)))
	var previous *Transaction[*inputs]
	for i := range 8 {
		k := temporaryAssertion(i)
		add := e.Updater(new(inputs))
		ChangedTo(add, k, i)
		live := commitSnapshot(t, add)
		if previous != nil {
			previous.Close()
		}
		force := e.Updater(new(inputs))
		Changed(force, k)
		previous = commitSnapshot(t, force)
		expectValue(t, previous, k, -1)
		live.Close()
	}
	expire := e.Updater(new(inputs))
	Changed(expire, constant(99))
	commitSnapshot(t, expire)
	previous.Close()
	if got := len(held.observations.inputs); got != 0 {
		t.Fatalf("old reader retained %d introductions after their values expired", got)
	}
}
