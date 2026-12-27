package dice

import (
	"context"
	"errors"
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

func TestOverlappingDynamicReadsStayIsolated(t *testing.T) {
	e := NewEngine[*inputs]()
	snapshot := func(name, text string) *Transaction[*inputs] {
		u := e.Updater(&inputs{})
		ChangedTo(u, file("selector"), name)
		ChangedTo(u, file(name), text)
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tx.Close)
		return tx
	}
	check := func(tx *Transaction[*inputs], want int) {
		v, err := Compute(tx, length{})
		if err != nil || v != want {
			t.Fatal(v, err, want)
		}
	}
	a := snapshot("a", "1")
	check(a, 1)
	b := snapshot("b", "22")
	c := snapshot("a", "333")
	check(c, 3)
	check(b, 2)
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
	if a.graph != nil || a.input != nil || a.engine != nil {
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
