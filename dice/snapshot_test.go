package dice

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
)

func TestCommitWhileOlderRootRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old, in := blockingTransaction(t)
		defer old.Close()
		done := make(chan error, 1)
		go func() {
			v, err := Compute(old, blockingKey(1))
			if v != 1 {
				t.Errorf("old value %d", v)
			}
			done <- err
		}()
		<-in.started
		u := old.engine.Updater(&blockingInput{})
		ChangedTo(u, blockingKey(1), 42)
		next, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		check := func() {
			v, err := Compute(next, blockingKey(1))
			if err != nil || v != 42 {
				t.Fatal(v, err)
			}
		}
		check()
		close(in.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		check()
	})
}

func TestCloseCancelsOnlyOwnSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old, in := blockingTransaction(t)
		next, err := old.engine.Updater(in).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		done := make(chan error, 1)
		go func() { _, err := ComputeContext(t.Context(), old, blockingKey(1)); done <- err }()
		<-in.started
		old.Close()
		old.Close()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, err := Compute(old, blockingKey(1)); !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
		close(in.release)
		if v, err := Compute(next, blockingKey(1)); err != nil || v != 1 {
			t.Fatal(v, err)
		}
	})
}

func commitSnapshot(t *testing.T, u *TransactionUpdater[*inputs]) *Transaction[*inputs] {
	t.Helper()
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Close)
	return tx
}

func TestOverlappingDynamicReadsStayIsolated(t *testing.T) {
	e := NewEngine[*inputs]()
	snapshot := func(name, text string) *Transaction[*inputs] {
		u := e.Updater(&inputs{})
		ChangedTo(u, file("selector"), name)
		ChangedTo(u, file(name), text)
		return commitSnapshot(t, u)
	}
	check := func(tx *Transaction[*inputs], want int) {
		v, err := Compute(tx, length{})
		if err != nil || v != want {
			t.Fatal(v, err, want)
		}
	}
	a := snapshot("a", "1")
	check(a, 1)
	edited := snapshot("a", "1234")
	check(edited, 4)
	key := query[*inputs, string, file]{"a"}
	original := a.graph.nodes[key].users
	if reflect.ValueOf(original).Pointer() != reflect.ValueOf(edited.graph.nodes[key].users).Pointer() {
		t.Fatal("a value edit copied unchanged reverse edges")
	}
	b := snapshot("b", "22")
	c := snapshot("a", "333")
	check(c, 3)
	check(b, 2)
	if len(original) != 1 || len(edited.graph.nodes[key].users) != 1 || len(b.graph.nodes[key].users) != 0 {
		t.Fatal("replacing a dependency changed an earlier reverse edge")
	}
	check(edited, 4)
	check(a, 1)
	if err := Retain(t.Context(), e, file("selector")); err != nil {
		t.Fatal(err)
	}
	check(a, 1)
	check(b, 2)
	check(c, 3)
}

func TestClosedSnapshotReusesGraphAndOpenOneSharesUnchangedNodes(t *testing.T) {
	e := NewEngine[*inputs]()
	u := e.Updater(&inputs{})
	ChangedTo(u, file("x"), "one")
	ChangedTo(u, file("y"), "two")
	a, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	initial := a.graph
	a.Close()
	if a.snapshot != nil || a.engine != nil {
		t.Fatal("closed handle retains snapshot")
	}
	b, err := e.Updater(&inputs{}).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.graph != initial {
		t.Fatal("copied an idle graph")
	}
	u = e.Updater(&inputs{})
	ChangedTo(u, file("x"), "three")
	c, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	x, y := query[*inputs, string, file]{"x"}, query[*inputs, string, file]{"y"}
	if b.graph == c.graph || b.graph.nodes[x] == c.graph.nodes[x] || b.graph.nodes[y] != c.graph.nodes[y] {
		t.Fatal("unexpected snapshot sharing")
	}
}

