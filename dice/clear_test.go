package dice

import (
	"errors"
	"testing"
	"testing/synctest"
)

// Adapted from Buck2 903bfd7a61, dice/dice_tests/src/general.rs under
// the MIT license in compare/LICENSE-MIT.
type clearFib int

func (clearFib) Equal(int, int) bool { return false }
func (n clearFib) Compute(c *Computations[*inputs]) (int, error) {
	if n < 2 {
		return 1, nil
	}
	a, err := Compute(c, n-1)
	if err != nil {
		return 0, err
	}
	b, err := Compute(c, n-2)
	return a + b, err
}

func TestBuck2ClearRejectsRequestsOnOldTransaction(t *testing.T) {
	e := NewEngine[*inputs]()
	tx := inject(t, e)
	expectValue(t, tx, clearFib(3), 3)
	e.Updater(new(inputs)).Clear()
	if _, err := Compute(tx, clearFib(10)); !errors.Is(err, ErrCleared) {
		t.Fatalf("old transaction returned %v", err)
	}
	expectValue(t, inject(t, e), clearFib(10), 89)
}

func TestBuck2ClearDoesNotComputeInjectedLeaf(t *testing.T) {
	e := NewEngine[*inputs]()
	tx := inject(t, e, 1)
	// As with the unpolled Rust future, the first read starts after Clear.
	// layer panics if DICE tries to compute its injected leaf.
	pending := func() error {
		_, err := ComputeContext(t.Context(), tx, layer{0, 1})
		return err
	}
	e.Updater(new(inputs)).Clear()
	if err := pending(); !errors.Is(err, ErrCleared) {
		t.Fatalf("pending request returned %v", err)
	}
	expectValue(t, inject(t, e), layer{0, 1}, 1)
}

func TestClearDropsOnlyComputedValuesAndPreservesStagedUpdates(t *testing.T) {
	e := NewEngine[*inputs]()
	old := inject(t, e, 1, 2)
	expectValue(t, old, layer{0, 1}, 1)
	u := e.Updater(new(inputs))
	ChangedTo(u, layer{1, 0}, 3)
	u.Clear()
	if e.graph.nodeCount() != 2 || e.graph.revision <= old.graph.revision {
		t.Fatal("clear must keep only the two assertions in a new revision")
	}
	for _, n := range e.graph.allNodes() {
		if n.asserted == nil || len(n.users) != 0 {
			t.Fatal("clear kept computed dependencies")
		}
	}
	current := commitSnapshot(t, u)
	expectValue(t, current, layer{0, 1}, 1)
	expectValue(t, current, layer{1, 1}, 3)
	if current.input.builds != 2 {
		t.Fatalf("computed %d keys", current.input.builds)
	}
}

func TestClearRejectsOldWorkAcrossSnapshots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, in := blockingTransaction(t)
		defer first.Close()
		e := first.engine
		done := make(chan error, 2)
		go func() { _, err := Compute(first, blockingKey(1)); done <- err }()
		<-in.started
		u := e.Updater(in)
		Changed(u, blockingKey(1))
		second, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer second.Close()
		go func() { _, err := ComputeContext(t.Context(), second, blockingKey(1)); done <- err }()
		<-in.started
		u = e.Updater(in)
		u.Clear()
		ChangedTo(u, blockingKey(1), 42)
		current, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer current.Close()
		close(in.release)
		for range 2 {
			if err := <-done; !errors.Is(err, ErrCleared) {
				t.Fatalf("old result returned %v", err)
			}
		}
		CloseRetaining(first, blockingKey(2))
		second.Close()
		if got, err := Compute(current, blockingKey(1)); err != nil || got != 42 {
			t.Fatal(got, err)
		}
	})
}

func TestClearSkipsQueuedWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		defer tx.Close()
		done := make(chan error, 3)
		go func() { _, err := Compute(tx, blockingKey(1)); done <- err }()
		<-in.started
		go func() { _, err := Compute(tx, blockingKey(2)); done <- err }()
		go func() { _, err := ComputeContext(t.Context(), tx, blockingKey(3)); done <- err }()
		synctest.Wait()
		tx.engine.Updater(in).Clear()
		close(in.release)
		for range 3 {
			if err := <-done; !errors.Is(err, ErrCleared) {
				t.Fatalf("old request returned %v", err)
			}
		}
		if calls := in.calls.Load(); calls != 1 {
			t.Fatalf("ran %d keys including queued work", calls)
		}
	})
}
