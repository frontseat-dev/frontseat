package dice

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"
	"testing/synctest"
)

type joined int

func (joined) Equal(a, b []int) bool { return slices.Equal(a, b) }
func (k joined) Compute(c *Computations[*blockingInput]) ([]int, error) {
	if k == 0 {
		return ComputeJoin(c, []blockingKey{2, 1, 2})
	}
	_, err := ComputeJoin(c, []joined{0, k})
	return nil, err
}

func TestNestedJoinSharesAndOrdersReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		go func() { <-in.started; <-in.started; close(in.release) }()
		got, err := ComputeMany(tx, []joined{0}, 2)
		if err != nil || !slices.Equal(got[0], []int{2, 1, 2}) || in.calls.Load() != 2 {
			t.Fatal(got, err, in.calls.Load())
		}
		u := tx.engine.Updater(in)
		ChangedTo(u, blockingKey(2), 8)
		next, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		v, err := Compute(next, joined(0))
		if err != nil || !slices.Equal(v, []int{8, 1, 8}) {
			t.Fatal(v, err)
		}
	})
}

func TestNestedJoinRejectsParentCycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		close(in.release)
		if _, err := ComputeMany(tx, []joined{1}, 4); !errors.Is(err, ErrCycle) || tx.engine.graph.nodeCount() != 0 {
			t.Fatal(err)
		}
		if _, err := ComputeMany(tx, []joined{0}, 4); err != nil {
			t.Fatal(err)
		}
	})
}

type branch int

func (branch) Equal(a, b int) bool { return a == b }
func (k branch) Compute(c *Computations[*blockingInput]) (int, error) {
	if k >= 4 {
		return Compute(c, blockingKey(k))
	}
	values, err := ComputeJoin(c, []branch{2 * k, 2*k + 1})
	if err != nil {
		return 0, err
	}
	return values[0] + values[1], nil
}

func TestNestedJoinRespectsSharedLimit(t *testing.T) {
	for _, limit := range []int{1, 2, 3, 4} {
		synctest.Test(t, func(t *testing.T) {
			tx, in := blockingTransaction(t)
			done := make(chan error, 1)
			go func() {
				values, err := ComputeMany(tx, []branch{1}, limit)
				if err == nil && !slices.Equal(values, []int{22}) {
					t.Errorf("sum = %v", values)
				}
				done <- err
			}()
			synctest.Wait()
			started := len(in.started)
			close(in.release)
			if err := <-done; err != nil || started != limit {
				t.Fatalf("limit %d started %d, error %v", limit, started, err)
			}
		})
	}
}

type failingBranch int

var errBranch = errors.New("branch failed")

func (failingBranch) Equal(a, b int) bool { return a == b }
func (k failingBranch) Compute(c *Computations[*blockingInput]) (int, error) {
	switch k {
	case 0:
		values, err := ComputeJoin(c, []failingBranch{1, 2})
		if err != nil {
			return 0, err
		}
		return values[0] + values[1], nil
	case 1:
		select {
		case <-c.Input.started:
			return 0, errBranch
		case <-c.Done():
			return 0, c.Err()
		}
	default:
		return Compute(c, blockingKey(2))
	}
}

func TestFailedJoinCancelsSiblingAndRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		keys := []failingBranch{0}
		if _, err := ComputeMany(tx, keys, 2); !errors.Is(err, errBranch) || tx.engine.graph.nodeCount() != 0 {
			t.Fatal(err)
		}
		close(in.release)
		u := tx.engine.Updater(in)
		ChangedTo(u, failingBranch(1), 1)
		next, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ComputeMany(next, keys, 2); err != nil || !slices.Equal(got, []int{3}) || in.calls.Load() != 2 {
			t.Fatal(got, err, in.calls.Load())
		}
	})
}