func BenchmarkSnapshotCommit(b *testing.B) {
	for _, name := range []string{"serial", "overlap"} {
		b.Run(name, func(b *testing.B) {
			s := shape{name: "wide", width: 1000, depth: 1, fanIn: 1, inputs: 1}
			e, tx := s.prime(b, 1)
			for b.Loop() {
				if name == "serial" {
					tx.Close()
				}
				next, err := e.Updater(s).Commit(b.Context())
				if err != nil {
					b.Fatal(err)
				}
				if name == "overlap" {
					tx.Close()
				}
				tx = next
			}
			tx.Close()
		})
	}
}

func TestLateVersionCannotAdvanceOrPruneCurrentGraph(t *testing.T) {
	var versions Versions
	old, current := versions.Next().Bind(t.Context()), versions.Next().Bind(t.Context())
	engine := NewEngine[*inputs]()
	const key = file("source")
	supply := func(ctx context.Context, value string) *Transaction[*inputs] {
		u := engine.Updater(&inputs{})
		ChangedTo(u, key, value)
		tx, err := u.Commit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Compute(tx, key)
		if err != nil || got != value {
			t.Fatal(got, err)
		}
		return tx
	}
	// A late reader must not inherit a newer value it never supplied.
	live := supply(current, "current")
	lateRead, err := engine.Updater(&inputs{files: map[file]string{key: "original"}}).Commit(old)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Compute(lateRead, key); err != nil || got != "original" {
		t.Fatal(got, err)
	}
	lateRead.Close()
	late := supply(old, "late")
	CloseRetaining[*inputs, string, file](late)
	live.Close()
	if err := Retain[*inputs, string, file](old, engine); err != nil {
		t.Fatal(err)
	}
	next, err := engine.Updater(&inputs{}).Commit(versions.Next().Bind(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if got, err := Compute(next, key); err != nil || got != "current" {
		t.Fatal(got, err)
	}
}

func TestLatestPublishesInVersionOrder(t *testing.T) {
	var versions Versions
	var latest Latest[int]
	one, two := 1, 2
	a, b := versions.Next().Bind(t.Context()), versions.Next().Bind(t.Context())
	latest.Store(a, &one)
	if latest.Load() != &one {
		t.Fatal("unfinished newer request hid a completed value")
	}
	latest.Store(b, &two)
	latest.Store(a, &one)
	cancelled, cancel := context.WithCancel(versions.Next().Bind(t.Context()))
	cancel()
	latest.Store(cancelled, &one)
	if latest.Load() != &two {
		t.Fatal("earlier or cancelled request replaced a newer value")
	}
}

func TestOverlappingReadersShareIndexUntilEitherPublishes(t *testing.T) {
	for _, newer := range []bool{false, true} {
		e := NewEngine[*inputs]()
		start := func() *Transaction[*inputs] {
			u := e.Updater(&inputs{files: map[file]string{"new": "computed"}})
			ChangedTo(u, file("stable"), "supplied")
			tx, err := u.Commit(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(tx.Close)
			return tx
		}
		a, b := start(), start()
		shared := func() bool {
			return reflect.ValueOf(a.graph.nodes).Pointer() == reflect.ValueOf(b.graph.nodes).Pointer()
		}
		if _, err := Compute(b, file("stable")); err != nil || !shared() {
			t.Fatalf("read copied the index: %v", err)
		}
		writer, reader := a, b
		if newer {
			writer, reader = b, a
		}
		if _, err := Compute(writer, file("new")); err != nil {
			t.Fatal(err)
		}
		if shared() || len(reader.graph.nodes) != 1 || len(writer.graph.nodes) != 2 {
			t.Fatal("publication escaped its snapshot")
		}
		if v, err := Compute(reader, file("stable")); err != nil || v != "supplied" {
			t.Fatal(v, err)
		}
	}
}

func BenchmarkOverlappingValueEdit(b *testing.B) {
	s := shape{name: "wide", width: 1000, depth: 1, fanIn: 1, inputs: 1}
	e, tx := s.prime(b, 1)
	var v uint64
	for b.Loop() {
		v++
		next, err := s.update(e, v).Commit(b.Context())
		if err != nil {
			b.Fatal(err)
		}
		tx.Close()
		tx = next
		s.check(b, tx, v, 1)
	}
	tx.Close()
}

func TestSharedSnapshotRetainsOnlyForFutureReaders(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{}
	u := e.Updater(in)
	ChangedTo(u, file("a"), "one")
	ChangedTo(u, file("b"), "two")
	first := commitSnapshot(t, u)
	second := commitSnapshot(t, e.Updater(in))
	if first.snapshot != second.snapshot {
		t.Fatal("unchanged reader forked")
	}
	CloseRetaining(second, file("a"))
	if got, err := Compute(first, file("b")); err != nil || got != "two" {
		t.Fatalf("live reader lost b, got %q, %v", got, err)
	}
	next := commitSnapshot(t, e.Updater(in))
	if _, err := Compute(next, file("b")); err == nil {
		t.Fatal("retired b survived pruning")
	}
	CloseRetaining(first, file("b"))
	if got, err := Compute(next, file("a")); err != nil || got != "one" {
		t.Fatalf("superseded reader pruned a, got %q, %v", got, err)
	}
}

func TestSharedSnapshotSeparatesContextsAndEdits(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"selector": "a", "a": "x"}}
	first := commitSnapshot(t, e.Updater(in))
	peer := commitSnapshot(t, e.Updater(in))
	if got, err := ComputeContext(t.Context(), first, length{}); err != nil || got != 1 {
		t.Fatal(got, err)
	}
	u := e.Updater(in)
	ChangedTo(u, file("a"), "abc")
	edited := commitSnapshot(t, u)
	if got, err := Compute(edited, length{}); err != nil || got != 3 {
		t.Fatalf("shared dependency did not invalidate, got %d, %v", got, err)
	}
	if got, err := Compute(peer, length{}); err != nil || got != 1 {
		t.Fatalf("edit leaked to peer, got %d, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	other, err := e.Updater(in).Commit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if other.snapshot == edited.snapshot {
		t.Fatal("distinct cancellation scopes joined")
	}
}

func TestReassertingLiveInputKeepsWorkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base, in := blockingTransaction(t)
		e := base.engine
		base.Close()
		assert := func(value int) *Transaction[*blockingInput] {
			u := e.Updater(in)
			Changed(u, blockingKey(1))
			ChangedTo(u, blockingKey(1), value)
			ChangedTo(u, blockingKey(2), 33)
			tx, err := u.Commit(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return tx
		}
		first := assert(11)
		defer first.Close()
		results := make(chan int, 2)
		read := func(tx *Transaction[*blockingInput]) {
			got, err := ComputeContext(t.Context(), tx, blockingKey(7))
			if err != nil {
				t.Error(err)
			}
			results <- got
		}
		go read(first)
		<-in.started
		same := assert(11)
		defer same.Close()
		go read(same)
		synctest.Wait()
		edited := assert(22)
		defer edited.Close()
		close(in.release)
		for range 2 {
			if got := <-results; got != 7 {
				t.Fatalf("reader got %d", got)
			}
		}
		if in.calls.Load() != 1 {
			t.Fatalf("unchanged assertion started %d workers", in.calls.Load())
		}
		for tx, want := range map[*Transaction[*blockingInput]]int{first: 11, same: 11, edited: 22} {
			if got, err := Compute(tx, blockingKey(1)); err != nil || got != want {
				t.Fatalf("got %d, %v, want %d", got, err, want)
			}
			if got, err := Compute(tx, blockingKey(2)); err != nil || got != 33 {
				t.Fatalf("mixed update lost unchanged input, got %d, %v", got, err)
			}
		}
	})
}
