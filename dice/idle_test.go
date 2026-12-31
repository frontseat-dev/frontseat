// Adapted from Buck2 903bfd7a61, epoch/tests/general.rs and core/internals.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestBuck2IdleRespectsActiveTransactions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		e := tx.engine
		done := make(chan error, 1)
		go func() { _, err := ComputeContext(t.Context(), tx, blockingKey(1)); done <- err }()
		<-in.started
		if !e.IsIdle() || e.WaitForIdle(t.Context()) != nil {
			t.Error("an active transaction counted as pending cancellation")
		}
		close(in.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !e.IsIdle() || e.WaitForIdle(t.Context()) != nil {
			t.Fatal("completed work counted as pending cancellation")
		}
		tx.Close()
	})
}

// Hold the cancelled worker in cleanup. The caller may have already left
// before Close, or Close itself may cancel a running request.
func drainingView(t *testing.T, e *Engine[*blockingInput], detached bool) (*blockingInput, chan struct{}) {
	t.Helper()
	in := &blockingInput{release: make(chan struct{})}
	tx, err := e.Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _, err := ComputeContext(ctx, tx, cleanupKey(1)); done <- err }()
	synctest.Wait()
	if detached {
		cancel()
		synctest.Wait()
		if !e.IsIdle() {
			t.Error("individual cancellation in a live view affected idle state")
		}
	}
	if in.calls.Load() != 1 {
		t.Fatal("worker did not run")
	}
	closed := make(chan struct{})
	go func() { tx.Close(); close(closed) }()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	synctest.Wait()
	if e.IsIdle() {
		t.Error("Close is waiting for cancellation but the engine reports idle")
	}
	return in, closed
}

func TestBuck2WaitForIdleAfterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := NewEngine[*blockingInput]()
		in, closed := drainingView(t, e, true)
		ctx, cancel := context.WithCancel(t.Context())
		wait := make(chan error, 2)
		go func() { wait <- e.WaitForIdle(ctx) }()
		go func() { wait <- e.WaitForIdle(t.Context()) }()
		synctest.Wait()
		if len(wait) != 0 {
			t.Error("wait returned during cancellation")
		}
		cancel()
		if err := <-wait; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if e.IsIdle() {
			t.Error("cancelled waiter affected cleanup")
		}
		close(in.release)
		<-closed
		if err := <-wait; err != nil || !e.IsIdle() {
			t.Fatal(err)
		}
		retry, err := e.Updater(in).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer retry.Close()
		if got, err := Compute(retry, cleanupKey(1)); err != nil || got != 2 {
			t.Fatal(got, err)
		}
	})
}

func TestIdleWaitSnapshotsPendingCancellations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := NewEngine[*blockingInput]()
		first, closed1 := drainingView(t, e, false)
		second, closed2 := drainingView(t, e, false)
		done := make(chan error, 1)
		go func() { done <- e.WaitForIdle(t.Context()) }()
		synctest.Wait()
		third, closed3 := drainingView(t, e, false)
		close(second.release)
		<-closed2
		synctest.Wait()
		if len(done) != 0 {
			t.Error("missed the first pending cancellation")
		}
		close(first.release)
		<-closed1
		synctest.Wait()
		if len(done) != 1 || e.IsIdle() {
			t.Error("later cancellation changed the original wait")
		}
		close(third.release)
		<-closed3
		if err := <-done; err != nil || !e.IsIdle() {
			t.Fatal(err)
		}
	})
}

type idleBatch struct{}

func (idleBatch) Equal(a, b int) bool { return a == b }
func (idleBatch) Compute(c *Computations[*blockingInput]) (int, error) {
	c.Input.started <- 1
	<-c.Done()
	c.Input.started <- 2
	<-c.Input.release
	return 0, c.Err()
}

func TestIdleBatchReportsCancellationDuringCleanup(t *testing.T) {
	tx, in := blockingTransaction(t)
	e := tx.engine
	result := make(chan error, 1)
	go func() { _, err := Compute(tx, idleBatch{}); result <- err }()
	<-in.started
	closed := make(chan struct{})
	go func() { tx.Close(); close(closed) }()
	<-in.started
	if e.IsIdle() {
		t.Error("running batch cancellation was not tracked")
	}
	close(in.release)
	<-closed
	if err := <-result; !errors.Is(err, context.Canceled) || !e.IsIdle() {
		t.Fatalf("after Close, idle=%v, error=%v", e.IsIdle(), err)
	}
}

type idlePage struct{ numberKey }

func (idlePage) Compute(*Computations[*blockingInput]) (uint64, error) { return 1, nil }

type stalledPageWrite struct {
	PageStore
	started, release chan struct{}
}

func (s stalledPageWrite) Put(ctx context.Context, _ [32]byte, _ []byte) error {
	close(s.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
		return nil
	}
}

func TestIdleDuringPageOut(t *testing.T) {
	old, in := blockingTransaction(t)
	e := old.engine
	go func() { _, _ = Compute(old, idleBatch{}) }()
	<-in.started
	head, err := e.Updater(new(blockingInput)).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compute(head, idlePage{}); err != nil {
		t.Fatal(err)
	}
	head.Close()
	// Stall the current head's page write while the older view cancels.
	store := stalledPageWrite{started: make(chan struct{}), release: make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	written := make(chan error, 1)
	go func() { _, err := e.PageOut(ctx, store, nil); written <- err }()
	select {
	case <-store.started:
	case err := <-written:
		t.Fatalf("page write did not start: %v", err)
	}
	closed := make(chan struct{})
	go func() { old.Close(); close(closed) }()
	<-in.started
	if e.IsIdle() {
		t.Error("cleanup not visible during page write")
	}
	close(in.release)
	if err := e.WaitForIdle(ctx); err != nil {
		t.Error(err)
	}
	close(store.release)
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	<-closed
}
