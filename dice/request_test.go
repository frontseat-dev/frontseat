package dice

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

type blockingInput struct {
	calls   atomic.Int32
	started chan int
	release chan struct{}
}
type blockingKey int

func TestFailedBatchPublishesNothingAndClosedRootsAreRejected(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"a": "one"}}
	tx, err := e.Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	keys := []file{"a", "b"}
	if _, err := ComputeMany(tx, keys, 2); err == nil || len(e.graph.nodes) != 0 {
		t.Fatalf("failed batch left %d nodes, error %v", len(e.graph.nodes), err)
	}
	if got, err := ComputeContext(t.Context(), tx, keys[0]); err != nil || got != "one" {
		t.Fatalf("retry = %q, %v", got, err)
	}
	next, err := e.Updater(&inputs{files: map[file]string{"a": "one", "b": "two"}}).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ComputeMany(next, keys, 2); err != nil || !slices.Equal(got, []string{"one", "two"}) {
		t.Fatalf("new batch = %v, %v", got, err)
	}
	tx.Close()
	if _, err := ComputeMany(tx, keys, 2); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed batch = %v", err)
	}
	if _, err := ComputeContext(t.Context(), tx, keys[0]); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed request = %v", err)
	}
}

func (k blockingKey) Compute(c *Computations[*blockingInput]) (int, error) {
	c.Input.calls.Add(1)
	c.Input.started <- int(k)
	select {
	case <-c.Input.release:
		return int(k), nil
	case <-c.Done():
		return 0, c.Err()
	}
}
func (blockingKey) Equal(a, b int) bool { return a == b }

func blockingTransaction(t *testing.T) (*Transaction[*blockingInput], *blockingInput) {
	t.Helper()
	in := &blockingInput{started: make(chan int, 8), release: make(chan struct{})}
	tx, err := NewEngine[*blockingInput]().Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return tx, in
}

func TestCancelOneSharedRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		ctx, cancel := context.WithCancel(t.Context())
		first, second := make(chan error, 1), make(chan int, 1)
		go func() { _, err := ComputeContext(ctx, tx, blockingKey(7)); first <- err }()
		<-in.started
		go func() { v, _ := ComputeContext(t.Context(), tx, blockingKey(7)); second <- v }()
		synctest.Wait()
		cancel()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		close(in.release)
		if v := <-second; v != 7 || in.calls.Load() != 1 {
			t.Fatal(v, in.calls.Load())
		}
		if v, err := Compute(tx, blockingKey(7)); v != 7 || err != nil || in.calls.Load() != 1 {
			t.Fatal(v, err, in.calls.Load())
		}
	})
}

func TestCancelLastSharedRequestAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 2)
		for range 2 {
			go func() { _, err := ComputeContext(ctx, tx, blockingKey(3)); result <- err }()
		}
		synctest.Wait()
		cancel()
		for range 2 {
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if len(tx.engine.graph.nodes) != 0 || in.calls.Load() != 1 {
			t.Fatal("cancelled work published or repeated")
		}
		close(in.release)
		if v, err := ComputeContext(t.Context(), tx, blockingKey(3)); err != nil || v != 3 || in.calls.Load() != 2 {
			t.Fatal(v, err, in.calls.Load())
		}
	})
}

func TestTypedParallelRootsShareWorkAndPreserveOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		go func() { <-in.started; <-in.started; close(in.release) }()
		got, err := ComputeMany(tx, []blockingKey{2, 1, 2}, 2)
		if err != nil || !slices.Equal(got, []int{2, 1, 2}) || in.calls.Load() != 2 {
			t.Fatal(got, err, in.calls.Load())
		}
	})
}