// Buck2 epoch/worker/tests.rs checks independent branches eagerly. Record
// the join even when the first evaluation only has one worker.
func TestBuck2ParallelDependencyRevalidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, original := blockingTransaction(t)
		close(original.release)
		if _, err := Compute(tx, joined(0)); err != nil {
			t.Fatal(err)
		}
		e := tx.engine
		tx.Close()
		in := &blockingInput{started: make(chan int, 3), release: make(chan struct{})}
		u := e.Updater(in)
		for _, key := range []blockingKey{1, 2} {
			if err := Changed(u, key); err != nil {
				t.Fatal(err)
			}
		}
		next, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		done := make(chan error, 1)
		go func() {
			got, err := ComputeMany(next, []joined{0}, 2)
			if err == nil && !slices.Equal(got[0], []int{2, 1, 2}) {
				t.Error(got)
			}
			done <- err
		}()
		synctest.Wait()
		if len(in.started) != 2 {
			t.Errorf("only %d of two independent reads started", len(in.started))
		}
		close(in.release)
		if err := <-done; err != nil || in.calls.Load() != 2 {
			t.Fatal(err, in.calls.Load())
		}
	})
}

type guardedJoin struct{}

func (guardedJoin) Equal(a, b int) bool { return a == b }
func (guardedJoin) Compute(c *Computations[*blockingInput]) (int, error) {
	enabled, err := Compute(c, blockingKey(0))
	if err != nil || enabled == 0 {
		return 0, err
	}
	values, err := ComputeJoin(c, []blockingKey{1, 2})
	if err != nil {
		return 0, err
	}
	return values[0] + values[1], nil
}

func TestChangedSelectorSkipsObsoleteJoin(t *testing.T) {
	e := NewEngine[*blockingInput]()
	in := &blockingInput{started: make(chan int, 4), release: make(chan struct{})}
	close(in.release)
	for _, enabled := range []int{1, 0} {
		u := e.Updater(in)
		if err := ChangedTo(u, blockingKey(0), enabled); err != nil {
			t.Fatal(err)
		}
		if enabled == 0 {
			for _, k := range []blockingKey{1, 2} {
				if err := Changed(u, k); err != nil {
					t.Fatal(err)
				}
			}
		}
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		v, err := ComputeMany(tx, []guardedJoin{{}}, 2)
		tx.Close()
		if err != nil || v[0] != enabled*3 || in.calls.Load() != 2 {
			t.Fatal(enabled, v, err, in.calls.Load())
		}
	}
}

// Adapted from Buck2 903bfd7a61 epoch/worker/tests.rs under compare/LICENSE-MIT.
// Copyright (c) Meta Platforms, Inc. and affiliates.
// The root reads 0..2, three parallel series starting at 3, 8 and 13,
// then 18 and 19. A change at 9 ends its own series and the root early.
type eagerKey int
type eagerInputs struct {
	fail    bool
	seen    chan eagerKey
	release chan struct{}
}

func (eagerKey) Equal(a, b int) bool { return a == b }
func (k eagerKey) Compute(c *Computations[*eagerInputs]) (int, error) {
	switch k {
	case -1:
		for i := eagerKey(0); i < 3; i++ {
			if _, err := Compute(c, i); err != nil {
				return 0, err
			}
		}
		branches, err := ComputeJoin(c, []eagerKey{-3, -8, -13})
		if err != nil {
			return 0, err
		}
		if branches[1] != 0 {
			return branches[1], nil
		}
		if _, err := Compute(c, eagerKey(18)); err != nil {
			return 0, err
		}
		return Compute(c, eagerKey(19))
	case -3, -8, -13:
		start := -k
		if _, err := Compute(c, start); err != nil {
			return 0, err
		}
		if v, err := Compute(c, start+1); v != 0 || err != nil {
			return v, err
		}
		if _, err := ComputeJoin(c, []eagerKey{start + 2, start + 3}); err != nil {
			return 0, err
		}
		return Compute(c, start+4)
	}
	if c.Input.seen != nil {
		c.Input.seen <- k
		switch k {
		case 3, 13:
			select {
			case <-c.Input.release:
				if k == 3 && c.Input.fail {
					return 0, errBranch
				}
			case <-c.Done():
				return 0, c.Err()
			}
		case 9:
			return 1, nil
		}
	}
	return 0, nil
}

func TestBuck2EagerParallelBranches(t *testing.T) {
	for name, want := range map[string]error{"complete": nil, "failed": errBranch, "cancelled": context.Canceled} {
		t.Run(name, func(t *testing.T) { checkEagerBranches(t, want) })
	}
}

func checkEagerBranches(t *testing.T, want error) {
	synctest.Test(t, func(t *testing.T) {
		changed := make(chan struct{}, 1)
		e := NewEngineWithOptions[*eagerInputs](Options{Event: func(ev Event) {
			if ev.Kind == CheckDepsFinished && ev.Key == eagerKey(-1) {
				changed <- struct{}{}
			}
		}})
		first, err := e.Updater(new(eagerInputs)).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if v, err := Compute(first, eagerKey(-1)); err != nil || v != 0 {
			t.Fatal(v, err)
		}
		first.Close()
		in := &eagerInputs{fail: want == errBranch, seen: make(chan eagerKey, 20), release: make(chan struct{})}
		u := e.Updater(in)
		for i := range 20 {
			if err := Changed(u, eagerKey(i)); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		tx, err := u.Commit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		done := make(chan error, 1)
		go func() {
			v, err := ComputeMany(tx, []eagerKey{-1}, 6)
			if err == nil && !slices.Equal(v, []int{1}) {
				t.Errorf("root returned %v", v)
			}
			done <- err
		}()
		synctest.Wait()
		if len(changed) != 1 || len(done) != 0 {
			t.Error("root validation must report change while both siblings are blocked")
		}
		before := drainEagerKeys(in.seen)
		if want == context.Canceled {
			cancel()
		} else {
			close(in.release)
		}
		if err := <-done; !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
		if !slices.Equal(before, []eagerKey{0, 1, 2, 3, 8, 9, 13}) {
			t.Fatalf("before release: %v", before)
		}
		if want != nil {
			id := query[*eagerInputs, int, eagerKey]{9}
			if tx.graph.current(id, tx.graph.node(id)) {
				t.Fatal("failed join published the changed leaf")
			}
			return
		}
		after := drainEagerKeys(in.seen)
		if !slices.Equal(after, []eagerKey{4, 5, 6, 7, 14, 15, 16, 17}) {
			t.Fatalf("after release: %v", after)
		}
	})
}

func drainEagerKeys(seen chan eagerKey) []eagerKey {
	keys := make([]eagerKey, len(seen))
	for i := range keys {
		keys[i] = <-seen
	}
	slices.Sort(keys)
	return keys
}

func TestRequestJoinOverlapsAndSharesInputs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		defer tx.Close()
		done := make(chan error, 1)
		go func() {
			got, err := ComputeContext(t.Context(), tx, joined(0))
			if err == nil && !slices.Equal(got, []int{2, 1, 2}) {
				t.Errorf("order %v", got)
			}
			done <- err
		}()
		synctest.Wait()
		if n := in.calls.Load(); n != 2 {
			t.Errorf("got %d concurrent reads, want two", n)
		}
		close(in.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if _, err := ComputeContext(t.Context(), tx, joined(1)); !errors.Is(err, ErrCycle) {
			t.Fatal(err)
		}
	})
}

func TestRequestValidationObserverExitDrainsJoin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		exited := make(chan struct{})
		e := NewEngineWithOptions[*blockingInput](Options{Event: func(ev Event) {
			if ev.Kind == CheckDepsFinished && ev.Key == joined(0) {
				close(exited)
				runtime.Goexit()
			}
		}})
		in := &blockingInput{started: make(chan int, 4), release: make(chan struct{})}
		close(in.release)
		tx, err := e.Updater(in).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ComputeContext(t.Context(), tx, joined(0)); err != nil {
			t.Fatal(err)
		}
		tx.Close()
		next := &blockingInput{started: make(chan int, 4), release: make(chan struct{})}
		u := e.Updater(next)
		if err := ChangedTo(u, blockingKey(2), 9); err != nil {
			t.Fatal(err)
		}
		if err := Changed(u, blockingKey(1)); err != nil {
			t.Fatal(err)
		}
		tx, err = u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		_, err = ComputeContext(t.Context(), tx, joined(0))
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		select {
		case <-exited:
		default:
			t.Error("observer did not exit")
		}
	})
}
